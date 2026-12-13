<script lang="ts">
  import { onMount, tick, untrack } from 'svelte'
  import { describeEdge, type RelationEdge, type RelationSceneRef, type RelationTransition } from '../relationships/fold'
  import type { SliderPosition } from '../explorer/store.svelte'
  import { buildConstellationGraph, type ConstellationCharacter, type ConstellationGraph } from './layout'
  import { interpolatePose, keyframesFor } from './camera'
  import { buildConstellationScene, type ConstellationSceneHandle, type ThreeNamespace } from './scene'

  /**
   * Opt-in 3D constellation (T7.4). Bundle discipline: three is
   * loaded ONLY by the dynamic `import('three')` in `loadThree`
   * below, and only after the explicit "Open 3D constellation"
   * action — mounting the reader (or this panel) never fetches it,
   * and production builds emit it as a separate lazy chunk (verify:
   * the main reader chunk contains no WebGLRenderer code). When
   * WebGL is unavailable or scene creation fails, the same seeded
   * positions render as a static 2D SVG instead.
   *
   * Capture mode (`scripts/capture`): `?constellation=<seed>`
   * auto-opens the panel with that seed (and `&fixture=1` is
   * accepted for symmetry; the bundled demo data is already the
   * fixture). The component then exposes `window.__constellationReady`,
   * `window.__constellationSeek(t)`, `window.__constellationFrameTime`,
   * `window.__constellationMode` and `window.__constellationGraph`
   * for deterministic Playwright stepping.
   */
  interface ConstellationWindow extends Window {
    __constellationReady?: boolean
    __constellationSeek?: (t: number) => void
    __constellationFrameTime?: number
    __constellationMode?: string
    __constellationGraph?: { seed: number; nodes: string[]; edges: number }
  }
  const captureWindow = window as ConstellationWindow

  let {
    characters = [],
    transitions = [],
    edges,
    scenes = [],
    slider,
    scopeKey = '',
    seed,
    throughChapter = 0,
    status = 'ready',
    error = '',
    onRetry,
    loadThree,
  }: {
    characters?: readonly ConstellationCharacter[]
    transitions?: readonly RelationTransition[]
    edges?: readonly RelationEdge[]
    scenes?: readonly RelationSceneRef[]
    slider?: SliderPosition | null
    scopeKey?: string
    /** Caller seed; the URL `constellation` param (capture) wins when present. */
    seed?: string | number
    throughChapter?: number
    status?: 'loading' | 'ready' | 'empty' | 'error'
    error?: string
    onRetry?: () => void
    /** Injectable three loader (tests); defaults to the lazy dynamic import. */
    loadThree?: () => Promise<ThreeNamespace>
  } = $props()

  async function loadThreeImpl(): Promise<ThreeNamespace> {
    if (loadThree) return loadThree()
    return (await import('three')) as ThreeNamespace
  }

  const searchParams = new URLSearchParams(location.search)
  const captureSeed = searchParams.get('constellation')
  const captureMode = captureSeed !== null && captureSeed !== ''
  const effectiveSeed = $derived(captureSeed || seed || 'constellation')

  const graph = $derived(
    buildConstellationGraph({
      characters,
      transitions,
      edges,
      scenes,
      slider,
      scopeKey,
      seed: effectiveSeed,
      throughChapter,
    }),
  )
  const names = $derived(new Map(graph.nodes.map((n) => [n.id, n.name] as const)))

  // --- Reduced motion -------------------------------------------------
  const motionMedia =
    typeof window.matchMedia === 'function'
      ? window.matchMedia('(prefers-reduced-motion: reduce)')
      : null
  let mediaReduced = $state(motionMedia?.matches ?? false)
  // Tri-state: null = follow the OS setting, true = user forces
  // reduced motion, false = user forces motion (kept even if the
  // OS flips to reduce later). The toggle flips the EFFECTIVE
  // value, so opting out of an OS reduction stores `false`.
  let reducedOverride = $state<boolean | null>(null)
  const reducedMotion = $derived(reducedOverride ?? mediaReduced)

  const flight = $derived(
    keyframesFor(graph.seed, graph, { reducedMotion }),
  )
  const duration = $derived(flight.length ? flight[flight.length - 1].time : 0)

  // --- Open / close state ----------------------------------------------
  let open = $state(false)
  let busy = $state(false)
  let mode = $state<'webgl' | 'static' | null>(null)
  let fallbackReason = $state('')
  let playing = $state(false)
  let flyTime = $state(0)

  let invokerEl: HTMLButtonElement | null = $state(null)
  let closeEl: HTMLButtonElement | null = $state(null)
  let canvasEl: HTMLCanvasElement | null = $state(null)

  let sceneHandle: ConstellationSceneHandle | null = null
  let loadedThree: ThreeNamespace | null = null
  let builtKey = ''
  let generation = 0
  let rafId = 0
  let lastFrameAt = 0

  function poseAt(t: number) {
    return interpolatePose(flight, t)
  }

  function renderAt(t: number) {
    flyTime = t
    if (mode === 'webgl' && sceneHandle) {
      try {
        sceneHandle.renderAt(poseAt(t))
      } catch {
        enterStaticFallback('3D rendering failed.')
        return
      }
    }
    if (captureMode && mode) {
      captureWindow.__constellationFrameTime = t
      captureWindow.__constellationReady = true
    }
  }

  /** Cancel the animation frame only; `playing` (user intent) is kept. */
  function cancelLoop() {
    if (rafId) cancelAnimationFrame(rafId)
    rafId = 0
  }

  /** Pause with intent cleared (play/pause button, seek, close). */
  function stopLoop() {
    playing = false
    cancelLoop()
  }

  function startLoop() {
    if (reducedMotion || mode !== 'webgl' || !open) return
    cancelLoop()
    playing = true
    lastFrameAt = performance.now()
    const step = (now: number) => {
      rafId = 0
      if (!playing || !open || reducedMotion || mode !== 'webgl') return
      const dt = Math.min(0.1, (now - lastFrameAt) / 1000)
      lastFrameAt = now
      const next = duration > 0 && flyTime + dt >= duration ? 0 : flyTime + dt
      renderAt(next)
      if (playing && open && !reducedMotion && mode === 'webgl') {
        rafId = requestAnimationFrame(step)
      }
    }
    rafId = requestAnimationFrame(step)
  }

  /**
   * Dispose the current scene. Rebuilds pass `final=false` (no
   * forced context loss — the keyed canvas remounts for the new
   * renderer); only close/unmount pass `final=true`.
   */
  function disposeScene(final = false) {
    stopLoop()
    try {
      sceneHandle?.dispose({ forceContextLoss: final })
    } catch {
      // Disposal must never block closing or rebuilding.
    }
    sceneHandle = null
    builtKey = ''
  }

  function enterStaticFallback(reason: string) {
    disposeScene()
    mode = 'static'
    fallbackReason = reason
    if (captureMode) {
      captureWindow.__constellationMode = 'static'
      captureWindow.__constellationFrameTime = flyTime
      captureWindow.__constellationReady = true
    }
  }

  function exposeCaptureState() {
    if (!captureMode) return
    captureWindow.__constellationMode = mode ?? 'loading'
    captureWindow.__constellationGraph = {
      seed: graph.seed,
      nodes: graph.nodes.map((n) => n.id),
      edges: graph.edges.length,
    }
  }

  async function buildScene(gen: number): Promise<boolean> {
    if (!canvasEl || !loadedThree) return false
    const width = canvasEl.clientWidth || 960
    const height = canvasEl.clientHeight || 500
    try {
      sceneHandle = buildConstellationScene(loadedThree, canvasEl, graph, poseAt(flyTime), {
        width,
        height,
      })
    } catch {
      if (gen === generation) enterStaticFallback('WebGL is unavailable in this browser.')
      return false
    }
    if (gen !== generation) {
      disposeScene()
      return false
    }
    builtKey = graph.key
    mode = 'webgl'
    if (captureMode) {
      captureWindow.__constellationMode = 'webgl'
      captureWindow.__constellationFrameTime = flyTime
      captureWindow.__constellationReady = true
    }
    return true
  }

  async function openConstellation() {
    if (open || busy || graph.nodes.length === 0) return
    open = true
    busy = true
    fallbackReason = ''
    flyTime = 0
    const gen = ++generation
    await tick()
    try {
      loadedThree = await loadThreeImpl()
    } catch {
      if (gen === generation && open) enterStaticFallback('The 3D library could not be loaded.')
      busy = false
      exposeCaptureState()
      await focusClose()
      return
    }
    if (gen !== generation || !open) {
      busy = false
      return
    }
    await buildScene(gen)
    busy = false
    exposeCaptureState()
    await focusClose()
  }

  async function focusClose() {
    await tick()
    closeEl?.focus()
  }

  function clearCaptureGlobals() {
    if (!captureMode) return
    delete captureWindow.__constellationReady
    delete captureWindow.__constellationSeek
    delete captureWindow.__constellationFrameTime
    delete captureWindow.__constellationMode
    delete captureWindow.__constellationGraph
  }

  function closeConstellation() {
    generation++
    disposeScene(true)
    loadedThree = null
    open = false
    busy = false
    mode = null
    playing = false
    clearCaptureGlobals()
    // The invoker button remounts when the closed branch renders
    // again, so focus after the tick — when bind:this is current.
    void tick().then(() => invokerEl?.focus())
  }

  function handleWindowKeydown(event: KeyboardEvent) {
    if (open && event.key === 'Escape') {
      event.preventDefault()
      closeConstellation()
    }
  }

  function toggleReducedMotion() {
    // Flip the effective value: opting out of an OS reduction
    // stores override=false (force motion) until toggled again.
    reducedOverride = !reducedMotion
    if (reducedOverride) {
      cancelLoop()
      // Re-render the single static pose; keyframes collapse via `flight`.
      renderAt(0)
    } else if (playing && open && mode === 'webgl') {
      startLoop()
    }
  }

  function seek(event: Event) {
    stopLoop()
    renderAt(Number((event.currentTarget as HTMLInputElement).value))
  }

  // Scope/cast rebuild: a new graph key while open tears the old
  // scene down (without forcing context loss) and rebuilds from
  // the new graph only — no stale nodes. The canvas remounts via
  // {#key} so the new renderer gets a fresh canvas; if the
  // flythrough was playing, it resumes on the new scene.
  $effect(() => {
    const key = graph.key
    if (!open || mode !== 'webgl' || !loadedThree || key === builtKey) return
    const wasPlaying = untrack(() => playing)
    const gen = ++generation
    disposeScene(false)
    void (async () => {
      await tick()
      if (gen !== generation || !open) return
      const built = await buildScene(gen)
      if (!built) return
      builtKey = graph.key
      exposeCaptureState()
      if (wasPlaying && !reducedMotion) startLoop()
    })()
  })

  onMount(() => {
    const onMediaChange = (event: MediaQueryListEvent) => {
      mediaReduced = event.matches
      // An explicit user choice (either direction) wins over later
      // OS flips; only the auto (null) override follows the OS.
      if (reducedOverride !== null) return
      if (event.matches) {
        cancelLoop()
        renderAt(0)
      } else if (playing && open && mode === 'webgl') {
        startLoop()
      }
    }
    motionMedia?.addEventListener?.('change', onMediaChange)
    if (captureMode) {
      captureWindow.__constellationSeek = (t: number) => {
        stopLoop()
        renderAt(t)
      }
      void openConstellation()
    }
    return () => {
      motionMedia?.removeEventListener?.('change', onMediaChange)
      generation++
      disposeScene(true)
      clearCaptureGlobals()
    }
  })

  // Static-fallback projection of the same seeded x/y positions.
  const projection = $derived.by(() => {
    const span = Math.max(
      1,
      ...graph.nodes.flatMap((n) => [Math.abs(n.x), Math.abs(n.y)]),
    )
    const to2d = (n: ConstellationGraph['nodes'][number]) => ({
      x: 50 + (n.x / span) * 42,
      y: 32 + (n.y / span) * 26,
    })
    const byId = new Map(graph.nodes.map((n) => [n.id, to2d(n)] as const))
    return { byId }
  })
  const kindsPresent = $derived([...new Set(graph.edges.map((e) => e.kind))].sort())
