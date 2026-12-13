<script lang="ts">
  import type { StorylineSourceTarget } from '../storyline/api'
  import type { SliderPosition } from '../explorer/store.svelte'
  import {
    describeEdge,
    foldRelations,
    normalizeTransitions,
    sortedRelationScenes,
    validFoldEdges,
    type RelationEdge,
    type RelationSceneRef,
    type RelationTransition,
  } from './fold'
  import { computeStablePositions } from './layout'

  let {
    characters = [],
    transitions = [],
    edges: edgesProp,
    scenes = [],
    slider,
    selectedCharacterId,
    onSelectCharacter,
    onSliderChange,
    onOpenSource,
    status = 'ready',
    error = '',
    onRetry,
  }: {
    characters?: readonly { id: string; name: string }[]
    transitions?: readonly RelationTransition[]
    edges?: readonly RelationEdge[]
    scenes?: readonly RelationSceneRef[]
    // Controlled when the prop is present at all (including null,
    // as Explorer passes): internal slider state is then ignored
    // entirely and only onSliderChange reports movement.
    slider?: SliderPosition | null
    selectedCharacterId?: string | null
    onSelectCharacter?: (characterId: string) => void
    onSliderChange?: (position: SliderPosition) => void
    onOpenSource?: (target: StorylineSourceTarget) => void
    status?: 'loading' | 'ready' | 'empty' | 'error'
    error?: string
    onRetry?: () => void
  } = $props()

  // Slider points: 0 is "before the first recorded point", 1..N are
  // as-of each scene (or each transition chapter when no scenes).
  const points = $derived.by(() => {
    if (scenes.length) {
      return sortedRelationScenes(scenes).map((scene, i) => ({
        sceneId: scene.id,
        chapter: scene.chapter ?? scene.start_chapter,
        label: `As of scene ${i + 1}${scene.chapter ?? scene.start_chapter ? ` · Chapter ${scene.chapter ?? scene.start_chapter}` : ''}`,
      }))
    }
    const chapters = [...new Set(normalizeTransitions(transitions).map((t) => t.chapter))].sort(
      (a, b) => a - b,
    )
    return chapters.map((chapter) => ({
      sceneId: undefined as string | undefined,
      chapter,
      label: `As of chapter ${chapter}`,
    }))
  })
  const maxIndex = $derived(points.length)

  let internalIndex = $state<number | null>(null)
  let internalSelected = $state<string | null>(null)

  const controlledIndex = $derived.by(() => {
    if (!slider) return null
    if (slider.index !== null && slider.index !== undefined) return slider.index
    if (slider.sceneId) {
      const at = points.findIndex((p) => p.sceneId === slider.sceneId)
      return at >= 0 ? at + 1 : null
    }
    if (slider.chapter !== null && slider.chapter !== undefined) {
      return points.filter((p) => (p.chapter ?? 0) <= (slider.chapter as number)).length
    }
    return null
  })
  const isControlled = $derived(slider !== undefined)
  const sliderIndex = $derived(
    Math.min(
      maxIndex,
      Math.max(0, isControlled ? (controlledIndex ?? maxIndex) : (internalIndex ?? maxIndex)),
    ),
  )
  const currentPoint = $derived(sliderIndex > 0 ? points[sliderIndex - 1] : undefined)
  const sliderLabel = $derived(
    sliderIndex === 0
      ? 'Before the first recorded change'
      : (currentPoint?.label ?? 'Current relationships'),
  )

  const cleanTransitions = $derived(normalizeTransitions(transitions))
  const characterIds = $derived(characters.map((c) => c.id))
  // Edges-only callers (a pre-folded server view) get their latest
  // fold rendered at every slider position, honestly labelled —
  // scrubbing needs transitions.
  const edgesOnly = $derived(cleanTransitions.length === 0 && (edgesProp?.length ?? 0) > 0)
  const validEdgesProp = $derived(
    validFoldEdges(edgesProp ?? [], {
      characterIds,
      scenes: scenes.length ? scenes : undefined,
    }),
  )
  const visibleEdges = $derived.by(() => {
    if (edgesOnly) return validEdgesProp
    if (sliderIndex === 0) return []
    if (cleanTransitions.length) {
      return foldRelations(cleanTransitions, {
        sceneId: currentPoint?.sceneId ?? null,
        chapter: currentPoint?.sceneId ? null : (currentPoint?.chapter ?? null),
        scenes: scenes.length ? scenes : undefined,
        characterIds,
      })
    }
    return []
  })

  // Positions depend on the cast alone — never on the slider.
  const positions = $derived(computeStablePositions(characters))
  const names = $derived(new Map(characters.map((c) => [c.id, c.name] as const)))
  const effectiveSelected = $derived(
    selectedCharacterId !== undefined ? selectedCharacterId : internalSelected,
  )
  const renderedEdges = $derived(
    visibleEdges.flatMap((edge) => {
      const from = positions.get(edge.from_character_id)
      const to = positions.get(edge.to_character_id)
      if (!from || !to) return []
      return [{ edge, from, to, label: describeEdge(edge, names) }]
    }),
  )

  function positionFor(index: number): SliderPosition {
    if (index <= 0) return { index: 0, sceneId: null, chapter: null }
    const point = points[index - 1]
    return {
      index,
      sceneId: point?.sceneId ?? null,
      chapter: point?.chapter ?? null,
    }
  }

  function setSliderValue(value: number) {
    if (!isControlled) internalIndex = value
    onSliderChange?.(positionFor(value))
  }

  function handleSlider(event: Event) {
    setSliderValue(Number((event.currentTarget as HTMLInputElement).value))
  }

  // Explicit keyboard stepping (preventDefault stops the native
  // step so arrows move exactly one point in real browsers too).
  function handleSliderKeydown(event: KeyboardEvent) {
    const delta =
      event.key === 'ArrowLeft' || event.key === 'ArrowDown'
        ? -1
        : event.key === 'ArrowRight' || event.key === 'ArrowUp'
          ? 1
          : null
    let next: number | null = null
    if (delta !== null) next = sliderIndex + delta
    else if (event.key === 'Home') next = 0
    else if (event.key === 'End') next = maxIndex
    if (next === null) return
    event.preventDefault()
    setSliderValue(Math.min(maxIndex, Math.max(0, next)))
  }

  function select(id: string) {
    if (selectedCharacterId === undefined) internalSelected = id
    onSelectCharacter?.(id)
  }

  const dense = $derived(characters.length > 14)
  function displayLabel(name: string): string {
    return dense && name.length > 14 ? name.slice(0, 13) + '…' : name
  }

  function openEdge(edge: RelationEdge) {
    onOpenSource?.({ chapter: edge.chapter, quote: edge.quote, passage: edge.passage })
  }
