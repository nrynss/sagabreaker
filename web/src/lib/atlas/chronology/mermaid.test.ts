import { expect, it } from 'vitest'
import {
  buildRelationshipGraph,
  escapeMermaidLabel,
  exportMermaid,
  graphSizeWarning,
  isBlankGoTrimSpace,
  MERMAID_MAX_EDGES,
  MERMAID_MAX_NODES,
  MermaidExportError,
  mermaidNodeId,
  type MermaidGraph,
} from './mermaid'
import { expectedFixtureMermaid, fixtureMermaidGraph } from './fixtures'
import { fixtureExplorerData } from '../explorer/fixtures'
import { visibleCastCharacters } from '../explorer/api'

const visible = ['mina', 'sana', 'wren']

function codeOf(fn: () => unknown): string {
  try {
    fn()
  } catch (error) {
    if (error instanceof MermaidExportError) return error.code
    throw error
  }
  throw new Error('expected exportMermaid to throw')
}

it('renders the shared fixture byte-identically to the Go exporter', () => {
  expect(exportMermaid(fixtureMermaidGraph(), visible)).toBe(expectedFixtureMermaid)
})

it('is deterministic under input shuffling and repetition, without mutating input', () => {
  const graph: MermaidGraph = {
    nodes: [
      { id: 'sana', label: 'Sana' },
      { id: 'wren', label: 'Wren' },
      { id: 'mina', label: 'Mina' },
    ],
    edges: [
      { from: 'mina', to: 'wren', kind: 'ally', direction: 'mutual' },
      { from: 'sana', to: 'mina', kind: 'mentor', direction: 'directed' },
    ],
  }
  const first = exportMermaid(graph, visible)
  expect(first).toBe(expectedFixtureMermaid)
  expect(exportMermaid(graph, visible)).toBe(first)
  expect(graph.nodes.map((n) => n.id)).toEqual(['sana', 'wren', 'mina'])
  expect(graph.edges[0].from).toBe('mina')
})

it('escapes the kitchen-sink label exactly like Go', () => {
  const label =
    '  A "quoted" [x] {y} |pipe| ;semi; `tick` %%{init}%%\nnew\tline\\back#hash & amp <tag>  '
  expect(escapeMermaidLabel(label)).toBe(
    '  A #quot;quoted#quot; #91;x#93; #123;y#125; #124;pipe#124; #59;semi#59; #96;tick#96; #37;#37;#123;init#125;#37;#37; new line#92;back#35;hash #38; amp #60;tag#62;  ',
  )
})

it('labels cannot inject directives, edges or subgraphs', () => {
  const attacks = [
    '%%{init: {"theme":"dark"}}%%',
    'a" --x --> y',
    'x\nsubgraph evil\nA["pwned"]',
    'y";linkStyle 0 stroke:red;//',
    'back`tick` and [brackets] {braces} |pipes|',
  ]
  for (const label of attacks) {
    const out = exportMermaid({ nodes: [{ id: 'mina', label }], edges: [] }, ['mina'])
    expect(out).not.toContain('%%')
    const lines = out.trim().split('\n')
    expect(lines).toHaveLength(2)
    // The only raw quote pair on the node line is the label's own
    // delimiters; the inner text holds no quote that could break out.
    const match = lines[1].match(/^ {2}n_[A-Za-z0-9_]+\["(.*)"\]$/)
    expect(match, label).toBeTruthy()
    expect(match![1]).not.toContain('"')
  }
})

it('edge kinds are escaped and directed/mutual render distinctly', () => {
  const out = exportMermaid(
    {
      nodes: [
        { id: 'a', label: 'A' },
        { id: 'b', label: 'B' },
      ],
      edges: [
        { from: 'b', to: 'a', kind: '', direction: 'mutual' },
        { from: 'a', to: 'b', kind: 'x"| --> \n%%{init}%%', direction: 'directed' },
      ],
    },
    ['a', 'b'],
  )
  expect(out).toContain('  n_a --- n_b\n')
  expect(out).toContain('  n_a -->|"x#quot;#124; --#62;  #37;#37;#123;init#125;#37;#37;"| n_b\n')
  expect(out).not.toContain('%%')
})

