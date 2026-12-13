import type { AtlasBeat } from '../storyline/api'

/**
 * Telling order vs story chronology over already-stored beat facts
 * (T7.3). No new extraction happens here: `chronology_chapter` is
 * the fact the beats stage already stored verbatim — asserted (> 0)
 * only when the text made story time clear (e.g. a dated flashback),
 * 0/absent when unasserted (overview beats carry no chronology
 * chapter on the wire at all).
 *
 * Honest ordering rules:
 *
 * - Visibility is gated by the reader boundary exactly as before:
 *   a beat is visible only when its telling chapter (and reveal
 *   chapter, when asserted) lies within `through`. Story chronology
 *   never moves a post-limit beat into a restricted view — a
 *   chapter-4 revelation whose story time is chapter 1 stays hidden
 *   at through=3, because the reader has not been told it yet.
 * - Telling order is (telling chapter, passage position, ID).
 * - Chronology order is defined only for beats with an asserted
 *   story-time chapter at or within the limit: primary key
 *   `chronology_chapter`, tiebreak telling position for display
 *   stability only. Beats sharing a story-time chapter are grouped
 *   and presented in telling order with no finer story-time claim.
 * - Beats with no asserted story-time chapter (0/absent/invalid, or
 *   asserted beyond the limit) are never interpolated into the
 *   chronology; they form an explicit "order unknown" group in
 *   telling order.
 * - A beat's reveal chapter never changes: a flashback told and
 *   revealed in chapter 3 with story time in chapter 1 moves
 *   earlier in the chronology lane while remaining invisible to a
 *   reader limited before chapter 3.
 * - Beats without a positive telling chapter cannot be placed in
 *   either lane and are omitted (stored beats always carry one).
 */

export interface ChronologyEntry {
  beat: AtlasBeat
  /** Index in telling order among all visible beats. */
  tellingIndex: number
  /** True when a story-time chapter is asserted within the limit. */
  known: boolean
  /** Asserted story-time chapter, or null when unknown. */
  chronologyChapter: number | null
  /** Index in the asserted chronology lane, or null when unknown. */
  chronologyIndex: number | null
  /**
   * Internal ordering diagnostic only: chronologyIndex minus the
   * beat's rank among asserted beats in telling order. This rank
   * shift is peer-dependent and is NOT the basis for any reader
   * facing movement claim (see `moved`).
   */
  delta: number | null
  /**
   * Chapter comparison only: chronology chapter vs telling chapter
   * ('earlier' when happens < told, 'later' when happens > told,
   * 'same' when equal), or null when story time is unknown. This
   * is independent of which other beats share the lane.
   */
  moved: 'earlier' | 'later' | 'same' | null
}

export interface ChronologyComparison {
  /** All visible beats, in telling order. */
  telling: ChronologyEntry[]
  /** Asserted beats only, in story-chronology order. */
  chronological: ChronologyEntry[]
  /** Unasserted beats, in telling order — the explicit unknown group. */
  unknown: ChronologyEntry[]
  /** Normalised limit applied (0 = whole work, -1 = invalid limit). */
  throughChapter: number
}

/**
 * Normalise a reader limit. Only `undefined`/`0` mean whole work.
 * An explicit malformed limit (NaN, infinite, negative, or
 * non-integer) fails closed as -1, meaning "no beats" — a malformed
 * limit must never silently widen to the whole work.
 */
export function normalizeThrough(throughChapter: number | undefined): number {
  if (throughChapter === undefined || throughChapter === 0) return 0
  if (
    !Number.isFinite(throughChapter) ||
    throughChapter < 0 ||
    !Number.isInteger(throughChapter)
  ) {
    return -1
  }
  return throughChapter
}

function passageStart(beat: AtlasBeat): number {
  const start =
    beat.passage?.normalized?.Start ?? beat.passage?.original?.Start ?? 0
  return Number.isFinite(start) ? start : 0
}

/** Telling order: chapter, then passage position, then ID. */
export function compareTellingOrder(a: AtlasBeat, b: AtlasBeat): number {
  if (a.chapter !== b.chapter) return a.chapter - b.chapter
  const sa = passageStart(a)
  const sb = passageStart(b)
  if (sa !== sb) return sa - sb
  return a.id < b.id ? -1 : a.id > b.id ? 1 : 0
}

/**
 * Beats visible at `through` (undefined/0 = whole work, an explicit
 * malformed limit = no beats), in telling order. The gate is
 * telling/reveal based only — chronology plays no part, so an early
 * story-time chapter can never pull a not-yet-told beat into a
 * restricted view. At a finite limit a malformed reveal chapter
 * (non-integer, negative, non-finite, or non-number when present)
 * also hides the beat; `reveal_chapter: 0`/absent keeps the
 * telling-chapter semantics (the server resolves 0 to the passage
 * chapter, which the telling gate above already bounded).
 */
