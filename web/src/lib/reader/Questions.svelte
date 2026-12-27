<script lang="ts">
  import { onDestroy, tick } from 'svelte'
  import { ArrowUp, ArrowUpRight, BookOpen, MessageCircle, Search, Square } from '@lucide/svelte'
  import {
    find,
    formatCount,
    TOO_LONG_MESSAGE,
    type FindMatch,
    type Match,
    type Work,
  } from '../ingest/client'
  import { estimateLatency, estimateLine, formatElapsed, scopeTokens } from './progress' 
  import {
    createQuestion,
    followQuestion,
    QuestionError,
    missingChapters,
    savantScopeLine,
    stopQuestion,
    submission,
    type Answer,
  } from '../api/questions'
  import AnswerMentions from '../atlas/explorer/AnswerMentions.svelte'
  import { track } from '../posthog'
  import type { ResolvedMention } from '../atlas/explorer/api'
  import type { ExplorerStore } from '../atlas/explorer/store.svelte'

  let {
    work,
    chapter,
    read,
    explorer,
    askDisabled = false,
    resolveMentions: resolveMentionsForAnswer,
    onSelectCharacter,
    // Shared with the host app (T8.7 F1): the passcode entered in the
    // app's single unlock prompt is reused for questions, recap
    // generation, detail promotion and extraction starts, so a
    // reader unlocks once. This component shows no second field.
    passcode = $bindable(''),
    onPasscodeRequired,
    onLimitChange,
    limitBusy = false,
    limitError = '',
  }: {
    work: Work
    chapter: number
    read: (index: number, match: Match) => void
    // Optional shared explorer (T5.2): resolved mentions select in
    // the atlas, verified citations highlight the shared passage.
    explorer?: ExplorerStore
    // Gate Ask sends until the host atlas is provisioned (T9.3);
    // Find-phrase (local search) stays enabled regardless.
    askDisabled?: boolean
    resolveMentions?: (text: string) => readonly ResolvedMention[]
    onSelectCharacter?: (characterId: string) => void
    passcode?: string
    /** A live question was refused for want of unlock/sign-in: the host shows its single prompt. */
    onPasscodeRequired?: () => void
    /** The one limit for Ask, atlas and recap. Every chapter can still be opened. The host POSTs it and bumps the scope. */
    onLimitChange?: (through: number) => Promise<void> | void
    limitBusy?: boolean
    limitError?: string
  } = $props()

  const limitOptions = $derived(work.chapters.filter((chapter) => !chapter.uncertain).map((chapter) => chapter.ordinal))

  function selectLimit(event: Event) {
    const value = Number((event.currentTarget as HTMLSelectElement).value)
    if (!Number.isSafeInteger(value) || value < 0 || value === work.through) return
    void onLimitChange?.(value)
  }

  function openCitation(p: { chapter: number; original: NonNullable<Match['range']>; highlight: string }) {
    track('citation_opened', { chapter: p.chapter })
    explorer?.highlightPassage({
      chapter: p.chapter,
      quote: p.highlight,
      paragraph: p.highlight,
      passage: {
        chapter: p.chapter,
        original: p.original,
        normalized: p.original,
        before: '',
        highlight: p.highlight,
        after: '',
      },
    })
    read(p.chapter - 1, {
      index: p.chapter - 1,
      range: p.original,
      paragraph: p.highlight,
    })
  }

  interface Turn {
    question: string
    request?: ReturnType<typeof submission>
    id?: string
    answer?: Answer
    match?: Match
    /** Several matches for one Find-phrase search, capped by the server. */
    matches?: FindMatch[]
    total?: number
    /** Matches after the reading limit: counted, never shown. */
    beyond?: number
    error?: string
    stopped?: boolean
    needPasscode?: boolean
    /**
     * Chapter limit frozen when this turn was submitted (0 = whole
     * work) — the sole source of the answer's scope line. The server
     * snapshot carries scope_revision only, no through, but through
     * is immutable for a given scope_revision (every limit change
     * bumps the revision) and the server rejects a submission whose
     * scope_revision is no longer current, so the frozen value is
     * exactly the scope sent for that answer. Undefined on
     * Find-phrase (local search) turns.
     */
    through?: number
  }

  let turns = $state<Turn[]>([])
  let current = $state.raw<Turn>()
  let draft = $state('')
  let literal = $state(false)
  // 4.1.3: the polite status below announces a *terminal* result only.
  // Streaming answer tokens never touch this string, so a screen reader
  // hears one concise message when the answer/citations land, not each token.
  let announcement = $state('')
  // Each retry can resume an older turn. A distinct attempt also keeps
  // delayed stop errors from affecting a later reconnect of the same ID.
  let active = $state.raw<{ turn: Turn }>()
  let busy = $derived(active !== undefined)
  let stopping = $state(false)
  // The wait clock ticks in the visual line only (aria-hidden), never inside
  // the polite status region: a screen reader hears the size estimate once,
  // then the terminal announcement, not one update per second.
  let startedAt = $state(0)
  let elapsed = $state(0)
  $effect(() => {
    if (!busy) return
    const start = startedAt
    const update = () => (elapsed = Math.max(0, Math.floor((Date.now() - start) / 1000)))
    update()
    const timer = setInterval(update, 1000)
    return () => clearInterval(timer)
  })
  // Size of the live scope (the limit select is disabled while busy, so it
  // is effectively frozen), for the honest estimate while Savant reads.
  let readingTokens = $derived(scopeTokens(work))
  let expected = $derived(readingTokens === undefined ? undefined : estimateLatency(readingTokens))
  let showFindHint = $derived(busy && !literal && expected !== undefined && expected.high >= 60)
  // Opaque reasoning is shown only as a character count, outside the live
  // region. The server does not forward reasoning events today. Kept in its
  // own state because only the count is needed, not the answer object.
  let reasoning = $state(0)
  let input: HTMLInputElement
  let history: HTMLDivElement
  let detach: (() => void) | undefined
  const scope = new AbortController()
  const signal = scope.signal
  onDestroy(() => {
    scope.abort()
    detach?.()
  })

  export function focus() {
    input.focus()
  }

  async function scroll(force = false) {
    if (!force && history.scrollHeight - history.scrollTop - history.clientHeight > 60) return
    await tick()
    if (!signal.aborted) history.scrollTop = history.scrollHeight
  }

  function send(value: string) {
    const question = value.trim()
    if (!question) return
    if (busy) {
      // A local phrase search can run beside a live question; nothing else.
      if (literal) void findAlongside(question)
      return
    }
    if (!literal && askDisabled) return
    draft = ''
    // Reset between turns so an identical next answer still changes the
    // live region's text and is announced again.
    announcement = ''
    const request = literal ? undefined : submission(work, chapter, question)
    turns.push({ question, request, through: request ? work.through : undefined })
    if (request) track('question_asked', { reading_through: work.through, chapter })
    run(turns[turns.length - 1])
  }

  // One local search. It never touches the live question's `active` turn, so
  // the wait clock and Stop keep belonging to the answer still streaming.
  async function search(turn: Turn, announce: boolean) {
    try {
      const found = await find(work, turn.question, signal)
      turn.match = found.match
      turn.matches = found.matches
      turn.total = found.total
      turn.beyond = found.beyond
      const listed = found.matches.length
      track('phrase_searched', {
        match_count: found.total,
        matches_beyond_limit: found.beyond ?? 0,
        reading_through: work.through,
      })
      if (!turn.match && !listed && !turn.beyond)
        turn.error = 'No exact match. Try a longer passage or check the spelling.'
      // A no-match is already an alert; only announce a result here.
      if (!announce) return
      if (turn.match) announcement = 'Passage found.'
      else if (listed)
        announcement =
          `${found.total} match${found.total === 1 ? '' : 'es'} found.` +
          (found.beyond ? ` ${found.beyond} more beyond your chapter limit.` : '')
      else if (turn.beyond)
        announcement = `${turn.beyond} more match${turn.beyond === 1 ? '' : 'es'} beyond your chapter limit.`
    } catch (error) {
      if (!signal.aborted) turn.error = error instanceof Error ? error.message : 'Search failed.'
    }
  }

  async function findAlongside(question: string) {
    draft = ''
    turns.push({ question })
    // Mutate the array's own (proxied) object, not the pushed literal, or
    // the match lands without a re-render.
    await search(turns[turns.length - 1], false)
    scroll()
  }

  function suggestFind() {
    literal = true
    focus()
  }

  async function run(turn: Turn) {
    if (busy) return
    detach?.()
    literal = !turn.request
    current = turn
    startedAt = Date.now()
    reasoning = 0
    active = { turn }
    stopping = false
    turn.error = undefined
    turn.stopped = false
    if (turn === turns.at(-1)) scroll(true)
    focus()
    try {
      if (!turn.request) {
        await search(turn, true)
        active = undefined
        scroll()
        return
      }
      // A lost creation response reuses the original key and body. After an
      // ID arrives, connection recovery uses GET only.
      turn.id ??= await createQuestion(turn.request, signal, passcode)
      if (signal.aborted) return
      turn.needPasscode = false
      detach = followQuestion(
        work,
        turn.id,
        (answer) => {
          turn.answer = answer
          reasoning = answer.reasoning ?? 0
          if (answer.state === 'complete') explorer?.setSuggestions(answer.suggestions ?? [])
          if (answer.state === 'complete' || answer.state === 'failed') {
            active = undefined
            turn.error = undefined
            turn.stopped = stopping && answer.state === 'failed'
            track('answer_received', {
              state: answer.state,
              stopped: turn.stopped,
              failure_reason: answer.state === 'failed' ? answer.reason : undefined,
              citation_count: answer.citations?.length ?? 0,
              verified_citation_count:
                answer.citations?.filter((c) => c.status === 'exact').length ?? 0,
              duration_seconds: Math.max(0, Math.round((Date.now() - startedAt) / 1000)),
              reading_through: work.through,
            })
            stopping = false
            // Terminal only: intermediate 'text'/'citations' updates must
            // not churn the live region with streaming tokens.
            const verified = answer.citations?.filter((c) => c.status === 'exact').length ?? 0
            announcement = turn.stopped
              ? 'Answer stopped.'
              : answer.state === 'failed'
                ? 'Answer could not be completed.'
                : verified
                  ? `Answer ready. ${verified} verified citation${verified === 1 ? '' : 's'}.`
                  : 'Answer ready.'
          }
          scroll()
        },
        () => {
          turn.error = 'Connection lost. Reconnect to check this answer.'
          turn.answer = undefined
          active = undefined
          stopping = false
          scroll()
        },
      )
    } catch (error) {
      if (signal.aborted) return
      turn.needPasscode = error instanceof QuestionError && error.status === 403
      if (turn.needPasscode) onPasscodeRequired?.()
      turn.error = turn.needPasscode
        ? 'Live questions on private books need the owner session, sign-in, or the operator passcode. Enter the unlock passcode in the prompt above, or sign in, then Retry.'
        : error instanceof QuestionError || (!turn.request && error instanceof Error)
          ? error.message
          : 'Could not confirm delivery. Retry to check the same question.'
      active = undefined
      scroll()
    }
  }

  async function stop() {
    const attempt = active
    if (!attempt || stopping) return
    const { turn } = attempt
    if (!turn.id) return
    stopping = true
    turn.error = undefined
    try {
      await stopQuestion(turn.id, signal)
    } catch {
      if (signal.aborted || active !== attempt) return
      turn.error = 'Could not confirm stop. Try again.'
      stopping = false
    }
  }
