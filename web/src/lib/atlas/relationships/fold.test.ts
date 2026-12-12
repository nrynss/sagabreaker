import { expect, it } from 'vitest'
import { fixtureExplorerData } from '../explorer/fixtures'
import {
  foldRelations,
  foldRelationsAsOfChapter,
  foldRelationsAsOfScene,
  validFoldEdges,
  type RelationSceneRef,
  type RelationTransition,
} from './fold'

const data = fixtureExplorerData('whole')
const transitions = data.transitions
const scenes = data.scenes

const pair = (edges: ReturnType<typeof foldRelations>, a: string, b: string) =>
  edges.filter(
    (e) =>
      (e.from_character_id === a && e.to_character_id === b) ||
      (e.from_character_id === b && e.to_character_id === a),
  )

it('folds ally at scene 1, then mentor, then estranged replaces ally', () => {
  const atScene1 = foldRelationsAsOfScene(transitions, scenes, 'scene-1')
  expect(pair(atScene1, 'mina', 'wren')).toMatchObject([{ kind: 'ally', direction: 'mutual' }])
  expect(atScene1).toHaveLength(1)

  const atScene3 = foldRelationsAsOfScene(transitions, scenes, 'scene-3')
  expect(pair(atScene3, 'mina', 'wren')).toMatchObject([{ kind: 'ally', direction: 'mutual' }])
  expect(pair(atScene3, 'sana', 'mina')).toMatchObject([
    { kind: 'mentor', direction: 'directed', from_character_id: 'sana', to_character_id: 'mina' },
  ])

  const atScene5 = foldRelationsAsOfScene(transitions, scenes, 'scene-5')
  // Scrubbing forward replaced ally with estranged...
  expect(pair(atScene5, 'mina', 'wren')).toMatchObject([{ kind: 'estranged', direction: 'mutual' }])

  const atScene6 = foldRelationsAsOfScene(transitions, scenes, 'scene-6')
  expect(pair(atScene6, 'wren', 'rue')).toMatchObject([{ kind: 'kin', direction: 'mutual' }])
  expect(atScene6).toHaveLength(3)
})

it('scrubbing backward restores the earlier edge and clears later ones', () => {
  const latest = foldRelations(transitions)
  expect(pair(latest, 'mina', 'wren')[0].kind).toBe('estranged')

  const back = foldRelationsAsOfChapter(transitions, 1)
  expect(pair(back, 'mina', 'wren')).toMatchObject([{ kind: 'ally', direction: 'mutual' }])
  expect(pair(back, 'sana', 'mina')).toEqual([])

  const mid = foldRelationsAsOfChapter(transitions, 2)
  expect(pair(mid, 'mina', 'wren')[0].kind).toBe('ally')
  expect(pair(mid, 'sana', 'mina')).toHaveLength(1)
  expect(pair(mid, 'wren', 'rue')).toEqual([])
})

it('a none transition deletes its pair edge only from that point on', () => {
  const ended: RelationTransition[] = [
    ...transitions,
    {
      id: 'rel-end',
      ordinal: 4,
      from_character_id: 'wren',
      to_character_id: 'mina',
      kind: 'none',
      direction: 'mutual',
      scene_id: 'scene-6',
      chapter: 4,
    },
  ]
  expect(pair(foldRelationsAsOfScene(ended, scenes, 'scene-5'), 'mina', 'wren')).toHaveLength(1)
  expect(pair(foldRelations(ended), 'mina', 'wren')).toEqual([])
  // The unrelated kin edge survives the deletion.
  expect(pair(foldRelations(ended), 'wren', 'rue')).toHaveLength(1)
})

it('mutual reversals fold onto one edge, directed reversals stay distinct', () => {
  const mutual: RelationTransition[] = [
    { id: 'm1', from_character_id: 'mina', to_character_id: 'wren', kind: 'ally', direction: 'mutual', chapter: 1 },
    { id: 'm2', from_character_id: 'wren', to_character_id: 'mina', kind: 'rival', direction: 'mutual', chapter: 2 },
  ]
  expect(foldRelations(mutual)).toMatchObject([{ kind: 'rival', direction: 'mutual' }])
  expect(foldRelations(mutual)).toHaveLength(1)

  const directed: RelationTransition[] = [
    { id: 'd1', from_character_id: 'sana', to_character_id: 'mina', kind: 'mentor', direction: 'directed', chapter: 1 },
    { id: 'd2', from_character_id: 'mina', to_character_id: 'sana', kind: 'mentor', direction: 'directed', chapter: 2 },
  ]
  const edges = foldRelations(directed)
  expect(edges).toHaveLength(2)
  expect(edges.map((e) => `${e.from_character_id}->${e.to_character_id}`)).toEqual([
    'mina->sana',
    'sana->mina',
  ])
})

it('drops invalid kind/direction pairings like ValidRelationKindDirection', () => {
  const badPairings = [
    // mentor mutual and ally directed are outside the vocabulary
    { id: 'p1', from_character_id: 'mina', to_character_id: 'wren', kind: 'mentor', direction: 'mutual', chapter: 1 },
    { id: 'p2', from_character_id: 'mina', to_character_id: 'wren', kind: 'ally', direction: 'directed', chapter: 1 },
    { id: 'p3', from_character_id: 'mina', to_character_id: 'wren', kind: 'subordinate', direction: 'mutual', chapter: 1 },
  ] as unknown as RelationTransition[]
  expect(foldRelations(badPairings)).toEqual([])

  // none may close either form.
  const closeDirected: RelationTransition[] = [
    { id: 'c1', from_character_id: 'sana', to_character_id: 'mina', kind: 'mentor', direction: 'directed', chapter: 1 },
    { id: 'c2', from_character_id: 'sana', to_character_id: 'mina', kind: 'none', direction: 'directed', chapter: 2 },
  ]
  expect(foldRelations(closeDirected)).toEqual([])
  const closeMutual: RelationTransition[] = [
    { id: 'c3', from_character_id: 'mina', to_character_id: 'wren', kind: 'ally', direction: 'mutual', chapter: 1 },
    { id: 'c4', from_character_id: 'mina', to_character_id: 'wren', kind: 'none', direction: 'mutual', chapter: 2 },
  ]
  expect(foldRelations(closeMutual)).toEqual([])
})

