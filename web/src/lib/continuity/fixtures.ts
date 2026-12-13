import type { Continuity, ContinuityEvidence, ContinuityFinding, ContinuityPassage } from './api'

function passage(chapter: number, highlight: string): ContinuityPassage {
  return {
    chapter,
    original: { Start: 0, End: highlight.length },
    normalized: { Start: 0, End: highlight.length },
    before: '',
    highlight,
    after: '',
  }
}

function evidence(chapter: number, quote: string, evidenceId?: string): ContinuityEvidence {
  return { evidence_id: evidenceId, quote, chapter, passage: passage(chapter, quote) }
}

const SIX = 'On the final crossing of the Heron, exactly six passengers came home.'
const SEVEN = 'On the final crossing of the Heron, exactly seven passengers came home.'

// The bell-book planted inconsistency (testdata/stories/
// the-bell-book.json kind "contradiction"): the book entry read
// aloud in chapter 2 says exactly six passengers; the chapter-3
// narration of the same crossing says exactly seven. Both anchors
// are verbatim fixture quotes. The finding is tentative — the two
// passages may support a hypothesis without proving a
// contradiction — and carries no verified alternative, so it
// renders tentative-plain.
const BELL_FINDING: ContinuityFinding = {
  id: 'cont_fixture_bell_passengers',
  local_key: 'k1',
  ordinal: 0,
  kind: 'object',
  status: 'tentative',
  claim:
    'The bell book entry on the final crossing of the Heron exactly six passengers came home and exactly seven passengers came home',
  character_ids: ['mina'],
  character_names: ['Mina'],
  evidence_a: evidence(2, SIX, 'fixture-ev-six'),
  evidence_b: evidence(3, SEVEN, 'fixture-ev-seven'),
}

/**
 * The deterministic continuity findings at one stopping point.
 * `through` <= 0 or >= totalChapters is the entire work; the
 * planted finding needs both of its anchors readable, so at
 * through < 3 the list is empty — the chapter-3 anchor is
 * suppressed entirely and nothing in the result hints it exists.
 */
export function fixtureContinuityForThrough(through: number, totalChapters = 4): Continuity {
  const total =
    Number.isFinite(totalChapters) && totalChapters > 0 ? Math.floor(totalChapters) : 4
  const entire = !(through > 0) || through >= total
  const limit = entire ? total : Math.floor(through)
  return { findings: limit >= 3 ? [BELL_FINDING] : [] }
}

export function fixtureContinuity(scope: 'restricted' | 'entire_work' | 'empty' = 'restricted'): Continuity {
  if (scope === 'empty') return { findings: [] }
  return fixtureContinuityForThrough(scope === 'entire_work' ? 0 : 2)
}
