<script lang="ts">
  import { ChevronLeft, ChevronRight } from '@lucide/svelte'
  import type { DisplayBlock } from './reflow'
  import ReadingSettings from './ReadingSettings.svelte'
  import type { ReadingSettings as Settings } from './reading-settings'
  import Illustration from '../atlas/illustrations/Illustration.svelte'
  import type { AtlasIllustration } from '../atlas/illustrations/api'

  let {
    title,
    showTitle = false,
    chapterLabel,
    blocks,
    loading = false,
    error = '',
    hidden = false,
    prevDisabled = false,
    nextDisabled = false,
    onPrev,
    onNext,
    onScroll,
    settings,
    onSettingsChange,
    id,
    tabPanel = false,
    scrollElement = $bindable<HTMLElement>(),
    illustration = null,
    onOpenIllustration,
  }: {
    id?: string
    tabPanel?: boolean
    settings: Settings
    onSettingsChange: (next: Settings) => void
    title: string
    showTitle?: boolean
    chapterLabel: string
    blocks: DisplayBlock[]
    loading?: boolean
    error?: string
    hidden?: boolean
    prevDisabled?: boolean
    nextDisabled?: boolean
    onPrev: () => void
    onNext: () => void
    onScroll?: (event: Event) => void
    scrollElement?: HTMLElement
    /** Whole-book scene for this chapter; null renders nothing. */
    illustration?: AtlasIllustration | null
    onOpenIllustration?: (illustration: AtlasIllustration) => void
  } = $props()
</script>

<section
  bind:this={scrollElement}
  {id}
  role={tabPanel ? 'tabpanel' : 'region'}
  class="reading-pane"
  data-text-size={settings.textSize}
  data-line-spacing={settings.lineSpacing}
  data-margins={settings.margins}
  aria-label="Chapter text"
  {hidden}
  onscroll={onScroll}
>
  <div class="reading-head">
    <h2 class="label" tabindex="-1">{chapterLabel}</h2>
    <div class="head-actions">
      <ReadingSettings {settings} onChange={onSettingsChange} />
      <div class="arrows">
        <button
          class="icon"
          aria-label="Previous chapter"
          disabled={prevDisabled}
          onclick={onPrev}
        >
          <ChevronLeft size={17} />
        </button>
        <button class="icon" aria-label="Next chapter" disabled={nextDisabled} onclick={onNext}>
          <ChevronRight size={17} />
        </button>
      </div>
    </div>
  </div>
  {#if illustration && !hidden}
    <div class="chapter-illustration">
      <Illustration {illustration} onOpen={onOpenIllustration} />
    </div>
  {/if}
  <div class="reading-text">
    {#if showTitle}<h2>{title}</h2>{/if}
    {#if error}
      <p role="alert">{error}</p>
    {:else if loading}
      <p role="status">Opening chapter…</p>
    {:else}
      {#each blocks as block}
        {#if block.kind === 'heading'}
          <h3 class="reading-heading">
            {#each block.segments as segment}{#if segment.highlighted}<mark
                  class="highlight">{segment.text}</mark
                >{:else}{segment.text}{/if}{/each}
          </h3>
        {:else}
          <p class:reading-verse={block.kind === 'verse'} class:reading-letter={block.kind === 'letter'} class:reading-rule={block.kind === 'rule'}>
            {#each block.segments as segment}{#if segment.highlighted}<mark
                  class="highlight">{segment.text}</mark
                >{:else}{segment.text}{/if}{/each}
          </p>
        {/if}
      {/each}
    {/if}
  </div>
</section>

<style>
  .chapter-illustration {
    margin: 0 0 18px;
  }
</style>
