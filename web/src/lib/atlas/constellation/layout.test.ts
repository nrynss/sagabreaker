import { expect, it } from 'vitest'
import { fixtureExplorerData } from '../explorer/fixtures'
import { visibleCastCharacters } from '../explorer/api'
import { buildConstellationGraph, colorForKind, seedForGraph } from './layout'

function wholeInput(overrides: Record<string, unknown> = {}) {
  const data = fixtureExplorerData('whole')
  return {
    characters: visibleCastCharacters(data),
    transitions: data.transitions,
    scenes: data.scenes,
    scopeKey: 'fixture:0:ready',
    seed: '42',
    ...overrides,
  }
}

it('same cast, scope and seed give byte-identical positions', () => {
  const a = buildConstellationGraph(wholeInput())
  const b = buildConstellationGraph(wholeInput())
  expect(JSON.stringify(a.nodes)).toBe(JSON.stringify(b.nodes))
  expect(a.key).toBe(b.key)
  expect(a).toEqual(b)
})

it('cast input order does not change seeded positions', () => {
  const input = wholeInput()
  const shuffled = { ...input, characters: [...input.characters].reverse() }
  const a = buildConstellationGraph(input)
  const b = buildConstellationGraph(shuffled)
  const byId = (nodes: typeof a.nodes) =>
    Object.fromEntries(nodes.map((n) => [n.id, [n.x, n.y, n.z]]))
  expect(byId(b.nodes)).toEqual(byId(a.nodes))
})

it('a different seed or scope re-seeds the layout', () => {
  const a = buildConstellationGraph(wholeInput())
  const otherSeed = buildConstellationGraph(wholeInput({ seed: '7' }))
  expect(otherSeed.nodes).not.toEqual(a.nodes)
  const otherScope = buildConstellationGraph(wholeInput({ scopeKey: 'fixture:0:partial' }))
  expect(otherScope.nodes).not.toEqual(a.nodes)
  expect(seedForGraph('42', 's', ['b', 'a'])).toBe(seedForGraph('42', 's', ['a', 'b']))
  expect(seedForGraph('42', 's', ['a'])).not.toBe(seedForGraph('43', 's', ['a']))
})

it('restricted scope: no hidden character, name or edge enters the graph', () => {
  const restricted = fixtureExplorerData('restricted')
  const whole = fixtureExplorerData('whole')
  // Deliberately pass the WHOLE transitions (incl. the chapter-4
  // Wren→Rue kin edge) against the restricted cast: the fold must
  // drop every edge touching a character outside the visible set.
  const graph = buildConstellationGraph({
    characters: visibleCastCharacters(restricted),
    transitions: whole.transitions,
    scenes: restricted.scenes,
    scopeKey: 'fixture:0:partial',
    seed: '42',
  })
  const ids = graph.nodes.map((n) => n.id)
  expect(ids).not.toContain('rue')
  expect(graph.edges.every((e) => ids.includes(e.from) && ids.includes(e.to))).toBe(true)
  expect(JSON.stringify(graph)).not.toContain('Lúcia Vale')
  expect(graph.nodes.find((n) => n.id === 'wren')?.name).toBe('Wren')
})

it('slider fold: early positions have no edges, latest has the folded set', () => {
  const atStart = buildConstellationGraph(wholeInput({ slider: { index: 0 } }))
  expect(atStart.edges).toEqual([])
  // Node positions are slider-independent (same cast+scope+seed).
  const latest = buildConstellationGraph(wholeInput())
  expect(atStart.nodes).toEqual(latest.nodes)
  expect(latest.edges.length).toBeGreaterThan(0)
  expect(latest.edges.map((e) => e.kind)).toContain('mentor')
})

it('narrative depth maps earliest telling chapter to Z', () => {
  const graph = buildConstellationGraph({
    characters: [
      { id: 'early', name: 'Early', first_chapter: 1 },
      { id: 'late', name: 'Late', first_chapter: 4 },
    ],
    scopeKey: 's',
    seed: 'x',
  })
  const early = graph.nodes.find((n) => n.id === 'early')!
  const late = graph.nodes.find((n) => n.id === 'late')!
  // 3 chapters × 4 units, ±1 jitter.
  expect(late.z).toBeLessThan(early.z - 10)
  expect(early.chapter).toBe(1)
  expect(late.chapter).toBe(4)
})

it('throughChapter drops cast beyond the telling limit', () => {
  const graph = buildConstellationGraph({
    characters: [
      { id: 'early', name: 'Early', first_chapter: 1 },
      { id: 'late', name: 'Late', first_chapter: 4 },
    ],
    scopeKey: 's',
    seed: 'x',
    throughChapter: 2,
  })
  expect(graph.nodes.map((n) => n.id)).toEqual(['early'])
})