export function visibleBeatsForChronology(
  beats: readonly AtlasBeat[] | undefined,
  throughChapter?: number,
): AtlasBeat[] {
  const through = normalizeThrough(throughChapter)
  if (through < 0) return []
  const seen = new Set<string>()
  const visible: AtlasBeat[] = []
  for (const beat of beats ?? []) {
    if (!beat?.id || seen.has(beat.id)) continue
    seen.add(beat.id)
    if (!Number.isInteger(beat.chapter) || beat.chapter < 1) continue
    if (through > 0 && beat.chapter > through) continue
    const reveal = beat.reveal_chapter
    if (through > 0 && reveal !== undefined && reveal !== null) {
      if (
        typeof reveal !== 'number' ||
        !Number.isFinite(reveal) ||
        reveal < 0 ||
        !Number.isInteger(reveal) ||
        reveal > through
      ) {
        continue
      }
    }
    visible.push(beat)
  }
  visible.sort(compareTellingOrder)
  return visible
}

function assertedChronologyChapter(beat: AtlasBeat, through: number): number | null {
  const chapter = beat.chronology_chapter
  if (typeof chapter !== 'number' || !Number.isInteger(chapter) || chapter < 1) return null
  // An asserted story-time chapter beyond the reader's limit is not
  // shown: displaying it would place a visible beat in unread story
  // time. Stored facts cannot do this (extraction bounds chronology
  // by the limit); this is defence in depth, degrading to unknown.
  if (through > 0 && chapter > through) return null
  return chapter
}

/** Compare telling order with story chronology for beats at a limit. */
export function compareChronology(
  beats: readonly AtlasBeat[] | undefined,
  throughChapter?: number,
): ChronologyComparison {
  const through = normalizeThrough(throughChapter)
  const visible = visibleBeatsForChronology(beats, through)

  const telling: ChronologyEntry[] = visible.map((beat, tellingIndex) => ({
    beat,
    tellingIndex,
    known: false,
    chronologyChapter: assertedChronologyChapter(beat, through),
    chronologyIndex: null,
    delta: null,
    moved: null,
  }))
  for (const entry of telling) {
    if (entry.chronologyChapter !== null) entry.known = true
  }

  const assertedTellingOrder = telling.filter((entry) => entry.known)
  const assertedTellingRank = new Map(
    assertedTellingOrder.map((entry, rank) => [entry.beat.id, rank] as const),
  )

  const chronological = [...assertedTellingOrder].sort((a, b) => {
    const byChronology =
      (a.chronologyChapter as number) - (b.chronologyChapter as number)
    if (byChronology !== 0) return byChronology
    // Same story-time chapter: telling order is the display
    // tiebreak only — no finer story-time order is claimed.
    return a.tellingIndex - b.tellingIndex
  })
  chronological.forEach((entry, chronologyIndex) => {
    entry.chronologyIndex = chronologyIndex
    const rank = assertedTellingRank.get(entry.beat.id) as number
    // Internal ordering diagnostic only — never label from this.
    entry.delta = chronologyIndex - rank
    // Movement claim comes from the chapter comparison alone, so a
    // beat told and happening in the same chapter is never labelled
    // "later/earlier" merely because asserted peers reordered it,
    // and a lone flashback is labelled even when its rank is unmoved.
    const happens = entry.chronologyChapter as number
    entry.moved =
      happens < entry.beat.chapter ? 'earlier' : happens > entry.beat.chapter ? 'later' : 'same'
  })

  return {
    telling,
    chronological,
    unknown: telling.filter((entry) => !entry.known),
    throughChapter: through,
  }
}

export interface ChronologyGroup {
  chapter: number
  entries: ChronologyEntry[]
}

/**
 * Group chronology-lane entries (already in chronology order) by
 * asserted story-time chapter, preserving order. Groups with more
 * than one entry are same-chapter groups: within them the telling
 * order is shown but carries no finer story-time claim.
 */
export function chronologyGroups(entries: readonly ChronologyEntry[]): ChronologyGroup[] {
  const groups: ChronologyGroup[] = []
  for (const entry of entries) {
    if (!entry.known || entry.chronologyChapter === null) continue
    const last = groups[groups.length - 1]
    if (last && last.chapter === entry.chronologyChapter) {
      last.entries.push(entry)
    } else {
      groups.push({ chapter: entry.chronologyChapter, entries: [entry] })
    }
  }
  return groups
}

/**
 * One-line comparison label in plain language, stated once:
 * `Happens in chapter 1 · Told in chapter 3`. When the text states
 * no story-time chapter, the label says so instead of guessing.
 */
export function chronologyLabel(entry: ChronologyEntry): string {
  if (!entry.known || entry.chronologyChapter === null) {
    return `Told in chapter ${entry.beat.chapter} · when it happens in the story isn't stated`
  }
  if (entry.chronologyChapter === entry.beat.chapter) {
    return `Happens and is told in chapter ${entry.beat.chapter}`
  }
  return `Happens in chapter ${entry.chronologyChapter} · Told in chapter ${entry.beat.chapter}`
}

/**
 * Movement wording from the chapter comparison (`moved`), or null
 * when happens and told chapters agree or story time is unknown.
 * The chronology UI no longer renders this as a second pill: the
 * label above already states both chapters once.
 */
export function movementLabel(entry: ChronologyEntry): string | null {
  if (entry.moved === 'earlier') return 'happens in an earlier chapter than told'
  if (entry.moved === 'later') return 'happens in a later chapter than told'
  return null
}
