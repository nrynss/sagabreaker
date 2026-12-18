<script lang="ts">
  import { tick } from 'svelte'
  import Storyline from '../storyline/Storyline.svelte'
  import { sliceStorylineData, type StorylineData, type StorylineSourceTarget } from '../storyline/api'
  import Relationships from '../relationships/Relationships.svelte'
  import type { RelationTransition } from '../relationships/fold'
  import Chronology from '../chronology/Chronology.svelte'
  import RelationshipExport from '../chronology/RelationshipExport.svelte'
  import AnswerMentions from './AnswerMentions.svelte'
  import { missingChapters } from '../../api/questions'
  import Illustration from '../illustrations/Illustration.svelte'
  import Portraits from '../illustrations/Portraits.svelte'
  import {
    sceneForChapter,
    type AtlasIllustration,
    type IllustrationsData,
  } from '../illustrations/api'
  import {
    overviewCastCharacters,
    resolveMentionsLocal,
    visibleCastCharacters,
    type ResolvedMention,
  } from './api'
  import { fixtureExplorerData, type ExplorerCitation, type ExplorerData, type ExplorerThread } from './fixtures'
  import type { ExplorerStore, SliderPosition } from './store.svelte'

  let {
    explorer,
    data,
    scopeKey,
    chapter,
    partial = false,
    partialThroughChapter = 2,
    threads: threadsProp,
    transitions: transitionsProp,
    answerText,
    mentions = [],
    citations = [],
    suggestions: suggestionsProp,
    onSuggestion,
    onOpenSource,
    onRequestDetail,
    onStartExtraction,
    onRetry,
    relationsLoading = false,
    status = 'ready',
    error = '',
    illustrations,
  }: {
    explorer: ExplorerStore
    data?: ExplorerData
    scopeKey: string
    /** 0-based current chapter, matching App/Questions. */
    chapter?: number
    partial?: boolean
    partialThroughChapter?: number
    threads?: readonly ExplorerThread[]
    transitions?: readonly RelationTransition[]
    answerText?: string
    mentions?: readonly ResolvedMention[]
    citations?: readonly ExplorerCitation[]
    suggestions?: readonly string[]
    onSuggestion?: (suggestion: string) => void
    onOpenSource?: (target: StorylineSourceTarget) => void
    onRequestDetail?: (request: { chapter: number; scopeKey: string }) => void | Promise<void>
    /** Explicit overview-extraction start for remote books (host-wired, gated); absent on the fixture demo. */
    onStartExtraction?: () => void | Promise<void>
    onRetry?: () => void
    /** Host relations fetch in flight: show loading, not hasn't-run. */
    relationsLoading?: boolean
    status?: 'loading' | 'ready' | 'empty' | 'error'
    error?: string
    /** Whole-book drawings at the scope; empty under any limit by the server. */
    illustrations?: IllustrationsData
  } = $props()

  // Demo default mirrors Storyline's own fixture default, so the
  // explorer is usable in App before a real analysis is wired.
  const fallbackData: ExplorerData = fixtureExplorerData('whole')
  const effectiveData: StorylineData = $derived(data ?? fallbackData)
  const explorerData = $derived(data ?? fallbackData)
  // Partial demo scope slices every view consistently — storyline,
  // relationships nodes/edges and selected lookups all see only the
  // mapped chapters, never later fixture transitions.
  const scopedData: StorylineData = $derived(
    partial ? sliceStorylineData(effectiveData, partialThroughChapter) : effectiveData,
  )
  const threadsList = $derived(threadsProp ?? explorerData.threads ?? [])
  const transitionsList = $derived(
    (transitionsProp ?? explorerData.transitions ?? []).filter(
      (t) => !partial || t.chapter <= partialThroughChapter,
    ),
  )
  const visibleCast = $derived(visibleCastCharacters(scopedData))
  // Honest empty states: hide Storyline and Relationships (plus
  // Export) on real books when no scenes or transitions exist for
  // this release. The fixture demo (no `data` prop) keeps its panels.
  const hideStoryline = $derived(data !== undefined && scopedData.scenes.length === 0)
  const hideRelationships = $derived(data !== undefined && transitionsList.length === 0)

  const selectedCharacter = $derived(
    explorer.selectedCharacterId
      ? (scopedData.characters.find((c) => c.id === explorer.selectedCharacterId) ?? null)
      : null,
  )
  const allBeats = $derived([...scopedData.beats, ...scopedData.detailBeats])
  // Full overview cast at this scope for mention/suggestion
  // resolution (server parity: mention-only characters resolve
  // and show in the selected panel even without a storyline lane).
  const overviewCast = $derived(overviewCastCharacters(scopedData))

  // Keep the store's beat registry current so its
  // selectCharacter/highlightPassage reconciliation is authoritative.
  $effect(() => {
    explorer.registerBeats(
      allBeats.map((b) => ({
        id: b.id,
        character_ids: b.character_ids,
        threadId: b.thread_ids?.length ? b.thread_ids[0] : null,
        threadTitle: b.thread_ids?.length
          ? (threadsList.find((t) => t.id === b.thread_ids![0])?.title ?? null)
          : null,
      })),
    )
  })
  const selectedBeat = $derived(
    explorer.selectedBeatId ? (allBeats.find((b) => b.id === explorer.selectedBeatId) ?? null) : null,
  )
  const beatThread = $derived(
    selectedBeat?.thread_ids?.length
      ? (threadsList.find((t) => t.id === selectedBeat.thread_ids![0]) ?? null)
      : null,
  )
  const selectedThread = $derived(
    beatThread ??
      (explorer.selectedThreadId
        ? (threadsList.find((t) => t.id === explorer.selectedThreadId) ?? null)
        : null),
  )
  const threadTitleShown = $derived(selectedThread?.title ?? null)
  const currentChapter1 = $derived(
    explorer.chapter ?? (chapter !== undefined ? chapter + 1 : undefined),
  )
  // The scene told in the current chapter, drawn from the whole book.
  // The server already returns nothing under a limit, so this never
  // needs a client-side spoiler decision.
  const chapterScene = $derived(sceneForChapter(illustrations, currentChapter1 ?? 1))
  function openIllustration(il: AtlasIllustration) {
    handleOpen({ chapter: il.chapter, quote: il.quote, passage: il.passage })
  }

  const STAGE_LABELS: Record<string, string> = {
    overview: 'Overview',
    illustrations: 'Illustrations',
    beats: 'Beats',
    scenes: 'Scenes',
    continuity: 'Continuity',
  }
  const stageRows = $derived(
    (effectiveData.stages ?? []).map((s) => ({
      stage: s.stage,
      status: s.status,
      label: STAGE_LABELS[s.stage] ?? s.stage,
      missing: s.status !== 'committed',
    })),
  )
  function stageStatusLabel(status: string): string {
    switch (status) {
      case 'committed':
        return 'committed'
      case 'running':
      case 'validated':
        return 'running'
      case 'failed':
        return 'failed'
      case 'uncertain':
        return 'uncertain'
      default:
        return 'not run yet'
    }
  }
  /** How a text too long for one call was read, and what is missing from it. */
  const partsLine = $derived.by(() => {
    const overview = (effectiveData.stages ?? []).find((s) => s.stage === 'overview')
    const parts = overview?.parts ?? []
    if (!overview || parts.length < 2) return ''
    if (overview.status === 'committed') return `Savant read this in ${parts.length} parts.`
    const unread = parts
      .filter((p) => p.status !== 'committed')
      .map((p) => ({ from: p.range_lo, to: p.range_hi }))
    if (overview.status === 'running')
      return `Savant is reading this in ${parts.length} parts. ${parts.length - unread.length} finished so far.`
    if (!unread.length)
      return `Savant read all ${parts.length} parts, but they could not be combined. Finished parts are kept.`
    return `Savant is reading this in ${parts.length} parts, and ${missingChapters(unread)} could not be read. No atlas is shown until every part is in. Finished parts are kept.`
  })
  const overviewMissing = $derived(
    !stageRows.some((r) => r.stage === 'overview' && r.status === 'committed'),
  )
  /** Plain-language chapter line for a beat: when it happens vs where it's told, stated once. */
  function beatMeta(beat: { chapter: number; chronology_chapter?: number }): string {
    if (beat.chronology_chapter && beat.chronology_chapter !== beat.chapter)
      return `Happens in chapter ${beat.chronology_chapter} · Told in chapter ${beat.chapter}`
    if (beat.chronology_chapter)
      return `Happens and is told in chapter ${beat.chapter}`
    return `Told in chapter ${beat.chapter}`
  }

  // --- Scope handling ---------------------------------------------
  // Pre-render effect: clearing the shared store synchronously on
  // a scope change means previous-scope labels never render again.
  let headingEl = $state<HTMLHeadingElement | null>(null)
  let detailBusy = $state(false)
  let detailError = $state('')
  let extractionBusy = $state(false)
  let extractionError = $state('')
  let scopePrimed = false
  let lastScopeSeen = ''
  $effect.pre(() => {
    const sk = scopeKey
    if (!scopePrimed) {
      scopePrimed = true
      lastScopeSeen = sk
      explorer.setScope(sk)
      return
    }
    if (sk !== lastScopeSeen) {
      lastScopeSeen = sk
      explorer.setScope(sk)
      detailBusy = false
      detailError = ''
      extractionBusy = false
      extractionError = ''
    }
  })

  // After a scope clear, focus moves to the container heading
  // (never body) so keyboard users keep their place.
  let focusPrimed = false
  let lastFocusScope = ''
  $effect(() => {
    const sk = scopeKey
    if (!focusPrimed) {
      focusPrimed = true
      lastFocusScope = sk
      return
    }
    if (sk !== lastFocusScope) {
      lastFocusScope = sk
      void tick().then(() => headingEl?.focus())
    }
  })

  // Suggestions live in the store under the current scope. The same
  // array carried across a scope change is stale and dropped; a new
  // array supplied with the new scope is adopted after the clear.
  let suggestionsPrimed = false
  let lastSuggestionsScope = ''
  let lastSuggestionsProp: readonly string[] | undefined
  $effect(() => {
    const sk = scopeKey
    const sug = suggestionsProp
    if (!suggestionsPrimed) {
      suggestionsPrimed = true
      lastSuggestionsScope = sk
      lastSuggestionsProp = sug
      if (sug) explorer.setSuggestions(sug)
      return
    }
    if (sk !== lastSuggestionsScope) {
      const isNew = sug !== lastSuggestionsProp
      lastSuggestionsScope = sk
      lastSuggestionsProp = sug
      if (isNew && sug) explorer.setSuggestions(sug)
      return
    }
    if (sug !== lastSuggestionsProp) {
      lastSuggestionsProp = sug
      explorer.setSuggestions(sug ?? [])
    }
  })

  $effect(() => {
    if (chapter !== undefined) explorer.setChapter(chapter + 1)
  })

  // --- Shared handlers --------------------------------------------
  function handleStorylineSelection(selection: { characterId: string | null; beatId: string | null }) {
    const character = selection.characterId
      ? scopedData.characters.find((c) => c.id === selection.characterId)
      : undefined
    explorer.selectCharacter(selection.characterId, character?.name)
    const beat = selection.beatId ? allBeats.find((b) => b.id === selection.beatId) : undefined
    const thread = beat?.thread_ids?.length
      ? threadsList.find((t) => t.id === beat.thread_ids![0])
      : undefined
    explorer.selectBeat(selection.beatId, {
      threadTitle: thread?.title ?? null,
      threadId: thread?.id ?? null,
      label: beat?.title,
    })
    if (thread) explorer.setThreadTitle(thread.title)
  }

  // Chronology beat selection goes through the same store
  // reconciliation as storyline selection (thread follows the beat).
  function handleChronologySelect(beatId: string | null) {
    const beat = beatId ? allBeats.find((b) => b.id === beatId) : undefined
    const thread = beat?.thread_ids?.length
      ? threadsList.find((t) => t.id === beat.thread_ids![0])
      : undefined
    explorer.selectBeat(beatId, {
      threadTitle: thread?.title ?? null,
      threadId: thread?.id ?? null,
      label: beat?.title,
    })
    if (thread) explorer.setThreadTitle(thread.title)
  }

  function handleSelectCharacter(id: string) {
    const character = scopedData.characters.find((c) => c.id === id)
    explorer.selectCharacter(id, character?.name)
  }

  /** The single character a suggestion unambiguously names, if any. */
  function suggestionCharacterId(suggestion: string): string | null {
    const ids = [
      ...new Set(
        resolveMentionsLocal(suggestion, overviewCast)
          .filter((m) => m.resolved && m.character_id)
          .map((m) => m.character_id as string),
      ),
    ]
    return ids.length === 1 ? ids[0] : null
  }

  function handleSuggestion(suggestion: string) {
    if (onSuggestion) {
      onSuggestion(suggestion)
      return
    }
    const id = suggestionCharacterId(suggestion)
    if (id) handleSelectCharacter(id)
  }

  function handleSlider(position: SliderPosition) {
    explorer.setSlider(position)
  }

  function handleOpen(target: StorylineSourceTarget) {
    explorer.highlightPassage({
      chapter: target.chapter,
      beatId: target.beatId,
      quote: target.quote,
      paragraph: target.passage?.highlight ?? target.quote,
      passage: target.passage,
    })
    onOpenSource?.(target)
  }

  async function requestDetail() {
    if (detailBusy || !onRequestDetail) return
    const targetChapter = explorer.chapter ?? (chapter !== undefined ? chapter + 1 : 1)
    detailBusy = true
    detailError = ''
    try {
      await onRequestDetail({ chapter: targetChapter, scopeKey })
    } catch (caught) {
      detailError = caught instanceof Error ? caught.message : 'Detail request failed.'
    } finally {
      detailBusy = false
    }
  }

  async function startExtraction() {
    if (extractionBusy || !onStartExtraction) return
    extractionBusy = true
    extractionError = ''
    try {
      await onStartExtraction()
    } catch (caught) {
      const message = caught instanceof Error ? caught.message : 'Extraction could not be started.'
      extractionError = /passcode/i.test(message)
        ? 'Extraction was refused. Sign in or enter the unlock passcode in the prompt above, then try again.'
        : message
    } finally {
      extractionBusy = false
    }
  }

  function openSelectedPassage() {
    if (explorer.highlightedPassage) {
      handleOpen(explorer.highlightedPassage)
      return
    }
    if (selectedBeat) {
      handleOpen({
        chapter: selectedBeat.chapter,
        beatId: selectedBeat.id,
        quote: selectedBeat.quote,
        passage: selectedBeat.passage,
      })
    }
  }
