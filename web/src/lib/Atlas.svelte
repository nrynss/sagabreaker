<script lang="ts">
  import { createAxis, unitsToPixels } from '@nrynss/chaaya/timeline'
  import { line, curveBumpX } from 'd3'
  import { threads } from './fixtures'
  import Storyline from './atlas/storyline/Storyline.svelte'
  import type { StorylineSourceTarget } from './atlas/storyline/api'

  let {
    chapter,
    thread,
    partial,
    select,
    focusThread,
    openSource,
  }: {
    chapter: number
    thread: number
    partial: boolean
    select: (index: number) => void
    focusThread: (index: number) => void
    openSource?: (target: StorylineSourceTarget) => void
  } = $props()
  const axis = createAxis(150, -0.5)
  const x = (i: number) => unitsToPixels(i, axis)
  const y = (rank: number) => 32 + rank * 54
  const path = line<number>()
    .x((_, i) => x(i))
    .y(y)
    .curve(curveBumpX)
</script>

<div class="chart">
  <svg aria-hidden="true" viewBox="0 0 600 176" preserveAspectRatio="none">
    {#each threads as route, i}
      <g style:color={route.color} opacity={thread < 0 || thread === i ? 1 : 0.18}>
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
            class:muted={thread >= 0 && thread !== j}
          ></i>
        {/each}
      {/if}
    </button>
  {/each}
</div>
<div class="legend">
  {#each threads as route, i}
    <button aria-pressed={i === thread} onclick={() => focusThread(i)}>
      <b style:background={route.color}></b>{route.name}
    </button>
  {/each}
</div>
<Storyline
  {partial}
  currentChapter={chapter + 1}
  onOpenSource={(target) => {
    if (target.chapter < 1) return
    if (openSource) openSource(target)
    else select(target.chapter - 1)
  }}
/>

<style>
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
