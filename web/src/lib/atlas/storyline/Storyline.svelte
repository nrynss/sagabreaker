<script lang="ts">
    import {
    createAxis,
    pixelsToUnits,
    unitsToPixels,
    visibleAxisRange,
    type Axis,
  } from '@nrynss/chaaya/timeline'
  import { curveBumpX, line } from 'd3'
  import { chapterToUnit, computeStorylineLayout, fitAxis, zoomAxisClamped, type LayoutPoint } from '../layout/layout'
  import {
    createFixtureStorylineSource,
    fixtureStorylineData,
  } from './fixtures'
  import { hasStoredChildren, visibleBeats } from './expansion'
  import { svgDataUrl, type AtlasIllustration } from '../illustrations/api'
  import {
    sliceStorylineData,
    type AtlasBeat,
    type StorylineData,
    type StorylineSource,
    type StorylineSourceTarget,
  } from './api'

  let {
    source,
    data: initialData,
    onOpenSource,
    maxVisible,
    pinned: initialPinned = [],
    currentChapter,
    partial,
    partialThroughChapter = 2,
    selectedCharacterId: controlledCharacterId,
    selectedBeatId: controlledBeatId,
    onSelectionChange,
    scopeKey,
    portraits = [],
  }: {
    source?: StorylineSource
    data?: StorylineData
    onOpenSource?: (target: StorylineSourceTarget) => void
    maxVisible?: number
    pinned?: string[]
    currentChapter?: number
    partial?: boolean
    partialThroughChapter?: number
    // Optional controlled selection (T5.2 explorer store). When
    // either prop is provided (including null), the explorer owns
    // the selection and this component mirrors it; user selections
    // here are reported back through onSelectionChange. Omitting
    // both keeps the original uncontrolled behaviour.
    selectedCharacterId?: string | null
    selectedBeatId?: string | null
    onSelectionChange?: (selection: { characterId: string | null; beatId: string | null }) => void
    // Scope identity from the explorer: changing it clears local
    // selection/expansion so no previous-scope label can linger.
    scopeKey?: string
    // Drawn portraits by character, shown beside the lane list.
    portraits?: AtlasIllustration[]
  } = $props()

  const VIEW_WIDTH = 720
  const LABEL_WIDTH = 132
  const PLOT_WIDTH = VIEW_WIDTH - LABEL_WIDTH - 16
  const TOP = 40
  const ROW = 28
  const BOTTOM = 26
  const COLORS = ['var(--rust)', 'var(--teal)', 'var(--gold)', 'var(--accent)', 'var(--dim)']

  // Portraits drawn for the cast, keyed by character. Rendered as tiny
  // images beside the lane list's names (decorative there: the name is
  // the label; the full caption lives in the explorer's portrait list).
  const portraitByCharacter = $derived.by(() => {
    const map = new Map<string, AtlasIllustration>()
    for (const p of portraits) {
      if (p.character_id) map.set(p.character_id, p)
    }
    return map
  })
  function portraitSrc(characterId: string): string | null {
    const p = portraitByCharacter.get(characterId)
    return p ? svgDataUrl(p.svg) : null
  }

  let status = $state<'loading' | 'ready' | 'empty' | 'error'>('loading')
  let storyData = $state<StorylineData | null>(null)
  let loadError = $state('')
  let pinnedIds = $state<string[]>([])
  let selectedCharacterId = $state<string | null>(null)
  let focusedCharacterId = $state<string | null>(null)
  let selectedBeatId = $state<string | null>(null)
  let focusedBeatId = $state<string | null>(null)
  let expandedBeatIds = $state<string[]>([])
  let axis = $state<Axis>(createAxis(80, -0.5))
  let homeAxis = $state<Axis>(createAxis(80, -0.5))

  let generation = 0
  let primedPinned = false
  let controller: AbortController | undefined

  function notifySelection() {
    onSelectionChange?.({ characterId: selectedCharacterId, beatId: selectedBeatId })
  }

  function applyData(loaded: StorylineData) {
    if (!primedPinned) {
      pinnedIds = [...initialPinned]
      primedPinned = true
    }
    storyData = loaded
    const visible = partial ? sliceStorylineData(loaded, partialThroughChapter) : loaded
    status = visible.scenes.length ? 'ready' : 'empty'
    // Controlled mode: a remounted storyline (e.g. after a mobile
    // tab switch) adopts the shared selection instead of clearing it.
    selectedCharacterId = controlledCharacterId !== undefined ? controlledCharacterId : null
    focusedCharacterId = controlledCharacterId ?? null
    selectedBeatId = controlledBeatId !== undefined ? controlledBeatId : null
    focusedBeatId = controlledBeatId ?? null
    expandedBeatIds = []
    const fit = fitAxis(Math.max(1, visible.scenes.length), PLOT_WIDTH)
    axis = fit
    homeAxis = fit
  }

  async function load() {
    const gen = ++generation
    controller?.abort()
    controller = new AbortController()
    if (initialData) {
      applyData(initialData)
      return
    }
    status = 'loading'
    loadError = ''
    try {
      const active = source ?? createFixtureStorylineSource(fixtureStorylineData())
      const loaded = await active.load(controller.signal)
      if (gen !== generation || controller.signal.aborted) return
      applyData(loaded)
    } catch (error) {
      if (gen !== generation || controller.signal.aborted) return
      status = 'error'
      loadError = error instanceof Error ? error.message : 'Storyline unavailable.'
    }
  }

  // Load on mount, and reload whenever the source/data prop
  // identity changes (the guard stops the initial run double-loading).
  let effectPrimed = false
  let lastSource: StorylineSource | undefined
  let lastData: StorylineData | undefined
  $effect(() => {
    const activeSource = source
    const activeData = initialData
    if (effectPrimed && activeSource === lastSource && activeData === lastData) return
    effectPrimed = true
    lastSource = activeSource
    lastData = activeData
    void load()
    return () => {
      generation += 1
      controller?.abort()
    }
  })

  // Controlled-selection sync (T5.2). Runs before render so a new
  // scope never flashes previous-scope selection, and an externally
  // selected character (answer mention, relationship node) lands
  // here without a duplicate source of truth. Uncontrolled usage
  // (both props undefined, no scopeKey) is untouched.
  let syncPrimed = false
  let lastScopeKey: string | undefined
  $effect.pre(() => {
    const cc = controlledCharacterId
    const cb = controlledBeatId
    const sk = scopeKey
    if (!syncPrimed) {
      syncPrimed = true
      lastScopeKey = sk
      return
    }
    if (sk !== undefined && sk !== lastScopeKey) {
      lastScopeKey = sk
      selectedCharacterId = cc ?? null
      focusedCharacterId = cc ?? null
      selectedBeatId = cb ?? null
      focusedBeatId = cb ?? null
      expandedBeatIds = []
      pinnedIds = []
      return
    }
    if (cc !== undefined && cc !== selectedCharacterId) {
      selectedCharacterId = cc
      focusedCharacterId = cc
      if (
        cc &&
        selectedBeatId &&
        !allVisibleBeats.some(
          (vb) => vb.beat.id === selectedBeatId && vb.beat.character_ids.includes(cc),
        )
      ) {
        selectedBeatId = null
        focusedBeatId = null
      }
    }
    if (cb !== undefined && cb !== selectedBeatId) {
      selectedBeatId = cb
      focusedBeatId = cb
    }
  })

  const effectiveData = $derived(
    storyData && partial ? sliceStorylineData(storyData, partialThroughChapter) : storyData,
  )
  const layout = $derived(
    effectiveData ? computeStorylineLayout(
      { characters: effectiveData.characters, scenes: effectiveData.scenes },
      { maxVisible, pinned: pinnedIds },
    ) : null,
  )
  // Display state derives from the CURRENT (sliced) layout, not the
  // load-time stored status: toggling `partial` after a sliced-empty
  // load must recompute ready/empty without a reload.
  const displayStatus = $derived.by(() => {
    if (status === 'loading' || status === 'error') return status
    if (!effectiveData) return 'loading'
    return layout && layout.scenes.length > 0 ? 'ready' : 'empty'
  })

  // Refit whenever the sliced scene count changes (partial toggle or
  // new data), so the home axis always fits what is on screen.
  const layoutSceneCount = $derived(layout?.scenes.length ?? 0)
  let lastFitSceneCount = 0
  $effect(() => {
    const count = layoutSceneCount
    if (!count || count === lastFitSceneCount) return
    lastFitSceneCount = count
    const fit = fitAxis(count, PLOT_WIDTH)
    axis = fit
    homeAxis = fit
  })

  const selectableCharacters = $derived(layout?.selectableCharacters ?? [])
  const allVisibleBeats = $derived(
    effectiveData ? visibleBeats(effectiveData.beats, effectiveData.detailBeats, expandedBeatIds) : [],
  )
  const filteredBeats = $derived(
    selectedCharacterId
      ? allVisibleBeats.filter((vb) => vb.beat.character_ids.includes(selectedCharacterId as string))
      : allVisibleBeats,
  )
  const selectedCharacter = $derived(
    selectableCharacters.find((c) => c.characterId === selectedCharacterId) ?? null,
  )
  // Roving-tabindex targets fall back to the first option when the
  // focused/selected id is absent from the current list (e.g. after
  // a character change filters the beats), so a list is never
  // keyboard-unreachable.
  const characterTabTargetId = $derived.by(() => {
    const ids = selectableCharacters.map((c) => c.characterId)
    if (focusedCharacterId && ids.includes(focusedCharacterId)) return focusedCharacterId
    if (selectedCharacterId && ids.includes(selectedCharacterId)) return selectedCharacterId
    return selectableCharacters[0]?.characterId
  })
  const beatTabTargetId = $derived.by(() => {
    const ids = filteredBeats.map((vb) => vb.beat.id)
    if (focusedBeatId && ids.includes(focusedBeatId)) return focusedBeatId
    if (selectedBeatId && ids.includes(selectedBeatId)) return selectedBeatId
    return filteredBeats[0]?.beat.id
  })
  const allBeatsById = $derived.by(() => {
    const byId = new Map<string, AtlasBeat>()
    for (const beat of [...(effectiveData?.beats ?? []), ...(effectiveData?.detailBeats ?? [])]) byId.set(beat.id, beat)
    return byId
  })
  const selectedBeat = $derived(selectedBeatId ? (allBeatsById.get(selectedBeatId) ?? null) : null)
  const selectedPinned = $derived(
    selectedCharacterId ? pinnedIds.includes(selectedCharacterId) : false,
  )
  const scenesStage = $derived(storyData?.stages.find((s) => s.stage === 'scenes'))
  // Honest empty state (T9.3): a missing or uncommitted scenes stage
  // means scene extraction hasn't run for this edition — never claim
  // the atlas is still building. A committed stage with no scenes is
  // the only genuine "ran, found none" case.
  const emptyMessage = $derived(
    scenesStage?.status === 'committed'
      ? 'No scenes recorded yet.'
      : "Scene extraction hasn't run for this edition yet. Scenes will appear here once it has.",
  )

  const range = $derived(visibleAxisRange(axis, PLOT_WIDTH))
  const inRange = (unit: number) => unit >= range.start - 1e-9 && unit <= range.end + 1e-9
  const visibleScenes = $derived(layout?.scenes.filter((s) => inRange(s.unit)) ?? [])
  // Lane names sit in the left column. Several lanes often enter at the
  // same height, so names are pushed apart to at least LABEL_GAP and
  // each is drawn in its lane's colour; the chart grows to fit them.
  const LABEL_GAP = 14
  const LABEL_CHARS = 20
  const shortName = (name: string) =>
    name.length > LABEL_CHARS ? `${name.slice(0, LABEL_CHARS - 1).trimEnd()}…` : name
  const plotHeight = $derived(Math.max(ROW, (layout?.maxGroupSize ?? 1) * ROW))
  const xForUnit = (unit: number) => LABEL_WIDTH + unitsToPixels(unit, axis)
  const yForRank = (rank: number) => TOP + rank * ROW + ROW / 2

  function unitForBeat(beat: AtlasBeat): number | undefined {
    return layout ? chapterToUnit(beat.chapter, layout.scenes) : undefined
  }
  const selectedBeatUnit = $derived(selectedBeat ? unitForBeat(selectedBeat) : undefined)

  const laneRenders = $derived(
    (layout?.lanes ?? []).map((lane, laneIndex) => {
      const points = lane.points.filter((p) => inRange(p.unit))
      const path = line<LayoutPoint>()
        .x((p) => xForUnit(p.unit))
        .y((p) => yForRank(p.rank))
        .curve(curveBumpX)
      const labelPoint = points[0] ?? lane.points[0]
      return {
        lane,
        color: COLORS[laneIndex % COLORS.length],
        points,
        d: points.length > 1 ? (path(points) ?? '') : '',
        labelY: labelPoint && inRange(labelPoint.unit) ? yForRank(labelPoint.rank) : null,
        opacity: !selectedCharacterId || selectedCharacterId === lane.characterId ? 1 : 0.22,
      }
    }),
  )
  const labelPlacements = $derived.by(() => {
    const wanted = laneRenders
      .map((lr, index) => ({ index, y: lr.labelY }))
      .filter((w): w is { index: number; y: number } => w.y !== null)
      .sort((a, b) => a.y - b.y || a.index - b.index)
    const placed = new Map<number, number>()
    let last = -Infinity
    for (const w of wanted) {
      const y = Math.max(w.y, last + LABEL_GAP)
      placed.set(w.index, y)
      last = y
    }
    return placed
  })
  const labelBottom = $derived(Math.max(0, ...labelPlacements.values()))
  const svgHeight = $derived(
    Math.max(TOP + plotHeight, labelBottom + ROW / 2) + BOTTOM,
  )
  // Chapter ticks: one label per chapter, and never closer than
  // TICK_GAP to the last one drawn, so a chapter with many scenes reads
  // once instead of as a smear of overlapping "Ch 1" labels.
  const TICK_GAP = 34
  const sceneTicks = $derived.by(() => {
    const ticks: { x: number; label: string }[] = []
    let lastChapter: number | undefined
    let lastX = -Infinity
    for (const scene of visibleScenes) {
      const x = xForUnit(scene.unit)
      const chapter = scene.chapter
      if (chapter !== undefined && chapter === lastChapter) continue
      if (x - lastX < TICK_GAP) continue
      ticks.push({ x, label: chapter ? `Ch ${chapter}` : String(scene.index + 1) })
      lastChapter = chapter
      lastX = x
    }
    return ticks
  })
  const colorByCharacter = $derived(
    new Map(laneRenders.map((lr) => [lr.lane.characterId, lr.color] as const)),
  )
  const groupRenders = $derived(
    visibleScenes.map((scene) => ({
      scene,
      x: xForUnit(scene.unit),
      ids: scene.presentVisibleIds,
      y1: scene.presentVisibleIds.length ? yForRank(0) : 0,
      y2: scene.presentVisibleIds.length ? yForRank(scene.presentVisibleIds.length - 1) : 0,
    })),
  )
  const beatMarkers = $derived(
    filteredBeats.flatMap((vb) => {
      const unit = unitForBeat(vb.beat)
      if (unit === undefined || !inRange(unit)) return []
      return [{ ...vb, x: xForUnit(unit), y: 12 + vb.depth * 11 }]
    }),
  )

  /** Plain-language chapter line for a moment: told where, and when it happens if stated. */
  function beatMeta(beat: AtlasBeat): string {
    const told = `Told in chapter ${beat.chapter}`
    return beat.chronology_chapter && beat.chronology_chapter !== beat.chapter
      ? `${told} · happens in chapter ${beat.chronology_chapter}`
      : told
  }

  const announcement = $derived(
    [
      selectedCharacter
        ? `${selectedCharacter.name} selected${selectedCharacter.pinned ? ', pinned' : ''}${selectedCharacter.visible ? '' : ', lane not shown'}`
        : '',
      selectedBeat ? `${selectedBeat.title}. ${beatMeta(selectedBeat)}` : '',
    ]
      .filter(Boolean)
      .join('. '),
  )

  function anchorUnit(): number {
    if (selectedBeatUnit !== undefined) return selectedBeatUnit
    if (selectedCharacterId && layout) {
      const lane = layout.lanes.find((l) => l.characterId === selectedCharacterId)
      const point = lane?.points.find((p) => inRange(p.unit)) ?? lane?.points[0]
      if (point) return point.unit
    }
    return (range.start + range.end) / 2
  }

  function zoomBy(factor: number) {
    if (!layout) return
    axis = zoomAxisClamped(axis, factor, anchorUnit(), PLOT_WIDTH, layout.scenes.length)
  }

  function resetZoom() {
    axis = homeAxis
  }

  function isZoomed(): boolean {
    return axis.pixelsPerUnit !== homeAxis.pixelsPerUnit || axis.origin !== homeAxis.origin
  }

  // Unified Esc chain for both lists, one step per press: beat
  // selection/focus → collapse expanded beats → reset zoom →
  // character selection/focus.
  function escapeStep() {
    if (selectedBeatId !== null || focusedBeatId !== null) {
      selectedBeatId = null
      focusedBeatId = null
    } else if (expandedBeatIds.length) {
      expandedBeatIds = []
    } else if (isZoomed()) {
      resetZoom()
    } else if (selectedCharacterId !== null || focusedCharacterId !== null) {
      selectedCharacterId = null
      focusedCharacterId = null
    }
    notifySelection()
  }

  function onWheel(event: WheelEvent) {
    if (!layout) return
    const rect = (event.currentTarget as HTMLElement).getBoundingClientRect()
    if (!rect.width) return
    const plotPixel = ((event.clientX - rect.left) * VIEW_WIDTH) / rect.width - LABEL_WIDTH
    const anchor = pixelsToUnits(plotPixel, axis)
    axis = zoomAxisClamped(axis, event.deltaY < 0 ? 1.2 : 1 / 1.2, anchor, PLOT_WIDTH, layout.scenes.length)
  }

  function selectCharacter(id: string) {
    selectedCharacterId = id
    focusedCharacterId = id
    const visibleForId = new Set(
      allVisibleBeats.filter((vb) => vb.beat.character_ids.includes(id)).map((vb) => vb.beat.id),
    )
    if (selectedBeatId && !visibleForId.has(selectedBeatId)) selectedBeatId = null
    if (focusedBeatId && !visibleForId.has(focusedBeatId)) focusedBeatId = null
    notifySelection()
  }

  function selectBeat(id: string) {
    selectedBeatId = id
    focusedBeatId = id
    notifySelection()
  }

  function togglePin(id: string) {
    pinnedIds = pinnedIds.includes(id) ? pinnedIds.filter((pinned) => pinned !== id) : [...pinnedIds, id]
  }

  function toggleExpand(id: string) {
    if (!effectiveData || !hasStoredChildren(effectiveData, id)) return
    expandedBeatIds = expandedBeatIds.includes(id)
      ? expandedBeatIds.filter((expanded) => expanded !== id)
      : [...expandedBeatIds, id]
  }

  function openBeat(id: string) {
    const beat = allBeatsById.get(id)
    if (!beat) return
    selectBeat(id)
    onOpenSource?.({ chapter: beat.chapter, beatId: beat.id, quote: beat.quote, passage: beat.passage })
  }

  function focusOption(event: Event, index: number) {
    const list = (event.currentTarget as HTMLElement).parentElement
    list?.querySelectorAll<HTMLElement>('[role="option"]')[index]?.focus()
  }

  function characterKeydown(event: KeyboardEvent, characterId: string) {
    const index = selectableCharacters.findIndex((c) => c.characterId === characterId)
    if (index < 0) return
    const count = selectableCharacters.length
    const move = (next: number) => {
      const wrapped = ((next % count) + count) % count
      selectCharacter(selectableCharacters[wrapped].characterId)
      focusOption(event, wrapped)
    }
    switch (event.key) {
      case 'ArrowDown':
      case 'ArrowRight':
        event.preventDefault()
        move(index + 1)
        break
      case 'ArrowUp':
      case 'ArrowLeft':
        event.preventDefault()
        move(index - 1)
        break
      case 'Home':
        event.preventDefault()
        move(0)
        break
      case 'End':
        event.preventDefault()
        move(count - 1)
        break
      case 'Enter':
      case ' ':
        event.preventDefault()
        selectCharacter(characterId)
        break
      case 'p':
      case 'P':
        event.preventDefault()
        selectCharacter(characterId)
        togglePin(characterId)
        break
      case 'Escape':
        event.preventDefault()
        escapeStep()
        break
    }
  }

  function beatKeydown(event: KeyboardEvent, beatId: string) {
    const index = filteredBeats.findIndex((vb) => vb.beat.id === beatId)
    if (index < 0) return
    const count = filteredBeats.length
    const move = (next: number) => {
      const wrapped = ((next % count) + count) % count
      selectBeat(filteredBeats[wrapped].beat.id)
      focusOption(event, wrapped)
    }
    switch (event.key) {
      case 'ArrowDown':
      case 'ArrowRight':
        event.preventDefault()
        move(index + 1)
        break
      case 'ArrowUp':
      case 'ArrowLeft':
        event.preventDefault()
        move(index - 1)
        break
      case 'Home':
        event.preventDefault()
        move(0)
        break
      case 'End':
        event.preventDefault()
        move(count - 1)
        break
      case 'Enter':
      case ' ':
        event.preventDefault()
        openBeat(beatId)
        break
      case 'e':
      case 'E':
        event.preventDefault()
        selectBeat(beatId)
        toggleExpand(beatId)
        break
      case 'Escape':
        event.preventDefault()
        escapeStep()
        break
    }
  }