</script>

{#snippet stagesBlock()}
  <section class="stages" aria-label="Atlas stage status">
    <h3>Atlas stages</h3>
    {#if stageRows.length === 0}
      <p class="muted">Stage status not reported for this scope.</p>
    {:else}
      <ul>
        {#each stageRows as row (row.stage)}
          <li>
            {row.label} stage: {stageStatusLabel(row.status)}
          </li>
        {/each}
      </ul>
      {#if partsLine}<p>{partsLine}</p>{/if}
      {#if stageRows.some((r) => r.stage === 'overview' && r.status === 'failed')}
        <p>
          Savant's last reply for this atlas did not pass our checks, or never arrived, so nothing is shown.
          Reading and Ask still work. You can try again below.
        </p>
      {/if}
      {#if stageRows.some((r) => r.missing)}
        <p class="muted">Stages that have not run yet stay empty until they finish. You can also request detail for a single chapter below.</p>
      {/if}
      {#if onStartExtraction && overviewMissing}
        <button
          type="button"
          class="tool"
          disabled={extractionBusy}
          onclick={() => void startExtraction()}
        >
          {extractionBusy ? 'Starting extraction…' : 'Start atlas extraction'}
        </button>
        <p class="muted">
          Extraction runs in the background on the operator&rsquo;s allowance. Questions work while
          it runs, and browsing this atlas needs no sign-in.
        </p>
        {#if extractionError}<p role="alert">{extractionError}</p>{/if}
      {/if}
    {/if}
  </section>
{/snippet}

<section class="explorer" aria-labelledby="explorer-title">
  <h2 id="explorer-title" tabindex="-1" bind:this={headingEl}>Atlas explorer</h2>
  <p class="announcer" aria-live="polite">{explorer.announcement}</p>

  {#if status === 'loading'}
    <div aria-busy="true">
      <p role="status">Loading atlas…</p>
    </div>
  {:else if status === 'error'}
    <div>
      <p role="alert">{error || 'Atlas unavailable.'}</p>
      {#if onRetry}<button type="button" class="tool" onclick={onRetry}>Retry</button>{/if}
    </div>
  {:else}
    {@render stagesBlock()}

    {#if status === 'empty'}
      <p class="muted">No atlas data in this scope yet.</p>
    {:else}
      {#if selectedCharacter || selectedBeat || threadTitleShown}
        <section class="selected" aria-label="Selected in atlas">
          {#if selectedCharacter || explorer.selectionLabel}
            <h3 class="selected-heading">{selectedCharacter?.name ?? explorer.selectionLabel}</h3>
          {/if}
          {#if selectedCharacter}<p><strong>{selectedCharacter.name}</strong> selected</p>{/if}
          {#if selectedBeat}
            <p><strong>What happened:</strong> {selectedBeat.title}</p>
            <p class="muted">{beatMeta(selectedBeat)}</p>
          {/if}
          {#if threadTitleShown}<p>Story thread: {threadTitleShown}</p>{/if}
          {#if selectedBeat || explorer.highlightedPassage}
            <button type="button" class="tool" onclick={openSelectedPassage}>Open selected passage</button>
          {/if}
          <button
            type="button"
            class="tool"
            onclick={() => handleStorylineSelection({ characterId: null, beatId: null })}
          >Clear selection</button>
        </section>
      {/if}

      {#if chapterScene}
        <section class="chapter-scene" aria-label={`Scene for chapter ${chapterScene.chapter}`}>
          <Illustration illustration={chapterScene} onOpen={openIllustration} />
        </section>
      {/if}

      {#if illustrations && illustrations.skipped_chapters.length > 0}
        <!-- One honest whole-book note; never a marker per chapter. -->
        <p class="muted skipped-note">
          {illustrations.skipped_chapters.length}
          {illustrations.skipped_chapters.length === 1 ? 'chapter' : 'chapters'} could not be drawn.
        </p>
      {/if}

      {#if !hideStoryline}
      <Storyline
        data={scopedData}
        partial={false}
        {partialThroughChapter}
        currentChapter={currentChapter1}
        selectedCharacterId={explorer.selectedCharacterId}
        selectedBeatId={explorer.selectedBeatId}
        onSelectionChange={handleStorylineSelection}
        scopeKey={scopeKey}
        onOpenSource={handleOpen}
        portraits={illustrations?.portraits ?? []}
      />

      <Portraits
        portraits={illustrations?.portraits ?? []}
        selectedCharacterId={explorer.selectedCharacterId}
        onOpen={openIllustration}
      />
      {/if}

      {#if !hideRelationships}
      <Relationships
        characters={visibleCast}
        transitions={transitionsList}
        scenes={scopedData.scenes}
        slider={explorer.slider}
        selectedCharacterId={explorer.selectedCharacterId}
        onSelectCharacter={handleSelectCharacter}
        onSliderChange={handleSlider}
        onOpenSource={handleOpen}
      />
      {/if}

      <!-- T7.3: chronology consumes the already-scoped beats (the
           partial slice above is the demo limit; throughChapter
           re-gates defensively by telling/reveal chapter) and the
           export builds from the same scoped cast/transitions and
           slider position the relationships panel renders. -->
      <Chronology
        beats={allBeats}
        throughChapter={partial ? partialThroughChapter : 0}
        selectedBeatId={explorer.selectedBeatId}
        onSelectBeat={handleChronologySelect}
        onOpenSource={handleOpen}
        scopeKey={scopeKey}
      />

      {#if !hideRelationships}
      <RelationshipExport
        characters={visibleCast}
        transitions={transitionsList}
        scenes={scopedData.scenes}
        slider={explorer.slider}
        scopeKey={scopeKey}
      />
      {/if}

      {#if answerText}
        <section class="answer-section" aria-label="Answer">
          <h3>Answer</h3>
          <AnswerMentions
            text={answerText}
            mentions={mentions}
            selectedCharacterId={explorer.selectedCharacterId}
            onSelectCharacter={handleSelectCharacter}
          />
        </section>
      {/if}

      {#if citations.length}
        <section aria-label="Citations">
          {#each citations as citation}
            {#if citation.status === 'exact' && citation.passage}
              {@const p = citation.passage}
              <button
                type="button"
                class="citation"
                onclick={() => handleOpen({ chapter: p.chapter, quote: p.highlight, passage: p })}
              >
                <span>Verified · Chapter {p.chapter}</span>
                <q>{p.highlight}</q>
              </button>
            {:else}
              <p class="muted">
                {citation.status === 'pending'
                  ? 'Checking quote…'
                  : citation.status === 'ambiguous'
                    ? 'Multiple matches · Unverified'
                    : 'Quote unverified'}
              </p>
            {/if}
          {/each}
        </section>
      {/if}

      {#if explorer.suggestions.length}
        <section aria-label="Suggestions">
          {#each explorer.suggestions as suggestion (suggestion)}
            {@const cid = suggestionCharacterId(suggestion)}
            {#if onSuggestion || cid}
              <button type="button" class="suggestion" onclick={() => handleSuggestion(suggestion)}>
                {suggestion}
              </button>
            {:else}
              <p class="suggestion-text">{suggestion}</p>
            {/if}
          {/each}
        </section>
      {/if}
    {/if}

    {#if onRequestDetail}
      <section class="detail" aria-label="Chapter detail">
        <button type="button" class="tool" disabled={detailBusy} onclick={() => void requestDetail()}>
          {detailBusy ? 'Requesting detail…' : 'Request chapter detail'}
        </button>
        {#if detailError}<p role="alert">{detailError}</p>{/if}
      </section>
    {/if}
  {/if}
</section>

<style>
  .explorer {
    margin-top: 28px;
    border-top: 1px solid var(--line);
    padding-top: 20px;
  }
  .explorer h2 {
    font-size: 22px;
  }
  .explorer h2:focus-visible {
    outline: 3px solid var(--teal);
    outline-offset: 4px;
  }
  .announcer {
    min-height: 1.2em;
    font-size: 13px;
    color: var(--accent);
    margin: 4px 0 0;
  }
  .muted,
  .stages li {
    color: var(--dim);
    font-size: 14px;
  }
  .stages {
    margin-top: 12px;
  }
  .chapter-scene {
    margin: 14px 0 18px;
    padding: 10px;
    border: 1px solid var(--line);
    border-radius: 12px;
    background: var(--ground);
  }
  .skipped-note {
    margin: 0 0 14px;
    font-size: 13px;
  }
  .stages h3 {
    font-size: 15px;
    margin-bottom: 6px;
  }
  .stages ul {
    margin: 0;
    padding-left: 18px;
  }
  .selected {
    margin-top: 14px;
    background: var(--sunken);
    border-radius: 10px;
    padding: 12px 14px;
    font-size: 14px;
    display: flex;
    flex-direction: column;
    gap: 6px;
    align-items: flex-start;
  }
  .selected p {
    margin: 0;
  }
  .selected-heading {
    font-size: 16px;
    margin: 0;
  }
  .suggestion-text {
    color: var(--dim);
    font-size: 14px;
    margin: 0 0 8px;
  }
  .tool {
    border: 1px solid var(--line);
    border-radius: 8px;
    padding: 6px 10px;
    font-size: 13px;
    color: var(--text);
    background: var(--surface);
  }
  .tool:hover:enabled {
    background: var(--sunken);
  }
  .detail {
    margin-top: 16px;
  }
  .answer-section {
    margin-top: 20px;
  }
  .answer-section h3 {
    font-size: 16px;
    margin-bottom: 8px;
  }
  .citation {
    flex-direction: column;
    align-items: start;
    text-align: left;
    border-left: 2px solid var(--teal);
    background: var(--ground);
    padding: 10px 12px;
    margin: 4px 0 12px;
    border-radius: 0 8px 8px 0;
    font: 14px/1.5 var(--serif);
    width: 100%;
  }
  .citation span {
    font: 600 13px 'DM Sans Variable', sans-serif;
    color: var(--accent);
  }
  .suggestion {
    display: flex;
    width: 100%;
    border: 1px solid var(--line);
    font-size: 13px;
    font-weight: 500;
    justify-content: flex-start;
    text-align: left;
    background: var(--ground);
    border-radius: 9px;
    padding: 11px 14px;
    margin-bottom: 8px;
  }
  .suggestion:hover {
    background: var(--sunken);
  }
</style>
