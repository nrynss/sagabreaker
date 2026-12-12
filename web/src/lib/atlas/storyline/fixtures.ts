import type { AtlasBeat, AtlasPassage, SceneParticipant, StorylineData, StorylineSource } from './api'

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

function beat(
  id: string,
  title: string,
  chapter: number,
  characterIds: string[],
  extra: Partial<AtlasBeat> = {},
): AtlasBeat {
  // Fixture quotes are verbatim sentences from the matching chapter
  // of the-bell-book (see web/src/lib/fixtures.ts), so opening a
  // beat in the demo app really highlights its paragraph instead
  // of an invented title that appears nowhere in the text.
  const quote = extra.quote ?? title
  return {
    id,
    source: extra.parent_id ? 'detail' : 'overview',
    title,
    kind: 'turning_point',
    chapter,
    reveal_chapter: chapter,
    chronology_chapter: chapter,
    character_ids: characterIds,
    thread_ids: [],
    quote,
    passage: passage(chapter, quote),
    ...extra,
  }
}

const present = (character_id: string, character_name: string): SceneParticipant => ({
  character_id,
  character_name,
  role: 'present',
})
const mention = (character_id: string, character_name: string): SceneParticipant => ({
  character_id,
  character_name,
  role: 'mention',
})
const recollection = (character_id: string, character_name: string): SceneParticipant => ({
  character_id,
  character_name,
  role: 'recollection',
})

/**
 * Deterministic offline storyline. Teo is mentioned in scenes but
 * never present, so he must never gain a lane point. Sana is
 * recollected (not present) in the fourth scene.
 */
export function fixtureStorylineData(): StorylineData {
  return {
    characters: [
      { id: 'mina', name: 'Mina', aliases: [], first_chapter: 1 },
      { id: 'wren', name: 'Wren', aliases: [], first_chapter: 1 },
      { id: 'sana', name: 'Sana', aliases: [], first_chapter: 1 },
      { id: 'ivo', name: 'Ivo', aliases: [], first_chapter: 2 },
      { id: 'rue', name: 'Rue', aliases: [], first_chapter: 3 },
      { id: 'teo', name: 'Teo', aliases: [], first_chapter: 1 },
    ],
    scenes: [
      {
        id: 'scene-1',
        ordinal: 0,
        location: 'Ferry office',
        chapter: 1,
        start_chapter: 1,
        end_chapter: 1,
        participants: [present('mina', 'Mina'), present('wren', 'Wren'), mention('teo', 'Teo')],
      },
      {
        id: 'scene-2',
        ordinal: 1,
        location: 'Counter',
        chapter: 1,
        start_chapter: 1,
        end_chapter: 1,
        participants: [present('mina', 'Mina'), present('sana', 'Sana')],
      },
      {
        id: 'scene-3',
        ordinal: 2,
        location: 'Ledger room',
        chapter: 2,
        start_chapter: 2,
        end_chapter: 2,
        participants: [present('wren', 'Wren'), present('sana', 'Sana'), present('ivo', 'Ivo'), mention('teo', 'Teo')],
      },
      {
        id: 'scene-4',
        ordinal: 3,
        location: 'Ferry office',
        chapter: 2,
        start_chapter: 2,
        end_chapter: 2,
        participants: [
          present('ivo', 'Ivo'),
          present('mina', 'Mina'),
          present('wren', 'Wren'),
          recollection('sana', 'Sana'),
        ],
      },
      {
        id: 'scene-5',
        ordinal: 4,
        location: 'River steps',
        chapter: 3,
        start_chapter: 3,
        end_chapter: 3,
        participants: [present('mina', 'Mina'), present('rue', 'Rue'), present('sana', 'Sana')],
      },
      {
        id: 'scene-6',
        ordinal: 5,
        location: 'Ferry deck',
        chapter: 4,
        start_chapter: 4,
        end_chapter: 4,
        participants: [present('wren', 'Wren'), present('rue', 'Rue'), present('mina', 'Mina'), present('ivo', 'Ivo')],
      },
    ],
    beats: [
      beat('beat-token', 'A token changes hands', 1, ['wren', 'mina'], {
        quote: 'A woman in a green coat set down a brass token.',
      }),
      beat('beat-ledger-opens', 'The ledger opens', 2, ['mina', 'sana'], {
        quote: 'On the final crossing of the Heron, exactly six passengers came home.',
      }),
      beat('beat-river-turns', 'The crossing turns', 3, ['mina', 'rue'], {
        quote: 'On the final crossing of the Heron, exactly seven passengers came home.',
      }),
    ],
    detailBeats: [
      beat('beat-token-arrives', 'Token arrives', 1, ['wren'], {
        parent_id: 'beat-token',
        quote: 'At low tide, Mina opened the ferry office for the first time in eleven years.',
      }),
      beat('beat-token-named', 'Token is named', 1, ['wren', 'mina'], {
        parent_id: 'beat-token',
        quote: 'They both laughed.',
      }),
      beat('beat-token-rim', 'Rim inscription', 1, ['mina'], {
        parent_id: 'beat-token-named',
        quote: 'Out beyond the windows, the river had begun to cover the road.',
      }),
      beat('beat-river-rises', 'Water rises', 3, ['rue'], {
        parent_id: 'beat-river-turns',
        quote: 'The girl reached back to help her.',
      }),
    ],
    stages: [
      { stage: 'overview', status: 'committed', through_chapter: 4 },
      { stage: 'beats', status: 'committed', through_chapter: 4 },
      { stage: 'scenes', status: 'committed', through_chapter: 4 },
    ],
    partial: false,
  }
}

/**
 * A dense cast: character 1 is present in every scene, character 2
 * in all but one, and so on, giving a strict importance order.
 */
export function denseStorylineData(characterCount = 30, sceneCount = 6): StorylineData {
  const characters = Array.from({ length: characterCount }, (_, i) => {
    const n = String(i + 1).padStart(2, '0')
    return { id: `char-${n}`, name: `Character ${n}`, aliases: [] as never[], first_chapter: 1 }
  })
  const scenes = Array.from({ length: sceneCount }, (_, sceneIndex) => ({
    id: `dense-scene-${sceneIndex + 1}`,
    ordinal: sceneIndex,
    location: `Place ${sceneIndex + 1}`,
    chapter: sceneIndex + 1,
    start_chapter: sceneIndex + 1,
    end_chapter: sceneIndex + 1,
    participants: characters
      .filter((_, i) => i < characterCount - sceneIndex)
      .map((c) => present(c.id, c.name)),
  }))
  return {
    characters,
    scenes,
    beats: [beat('dense-beat', 'Crowded opening', 1, ['char-01', 'char-02'])],
    detailBeats: [],
    stages: [{ stage: 'scenes', status: 'committed', through_chapter: sceneCount }],
    partial: false,
  }
}

function clone<T>(value: T): T {
  return JSON.parse(JSON.stringify(value)) as T
}

/** Offline source mirroring the questions fixture pattern: no network. */
export function createFixtureStorylineSource(data: StorylineData = fixtureStorylineData()): StorylineSource {
  return {
    load: async () => clone(data),
  }
}
