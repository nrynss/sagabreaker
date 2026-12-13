import type { Recap, RecapPassage, RecapStatement } from './api'

function passage(chapter: number, highlight: string): RecapPassage {
  return {
    chapter,
    original: { Start: 0, End: highlight.length },
    normalized: { Start: 0, End: highlight.length },
    before: '',
    highlight,
    after: '',
  }
}

function statement(
  text: string,
  quote: string,
  chapter: number,
  extra: Partial<RecapStatement> = {},
): RecapStatement {
  return {
    text,
    chapter,
    quote,
    character_ids: [],
    thread_ids: [],
    beat_ids: [],
    passage: passage(chapter, quote),
    ...extra,
  }
}

const SIX = 'On the final crossing of the Heron, exactly six passengers came home.'
const SEVEN = 'On the final crossing of the Heron, exactly seven passengers came home.'

// The full demo universe (verbatim chapter quotes from
// the-bell-book). Every scope is derived by filtering this universe
// to its chapter limit — never by relabelling — so through=1 holds
// no chapter-2+ content and through>=total is the entire work.
const RECENT: RecapStatement[] = [
  statement('A woman in a green coat set down a brass token.', 'A woman in a green coat set down a brass token.', 1, {
    character_ids: ['wren'],
  }),
  statement('Mina read the last entry aloud.', SIX, 2, {
    character_ids: ['mina'],
    thread_ids: ['thread-heron'],
  }),
  statement(SEVEN, SEVEN, 3, { character_ids: ['mina'], thread_ids: ['thread-heron'] }),
  statement('My name is Lúcia Vale.', 'My name is Lúcia Vale.', 4, { character_ids: ['wren'] }),
]

const LAST: RecapStatement[] = [
  statement(
    'Mina opened the ferry office for the first time in eleven years.',
    'Mina opened the ferry office for the first time in eleven years.',
    1,
    { character_ids: ['mina'] },
  ),
  statement('A woman in a green coat set down a brass token.', 'A woman in a green coat set down a brass token.', 1, {
    character_ids: ['wren'],
  }),
  statement('Mina read the last entry aloud.', 'Mina read the last entry aloud.', 2, {
    character_ids: ['mina'],
  }),
  statement('Wren lifted the book to the light.', 'Wren lifted the book to the light.', 2, {
    character_ids: ['wren'],
  }),
  statement('My name is Lúcia Vale.', 'My name is Lúcia Vale.', 4, { character_ids: ['wren'] }),
]

const OPEN_SIX = statement('Six passengers came home on the final crossing of the Heron.', SIX, 2, {
  character_ids: ['mina'],
  thread_ids: ['thread-heron'],
})
const OPEN_SEVEN = statement('Seven passengers came home on the final crossing of the Heron.', SEVEN, 3, {
  character_ids: ['mina'],
  thread_ids: ['thread-heron'],
})

function suggestionsFor(open: RecapStatement[], recent: RecapStatement[]): string[] {
  const out: string[] = []
  if (open.length > 0) out.push('What remains unresolved: The crossing?')
  // A character-naming suggestion (present at every through>=1 scope
  // with recent content) so hosts can sync it into character selection.
  if (recent.length > 0) out.push('Ask about Mina')
  const latest = recent.reduce((m, s) => Math.max(m, s.chapter), 0)
  if (latest > 0) out.push('What happens in chapter ' + latest + '?')
  return out
}

/**
 * The deterministic recap at one stopping point. `through` <= 0 or
 * >= totalChapters is the entire work; otherwise statements are the
 * universe filtered to chapters <= through (empty sections allowed)
 * and the open thread is its latest state at that limit. The
 * restricted scope knows Wren only by that name; the entire-work
 * scope may reveal the chapter-4 identity.
 */
export function fixtureRecapForThrough(through: number, totalChapters = 4): Recap {
  const total =
    Number.isFinite(totalChapters) && totalChapters > 0 ? Math.floor(totalChapters) : 4
  const entire = !(through > 0) || through >= total
  const limit = entire ? total : Math.floor(through)
  const recent = RECENT.filter((s) => s.chapter <= limit)
  const last = LAST.filter((s) => s.chapter <= limit)
  const openCandidate = limit >= 3 ? OPEN_SEVEN : OPEN_SIX
  const open = openCandidate.chapter <= limit ? [openCandidate] : []
  return {
    mode: entire ? 'entire_work' : 'chapter',
    through_chapter: entire ? 0 : limit,
    through_resolved_chapter: limit,
    last_saved_chapter: limit,
    recent_events: recent,
    last_appearances: last,
    open_threads: open,
    suggestions: suggestionsFor(open, recent),
    provenance: {
      recent_events: 'projection',
      last_appearances: 'projection',
      open_threads: 'projection',
    },
  }
}

export function fixtureRecap(scope: 'restricted' | 'entire_work' | 'empty' = 'restricted'): Recap {
  if (scope === 'empty') {
    return {
      mode: 'chapter',
      through_chapter: 2,
      through_resolved_chapter: 2,
      last_saved_chapter: 2,
      recent_events: [],
      last_appearances: [],
      open_threads: [],
      suggestions: [],
      provenance: {},
    }
  }
  return fixtureRecapForThrough(scope === 'entire_work' ? 0 : 2)
}