</script>

<section class="relationships" aria-labelledby="relationships-title">
  <h3 id="relationships-title" tabindex="-1">Relationships</h3>

  {#if status === 'loading'}
    <p role="status">Loading relationships…</p>
  {:else if status === 'error'}
    <div>
      <p role="alert">{error || 'Relationships unavailable.'}</p>
      {#if onRetry}<button type="button" class="tool" onclick={onRetry}>Retry</button>{/if}
    </div>
  {:else if characters.length === 0}
    <p class="muted">No characters in this scope yet.</p>
  {:else}
    <div class="slider-row">
      <label for="relationship-slider">Relationship time</label>
      <input
        id="relationship-slider"
        type="range"
        min="0"
        max={maxIndex}
        step="1"
        value={sliderIndex}
        disabled={maxIndex === 0 || edgesOnly}
        aria-label="Relationship time"
        aria-valuetext={sliderLabel}
        aria-describedby="relationship-slider-status"
        oninput={handleSlider}
        onchange={handleSlider}
        onkeydown={handleSliderKeydown}
      />
      <span id="relationship-slider-status" aria-live="polite">
        {sliderLabel} · {visibleEdges.length}
        {visibleEdges.length === 1 ? 'edge' : 'edges'}
      </span>
    </div>
    {#if edgesOnly}
      <p class="muted">showing latest recorded relationships (scrub unavailable for pre-folded data)</p>
    {/if}

    <div class="graph" class:dense data-testid="relationship-graph">
      <svg aria-hidden="true" viewBox="0 0 100 64" preserveAspectRatio="none">
        <defs>
          <marker id="relationship-arrow" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="7" markerHeight="7" orient="auto-start-reverse">
            <path d="M0 0L10 5L0 10z" fill="var(--accent)" />
          </marker>
        </defs>
        {#each renderedEdges as rendered (rendered.label)}
          <line
            class="edge"
            class:directed={rendered.edge.direction === 'directed'}
            x1={rendered.from.x}
            y1={rendered.from.y}
            x2={rendered.to.x}
            y2={rendered.to.y}
            marker-end={rendered.edge.direction === 'directed' ? 'url(#relationship-arrow)' : undefined}
          />
        {/each}
      </svg>
      {#each characters as character (character.id)}
        {@const pos = positions.get(character.id)}
        {#if pos}
          <button
            type="button"
            class="node"
            class:selected={effectiveSelected === character.id}
            style:left={`${pos.x}%`}
            style:top={`${(pos.y / 64) * 100}%`}
            data-character-id={character.id}
            data-x={pos.x}
            data-y={pos.y}
            aria-pressed={effectiveSelected === character.id}
            aria-label={`Select ${character.name} in the atlas`}
            onclick={() => select(character.id)}
          >
            <span class="initial" aria-hidden="true">{character.name.charAt(0)}</span>
          </button>
          <span class="node-label" style:left={`${pos.x}%`} style:top={`${(pos.y / 64) * 100}%`} aria-hidden="true">{displayLabel(character.name)}</span>
        {/if}
      {/each}
    </div>

    {#if visibleEdges.length === 0}
      <p class="muted">
        {maxIndex === 0 && !edgesOnly
          ? "Relationship extraction hasn't run for this edition yet."
          : 'No relationships recorded yet at this point.'}
      </p>
    {:else}
      <ul class="edge-list" aria-label="Visible relationships">
        {#each visibleEdges as edge (describeEdge(edge, names))}
          <li>
            <button type="button" class="edge-button" onclick={() => openEdge(edge)}>
              {describeEdge(edge, names)} · Chapter {edge.chapter}
            </button>
          </li>
        {/each}
      </ul>
    {/if}
  {/if}
</section>

<style>
  .relationships {
    margin-top: 20px;
    border-top: 1px solid var(--line);
    padding-top: 16px;
  }
  .relationships h3 {
    font-size: 18px;
    margin-bottom: 10px;
  }
  .muted {
    color: var(--dim);
    font-size: 14px;
  }
  .slider-row {
    display: flex;
    align-items: center;
    gap: 12px;
    flex-wrap: wrap;
    margin-bottom: 12px;
    font-size: 14px;
  }
  .slider-row input[type='range'] {
    flex: 1;
    min-width: 140px;
    cursor: pointer;
    accent-color: var(--accent);
  }
  .graph {
    position: relative;
    height: 240px;
    border: 1px solid var(--line);
    border-radius: 12px;
    background: var(--surface);
    overflow: hidden;
  }
  .graph svg {
    position: absolute;
    inset: 0;
    width: 100%;
    height: 100%;
  }
  .edge {
    stroke: var(--accent);
    stroke-width: 0.7;
    opacity: 0.75;
  }
  .node {
    position: absolute;
    transform: translate(-50%, -50%);
    width: 42px;
    height: 42px;
    border-radius: 50%;
    border: 2px solid var(--line);
    background: var(--ground);
    color: var(--text);
    font-weight: 650;
    z-index: 1;
  }
  .node.selected {
    border-color: var(--accent);
    background: var(--accent-soft);
  }
  .node-label {
    position: absolute;
    transform: translate(-50%, 24px);
    font-size: 12px;
    color: var(--dim);
    white-space: nowrap;
    pointer-events: none;
  }
  .graph.dense {
    height: 300px;
  }
  .graph.dense .node {
    width: 26px;
    height: 26px;
    font-size: 11px;
    border-width: 1px;
  }
  .graph.dense .node-label {
    font-size: 10px;
    max-width: 72px;
    overflow: hidden;
    text-overflow: ellipsis;
  }
  .edge-list {
    list-style: none;
    margin: 10px 0 0;
    padding: 0;
    display: flex;
    flex-direction: column;
    gap: 6px;
  }
  .edge-button {
    border: 1px solid var(--line);
    border-radius: 8px;
    padding: 7px 10px;
    font-size: 13px;
    background: var(--ground);
    justify-content: flex-start;
    text-align: left;
  }
  .edge-button:hover {
    background: var(--sunken);
  }
  .tool {
    border: 1px solid var(--line);
    border-radius: 8px;
    padding: 6px 10px;
    font-size: 13px;
    background: var(--surface);
  }
</style>
