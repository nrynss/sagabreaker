<script lang="ts">
  import { createAxis, unitsToPixels } from '@nrynss/chaaya/timeline'
  import { line, curveBumpX } from 'd3'
  import { threads } from './fixtures'
  import { fixtureExplorerThreads } from './atlas/explorer/fixtures'
  import Explorer from './atlas/explorer/Explorer.svelte'
  import type { ExplorerData } from './atlas/explorer/fixtures'
  import type { StorylineSourceTarget } from './atlas/storyline/api'
  import type { ExplorerStore } from './atlas/explorer/store.svelte'
  import { createExplorerStore } from './atlas/explorer/store.svelte'

  let {
    chapter,
    partial,
    select,
    openSource,
    onRequestDetail,
    onStartExtraction,
    relationsLoading = false,
    explorer,
    data,
    scopeKey = 'fixture-atlas',
    illustrations,
  }: {
    chapter: number
    // Real scoped atlas data (already limited server-side by the
    // reading session). When supplied, the explorer renders it
    // instead of the fixture picture and the legacy fixture
    // chart/legend below are hidden entirely (T9.3: fixture data
    // must never bleed into a real book); scope slicing must
    // already be off (partial=false) because the server scope
    // governs. Absent `data` means the bundled demo.
    data?: ExplorerData
    // Explicit chapter-detail promotion (App wires the real,
    // passcode-gated client; the fixture demo passes nothing).
    onRequestDetail?: (request: { chapter: number; scopeKey: string }) => void | Promise<void>
    /** Explicit overview-extraction start (remote books only); absent on the fixture demo. */
    onStartExtraction?: () => void | Promise<void>
    /** Host relations fetch in flight (remote scopes). */
    relationsLoading?: boolean
    partial: boolean
    select: (index: number) => void
    openSource?: (target: StorylineSourceTarget) => void
    // Shared T5.2 explorer store (owned by App above the tabs).
    // A caller that does not supply one gets a local instance.
    explorer?: ExplorerStore
    scopeKey?: string
    illustrations?: import('./atlas/illustrations/api').IllustrationsData
  } = $props()

  const localExplorer = createExplorerStore('')
  const sharedExplorer = $derived(explorer ?? localExplorer)

  // Legend/chart pressed state derives from the shared explorer
  // store (explicit thread, else the selected beat's thread), so
  // it follows beat selection in Storyline as well as legend clicks.
  const explorerThreadIndex = $derived.by(() => {
    const title = fixtureExplorerThreads.find((t) => t.id === sharedExplorer.effectiveThreadId)?.title
    return title ? threads.findIndex((r) => r.name === title) : -1
  })

  // Legacy legend thread focus also drives the shared explorer
  // thread when the fixture thread title resolves; otherwise the
  // store thread is left untouched.
  function focusLegendThread(i: number) {
    const wasPressed = explorerThreadIndex === i
    if (wasPressed) {
      sharedExplorer.selectThread(null)
      return
    }
    const resolved = fixtureExplorerThreads.find((t) => t.title === threads[i]?.name)
    if (resolved) sharedExplorer.selectThread(resolved.id, resolved.title)
  }
  const axis = createAxis(150, -0.5)
  const x = (i: number) => unitsToPixels(i, axis)
  const y = (rank: number) => 32 + rank * 54
  const path = line<number>()
    .x((_, i) => x(i))
    .y(y)
    .curve(curveBumpX)
</script>