</script>

<section class="storyline" aria-labelledby="storyline-title">
  <div class="heading">
    <h2 id="storyline-title">Storyline</h2>
    {#if displayStatus === 'ready' && layout}
      <p class="count-text">
        {layout.lanes.length} of {layout.presentCharacterCount} characters shown · {layout.scenes.length} scenes
      </p>
    {/if}
  </div>

  {#if displayStatus === 'loading'}
    <div aria-busy="true">
      <p class="loading-text" aria-live="polite">Loading storyline…</p>
      <div class="skeleton" aria-hidden="true"><span></span><span></span><span></span></div>
    </div>
  {:else if displayStatus === 'error'}
    <div class="state">
      <p role="alert">{loadError}</p>
      <button type="button" class="tool" onclick={() => void load()}>Retry</button>
    </div>
  {:else if displayStatus === 'empty' || !layout}
    <p class="state">{emptyMessage}</p>
  {:else}
    <p class="intro">
      A beat is a moment that matters in the story. Each line follows a character through those
      moments; pick one in the list to see where it&rsquo;s told and, when the text says so,
      when it happens.
    </p>
    <div class="toolbar" role="group" aria-label="Storyline controls">
      <button type="button" class="tool" onclick={() => zoomBy(1.5)}>Zoom in</button>
      <button type="button" class="tool" onclick={() => zoomBy(1 / 1.5)}>Zoom out</button>
      <button type="button" class="tool" onclick={resetZoom}>Reset zoom</button>
      <button
        type="button"
        class="tool"
        aria-pressed={selectedPinned}
        disabled={!selectedCharacterId}
        title={selectedCharacterId ? undefined : 'Select a character first'}
        onclick={() => selectedCharacterId && togglePin(selectedCharacterId)}
      >
        {selectedPinned ? 'Unpin selected character' : 'Pin selected character'}
      </button>
      <button
        type="button"
        class="tool"
        disabled={!selectedBeat || !hasStoredChildren(effectiveData as StorylineData, selectedBeat.id)}
        title={!selectedBeat
          ? 'Select a moment first'
          : hasStoredChildren(effectiveData as StorylineData, selectedBeat.id)
            ? undefined
            : 'This moment has no finer detail stored'}
        onclick={() => selectedBeat && toggleExpand(selectedBeat.id)}
      >
        {selectedBeat && expandedBeatIds.includes(selectedBeat.id)
          ? 'Hide finer detail'
          : 'Show finer detail'}
      </button>
      <button
        type="button"
        class="tool"
        disabled={!selectedBeat}
        title={selectedBeat ? undefined : 'Select a moment first'}
        onclick={() => selectedBeat && openBeat(selectedBeat.id)}
      >
        Read the passage
      </button>
    </div>

    <div class="chart-wrap" onwheel={onWheel}>
      <svg aria-hidden="true" focusable="false" viewBox={`0 0 ${VIEW_WIDTH} ${svgHeight}`}>
        {#each beatMarkers as marker}
          <circle
            cx={marker.x}
            cy={marker.y}
            r={marker.beat.id === selectedBeatId ? 5 : 3.5}
            class:marker-selected={marker.beat.id === selectedBeatId}
            class="beat-marker"
          />
        {/each}
        {#each groupRenders as group}
          {#if group.ids.length > 1}
            <line x1={group.x} x2={group.x} y1={group.y1} y2={group.y2} class="group-line" />
          {/if}
        {/each}
        {#each laneRenders as lr}
          {#if lr.d}
            <path
              class="lane"
              d={lr.d}
              fill="none"
              stroke={lr.color}
              stroke-width={lr.lane.pinned ? 3.5 : 2.5}
              opacity={lr.opacity}
            />
          {/if}
        {/each}
        {#each laneRenders as lr}
          {#each lr.points as point}
            <circle
              cx={xForUnit(point.unit)}
              cy={yForRank(point.rank)}
              r={lr.lane.characterId === selectedCharacterId ? 5 : 3.5}
              fill="var(--ground)"
              stroke={lr.color}
              stroke-width="2"
              opacity={lr.opacity}
            />
          {/each}
        {/each}
        {#each laneRenders as lr, index}
          {@const y = labelPlacements.get(index)}
          {#if y !== undefined}
            <text x="8" y={y + 4} class="lane-label" fill={lr.color} opacity={lr.opacity}>
              {shortName(lr.lane.name)}
            </text>
          {/if}
        {/each}
        {#each sceneTicks as tick}
          <text x={tick.x} y={svgHeight - 8} text-anchor="middle" class="scene-label">
            {tick.label}
          </text>
        {/each}
      </svg>
    </div>

    <p class="announcer" aria-live="polite">{announcement}</p>
    <p class="help">
      Arrow keys move through the lists. Enter reads the selected moment&rsquo;s passage. P pins
      the selected character. E shows finer detail. Esc clears in steps: moment, finer detail,
      zoom, character.
    </p>

    <div class="lists">
      <div class="list-column">
        <h3>Characters</h3>
        <div class="list" role="listbox" aria-label="Characters">
          {#each selectableCharacters as character, i}
            <div
              role="option"
              id={`storyline-character-${i}`}
              class="option"
              class:selected={character.characterId === selectedCharacterId}
              aria-selected={character.characterId === selectedCharacterId}
              tabindex={characterTabTargetId === character.characterId ? 0 : -1}
              onclick={() => selectCharacter(character.characterId)}
              onfocus={() => (focusedCharacterId = character.characterId)}
              onkeydown={(event) => characterKeydown(event, character.characterId)}
            >
              <span
                class="dot"
                aria-hidden="true"
                style:background={colorByCharacter.get(character.characterId) ?? COLORS[i % COLORS.length]}
              ></span>
              {#if portraitSrc(character.characterId)}
                <img class="char-portrait" src={portraitSrc(character.characterId)} alt="" aria-hidden="true" />
              {/if}
              <span>{character.name}</span>
              {#if character.pinned}<span class="tag">pinned</span>{/if}
              {#if !character.visible}<span class="tag">not shown</span>{/if}
            </div>
          {/each}
        </div>
      </div>
      <div class="list-column">
        <h3>What happened</h3>
        <div class="list" role="listbox" aria-label="What happened">
          {#if filteredBeats.length === 0}
            <p class="no-beats">
              {selectedCharacter ? `No moments for ${selectedCharacter.name} yet.` : 'No moments recorded yet.'}
            </p>
          {:else}
            {#each filteredBeats as vb, i}
              <div
                role="option"
                id={`storyline-beat-${i}`}
                class="option"
                class:selected={vb.beat.id === selectedBeatId}
                class:current={currentChapter !== undefined && vb.beat.chapter === currentChapter}
                aria-selected={vb.beat.id === selectedBeatId}
                tabindex={beatTabTargetId === vb.beat.id ? 0 : -1}
                style:padding-left={`calc(10px + ${vb.depth * 16}px)`}
                onclick={() => selectBeat(vb.beat.id)}
                onfocus={() => (focusedBeatId = vb.beat.id)}
                onkeydown={(event) => beatKeydown(event, vb.beat.id)}
              >
                <span class="beat-title">{vb.beat.title}</span>
                <span class="muted">{beatMeta(vb.beat)}</span>
                {#if vb.depth > 0}<span class="tag">finer detail</span>{/if}
              </div>
            {/each}
          {/if}
        </div>
      </div>
    </div>
  {/if}
</section>

<style>
  .storyline {
    margin-top: 28px;
    border-top: 1px solid var(--line);
    padding-top: 20px;
  }
  .heading {
    display: flex;
    align-items: baseline;
    justify-content: space-between;
    gap: 12px;
    flex-wrap: wrap;
  }
  .heading h2 {
    font-size: 20px;
  }
  .count-text,
  .help,
  .muted,
  .no-beats {
    color: var(--dim);
    font-size: 13px;
  }
  .toolbar {
    display: flex;
    flex-wrap: wrap;
    gap: 8px;
    margin: 12px 0;
  }
  .tool {
    border: 1px solid var(--line);
    border-radius: 8px;
    padding: 6px 10px;
    font-size: 13px;
    color: var(--text);
    background: var(--surface);
  }
  .tool:hover:enabled,
  .tool[aria-pressed='true'] {
    background: var(--sunken);
  }
  .chart-wrap {
    overflow: hidden;
  }
  .chart-wrap svg {
    display: block;
    width: 100%;
    height: auto;
    pointer-events: none;
  }
  .group-line {
    stroke: var(--line);
    stroke-width: 3;
  }
  .beat-marker {
    fill: var(--dim);
  }
  .beat-marker.marker-selected {
    fill: var(--accent);
  }
  .lane-label {
    font-size: 11px;
    font-weight: 600;
  }
  .scene-label {
    font-size: 11px;
    fill: var(--dim);
  }
  .announcer {
    min-height: 1.2em;
    font-size: 13px;
    color: var(--accent);
    margin: 4px 0 0;
  }
  .help {
    margin: 2px 0 14px;
  }
  .loading-text,
  .state {
    color: var(--dim);
    font-size: 14px;
  }
  .skeleton {
    display: flex;
    flex-direction: column;
    gap: 10px;
    margin-top: 12px;
  }
  .skeleton span {
    height: 12px;
    border-radius: 6px;
    background: var(--sunken);
  }
  .skeleton span:nth-child(2) {
    width: 72%;
  }
  .skeleton span:nth-child(3) {
    width: 48%;
  }
  .lists {
    display: grid;
    grid-template-columns: 1fr 1.4fr;
    gap: 18px;
  }
  .list-column h3 {
    font-size: 13px;
    letter-spacing: 0.14em;
    text-transform: uppercase;
    color: var(--dim);
    margin-bottom: 8px;
  }
  .list {
    border: 1px solid var(--line);
    border-radius: 10px;
    padding: 4px;
    max-height: 240px;
    overflow: auto;
    background: var(--surface);
  }
  .option {
    display: flex;
    align-items: center;
    gap: 8px;
    padding: 7px 10px;
    border-radius: 7px;
    font-size: 14px;
    cursor: pointer;
  }
  .option:hover {
    background: var(--sunken);
  }
  .option.selected {
    background: var(--accent-soft);
    font-weight: 600;
  }
  .option.current {
    box-shadow: inset 2px 0 0 var(--accent);
  }
  .dot {
    width: 10px;
    height: 10px;
    border-radius: 50%;
    flex: none;
  }
  .char-portrait {
    width: 20px;
    height: 20px;
    border-radius: 4px;
    object-fit: cover;
    flex: none;
    border: 1px solid var(--line);
  }
  .tag {
    font-size: 11px;
    color: var(--dim);
    border: 1px solid var(--line);
    border-radius: 999px;
    padding: 0 6px;
  }
  .no-beats {
    padding: 10px;
  }
  .intro {
    color: var(--dim);
    font-size: 13px;
    max-width: 68ch;
    margin: 0 0 4px;
  }
  @media (max-width: 640px) {
    .lists {
      grid-template-columns: 1fr;
    }
    .option {
      flex-wrap: wrap;
      padding-block: 10px;
    }
    .beat-title {
      flex: 1 1 100%;
      font-weight: 600;
    }
  }
</style>