it('slugs node labels into aliases with a hash fallback', () => {
  expect(mermaidNodeId('mina', 'Mina')).toBe('n_mina')
  expect(mermaidNodeId('c1', 'Ana Ruiz')).toBe('n_ana_ruiz')
  expect(mermaidNodeId('c2', '  --Hello,   World!-- ')).toBe('n_hello_world')
  expect(mermaidNodeId('a-b', '')).toBe('n_a_b')
  expect(mermaidNodeId('üser', '')).toBe('n_ser')
  expect(mermaidNodeId('!!!', '!!!')).toBe('n_e84c538e')
  expect(mermaidNodeId('�', '�')).toBe('n_83d544cc')
  const aliases = [
    mermaidNodeId('mina', 'Mina'),
    mermaidNodeId('a-b', ''),
    mermaidNodeId('c3', '123'),
    mermaidNodeId('char_ab', 'char_ab'),
  ]
  for (const alias of aliases) expect(alias).toMatch(/^[A-Za-z][A-Za-z0-9_]*$/)
})

it('assigns slug collision suffixes in sorted stable-ID order', () => {
  const out = exportMermaid(
    {
      nodes: [
        { id: 'b-id', label: 'Same Name' },
        { id: 'a-id', label: 'Same Name' },
        { id: 'c-id', label: 'Same Name' },
        { id: 'd-id', label: 'Same Name 2' },
      ],
      edges: [],
    },
    ['a-id', 'b-id', 'c-id', 'd-id'],
  )
  expect(out).toContain('n_same_name["Same Name"]')
  expect(out).toContain('n_same_name_2["Same Name"]')
  expect(out).toContain('n_same_name_3["Same Name"]')
  expect(out).toContain('n_same_name_2_2["Same Name 2"]')
})

it('falls back to the ID for blank labels and keeps duplicate labels distinct', () => {
  const out = exportMermaid(
    {
      nodes: [
        { id: 'mina', label: '   ' },
        { id: 'wren', label: 'Same Name' },
        { id: 'sana', label: 'Same Name' },
      ],
      edges: [],
    },
    visible,
  )
  expect(out).toContain('n_mina["mina"]')
  // Duplicate labels slug identically; sorted-ID order (sana before
  // wren) assigns the base alias to sana and "_2" to wren.
  expect(out).toContain('n_same_name_2["Same Name"]')
  expect(out).toContain('n_same_name["Same Name"]')
})

it('refuses hidden nodes and edge endpoints (code unknown-node)', () => {
  expect(
    codeOf(() =>
      exportMermaid(
        {
          nodes: [
            { id: 'mina', label: 'Mina' },
            { id: 'rue', label: 'Hidden Rue' },
          ],
          edges: [],
        },
        ['mina'],
      ),
    ),
  ).toBe('unknown-node')
  expect(
    codeOf(() =>
      exportMermaid(
        {
          nodes: [
            { id: 'mina', label: 'Mina' },
            { id: 'wren', label: 'Wren' },
          ],
          edges: [{ from: 'mina', to: 'rue', kind: 'kin', direction: 'mutual' }],
        },
        ['mina', 'wren', 'rue'],
      ),
    ),
  ).toBe('unknown-node')
  // Empty visible set fails closed.
  expect(codeOf(() => exportMermaid(fixtureMermaidGraph(), []))).toBe('unknown-node')
})

it('refuses invalid and oversized graphs with typed codes', () => {
  expect(
    codeOf(() => exportMermaid({ nodes: [{ id: '', label: 'X' }], edges: [] }, [''])),
  ).toBe('invalid-node')
  expect(
    codeOf(() =>
      exportMermaid(
        {
          nodes: [
            { id: 'a', label: 'A' },
            { id: 'a', label: 'Again' },
          ],
          edges: [],
        },
        ['a'],
      ),
    ),
  ).toBe('duplicate-node')
  expect(
    codeOf(() =>
      exportMermaid(
        {
          nodes: [{ id: 'a', label: 'A' }],
          edges: [{ from: 'a', to: 'a', kind: 'ally', direction: 'mutual' }],
        },
        ['a'],
      ),
    ),
  ).toBe('invalid-edge')
  expect(
    codeOf(() =>
      exportMermaid(
        {
          nodes: [
            { id: 'a', label: 'A' },
            { id: 'b', label: 'B' },
          ],
          edges: [{ from: 'a', to: 'b', kind: 'ally', direction: 'sideways' }],
        },
        ['a', 'b'],
      ),
    ),
  ).toBe('invalid-edge')

  const manyNodes = Array.from({ length: MERMAID_MAX_NODES + 1 }, (_, i) => ({
    id: `c${i}`,
    label: `C${i}`,
  }))
  expect(
    codeOf(() =>
      exportMermaid({ nodes: manyNodes, edges: [] }, manyNodes.map((n) => n.id)),
    ),
  ).toBe('too-large')

  const dupEdges = Array.from({ length: MERMAID_MAX_EDGES + 1 }, () => ({
    from: 'a',
    to: 'b',
    kind: 'ally',
    direction: 'mutual',
  }))
  expect(
    codeOf(() =>
      exportMermaid(
        {
          nodes: [
            { id: 'a', label: 'A' },
            { id: 'b', label: 'B' },
          ],
          edges: dupEdges,
        },
        ['a', 'b'],
      ),
    ),
  ).toBe('too-large')
})