it('through=2: a chapter-4 transition cannot give a node chapter 4', () => {
  const graph = buildConstellationGraph({
    characters: [
      { id: 'a', name: 'A' },
      { id: 'b', name: 'B' },
    ],
    transitions: [
      { id: 't4', from_character_id: 'a', to_character_id: 'b', kind: 'kin', direction: 'mutual', chapter: 4 },
    ],
    scopeKey: 's',
    seed: 'x',
    throughChapter: 2,
  })
  for (const node of graph.nodes) {
    expect(node.chapter).toBe(0)
    expect(node.chapter).not.toBe(4)
  }
})

it('restricted cast + whole transitions: wren chapter is never the hidden 4', () => {
  const restricted = fixtureExplorerData('restricted')
  const whole = fixtureExplorerData('whole')
  const withFirst = buildConstellationGraph({
    characters: visibleCastCharacters(restricted),
    transitions: whole.transitions,
    scenes: restricted.scenes,
    scopeKey: 'fixture:0:partial',
    seed: '42',
    throughChapter: 2,
  })
  const wren = withFirst.nodes.find((n) => n.id === 'wren')!
  expect(wren.chapter).toBeLessThanOrEqual(2)
  expect(wren.chapter).not.toBe(4)

  // Without first_chapter, only the folded (visible) ally edge at
  // chapter 1 may contribute — never the chapter-3/4 transitions.
  const stripped = visibleCastCharacters(restricted).map((c) => ({ id: c.id, name: c.name }))
  const withoutFirst = buildConstellationGraph({
    characters: stripped,
    transitions: whole.transitions,
    scenes: restricted.scenes,
    scopeKey: 'fixture:0:partial',
    seed: '42',
    throughChapter: 2,
  })
  const wren2 = withoutFirst.nodes.find((n) => n.id === 'wren')!
  expect(wren2.chapter).toBeLessThanOrEqual(2)
  expect(wren2.chapter).not.toBe(4)
})

it('slider index 0: chapters come from first_chapter only, never transitions', () => {
  const graph = buildConstellationGraph({
    characters: [
      { id: 'a', name: 'A' },
      { id: 'b', name: 'B', first_chapter: 2 },
    ],
    transitions: [
      { id: 't4', from_character_id: 'a', to_character_id: 'b', kind: 'kin', direction: 'mutual', chapter: 4 },
    ],
    slider: { index: 0 },
    scopeKey: 's',
    seed: 'x',
  })
  expect(graph.edges).toEqual([])
  expect(graph.nodes.find((n) => n.id === 'a')!.chapter).toBe(0)
  expect(graph.nodes.find((n) => n.id === 'b')!.chapter).toBe(2)
})

it('duplicate cast id: first occurrence name wins', () => {
  const graph = buildConstellationGraph({
    characters: [
      { id: 'wren', name: 'Wren' },
      { id: 'wren', name: 'Lúcia Vale' },
      { id: 'mina', name: 'Mina' },
    ],
    scopeKey: 's',
    seed: 'x',
  })
  expect(graph.nodes.filter((n) => n.id === 'wren')).toHaveLength(1)
  expect(graph.nodes.find((n) => n.id === 'wren')!.name).toBe('Wren')
})

it('graph key is identical under cast input shuffle', () => {
  const input = wholeInput()
  const a = buildConstellationGraph(input)
  const b = buildConstellationGraph({ ...input, characters: [...input.characters].reverse() })
  expect(b.key).toBe(a.key)
})

it('unknown-chapter node sits at neutral centroid depth between known depths', () => {
  const graph = buildConstellationGraph({
    characters: [
      { id: 'early', name: 'Early', first_chapter: 1 },
      { id: 'late', name: 'Late', first_chapter: 4 },
      { id: 'mystery', name: 'Mystery' },
    ],
    scopeKey: 's',
    seed: 'x',
  })
  const early = graph.nodes.find((n) => n.id === 'early')!
  const late = graph.nodes.find((n) => n.id === 'late')!
  const mystery = graph.nodes.find((n) => n.id === 'mystery')!
  expect(mystery.chapter).toBe(0)
  expect(mystery.z).toBeGreaterThan(late.z)
  expect(mystery.z).toBeLessThan(early.z)
})