it('drops transitions with dangling scenes or cast outside the supplied sets', () => {
  const dangling: RelationTransition[] = [
    { id: 'd1', from_character_id: 'mina', to_character_id: 'wren', kind: 'ally', direction: 'mutual', scene_id: 'scene-999', chapter: 1 },
    { id: 'd2', from_character_id: 'mina', to_character_id: 'wren', kind: 'ally', direction: 'mutual', scene_id: 'scene-1', chapter: 1 },
  ]
  // With a scene set supplied, the dangling transition is dropped
  // (the valid ally from scene-1 survives).
  expect(foldRelations(dangling, { scenes })).toMatchObject([{ kind: 'ally', transition_id: 'd2' }])
  expect(foldRelations(dangling, { scenes })).toHaveLength(1)

  const outsider: RelationTransition[] = [
    { id: 'o1', from_character_id: 'mina', to_character_id: 'rue', kind: 'kin', direction: 'mutual', chapter: 1 },
    { id: 'o2', from_character_id: 'mina', to_character_id: 'wren', kind: 'ally', direction: 'mutual', chapter: 1 },
  ]
  expect(foldRelations(outsider, { characterIds: ['mina', 'wren'] })).toMatchObject([
    { kind: 'ally', transition_id: 'o2' },
  ])

  // Pre-folded edges get the same validity treatment.
  const edges = validFoldEdges(
    [
      { from_character_id: 'mina', to_character_id: 'wren', kind: 'mentor', direction: 'mutual', chapter: 1 },
      { from_character_id: 'mina', to_character_id: 'rue', kind: 'kin', direction: 'mutual', chapter: 1 },
      { from_character_id: 'mina', to_character_id: 'sana', kind: 'ally', direction: 'mutual', chapter: 1, scene_id: 'scene-999' },
      { from_character_id: 'mina', to_character_id: 'wren', kind: 'ally', direction: 'mutual', chapter: 1 },
    ],
    { characterIds: ['mina', 'wren', 'sana'], scenes },
  )
  expect(edges).toMatchObject([{ kind: 'ally', from_character_id: 'mina', to_character_id: 'wren' }])
  expect(edges).toHaveLength(1)
})

it('orders by effective start: linked ally@500 then scene-less estranged@900 wins latest', () => {
  const probeScenes: RelationSceneRef[] = [
    { id: 's-a', ordinal: 0, chapter: 1, start_passage: { original: { Start: 500, End: 800 } }, end_passage: { original: { Start: 500, End: 800 } } },
    { id: 's-b', ordinal: 1, chapter: 1, start_passage: { original: { Start: 1000, End: 1800 } }, end_passage: { original: { Start: 1000, End: 1800 } } },
  ]
  const probe: RelationTransition[] = [
    {
      id: 'probe-ally',
      from_character_id: 'mina',
      to_character_id: 'wren',
      kind: 'ally',
      direction: 'mutual',
      scene_id: 's-a',
      chapter: 1,
      passage: { chapter: 1, original: { Start: 600, End: 640 }, normalized: { Start: 600, End: 640 }, before: '', highlight: 'ally quote', after: '' },
    },
    {
      id: 'probe-estranged',
      from_character_id: 'mina',
      to_character_id: 'wren',
      kind: 'estranged',
      direction: 'mutual',
      chapter: 1,
      passage: { chapter: 1, original: { Start: 900, End: 940 }, normalized: { Start: 900, End: 940 }, before: '', highlight: 'estranged quote', after: '' },
    },
  ]
  // Latest fold: estranged (effective start 900) applied after ally
  // (scene start 500), so it wins regardless of input order.
  expect(foldRelations([...probe].reverse(), { scenes: probeScenes })).toMatchObject([
    { kind: 'estranged', transition_id: 'probe-estranged' },
  ])
  // Scrub position at s-a: ally is in (scene start ≤ cutoff start),
  // scene-less estranged at 900 is not < s-a end 800, so ally shows.
  expect(foldRelationsAsOfScene(probe, probeScenes, 's-a')).toMatchObject([
    { kind: 'ally', transition_id: 'probe-ally' },
  ])
  // At s-b the scene-less passage (900 < 1800) is included and wins.
  expect(foldRelationsAsOfScene(probe, probeScenes, 's-b')).toMatchObject([
    { kind: 'estranged', transition_id: 'probe-estranged' },
  ])
})

it('drops invalid transitions instead of folding them', () => {
  const bad = [
    { id: 'x', from_character_id: 'mina', to_character_id: 'mina', kind: 'ally', direction: 'mutual', chapter: 1 },
    { id: 'y', from_character_id: 'mina', to_character_id: 'wren', kind: 'bestie', direction: 'mutual', chapter: 1 },
    { id: 'z', from_character_id: 'mina', to_character_id: 'wren', kind: 'ally', direction: 'sideways', chapter: 1 },
  ] as unknown as RelationTransition[]
  expect(foldRelations(bad)).toEqual([])
})