it('warns above the small-graph thresholds but exports at the hard caps', () => {
  expect(graphSizeWarning(25, 60)).toBe('')
  expect(graphSizeWarning(26, 0)).toContain('26 nodes')
  expect(graphSizeWarning(0, 61)).toContain('61 edges')
  const nodes = Array.from({ length: MERMAID_MAX_NODES }, (_, i) => ({
    id: `c${i}`,
    label: `C${i}`,
  }))
  expect(() =>
    exportMermaid({ nodes, edges: [] }, nodes.map((n) => n.id)),
  ).not.toThrow()
})

it('buildRelationshipGraph folds the scoped transitions at the latest slider point', () => {
  const data = fixtureExplorerData('whole')
  const result = buildRelationshipGraph({
    characters: visibleCastCharacters(data),
    transitions: data.transitions,
    scenes: data.scenes,
  })
  expect(result.error).toBeNull()
  expect(result.text).toContain('graph TD\n')
  // Latest fold: estranged replaces ally; mentor directed; kin.
  expect(result.text).toContain('-->|"mentor"|')
  expect(result.text).toContain('estranged')
  expect(result.text).not.toContain('"ally"')
  expect(result.text).toContain('Lúcia Vale')
})

it('buildRelationshipGraph respects the slider position', () => {
  const data = fixtureExplorerData('whole')
  const result = buildRelationshipGraph({
    characters: visibleCastCharacters(data),
    transitions: data.transitions,
    scenes: data.scenes,
    slider: { index: 1, sceneId: 'scene-1', chapter: 1 },
  })
  expect(result.text).toContain('"ally"')
  expect(result.text).not.toContain('estranged')
  expect(result.text).not.toContain('mentor')
})

it('buildRelationshipGraph never includes hidden cast or edges in a restricted scope', () => {
  const data = fixtureExplorerData('restricted')
  const result = buildRelationshipGraph({
    characters: visibleCastCharacters(data),
    transitions: data.transitions,
    scenes: data.scenes,
  })
  expect(result.text).not.toContain('Rue')
  expect(result.text).not.toContain('Lúcia Vale')
  expect(result.text).not.toContain('estranged')
  expect(result.text).toContain('"Wren"')
  expect(result.visibleIds).not.toContain('rue')
})

it('buildRelationshipGraph drops a pre-folded edge to a hidden endpoint', () => {
  const result = buildRelationshipGraph({
    characters: [
      { id: 'mina', name: 'Mina' },
      { id: 'wren', name: 'Wren' },
    ],
    transitions: [],
    edges: [
      { from_character_id: 'mina', to_character_id: 'rue', kind: 'kin', direction: 'mutual', chapter: 1 },
      { from_character_id: 'mina', to_character_id: 'wren', kind: 'ally', direction: 'mutual', chapter: 1 },
    ],
    scenes: [],
  })
  expect(result.error).toBeNull()
  expect(result.text).toContain('n_mina ---|"ally"| n_wren')
  expect(result.text).not.toContain('rue')
  expect(result.edgeCount).toBe(1)
})

