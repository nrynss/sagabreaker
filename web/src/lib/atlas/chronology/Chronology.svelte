<script lang="ts">
  import type { AtlasBeat, StorylineSourceTarget } from '../storyline/api'
  import {
    chronologyGroups,
    chronologyLabel,
    compareChronology,
    movementLabel,
    type ChronologyEntry,
  } from './chronology'

  let {
    beats = [],
    throughChapter,
    selectedBeatId: controlledBeatId,
    onSelectBeat,
    onOpenSource,
    scopeKey,
  }: {
    /** Overview + detail beats (already scope-fetched by the host). */
    beats?: readonly AtlasBeat[]
    /** Reader limit for the spoiler gate; 0/absent = whole work. */
    throughChapter?: number
    // Controlled selection mirroring the explorer store (T5.2):
    // when the prop is provided (including null) the host owns the
    // selection and user selections are reported via onSelectBeat.
    selectedBeatId?: string | null
    onSelectBeat?: (beatId: string | null) => void
    onOpenSource?: (target: StorylineSourceTarget) => void
    // Changing scope clears local selection and returns to telling
    // order, so no previous-scope beat or mode can linger.
    scopeKey?: string
  } = $props()

  type Mode = 'telling' | 'chronology'
  type Row =
    | { kind: 'heading'; text: string; note?: string }
    | { kind: 'entry'; entry: ChronologyEntry }

  let mode = $state<Mode>('telling')
  let selectedId = $state<string | null>(null)

  // Controlled-selection + scope sync (mirrors Storyline's pattern):
  // runs pre-render so a new scope never flashes stale selection.
  let syncPrimed = false
  let lastScopeKey: string | undefined
  let lastControlled: string | null | undefined
  $effect.pre(() => {
    const controlled = controlledBeatId
    const sk = scopeKey
    if (!syncPrimed) {
      syncPrimed = true
      lastScopeKey = sk
      lastControlled = controlled
      if (controlled !== undefined) selectedId = controlled
      return
    }
    if (sk !== undefined && sk !== lastScopeKey) {
      lastScopeKey = sk
      lastControlled = controlled
      selectedId = controlled ?? null
      mode = 'telling'
      return
    }
    if (controlled !== undefined && controlled !== lastControlled) {
      lastControlled = controlled
      selectedId = controlled
    }
  })

  const comparison = $derived(compareChronology(beats, throughChapter))
  const flatEntries = $derived(
    mode === 'telling' ? comparison.telling : [...comparison.chronological, ...comparison.unknown],
  )
  const rows = $derived.by<Row[]>(() => {
    if (mode === 'telling') {
      return comparison.telling.map((entry) => ({ kind: 'entry', entry }) as Row)
    }
    const out: Row[] = []
    for (const group of chronologyGroups(comparison.chronological)) {
      out.push({
        kind: 'heading',
        text: `Happens in chapter ${group.chapter}`,
        note:
          group.entries.length > 1
            ? 'Same chapter — shown in telling order; no finer story-time order is claimed.'
            : undefined,
      })
      for (const entry of group.entries) out.push({ kind: 'entry', entry })
    }
    if (comparison.unknown.length > 0) {
      out.push({
        kind: 'heading',
        text: 'Order unknown',
        note: 'No story-time chapter is asserted for these beats, so they are not placed in the chronology.',
      })
      for (const entry of comparison.unknown) out.push({ kind: 'entry', entry })
    }
    return out
  })

  const effectiveSelectedId = $derived(
    selectedId && flatEntries.some((entry) => entry.beat.id === selectedId) ? selectedId : null,
  )
  const selectedEntry = $derived(
    effectiveSelectedId
      ? (flatEntries.find((entry) => entry.beat.id === effectiveSelectedId) ?? null)
      : null,
  )
  const announcement = $derived(
    selectedEntry
      ? `${selectedEntry.beat.title || 'Untitled beat'}, ${chronologyLabel(selectedEntry)}`
      : '',
  )

  function select(id: string | null) {
    selectedId = id
    onSelectBeat?.(id)
  }

  function openBeat(id: string) {
    const entry = flatEntries.find((candidate) => candidate.beat.id === id)
    if (!entry) return
    select(id)
    onOpenSource?.({
      chapter: entry.beat.chapter,
      beatId: entry.beat.id,
      quote: entry.beat.quote,
      passage: entry.beat.passage,
    })
  }

  function focusBeatOption(event: Event, index: number) {
    const list = (event.currentTarget as HTMLElement).closest('.beat-list')
    list?.querySelectorAll<HTMLButtonElement>('button.beat')[index]?.focus()
  }

  function beatKeydown(event: KeyboardEvent, beatId: string) {
    const index = flatEntries.findIndex((entry) => entry.beat.id === beatId)
    if (index < 0) return
    const count = flatEntries.length
    const move = (next: number) => {
      const wrapped = ((next % count) + count) % count
      const id = flatEntries[wrapped].beat.id
      select(id)
      focusBeatOption(event, wrapped)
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
      case 'Escape':
        event.preventDefault()
        select(null)
        break
    }
  }
</script>

