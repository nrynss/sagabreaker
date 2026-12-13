<script lang="ts">
  import { ArrowUpRight } from '@lucide/svelte'
  import { recapModeLabel, type Recap, type RecapStatement } from './api'

  let {
    recap = null,
    loading = false,
    error = '',
    lastSavedChapter,
    totalChapters,
    canEntireWork = false,
    selectedThrough,
    onSelectThrough,
    onGenerate,
    onRetry,
    generateDisabled = false,
    onOpenPassage,
    onSuggestion,
  }: {
    recap?: Recap | null
    loading?: boolean
    error?: string
    /** Last saved chapter of the session (the default stopping point). */
    lastSavedChapter?: number
    totalChapters?: number
    /** Offer the entire-work option only to whole-work sessions. */
    canEntireWork?: boolean
    /** Controlled selector value: 0 = entire work, else a chapter. */
    selectedThrough?: number
    onSelectThrough?: (through: number) => void
    onGenerate?: () => void | Promise<void>
    onRetry?: () => void | Promise<void>
    /** Gate generation until the host atlas is provisioned (T9.3). */
    generateDisabled?: boolean
    onOpenPassage?: (statement: RecapStatement) => void
    onSuggestion?: (suggestion: string) => void
  } = $props()

  // Uncontrolled fallback for hosts that do not drive the selector:
  // the default is always the last saved chapter.
  let internalThrough = $state<number | undefined>(undefined)
  const effectiveThrough = $derived(
    selectedThrough ?? internalThrough ?? lastSavedChapter ?? recap?.through_resolved_chapter ?? 0,
  )
  // Whole-work sessions (last saved chapter is the final chapter)
  // have nothing to choose between, so the selector is hidden (T9.3).
  const hasSelector = $derived(
    !(
      lastSavedChapter !== undefined &&
      totalChapters !== undefined &&
      lastSavedChapter === totalChapters
    ) && ((lastSavedChapter !== undefined && lastSavedChapter > 0) || canEntireWork),
  )
  const modeLabel = $derived(
    recap ? recapModeLabel(recap) : effectiveThrough === 0 ? 'Entire work' : 'Through chapter ' + effectiveThrough,
  )
  const modeValue = $derived(recap?.mode ?? (effectiveThrough === 0 ? 'entire_work' : 'chapter'))
  const retry = $derived(onRetry ?? onGenerate)

  function provenanceLabel(section: string): string {
    switch (recap?.provenance?.[section]) {
      case 'projection':
        return 'From story map'
      case 'fallback_qa':
        return 'From a fresh answer'
      default:
        return ''
    }
  }

  const sections = $derived([
    { key: 'recent_events', heading: 'Recent events', statements: recap?.recent_events ?? [] },
    { key: 'last_appearances', heading: 'Last appearances', statements: recap?.last_appearances ?? [] },
    { key: 'open_threads', heading: 'Open threads', statements: recap?.open_threads ?? [] },
  ])

  function choose(event: Event) {
    const value = Number((event.currentTarget as HTMLSelectElement).value)
    if (!Number.isFinite(value)) return
    internalThrough = value
    onSelectThrough?.(value)
  }
</script>

<section class="recap" aria-label="Previously on">
  <div class="recap-head">
    <h3>Previously on</h3>
    <span class="mode" data-mode={modeValue}>{modeLabel}</span>
  </div>
  {#if hasSelector}
    <label class="through">
      Recap through
      <select aria-label="Recap through chapter" value={effectiveThrough} onchange={choose}>
        {#if lastSavedChapter !== undefined && lastSavedChapter > 0}
          <option value={lastSavedChapter}>
            {totalChapters
              ? `Last saved chapter (${lastSavedChapter} of ${totalChapters})`
              : `Last saved chapter (${lastSavedChapter})`}
          </option>
        {/if}
        {#if canEntireWork}
          <option value={0}>Entire work</option>
        {/if}
      </select>
    </label>
  {/if}
  {#if loading}
    <p role="status">Preparing your recap…</p>
  {:else if error}
    <p role="alert">{error}</p>
    {#if retry}
      <button
        class="generate"
        disabled={generateDisabled}
        title={generateDisabled ? 'Unlock the atlas first' : undefined}
        onclick={() => void retry()}>Retry</button
      >
    {/if}
  {:else if !recap}
    <p class="empty">No recap yet for this stopping point.</p>
    {#if onGenerate}
      <button
        class="generate"
        disabled={generateDisabled}
        title={generateDisabled ? 'Unlock the atlas first' : undefined}
        onclick={() => void onGenerate()}
      >
        {generateDisabled ? 'Unlock the atlas first' : 'Generate recap'}
      </button>
    {/if}
  {:else}
    {#each sections as section}
      <h4>
        {section.heading}
        {#if provenanceLabel(section.key)}
          <span class="prov" data-provenance={recap.provenance[section.key]}
            >{provenanceLabel(section.key)}</span
          >
        {/if}
      </h4>
      {#if section.statements.length === 0}
        <p class="empty">Nothing recorded here yet.</p>
      {:else}
        <ul>
          {#each section.statements as statement}
            <li>
              <p>{statement.text}</p>
              {#if onOpenPassage}
                <button
                  class="cite"
                  aria-label={'Open passage in chapter ' + statement.chapter + ': ' + statement.text}
                  onclick={() => onOpenPassage(statement)}
                >
                  Chapter {statement.chapter}<ArrowUpRight size={14} />
                </button>
              {/if}
            </li>
          {/each}
        </ul>
      {/if}
    {/each}
    {#if recap.suggestions.length > 0}
      <h4>Keep exploring</h4>
      <div class="suggestions">
        {#each recap.suggestions as suggestion}
          <button class="prompt" onclick={() => onSuggestion?.(suggestion)}>
            {suggestion}<ArrowUpRight size={14} />
          </button>
        {/each}
      </div>
    {/if}
  {/if}
</section>

<style>
  .recap {
    margin-bottom: 18px;
  }
  .recap-head {
    display: flex;
    align-items: baseline;
    gap: 8px;
    flex-wrap: wrap;
  }
  .recap-head h3 {
    margin: 0;
  }
  .mode {
    font-size: 12px;
    font-weight: 600;
    color: var(--accent);
    border: 1px solid var(--line);
    border-radius: 999px;
    padding: 2px 8px;
  }
  .through {
    display: flex;
    align-items: center;
    gap: 8px;
    margin: 10px 0;
    color: var(--dim);
    font-size: 13px;
  }
  .through select {
    border: 1px solid var(--line);
    border-radius: 6px;
    background: var(--ground);
    color: var(--text);
    font: inherit;
    padding: 4px 6px;
  }
  .recap h4 {
    margin: 14px 0 6px;
    font-size: 13px;
    color: var(--dim);
  }
  .prov {
    font-weight: 400;
    font-size: 12px;
    margin-left: 6px;
  }
  .recap ul {
    list-style: none;
    margin: 0;
    padding: 0;
  }
  .recap li {
    margin: 0 0 10px;
  }
  .recap li p {
    margin: 0 0 4px;
    font: 15px/1.5 var(--serif);
    white-space: pre-wrap;
  }
  .empty {
    color: var(--dim);
    font-size: 14px;
  }
  .suggestions {
    display: flex;
    flex-direction: column;
    gap: 8px;
    align-items: stretch;
  }
</style>