</script>

<div class="modes" role="group" aria-label="Reading tools">
  <button
    aria-pressed={!literal}
    onclick={() => {
      literal = false
      focus()
    }}
  >
    <MessageCircle size={15} /> Ask
  </button>
  <button
    aria-pressed={literal}
    onclick={() => {
      literal = true
      focus()
    }}
  >
    <Search size={15} /> Find phrase
  </button>
</div>
<div class="history" bind:this={history}>
  {#if turns.length === 0}
    <div class="welcome">
      <BookOpen size={34} strokeWidth={1.35} />
      <h3>{literal ? 'Find a passage' : 'Explore the story'}</h3>
      <p>
        {literal
          ? 'Enter an exact phrase from the visible text.'
          : 'Ask about a character or moment. Open a verified quote to read it in context.'}
      </p>
    </div>
  {/if}
  {#each turns as turn}
    {@const answer = turn.answer}
    {@const matches = turn.matches ?? []}
    <p class="question">{turn.question}</p>
    {#if turn.match}
      {@const match = turn.match}
      <blockquote>{match.paragraph}</blockquote>
      <button class="cite" onclick={() => read(match.index, match)}>
        Chapter {match.index + 1}<ArrowUpRight size={15} />
      </button>
    {/if}
    {#if matches.length}
      <p class="note">
        {turn.total ?? matches.length} match{turn.total === 1 ? '' : 'es'}{matches.length <
        (turn.total ?? matches.length)
          ? `, showing the first ${matches.length}`
          : ''}.
      </p>
      <ul class="matches" aria-label="Matching passages">
        {#each matches as match}
          <li>
            <button
              class="cite match"
              title={match.title}
              onclick={() =>
                read(match.chapter - 1, {
                  index: match.chapter - 1,
                  paragraph: match.snippet,
                  range: match.original,
                })}
            >
              <span class="chapter">Chapter {match.chapter}:</span> {match.snippet}
            </button>
          </li>
        {/each}
      </ul>
    {/if}
    {#if turn.beyond}
      <p class="note">
        {turn.beyond} more match{turn.beyond === 1 ? '' : 'es'} beyond your chapter limit
      </p>
    {/if}
    {#if answer}
      {#if answer.answer}
        {#if resolveMentionsForAnswer}
          <AnswerMentions
            text={answer.answer}
            mentions={resolveMentionsForAnswer(answer.answer)}
            selectedCharacterId={explorer?.selectedCharacterId ?? null}
            onSelectCharacter={(id) => {
              explorer?.selectCharacter(id)
              onSelectCharacter?.(id)
            }}
          />
        {:else}
          <p class="answer">{answer.answer}</p>
        {/if}
        {#if turn.request}
          {@const scopeLine = savantScopeLine(turn.through, answer.reading)}
          {#if scopeLine}
            <p class="scope-line">{scopeLine}</p>
          {/if}
        {/if}
      {/if}
      {#each answer.citations ?? [] as citation}
        {#if citation.status === 'exact' && citation.passage}
          {@const p = citation.passage}
          <button class="source-link" onclick={() => openCitation(p)}>
            <span>Verified · Chapter {p.chapter}<ArrowUpRight size={15} /></span>
            <q>{p.highlight}</q>
          </button>
        {:else}
          <p class="note">
            {citation.status === 'pending'
              ? 'Checking quote…'
              : citation.status === 'ambiguous'
                ? 'Multiple matches · Unverified'
                : 'Quote unverified'}
          </p>
        {/if}
      {/each}
      {#if answer.state === 'failed'}
        <!-- Visible outcome only: the single polite status region below is
             the authoritative announcer (no near-duplicate live nodes). -->
        <p>
          {turn.stopped
            ? 'Stopped.'
            : answer.reason === 'too_long'
              ? TOO_LONG_MESSAGE
              : 'The answer could not be completed.'}
          {#if !turn.stopped && answer.reading?.missing?.length}
            Savant could not read {missingChapters(answer.reading.missing)}.
          {/if}
        </p>
        {#if !busy}
          <button
            class="cite"
            onclick={() => {
              literal = false
              send(turn.question)
            }}
          >
            Retry as new question
          </button>
        {/if}
      {:else if turn === current && answer.state === 'complete' && !literal && !busy}
        {#each answer.suggestions ?? [] as suggestion}
          <button class="prompt" onclick={() => send(suggestion)}>
            {suggestion}<ArrowUpRight size={15} />
          </button>
        {/each}
      {/if}
    {/if}
    {#if turn.error}
      <p role="alert">{turn.error}</p>
      {#if turn.request && !busy}
        <button class="cite" onclick={() => run(turn)}>{turn.id ? 'Reconnect' : 'Retry'}</button>
      {/if}
    {/if}
  {/each}
</div>
<!-- One polite status region for the whole question lifecycle: busy text and
     a stable size estimate, then a single terminal announcement. Focus stays
     on the input, which is fine because the result is announced here (4.1.3).
     The ticking clock sits outside it and is hidden from assistive
     technology, so it never announces once per second. -->
<div class="status-line">
  <span role="status" aria-live="polite" aria-atomic="true" class="note">
    {#if busy}
      {active?.turn.request
        ? stopping
          ? 'Stopping…'
          : 'Checking the visible text…'
        : 'Searching…'}
      {#if active?.turn.request && !stopping && readingTokens !== undefined}
        <span class="estimate">{estimateLine(readingTokens)}</span>
      {/if}
    {:else if announcement}
      {announcement}
    {:else if current?.answer?.state === 'complete'}
      Answer complete
    {/if}
  </span>
  {#if busy}
    <span class="elapsed" aria-hidden="true">{formatElapsed(elapsed)}</span>
  {/if}
</div>
{#if reasoning > 0 && busy}
  <!-- Count only, never reasoning text, and not a live region: it updates
       as deltas arrive without being announced each time. -->
  <p class="note progress-detail">Reasoning · {formatCount(reasoning)} characters</p>
{/if}
{#if showFindHint}
  <p class="hint">
    For exact words, <button type="button" class="link" onclick={suggestFind}>Find phrase in the visible text</button>
    runs beside this answer.
  </p>
{/if}
<form
  onsubmit={(event) => {
    event.preventDefault()
    send(draft)
  }}
>
  <input
    aria-label="Ask a question"
    placeholder={literal ? 'Find an exact phrase…' : 'Ask a question…'}
    bind:this={input}
    bind:value={draft}
    maxlength="4096"
    onkeydown={(event) => {
      // While an answer streams the form's default button is Stop, so route
      // Enter for a Find-phrase search here instead of relying on implicit
      // submission.
      if (event.key === 'Enter' && busy && literal) {
        event.preventDefault()
        send(draft)
      }
    }}
  />
  {#if active?.turn.id}
    <button type="button" disabled={stopping} onclick={stop}>
      <Square size={13} fill="currentColor" /> Stop
    </button>
  {:else}
    <button
      aria-label={literal ? 'Find passage' : 'Send question'}
      disabled={busy || !draft.trim() || (askDisabled && !literal)}
      title={askDisabled && !literal ? 'Opening the atlas first' : undefined}
    >
      <ArrowUp size={19} />
    </button>
  {/if}
</form>
{#if onLimitChange}
  <div class="limit">
    <label for="ask-limit">Savant reads</label>
    <select
      id="ask-limit"
      aria-label="Savant reads through chapter"
      value={work.through}
      disabled={limitBusy || busy}
      onchange={selectLimit}
    >
      <option value={0}>Whole book</option>
      {#each limitOptions as ordinal}
        <option value={ordinal}>Through chapter {ordinal}</option>
      {/each}
    </select>
    {#if limitBusy}<span role="status">Updating…</span>{/if}
  </div>
  {#if limitError}<p class="limit-error" role="alert">{limitError}</p>{/if}
{/if}
<small>
  {#if askDisabled && !literal}Opening the atlas… · {/if}{work.through
    ? 'Through chapter ' + work.through
    : 'Whole book'} · {literal ? 'Local search' : 'Source-based answers'}
</small>

<style>
  .modes {
    display: flex;
    padding: 3px;
    border-radius: 10px;
    background: var(--sunken);
  }
  .modes button {
    flex: 1;
    padding: 8px;
    border-radius: 8px;
    font-size: 13px;
    color: var(--dim);
  }
  .modes button[aria-pressed='true'] {
    background: var(--ground);
    color: var(--text);
    box-shadow: 0 1px 4px #28180714;
  }
  .source-link {
    flex-direction: column;
    align-items: start;
    text-align: left;
    border-left: 2px solid var(--teal);
    background: var(--ground);
    padding: 10px 12px;
    margin: 4px 0 16px;
    border-radius: 0 8px 8px 0;
    font: 14px/1.5 var(--serif);
  }
  .source-link:hover {
    background: var(--sunken);
  }
  .source-link span {
    display: flex;
    align-items: center;
    gap: 6px;
    font:
      600 13px 'DM Sans Variable',
      sans-serif;
    color: var(--accent);
  }
  .answer {
    font: 18px/1.5 var(--serif);
    white-space: pre-wrap;
    margin: 0 0 10px;
  }
  .scope-line {
    color: var(--dim);
    font-size: 13px;
    line-height: 1.5;
    margin: 0 0 12px;
  }
  .note {
    color: var(--dim);
    font-size: 13px;
  }
  .matches {
    list-style: none;
    margin: 2px 0 10px;
    padding: 0;
    display: flex;
    flex-direction: column;
    gap: 6px;
  }
  .match {
    display: block;
    text-align: left;
    padding: 7px 10px;
    border-left: 2px solid var(--line);
    border-radius: 0 7px 7px 0;
    background: var(--ground);
    width: 100%;
    font: 14px/1.45 var(--serif);
    color: var(--text);
  }
  .match:hover,
  .match:focus-visible {
    border-left-color: var(--teal);
    background: var(--sunken);
  }
  .match .chapter {
    font:
      600 12px 'DM Sans Variable',
      sans-serif;
    color: var(--accent);
  }
  .note:empty {
    display: none;
  }
  .status-line {
    display: flex;
    align-items: baseline;
    gap: 10px;
  }
  .status-line .note {
    flex: 1;
  }
  .estimate {
    display: block;
    margin-top: 2px;
    color: var(--dim);
  }
  .elapsed {
    color: var(--dim);
    font-size: 13px;
    font-variant-numeric: tabular-nums;
    white-space: nowrap;
  }
  .progress-detail {
    margin: 2px 0 0;
  }
  .hint {
    margin: 4px 0 0;
    color: var(--dim);
    font-size: 13px;
  }
  .link {
    padding: 0;
    border: 0;
    background: none;
    color: var(--accent);
    font: inherit;
    text-decoration: underline;
    cursor: pointer;
  }
  .limit {
    display: flex;
    align-items: center;
    gap: 8px;
    flex-wrap: wrap;
    margin-top: 10px;
    padding-top: 10px;
    border-top: 1px solid var(--line);
    color: var(--dim);
    font-size: 13px;
  }
  .limit label {
    font-weight: 600;
  }
  .limit select {
    border: 1px solid var(--line);
    border-radius: 7px;
    background: var(--ground);
    color: var(--text);
    padding: 5px 8px;
    font: inherit;
  }
  .limit-error {
    color: var(--rust);
    font-size: 13px;
    margin: 8px 0 0;
  }
</style>