<section class="chronology" aria-labelledby="chronology-title">
  <div class="heading">
    <h3 id="chronology-title">Story chronology</h3>
    <div class="mode-toggle" role="group" aria-label="Beat order">
      <button
        type="button"
        class="tool"
        aria-pressed={mode === 'telling'}
        onclick={() => (mode = 'telling')}
      >Telling order</button>
      <button
        type="button"
        class="tool"
        aria-pressed={mode === 'chronology'}
        disabled={comparison.chronological.length === 0}
        title={comparison.chronological.length === 0
          ? 'Unavailable — no beats have an asserted story-time chapter'
          : undefined}
        onclick={() => (mode = 'chronology')}
      >Story chronology</button>
    </div>
  </div>
  <p class="note">
    Telling order is where the book tells each beat; story chronology uses only beats with an
    asserted story-time chapter. Order unknown beats are listed separately, never placed by guess.
  </p>
  {#if comparison.telling.length > 0 && comparison.chronological.length === 0}
    <p class="note">
      Story chronology is unavailable for this scope — no beats have an asserted story-time
      chapter.
    </p>
  {/if}

  {#if comparison.telling.length === 0}
    <p class="muted">No beats in this scope yet.</p>
  {:else}
    {#if mode === 'chronology' && comparison.chronological.length === 0}
      <p class="muted">No beats in this scope have an asserted story-time chapter.</p>
    {/if}
    <ul class="beat-list" aria-label={mode === 'telling' ? 'Beats in telling order' : 'Beats in story chronology'}>
      {#each rows as row (row.kind === 'entry' ? row.entry.beat.id : row.text)}
        {#if row.kind === 'heading'}
          <li class="group-heading">
            <h4>{row.text}</h4>
            {#if row.note}<p>{row.note}</p>{/if}
          </li>
        {:else}
          {@const entry = row.entry}
          <li>
            <button
              type="button"
              class="beat"
              class:selected={entry.beat.id === effectiveSelectedId}
              aria-pressed={entry.beat.id === effectiveSelectedId}
              data-beat-id={entry.beat.id}
              onclick={() => select(entry.beat.id)}
              onkeydown={(event) => beatKeydown(event, entry.beat.id)}
            >
              <span class="beat-title">{entry.beat.title || '(untitled beat)'}</span>
              <span class="beat-meta">{chronologyLabel(entry)}</span>
              {#if movementLabel(entry)}
                <span class="moved">{movementLabel(entry)}</span>
              {/if}
              {#if !entry.known && mode !== 'chronology'}
                <span class="tag">order unknown</span>
              {/if}
            </button>
          </li>
        {/if}
      {/each}
    </ul>
    <p class="announcer" aria-live="polite">{announcement}</p>
    <p class="help">
      Arrow keys move between beats. Enter opens a beat's source. Esc clears the beat selection.
    </p>
  {/if}
</section>

<style>
  .chronology {
    margin-top: 20px;
    border-top: 1px solid var(--line);
    padding-top: 16px;
  }
  .heading {
    display: flex;
    align-items: baseline;
    justify-content: space-between;
    flex-wrap: wrap;
    gap: 8px;
  }
  .chronology h3 {
    font-size: 18px;
    margin-bottom: 10px;
  }
  .mode-toggle {
    display: flex;
    gap: 8px;
  }
  .note,
  .help,
  .muted {
    color: var(--dim);
    font-size: 13px;
  }
  .beat-list {
    list-style: none;
    margin: 12px 0 0;
    padding: 0;
    display: flex;
    flex-direction: column;
    gap: 6px;
  }
  .group-heading {
    margin-top: 10px;
  }
  .group-heading h4 {
    font-size: 13px;
    letter-spacing: 0.08em;
    text-transform: uppercase;
    color: var(--dim);
    margin: 0;
  }
  .group-heading p {
    color: var(--dim);
    font-size: 13px;
    margin: 2px 0 0;
  }
  .beat {
    width: 100%;
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: 8px;
    border: 1px solid var(--line);
    border-radius: 8px;
    padding: 7px 10px;
    font-size: 14px;
    background: var(--ground);
    color: var(--text);
    text-align: left;
  }
  .beat:hover {
    background: var(--sunken);
  }
  .beat.selected {
    background: var(--accent-soft);
    font-weight: 600;
  }
  .beat-meta {
    color: var(--dim);
    font-size: 13px;
  }
  .moved {
    font-size: 12px;
    font-weight: 600;
    color: var(--accent);
  }
  .tag {
    font-size: 11px;
    color: var(--dim);
    border: 1px solid var(--line);
    border-radius: 999px;
    padding: 0 6px;
  }
  .tool {
    border: 1px solid var(--line);
    border-radius: 8px;
    padding: 6px 10px;
    font-size: 13px;
    color: var(--text);
    background: var(--surface);
  }
  .tool:hover,
  .tool[aria-pressed='true'] {
    background: var(--sunken);
  }
  .announcer {
    min-height: 1.2em;
    font-size: 13px;
    color: var(--accent);
    margin: 8px 0 0;
  }
  .help {
    margin: 2px 0 0;
  }
</style>