</script>

<svelte:window onkeydown={handleWindowKeydown} />

<section class="constellation" aria-labelledby="constellation-title">
  <h3 id="constellation-title">Constellation</h3>
  {#if status === 'loading'}
    <p role="status">Loading constellation…</p>
  {:else if status === 'error'}
    <div>
      <p role="alert">{error || 'Constellation unavailable.'}</p>
      {#if onRetry}<button type="button" class="tool" onclick={onRetry}>Retry</button>{/if}
    </div>
  {:else if graph.nodes.length === 0}
    <p class="muted">No characters in this scope yet.</p>
  {:else if !open}
    <p class="muted">
      Optional 3D view of the {graph.nodes.length}
      {graph.nodes.length === 1 ? 'character' : 'characters'} and {graph.edges.length}
      {graph.edges.length === 1 ? 'relationship' : 'relationships'} in this scope. The 2D
      views above remain the standard reader and work without WebGL.
    </p>
    <button
      type="button"
      class="tool"
      bind:this={invokerEl}
      disabled={busy}
      onclick={() => void openConstellation()}
    >
      Open 3D constellation
    </button>
  {:else}
    <div class="panel" role="group" aria-label="3D constellation" data-testid="constellation-panel">
      <div class="panel-head">
        <p class="status" aria-live="polite">
          {#if busy}
            Loading constellation…
          {:else if mode === 'static'}
            Static 2D view — {fallbackReason} The same characters and relationships are listed below.
          {:else}
            3D constellation · {graph.nodes.length} characters · {graph.edges.length} relationships
          {/if}
        </p>
        <button type="button" class="tool" bind:this={closeEl} onclick={closeConstellation}>
          Close constellation
        </button>
      </div>

      {#if mode === 'static'}
        <div class="stage" data-testid="constellation-static">
          <svg aria-hidden="true" viewBox="0 0 100 64" preserveAspectRatio="none">
            {#each graph.edges as edge (edge.from + edge.to + edge.kind)}
              {@const a = projection.byId.get(edge.from)}
              {@const b = projection.byId.get(edge.to)}
              {#if a && b}
                <line x1={a.x} y1={a.y} x2={b.x} y2={b.y} stroke={edge.color} stroke-width="0.7" opacity="0.85" />
              {/if}
            {/each}
            {#each graph.nodes as node (node.id)}
              {@const p = projection.byId.get(node.id)}
              {#if p}
                <circle cx={p.x} cy={p.y} r="2.1" fill="var(--surface)" stroke="var(--line)" stroke-width="0.6" />
                <text x={p.x} y={p.y + 4.6} text-anchor="middle" font-size="3.1" fill="var(--dim)">{node.name}</text>
              {/if}
            {/each}
          </svg>
        </div>
      {:else}
        <div class="stage">
          {#key graph.key}
            <canvas bind:this={canvasEl} aria-hidden="true" data-testid="constellation-canvas"></canvas>
          {/key}
          {#if busy}<p class="loading" role="status">Loading constellation…</p>{/if}
        </div>
      {/if}

      <div class="controls">
        <button
          type="button"
          class="tool"
          aria-pressed={reducedMotion}
          onclick={toggleReducedMotion}
        >
          Reduce motion
        </button>
        {#if !reducedMotion && mode === 'webgl'}
          <button
            type="button"
            class="tool"
            aria-label={playing ? 'Pause flythrough' : 'Play flythrough'}
            onclick={() => (playing ? stopLoop() : startLoop())}
          >
            {playing ? 'Pause flythrough' : 'Play flythrough'}
          </button>
          <label for="constellation-seek">Flythrough position</label>
          <input
            id="constellation-seek"
            type="range"
            min="0"
            max={duration}
            step="0.1"
            value={flyTime}
            disabled={duration === 0}
            oninput={seek}
            onchange={seek}
          />
        {/if}
        {#if reducedMotion}
          <span class="muted">Camera motion reduced — showing a still view.</span>
        {/if}
      </div>

      {#if kindsPresent.length}
        <ul class="legend" aria-label="Relationship colours">
          {#each kindsPresent as kind (kind)}
            <li>
              <span class="swatch" style:background={graph.edges.find((e) => e.kind === kind)?.color} aria-hidden="true"></span>
              {kind}
            </li>
          {/each}
        </ul>
      {/if}

      <div class="text-alt">
        <h4>Characters and relationships in this view</h4>
        <ul>
          {#each graph.nodes as node (node.id)}
            <li>{node.name}{node.chapter ? ` — first told in chapter ${node.chapter}` : ''}</li>
          {/each}
        </ul>
        {#if graph.edges.length}
          <ul aria-label="Visible relationships">
            {#each graph.edges as edge (edge.from + edge.to + edge.kind + edge.direction)}
              <li>{describeEdge({ from_character_id: edge.from, to_character_id: edge.to, kind: edge.kind, direction: edge.direction, chapter: edge.chapter }, names)}</li>
            {/each}
          </ul>
        {:else}
          <p class="muted">No relationships recorded yet at this point.</p>
        {/if}
      </div>
    </div>
  {/if}
</section>

<style>
  .constellation {
    margin-top: 20px;
    border-top: 1px solid var(--line);
    padding-top: 16px;
  }
  .constellation h3 {
    font-size: 18px;
  }
  .muted {
    color: var(--dim);
    font-size: 14px;
  }
  .tool {
    border: 1px solid var(--line);
    border-radius: 8px;
    padding: 6px 10px;
    font-size: 13px;
    background: var(--surface);
    color: var(--text);
  }
  .tool:hover:enabled {
    background: var(--sunken);
  }
  .tool:disabled {
    opacity: 0.55;
  }
  .panel {
    margin-top: 10px;
  }
  .panel-head {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 12px;
    flex-wrap: wrap;
  }
  .status {
    margin: 0;
    font-size: 14px;
    color: var(--dim);
  }
  .stage {
    position: relative;
    height: 340px;
    margin-top: 10px;
    border: 1px solid var(--line);
    border-radius: 12px;
    background: var(--surface);
    overflow: hidden;
  }
  .stage canvas {
    width: 100%;
    height: 100%;
    display: block;
  }
  .stage svg {
    position: absolute;
    inset: 0;
    width: 100%;
    height: 100%;
  }
  .loading {
    position: absolute;
    inset: 12px auto auto 12px;
    margin: 0;
    font-size: 14px;
    color: var(--dim);
  }
  .controls {
    display: flex;
    align-items: center;
    gap: 10px;
    flex-wrap: wrap;
    margin-top: 10px;
    font-size: 14px;
  }
  .controls input[type='range'] {
    flex: 1;
    min-width: 140px;
    cursor: pointer;
    accent-color: var(--accent);
  }
  .legend {
    list-style: none;
    display: flex;
    gap: 14px;
    flex-wrap: wrap;
    margin: 10px 0 0;
    padding: 0;
    font-size: 13px;
    color: var(--dim);
  }
  .legend li {
    display: inline-flex;
    align-items: center;
    gap: 6px;
  }
  .swatch {
    width: 10px;
    height: 10px;
    border-radius: 50%;
    display: inline-block;
  }
  .text-alt {
    margin-top: 14px;
    font-size: 14px;
  }
  .text-alt h4 {
    font-size: 15px;
    margin: 0 0 6px;
  }
  .text-alt ul {
    margin: 0 0 8px;
    padding-left: 18px;
  }
</style>
