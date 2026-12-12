import type { AtlasPassage, StorylineData } from '../storyline/api'
import { fixtureStorylineData } from '../storyline/fixtures'
import type { RelationTransition } from '../relationships/fold'
import type { ResolvedMention } from './api'

export interface ExplorerThread {
  id: string
  title: string
  status?: string
}

export interface ExplorerData extends StorylineData {
  threads: ExplorerThread[]
  transitions: RelationTransition[]
}

export type ExplorerFixtureScope = 'whole' | 'restricted' | 'pending'

function passage(chapter: number, highlight: string): AtlasPassage {
  return {
    chapter,
    original: { Start: 0, End: highlight.length },
    normalized: { Start: 0, End: highlight.length },
    before: '',
    highlight,
    after: '',
  }
}

export const fixtureExplorerThreads: ExplorerThread[] = [
  { id: 'thread-token', title: 'The brass token' },
  { id: 'thread-ledger', title: 'The ledger' },
  { id: 'thread-crossing', title: 'The crossing' },
]

const THREADS: ExplorerThread[] = fixtureExplorerThreads

const BEAT_THREADS: Record<string, string[]> = {
  'beat-token': ['thread-token'],
  'beat-ledger-opens': ['thread-ledger'],
  'beat-river-turns': ['thread-crossing'],
}

const TRANSITIONS: RelationTransition[] = [
  {
    id: 'rel-ally',
    ordinal: 0,
    from_character_id: 'mina',
    to_character_id: 'wren',
    kind: 'ally',
    direction: 'mutual',
    scene_id: 'scene-1',
    chapter: 1,
    quote: 'A woman in a green coat set down a brass token.',
    passage: passage(1, 'A woman in a green coat set down a brass token.'),
  },
  {
    id: 'rel-mentor',
    ordinal: 1,
    from_character_id: 'sana',
    to_character_id: 'mina',
    kind: 'mentor',
    direction: 'directed',
    scene_id: 'scene-3',
    chapter: 2,
    // Verbatim chapter 2 sentence (the-bell-book): “Mina read the last entry aloud.”
    quote: 'Mina read the last entry aloud.',
    passage: passage(2, 'Mina read the last entry aloud.'),
  },
  {
    id: 'rel-estranged',
    ordinal: 2,
    from_character_id: 'mina',
    to_character_id: 'wren',
    kind: 'estranged',
    direction: 'mutual',
    scene_id: 'scene-5',
    chapter: 3,
    quote: 'The girl reached back to help her.',
    passage: passage(3, 'The girl reached back to help her.'),
  },
  {
    id: 'rel-kin',
    ordinal: 3,
    from_character_id: 'wren',
    to_character_id: 'rue',
    kind: 'kin',
    direction: 'mutual',
    scene_id: 'scene-6',
    chapter: 4,
    // Verbatim chapter 4 sentence (the-bell-book): “My name is Lúcia Vale.”
    quote: 'My name is Lúcia Vale.',
    passage: passage(4, 'My name is Lúcia Vale.'),
  },
]

/**
 * Deterministic explorer fixture built on the T5.1 storyline
 * fixture (verbatim chapter quotes). Two extra present characters
 * share the alias "Captain" so ambiguous mentions exist, and the
 * whole scope reveals Wren's full name while the restricted scope
 * (through chapter 2) only knows her as Wren — switching scopes
 * must therefore never keep showing "Lúcia Vale".
 */
export function fixtureExplorerData(scope: ExplorerFixtureScope = 'whole'): ExplorerData {
  const base = fixtureStorylineData()
  const clone = JSON.parse(JSON.stringify(base)) as StorylineData

  // Ana (scene 2) and Tomas (scene 4) are present, so both are
  // selectable in the storyline and visible in relationships.
  const scene2 = clone.scenes.find((s) => s.id === 'scene-2')
  scene2?.participants.push({ character_id: 'ana', character_name: 'Ana Ruiz', role: 'present' })
  const scene4 = clone.scenes.find((s) => s.id === 'scene-4')
  scene4?.participants.push({ character_id: 'tomas', character_name: 'Tomas Vale', role: 'present' })

  // Scene start/end passages with increasing original offsets, so
  // the client fold orders by effective start like the server.
  clone.scenes.forEach((scene, i) => {
    const start = i * 1000
    scene.start_passage = {
      chapter: scene.chapter,
      original: { Start: start, End: start + 800 },
      normalized: { Start: start, End: start + 800 },
      before: '',
      highlight: scene.location,
      after: '',
    }
    scene.end_passage = scene.start_passage
  })

  clone.characters.push(
    { id: 'ana', name: 'Ana Ruiz', aliases: [{ name: 'Captain' }], first_chapter: 1 },
    { id: 'tomas', name: 'Tomas Vale', aliases: [{ name: 'Captain' }], first_chapter: 2 },
  )
  for (const beat of [...clone.beats, ...clone.detailBeats]) {
    beat.thread_ids = BEAT_THREADS[beat.id] ?? beat.thread_ids ?? []
  }

  if (scope === 'whole') {
    const wren = clone.characters.find((c) => c.id === 'wren')
    if (wren) {
      wren.name = 'Lúcia Vale'
      wren.aliases = [{ name: 'Wren' }]
    }
    return {
      ...clone,
      threads: THREADS.map((t) => ({ ...t })),
      transitions: TRANSITIONS.map((t) => ({ ...t })),
    }
  }

  // Restricted through chapter 2: Wren is not yet named, Rue has not
  // appeared, and only the first two transitions exist.
  clone.characters = clone.characters.filter((c) => c.id !== 'rue')
  const wren = clone.characters.find((c) => c.id === 'wren')
  if (wren) {
    wren.name = 'Wren'
    wren.aliases = []
  }
  clone.scenes = clone.scenes.filter((s) => s.chapter <= 2)
  clone.beats = clone.beats.filter((b) => b.chapter <= 2)
  clone.detailBeats = clone.detailBeats.filter((b) => b.chapter <= 2)
  const threads =
    scope === 'pending'
      ? THREADS.filter((t) => t.id !== 'thread-crossing').map((t) => ({ ...t }))
      : THREADS.filter((t) => t.id !== 'thread-crossing').map((t) => ({ ...t }))
  const data: ExplorerData = {
    ...clone,
    threads,
    transitions: TRANSITIONS.filter((t) => t.chapter <= 2).map((t) => ({ ...t })),
  }
  if (scope === 'pending') {
    data.stages = [
      { stage: 'overview', status: 'committed', through_chapter: 2 },
      { stage: 'beats', status: 'pending', through_chapter: 2 },
      { stage: 'scenes', status: 'pending', through_chapter: 2 },
    ]
    data.partial = true
  }
  return data
}

export const fixtureAnswerText = 'Mina met the Captain, and Wren set down a brass token.'

export const fixtureAnswerMentions: ResolvedMention[] = [
  { text: 'Mina', resolved: true, character_id: 'mina' },
  { text: 'Captain', resolved: false, ambiguous: true, candidates: ['ana', 'tomas'] },
  { text: 'Wren', resolved: true, character_id: 'wren' },
]

export interface ExplorerCitation {
  status: string
  passage?: AtlasPassage
}

/** Verified citation whose quote is a verbatim sentence of chapter 1. */
export const fixtureCitations: ExplorerCitation[] = [
  {
    status: 'exact',
    passage: passage(1, 'A woman in a green coat set down a brass token.'),
  },
  { status: 'rejected', passage: passage(1, 'A woman in a green coat set down a brass token.') },
]