// Shared Go↔TS parity cases (mirrored verbatim in
// internal/atlas/export/export_test.go): C1 controls become
// spaces, U+0085 is a control, U+FEFF passes through (it is not
// Go-White_Space and not a control), bidi controls are stripped,
// and ZWJ (U+200D) is preserved so emoji sequences stay intact.
it('escapes shared parity cases (C1, U+0085, U+FEFF, bidi, ZWJ) identically to Go', () => {
  const cases: [string, string][] = [
    ['A\u0080B\u009fC', 'A B C'],
    ['A\u0085B', 'A B'],
    ['A\uFEFFB', 'A\uFEFFB'],
    ['evil\u202Etxet', 'eviltxet'],
    ['x\u200Ey\u200Fz\u202A1\u2066g\u2069', 'xyz1g'],
    ['👨\u200d👩\u200d👧', '👨\u200d👩\u200d👧'],
  ]
  for (const [label, escaped] of cases) {
    expect(escapeMermaidLabel(label), JSON.stringify(label)).toBe(escaped)
  }
  // Lone surrogates become U+FFFD, matching Go's invalid-UTF-8
  // replacement; TextEncoder likewise maps them for node aliases
  // (the slug is empty, so the hash fallback hashes the UTF-8
  // replacement bytes EF BF BD, exactly as Go hashes U+FFFD).
  expect(escapeMermaidLabel('A\ud800B\udfffC')).toBe('A\ufffdB\ufffdC')
  expect(mermaidNodeId('\ud800', '\ud800')).toBe('n_83d544cc')
})

it('blank checks use Go TrimSpace semantics, not JS trim (FEFF is not blank)', () => {
  expect(isBlankGoTrimSpace('')).toBe(true)
  expect(isBlankGoTrimSpace(' \t\n')).toBe(true)
  expect(isBlankGoTrimSpace('\u0085')).toBe(true)
  expect(isBlankGoTrimSpace('\u00a0')).toBe(true)
  expect(isBlankGoTrimSpace('\u2028\u3000')).toBe(true)
  expect(isBlankGoTrimSpace('\uFEFF')).toBe(false)
  expect(isBlankGoTrimSpace(' x ')).toBe(false)

  const out = exportMermaid(
    {
      nodes: [
        { id: 'mina', label: '\u0085' },
        { id: 'wren', label: '\uFEFF' },
        { id: 'sana', label: '\u00a0' },
      ],
      edges: [
        { from: 'mina', to: 'wren', kind: '\u00a0', direction: 'mutual' },
        { from: 'sana', to: 'mina', kind: '\uFEFFx', direction: 'directed' },
      ],
    },
    visible,
  )
  // U+0085 / U+00A0-only labels fall back to IDs; U+FEFF-only does not
  // (its slug is empty, so wren's alias is the hash fallback).
  expect(out).toContain('n_mina["mina"]')
  expect(out).toContain('n_sana["sana"]')
  expect(out).toContain('n_b1e3c2ec["\uFEFF"]')
  // NBSP-only kind is blank (unlabelled); FEFF+x kind is labelled.
  expect(out).toContain('  n_mina --- n_b1e3c2ec\n')
  expect(out).toContain('  n_sana -->|"\uFEFFx"| n_mina\n')
})

it('bidi override in a label cannot spoof the exported text; ZWJ emoji survives', () => {
  const out = exportMermaid(
    {
      nodes: [
        { id: 'mina', label: 'evil\u202Etxet' },
        { id: 'wren', label: 'crew 👨\u200d👩\u200d👧' },
      ],
      edges: [],
    },
    ['mina', 'wren'],
  )
  expect(out).not.toContain('\u202E')
  expect(out).toContain('n_evil_txet["eviltxet"]')
  expect(out).toContain('👨\u200d👩\u200d👧')
})

it('dedupe keys cannot collide across NUL-bearing IDs', () => {
  const out = exportMermaid(
    {
      nodes: [
        { id: 'a', label: 'A' },
        { id: 'c', label: 'C' },
        { id: 'b\u0000c', label: 'BC' },
        { id: 'a\u0000b', label: 'AB' },
      ],
      edges: [
        { from: 'a', to: 'b\u0000c', kind: 'ally', direction: 'mutual' },
        { from: 'a\u0000b', to: 'c', kind: 'ally', direction: 'mutual' },
      ],
    },
    ['a', 'c', 'b\u0000c', 'a\u0000b'],
  )
  // With a NUL-joined key these two edges would collide into one.
  // (Aliases are label slugs here: A, BC, AB, C.)
  expect(out).toContain('n_a ---|"ally"| n_bc')
  expect(out).toContain('n_ab ---|"ally"| n_c')
})

it('buildRelationshipGraph reports refusal instead of throwing when over the cap', () => {
  const characters = Array.from({ length: MERMAID_MAX_NODES + 1 }, (_, i) => ({
    id: `c${i}`,
    name: `Character ${i}`,
  }))
  const result = buildRelationshipGraph({ characters, transitions: [], scenes: [] })
  expect(result.text).toBeNull()
  expect(result.error).toContain('too large')
  expect(result.warning).toContain(`${MERMAID_MAX_NODES + 1} nodes`)
})