{#if !data}
  <p class="fixture-chip">Bundled demo text — hand-authored atlas (not extracted)</p>
<div class="chart">
  <svg aria-hidden="true" viewBox="0 0 600 176" preserveAspectRatio="none">
    {#each threads as route, i}
      <g style:color={route.color} opacity={explorerThreadIndex < 0 || explorerThreadIndex === i ? 1 : 0.18}>
        <path
          d={path(route.ranks.slice(0, partial ? 2 : 4))}
          stroke="var(--ground)"
          stroke-width="8"
          fill="none"
        />
        <path
          d={path(route.ranks.slice(0, partial ? 2 : 4))}
          stroke="currentColor"
          stroke-width="3.5"
          fill="none"
        />
      </g>
    {/each}
  </svg>
  {#each [0, 1, 2, 3] as i}
    <button
      class:current={chapter === i}
      aria-current={chapter === i ? 'step' : undefined}
      aria-label={`Map chapter ${i + 1}`}
      onclick={() => select(i)}
    >
      <span>Ch. {i + 1}</span>
      {#if !partial || i < 2}
        {#each threads as route, j}
          <i
            style:top={`calc(32px + (100% - 32px) * ${y(route.ranks[i]) / 176})`}
            style:color={route.color}
            class:muted={explorerThreadIndex >= 0 && explorerThreadIndex !== j}
          ></i>
        {/each}
      {/if}
    </button>
  {/each}
</div>
<div class="legend">
  {#each threads as route, i}
    <button aria-pressed={i === explorerThreadIndex} onclick={() => focusLegendThread(i)}>
      <b style:background={route.color}></b>{route.name}
    </button>
  {/each}
</div>
{/if}
<!--
  With provisioned remote data (T8.2) the explorer renders the real
  scoped picture; without it the fixture demo remains. Relations
  transitions arrive via the host app's stored GET (App fetches
  fetchRelations once a cast exists — T8.7 F2). Detail promotion
  is explicit user-action wiring: App passes onRequestDetail
  (explorer/api requestChapterDetail, passcode-gated) for remote
  books only.
-->
<Explorer
  data={data}
  explorer={sharedExplorer}
  {scopeKey}
  {chapter}
  {partial}
  {onRequestDetail}
  {onStartExtraction}
  {relationsLoading}
  {illustrations}
  onOpenSource={(target) => {
    if (target.chapter < 1) return
    if (openSource) openSource(target)
    else select(target.chapter - 1)
  }}
/>

<style>
  .fixture-chip {
    display: inline-block;
    margin: 0 0 12px;
    padding: 3px 10px;
    border: 1px solid var(--line);
    border-radius: 999px;
    font-size: 12px;
    font-weight: 600;
    color: var(--dim);
    background: var(--sunken);
  }
  .chart {
    display: flex;
    position: relative;
    height: clamp(176px, 23vh, 242px);
    isolation: isolate;
  }
  svg {
    position: absolute;
    top: 32px;
    width: 100%;
    height: calc(100% - 32px);
    pointer-events: none;
    z-index: -1;
  }
  button {
    background: none;
  }
  .chart button {
    position: relative;
    width: 25%;
    display: flex;
    align-items: flex-start;
    justify-content: center;
    padding: 0;
    color: var(--dim);
  }
  .chart button:before {
    content: '';
    position: absolute;
    inset: 32px 50% 0;
    border-left: 1px dashed var(--line);
    z-index: -2;
  }
  .chart button:is(:hover, .current):after {
    content: '';
    position: absolute;
    inset: 0 22%;
    background: var(--accent-soft);
    border-radius: 8px;
    z-index: -3;
  }
  .chart button.current:before {
    border-color: var(--accent);
  }
  span {
    font-size: 12px;
    font-weight: 600;
    line-height: 32px;
  }
  button.current span {
    color: var(--accent);
  }
  i {
    position: absolute;
    width: 13px;
    height: 13px;
    border: 3px solid currentColor;
    background: var(--ground);
    border-radius: 50%;
    transform: translateY(-50%);
  }
  .current i {
    background: currentColor;
    box-shadow: 0 0 0 3px var(--ground);
  }
  i.muted {
    opacity: 0.25;
  }
  .legend {
    display: flex;
    justify-content: center;
    gap: clamp(0px, 1vw, 18px);
    flex-wrap: wrap;
    margin-top: 12px;
  }
  .legend button {
    display: flex;
    align-items: center;
    gap: 7px;
    font-size: 13px;
    padding: 7px;
    border-radius: 6px;
  }
  .legend button:hover,
  .legend button[aria-pressed='true'] {
    background: var(--sunken);
  }
  b {
    width: 10px;
    height: 10px;
    border-radius: 50%;
  }
  @media (max-width: 500px) {
    .legend button {
      font-size: 12px;
      gap: 4px;
      padding: 6px 4px;
    }
  }
</style>
