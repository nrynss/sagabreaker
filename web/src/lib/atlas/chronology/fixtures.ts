import type { AtlasBeat, AtlasPassage } from '../storyline/api'
import type { MermaidGraph } from './mermaid'

function passage(chapter: number, highlight: string, start = 0): AtlasPassage {
  return {
    chapter,
    original: { Start: start, End: start + highlight.length },
    normalized: { Start: start, End: start + highlight.length },
    before: '',
    highlight,
    after: '',
  }
}

function beat(
  id: string,
  title: string,
  chapter: number,
  characterIds: string[],
  extra: Partial<AtlasBeat> = {},
): AtlasBeat {
  const quote = extra.quote ?? title
  return {
    id,
    source: extra.parent_id ? 'detail' : 'overview',
    title,
    kind: 'turning_point',
    chapter,
    reveal_chapter: chapter,
    // Overview beats carry no chronology_chapter on the wire (the Go
    // overview Beat has no such field): absent = unasserted, joining
    // the explicit unknown-order group. Detail beats carry the
    // beats-stage assertion verbatim, 0 when unasserted.
    character_ids: characterIds,
    thread_ids: [],
    quote,
    passage: passage(chapter, quote, extra.passage?.normalized?.Start ?? 0),
    ...extra,
  }
}

/**
 * Deterministic Bell Book chronology fixture. Quotes are verbatim
 * sentences of the-bell-book in their telling chapters:
 *
 * - the chapter-3 passage opens "Eleven years earlier, …" — a
 *   retrospective detail beat asserted at story-time chapter 1. It
 *   is told (and revealed) in chapter 3 but happens before the
 *   chapter-2 ledger entry, so the chronology lane moves it ahead
 *   of that entry while its reveal chapter stays 3;
 * - the chapter-4 name reveal is likewise asserted at story-time
 *   chapter 1: at through=3 (or 2) it must stay hidden even though
 *   its story time is early — chronology never widens revelation;
 * - overview beats and one detail beat have no asserted story-time
 *   chapter and belong to the explicit unknown-order group.
 */
export function fixtureChronologyBeats(): AtlasBeat[] {
  return [
    beat('beat-token', 'A token changes hands', 1, ['wren', 'mina'], {
      quote: 'A woman in a green coat set down a brass token.',
    }),
    beat('beat-ledger-opens', 'The ledger opens', 2, ['mina', 'sana'], {
      quote: 'On the final crossing of the Heron, exactly six passengers came home.',
    }),
    beat('detail-ledger-entry', 'Mina reads the six-passenger entry', 2, ['mina'], {
      parent_id: 'beat-ledger-opens',
      chronology_chapter: 2,
      quote: 'On the final crossing of the Heron, exactly six passengers came home.',
      passage: passage(2, 'Mina read the last entry aloud.', 100),
    }),
    beat('beat-crossing-turns', 'The crossing turns', 3, ['mina', 'rue'], {
      quote: 'On the final crossing of the Heron, exactly seven passengers came home.',
    }),
    beat('detail-flashback', 'Mina sits on the ferryman’s tool chest', 3, ['mina'], {
      parent_id: 'beat-crossing-turns',
      chronology_chapter: 1,
      quote: 'Eleven years earlier, Mina had been small enough to sit on the ferryman’s tool chest.',
      passage: passage(
        3,
        'Eleven years earlier, Mina had been small enough to sit on the ferryman’s tool chest.',
        100,
      ),
    }),
    beat('detail-helping-hand', 'The girl reaches back to help her', 3, ['mina', 'rue'], {
      parent_id: 'beat-crossing-turns',
      chronology_chapter: 0,
      quote: 'The girl reached back to help her.',
      passage: passage(3, 'The girl reached back to help her.', 200),
    }),
    beat('beat-name-margin', 'A name in the margin', 4, ['mina', 'wren'], {
      quote: 'My name is Lúcia Vale.',
    }),
    beat('detail-name-reveal', 'Wren names herself', 4, ['wren'], {
      parent_id: 'beat-name-margin',
      chronology_chapter: 1,
      quote: 'My name is Lúcia Vale.',
      passage: passage(4, 'My name is Lúcia Vale.', 100),
    }),
  ]
}

/** The canonical small graph shared with the Go exporter tests. */
export function fixtureMermaidGraph(): MermaidGraph {
  return {
    nodes: [
      { id: 'wren', label: 'Wren' },
      { id: 'mina', label: 'Mina' },
      { id: 'sana', label: 'Sana' },
    ],
    edges: [
      { from: 'sana', to: 'mina', kind: 'mentor', direction: 'directed' },
      { from: 'wren', to: 'mina', kind: 'ally', direction: 'mutual' },
    ],
  }
}

/**
 * The exact bytes both the Go exporter
 * (`internal/atlas/export`) and this mirror must produce for
 * `fixtureMermaidGraph()`.
 */
export const expectedFixtureMermaid =
  'graph TD\n' +
  '  n_mina["Mina"]\n' +
  '  n_sana["Sana"]\n' +
  '  n_wren["Wren"]\n' +
  '  n_mina ---|"ally"| n_wren\n' +
  '  n_sana -->|"mentor"| n_mina\n'