it('edge chapter is the folded edge chapter, not the from-node chapter', () => {
  const graph = buildConstellationGraph({
    characters: [
      { id: 'sana', name: 'Sana', first_chapter: 1 },
      { id: 'mina', name: 'Mina', first_chapter: 1 },
    ],
    transitions: [
      { id: 't4', from_character_id: 'sana', to_character_id: 'mina', kind: 'mentor', direction: 'directed', chapter: 4 },
    ],
    scopeKey: 's',
    seed: 'x',
  })
  const edge = graph.edges.find((e) => e.kind === 'mentor')!
  expect(edge.chapter).toBe(4)
  expect(graph.nodes.find((n) => n.id === 'sana')!.chapter).toBe(1)
})

it('through=2 gates the fold: ch4 ally renders no edge, chapters stay 1', () => {
  const graph = buildConstellationGraph({
    characters: [
      { id: 'a', name: 'A', first_chapter: 1 },
      { id: 'b', name: 'B', first_chapter: 1 },
    ],
    transitions: [
      { id: 't4', from_character_id: 'a', to_character_id: 'b', kind: 'ally', direction: 'mutual', chapter: 4 },
    ],
    scopeKey: 's',
    seed: 'x',
    throughChapter: 2,
  })
  expect(graph.edges).toEqual([])
  expect(graph.nodes.find((n) => n.id === 'a')!.chapter).toBe(1)
  expect(graph.nodes.find((n) => n.id === 'b')!.chapter).toBe(1)
})

it('through=0 (whole work) leaves the same input ungated: ch4 edge present', () => {
  const graph = buildConstellationGraph({
    characters: [
      { id: 'a', name: 'A', first_chapter: 1 },
      { id: 'b', name: 'B', first_chapter: 1 },
    ],
    transitions: [
      { id: 't4', from_character_id: 'a', to_character_id: 'b', kind: 'ally', direction: 'mutual', chapter: 4 },
    ],
    scopeKey: 's',
    seed: 'x',
    throughChapter: 0,
  })
  expect(graph.edges).toHaveLength(1)
  expect(graph.edges[0].chapter).toBe(4)
})

it('slider interplay: through=2 at latest slider keeps only <=2 edges', () => {
  const input = {
    characters: [
      { id: 'a', name: 'A', first_chapter: 1 },
      { id: 'b', name: 'B', first_chapter: 1 },
      { id: 'c', name: 'C', first_chapter: 1 },
    ],
    transitions: [
      { id: 't1', from_character_id: 'a', to_character_id: 'b', kind: 'ally', direction: 'mutual', chapter: 1 },
      { id: 't4', from_character_id: 'b', to_character_id: 'c', kind: 'kin', direction: 'mutual', chapter: 4 },
    ],
    scopeKey: 's',
    seed: 'x',
  }
  // Latest slider (no slider = latest fold) gated to through=2.
  const latest = buildConstellationGraph({ ...input, throughChapter: 2 })
  expect(latest.edges.map((e) => [e.kind, e.chapter])).toEqual([['ally', 1]])
  // Explicit latest slider position is gated the same way.
  const atLatest = buildConstellationGraph({ ...input, throughChapter: 2, slider: { chapter: 99 } })
  expect(atLatest.edges.map((e) => e.kind)).toEqual(['ally'])
  // Slider Home still gates nothing in (no edges at index 0).
  const atHome = buildConstellationGraph({ ...input, throughChapter: 2, slider: { index: 0 } })
  expect(atHome.edges).toEqual([])
  // Whole work at latest keeps both edges.
  const whole = buildConstellationGraph({ ...input, throughChapter: 0 })
  expect(whole.edges.map((e) => e.chapter).sort()).toEqual([1, 4])
})

it('through=2 also gates pre-folded edges-only inputs', () => {
  const graph = buildConstellationGraph({
    characters: [
      { id: 'a', name: 'A', first_chapter: 1 },
      { id: 'b', name: 'B', first_chapter: 1 },
    ],
    edges: [
      { from_character_id: 'a', to_character_id: 'b', kind: 'ally', direction: 'mutual', chapter: 4 },
    ],
    scopeKey: 's',
    seed: 'x',
    throughChapter: 2,
  })
  expect(graph.edges).toEqual([])
})

it('relation colours are kind-keyed with a stable default', () => {
  expect(colorForKind('ally')).toBe(colorForKind('ally'))
  expect(colorForKind('ally')).not.toBe(colorForKind('enemy'))
  expect(colorForKind('not-a-kind')).toBe(colorForKind('ally'))
  const graph = buildConstellationGraph(wholeInput())
  for (const edge of graph.edges) expect(edge.color).toBe(colorForKind(edge.kind))
})
