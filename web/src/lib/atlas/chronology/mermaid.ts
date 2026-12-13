import {
  foldRelations,
  normalizeTransitions,
  sortedRelationScenes,
  validFoldEdges,
  type RelationEdge,
  type RelationSceneRef,
  type RelationTransition,
} from '../relationships/fold'

/**
 * Web mirror of the Go exporter (`internal/atlas/export`). The pure
 * core — `exportMermaid` — takes plain nodes/edges plus the caller's
 * visible ID set for the current scope and renders the SAME bytes
 * the Go package renders for the same graph (asserted against a
 * shared canned expectation in both test suites):
 *
 * - deterministic: nodes/edges sorted by stable ID, mutual edges
 *   canonicalised to ID order, exact duplicates collapsed, repeated
 *   exports byte-identical;
 * - labels are data, never syntax: node labels and edge kinds are
 *   quoted after escaping quotes, backslashes, controls/newlines
 *   (incl. C1) and [, ], {, }, |, ;, `, %, #, <, >, & as Mermaid
 *   entities, stripping bidi controls, so a label cannot inject a
 *   directive (`%%{init…}%%`), a subgraph or an edge, and blank
 *   checks use Go TrimSpace (White_Space) semantics, not JS trim;
 * - node aliases are readable slugs of the node label
 *   (`mermaidNodeId`), with a hash-of-ID fallback and deterministic
 *   collision suffixes in sorted stable-ID order;
 * - spoiler boundary: any node or edge endpoint outside the
 *   supplied visible set is refused (`unknown-node`) — names are
 *   never looked up beyond the supplied nodes;
 * - small graphs only: above 40 nodes / 80 edges the export is
 *   refused (`too-large`); above 25 nodes / 60 edges callers should
 *   show `graphSizeWarning` before offering the download.
 *
 * There is no server export endpoint yet: the web panel builds its
 * graph from already-fetched scoped cast/relations (see
 * `buildRelationshipGraph`); a future endpoint would take its
 * visible set from the session scope server-side.
 */

export interface MermaidNode {
  id: string
  label: string
}

export interface MermaidEdge {
  from: string
  to: string
  kind: string
  direction: string
  /** Winning folded transition's chapter, when known. Export text ignores it. */
  chapter?: number
}

export interface MermaidGraph {
  nodes: MermaidNode[]
  edges: MermaidEdge[]
}

export type MermaidExportErrorCode =
  | 'too-large'
  | 'unknown-node'
  | 'invalid-node'
  | 'duplicate-node'
  | 'invalid-edge'

export class MermaidExportError extends Error {
  readonly code: MermaidExportErrorCode
  constructor(code: MermaidExportErrorCode, message: string) {
    super(message)
    this.code = code
    this.name = 'MermaidExportError'
  }
}

export const MERMAID_MAX_NODES = 40
export const MERMAID_MAX_EDGES = 80
export const MERMAID_WARN_NODES = 25
export const MERMAID_WARN_EDGES = 60
export const MERMAID_MAX_NODE_ID_BYTES = 256

export const MERMAID_DIRECTION_DIRECTED = 'directed'
export const MERMAID_DIRECTION_MUTUAL = 'mutual'

/** Advisory size warning, mirroring Go `export.Warning` wording. */
export function graphSizeWarning(nodeCount: number, edgeCount: number): string {
  if (nodeCount <= MERMAID_WARN_NODES && edgeCount <= MERMAID_WARN_EDGES) return ''
  return (
    `Large graph: ${nodeCount} nodes, ${edgeCount} edges — keep exported graphs small ` +
    `(at or below ${MERMAID_WARN_NODES} nodes and ${MERMAID_WARN_EDGES} edges).`
  )
}

const encoder = new TextEncoder()

/** Bytewise (UTF-8) string order, matching Go's `<` on strings. */
export function compareIds(a: string, b: string): number {
  const ab = encoder.encode(a)
  const bb = encoder.encode(b)
  const n = Math.min(ab.length, bb.length)
  for (let i = 0; i < n; i++) {
    if (ab[i] !== bb[i]) return ab[i] - bb[i]
  }
  return ab.length - bb.length
}

/**
 * Go `strings.TrimSpace` equivalence: a code point is blank iff it
 * has the Unicode White_Space property (TAB–CR, space, U+0085,
 * U+00A0, Zs, U+2028/U+2029, U+202F, U+205F, U+3000). U+FEFF is NOT
 * White_Space and is therefore not blank — unlike JS `trim()`,
 * which also strips U+FEFF. Use this, not `.trim()`, for every
 * blank-label check so web and Go agree byte-for-byte.
 */
export function isGoWhiteSpace(cp: number): boolean {
  return (
    (cp >= 0x09 && cp <= 0x0d) ||
    cp === 0x20 ||
    cp === 0x85 ||
    cp === 0xa0 ||
    cp === 0x1680 ||
    (cp >= 0x2000 && cp <= 0x200a) ||
    cp === 0x2028 ||
    cp === 0x2029 ||
    cp === 0x202f ||
    cp === 0x205f ||
    cp === 0x3000
  )
}

/** True when every code point is Go-White_Space (or the string is empty). */
export function isBlankGoTrimSpace(label: string): boolean {
  for (const ch of label ?? '') {
    if (!isGoWhiteSpace(ch.codePointAt(0) ?? 0)) return false
  }
  return true
}

/**
 * Render a label safe inside a quoted Mermaid string: controls
 * (incl. newlines/tabs and the C1 range U+007F–U+009F, matching Go
 * `unicode.IsControl`) become spaces; bidi controls
 * (U+202A–U+202E, U+2066–U+2069, U+200E, U+200F) are stripped
 * entirely (ZWJ U+200D is kept); lone surrogates become U+FFFD,
 * matching Go's handling of invalid UTF-8; syntax-bearing
 * characters become Mermaid entity codes. Mirrors Go `EscapeLabel`.
 */
export function escapeMermaidLabel(label: string): string {
  let out = ''
  for (const ch of label ?? '') {
    const cp = ch.codePointAt(0) ?? 0
    if (cp >= 0xd800 && cp <= 0xdfff) {
      out += '\ufffd'
      continue
    }
    if (
      (cp >= 0x202a && cp <= 0x202e) ||
      (cp >= 0x2066 && cp <= 0x2069) ||
      cp === 0x200e ||
      cp === 0x200f
    ) {
      continue
    }
    if (
      cp < 0x20 ||
      (cp >= 0x7f && cp <= 0x9f) ||
      cp === 0x2028 ||
      cp === 0x2029
    ) {
      out += ' '
      continue
    }
    switch (ch) {
      case '"':
        out += '#quot;'
        break
      case '\\':
        out += '#92;'
        break
      case '#':
        out += '#35;'
        break
      case '%':
        out += '#37;'
        break
      case '`':
        out += '#96;'
        break
      case '[':
        out += '#91;'
        break
      case ']':
        out += '#93;'
        break
      case '{':
        out += '#123;'
        break
      case '}':
        out += '#125;'
        break
      case '|':
        out += '#124;'
        break
      case ';':
        out += '#59;'
        break
      case '<':
        out += '#60;'
        break
      case '>':
        out += '#62;'
        break
      case '&':
        out += '#38;'
        break
      default:
        out += ch
    }
  }
  return out
}

const SHA256_K = [
  0x428a2f98, 0x71374491, 0xb5c0fbcf, 0xe9b5dba5, 0x3956c25b, 0x59f111f1, 0x923f82a4, 0xab1c5ed5,
  0xd807aa98, 0x12835b01, 0x243185be, 0x550c7dc3, 0x72be5d74, 0x80deb1fe, 0x9bdc06a7, 0xc19bf174,
  0xe49b69c1, 0xefbe4786, 0x0fc19dc6, 0x240ca1cc, 0x2de92c6f, 0x4a7484aa, 0x5cb0a9dc, 0x76f988da,
  0x983e5152, 0xa831c66d, 0xb00327c8, 0xbf597fc7, 0xc6e00bf3, 0xd5a79147, 0x06ca6351, 0x14292967,
  0x27b70a85, 0x2e1b2138, 0x4d2c6dfc, 0x53380d13, 0x650a7354, 0x766a0abb, 0x81c2c92e, 0x92722c85,
  0xa2bfe8a1, 0xa81a664b, 0xc24b8b70, 0xc76c51a3, 0xd192e819, 0xd6990624, 0xf40e3585, 0x106aa070,
  0x19a4c116, 0x1e376c08, 0x2748774c, 0x34b0bcb5, 0x391c0cb3, 0x4ed8aa4a, 0x5b9cca4f, 0x682e6ff3,
  0x748f82ee, 0x78a5636f, 0x84c87814, 0x8cc70208, 0x90befffa, 0xa4506ceb, 0xbef9a3f7, 0xc67178f2,
]

function sha256Hex(bytes: Uint8Array): string {
  const rotr = (x: number, n: number) => (x >>> n) | (x << (32 - n))
  let h0 = 0x6a09e667, h1 = 0xbb67ae85, h2 = 0x3c6ef372, h3 = 0xa54ff53a
  let h4 = 0x510e527f, h5 = 0x9b05688c, h6 = 0x1f83d9ab, h7 = 0x5be0cd19
  const bitLenHi = Math.floor(bytes.length / 0x20000000)
  const bitLenLo = (bytes.length * 8) >>> 0
  const paddedLen = Math.ceil((bytes.length + 9) / 64) * 64
  const msg = new Uint8Array(paddedLen)
  msg.set(bytes)
  msg[bytes.length] = 0x80
  const view = new DataView(msg.buffer)
  view.setUint32(paddedLen - 8, bitLenHi)
  view.setUint32(paddedLen - 4, bitLenLo)
  const w = new Uint32Array(64)
  for (let block = 0; block < paddedLen; block += 64) {
    for (let i = 0; i < 16; i++) w[i] = view.getUint32(block + i * 4)
    for (let i = 16; i < 64; i++) {
      const s0 = rotr(w[i - 15], 7) ^ rotr(w[i - 15], 18) ^ (w[i - 15] >>> 3)
      const s1 = rotr(w[i - 2], 17) ^ rotr(w[i - 2], 19) ^ (w[i - 2] >>> 10)
      w[i] = (w[i - 16] + s0 + w[i - 7] + s1) >>> 0
    }
    let a = h0, b = h1, c = h2, d = h3, e = h4, f = h5, g = h6, h = h7
    for (let i = 0; i < 64; i++) {
      const s1 = rotr(e, 6) ^ rotr(e, 11) ^ rotr(e, 25)
      const ch = (e & f) ^ (~e & g)
      const t1 = (h + s1 + ch + SHA256_K[i] + w[i]) >>> 0
      const s0 = rotr(a, 2) ^ rotr(a, 13) ^ rotr(a, 22)
      const maj = (a & b) ^ (a & c) ^ (b & c)
      const t2 = (s0 + maj) >>> 0
      h = g; g = f; f = e; e = (d + t1) >>> 0; d = c; c = b; b = a; a = (t1 + t2) >>> 0
    }
    h0 = (h0 + a) >>> 0; h1 = (h1 + b) >>> 0; h2 = (h2 + c) >>> 0; h3 = (h3 + d) >>> 0
    h4 = (h4 + e) >>> 0; h5 = (h5 + f) >>> 0; h6 = (h6 + g) >>> 0; h7 = (h7 + h) >>> 0
  }
  return [h0, h1, h2, h3, h4, h5, h6, h7]
    .map((x) => (x >>> 0).toString(16).padStart(8, '0'))
    .join('')
}

/**
 * Base Mermaid-safe alias for a node, mirroring Go `NodeID`: a slug
 * of the display label — ASCII-lowercased, runs of characters
 * outside [a-z0-9_] collapsed to one "_", edges trimmed — prefixed
 * with "n_". A blank (Go-TrimSpace) label falls back to the stable
 * ID as slug source; an empty slug falls back to
 * "n_" + sha256(id)[:8]. Collision suffixes are assigned by
 * `exportMermaid` in sorted stable-ID order, not here.
 */
export function mermaidNodeId(id: string, label: string): string {
  const effective = isBlankGoTrimSpace(label ?? '') ? id : label
  let out = 'n_'
  let pendingSep = true
  for (const ch of effective ?? '') {
    let cp = ch.codePointAt(0) ?? 0
    if (cp >= 0x41 && cp <= 0x5a) cp += 0x20
    if ((cp >= 0x61 && cp <= 0x7a) || (cp >= 0x30 && cp <= 0x39) || cp === 0x5f) {
      if (pendingSep && out.length > 2) out += '_'
      out += String.fromCharCode(cp)
      pendingSep = false
    } else {
      pendingSep = true
    }
  }
  const slug = out.slice(2).replace(/^_+|_+$/g, '')
  if (!slug) return 'n_' + sha256Hex(encoder.encode(id)).slice(0, 8)
  return 'n_' + slug
}

interface CanonEdge {
  from: string
  to: string
  kind: string
  dir: string
}

/**
 * Render `graph` as Mermaid `graph TD` text. `visibleIds` is the
 * caller's visible node set for the scope: every node and edge
 * endpoint must be in it. Throws `MermaidExportError` otherwise or
 * when the graph exceeds the hard caps. Does not mutate its input.
 */
export function exportMermaid(graph: MermaidGraph, visibleIds: readonly string[]): string {
  const nodesIn = graph?.nodes ?? []
  const edgesIn = graph?.edges ?? []
  if (nodesIn.length > MERMAID_MAX_NODES || edgesIn.length > MERMAID_MAX_EDGES) {
    throw new MermaidExportError(
      'too-large',
      `This graph is too large to export (${nodesIn.length} nodes, ${edgesIn.length} edges; maximum ${MERMAID_MAX_NODES} nodes and ${MERMAID_MAX_EDGES} edges).`,
    )
  }
  const visible = new Set(visibleIds ?? [])
  const alias = new Map<string, string>()
  const usedAlias = new Set<string>()
  const nodes: MermaidNode[] = nodesIn.map((node) => ({
    id: node?.id ?? '',
    label: node.label ?? '',
  }))
  // Aliases are assigned in sorted stable-ID order so collision
  // suffixes ("_2", "_3", …) are deterministic across runs.
  nodes.sort((a, b) => compareIds(a.id, b.id))
  for (const node of nodes) {
    const id = node.id
    if (!id || encoder.encode(id).length > MERMAID_MAX_NODE_ID_BYTES) {
      throw new MermaidExportError('invalid-node', 'A node has an empty or over-long ID.')
    }
    if (alias.has(id)) {
      throw new MermaidExportError('duplicate-node', 'Two nodes share the same ID.')
    }
    if (!visible.has(id)) {
      throw new MermaidExportError(
        'unknown-node',
        'A node is outside the visible cast for this scope.',
      )
    }
    const base = mermaidNodeId(id, node.label)
    let candidate = base
    for (let suffix = 2; usedAlias.has(candidate); suffix++) {
      candidate = `${base}_${suffix}`
    }
    usedAlias.add(candidate)
    alias.set(id, candidate)
  }

  const edges: CanonEdge[] = []
  const seen = new Set<string>()
  for (const edge of edgesIn) {
    const from = edge?.from ?? ''
    const to = edge?.to ?? ''
    const direction = edge?.direction ?? ''
    if (
      direction !== MERMAID_DIRECTION_DIRECTED &&
      direction !== MERMAID_DIRECTION_MUTUAL
    ) {
      throw new MermaidExportError(
        'invalid-edge',
        'An edge has a direction outside directed/mutual.',
      )
    }
    if (from === to) {
      throw new MermaidExportError('invalid-edge', 'An edge relates a character to themselves.')
    }
    if (!alias.has(from) || !visible.has(from)) {
      throw new MermaidExportError(
        'unknown-node',
        'An edge names a character outside the visible cast for this scope.',
      )
    }
    if (!alias.has(to) || !visible.has(to)) {
      throw new MermaidExportError(
        'unknown-node',
        'An edge names a character outside the visible cast for this scope.',
      )
    }
    let cf = from
    let ct = to
    if (direction === MERMAID_DIRECTION_MUTUAL && compareIds(to, from) < 0) {
      cf = to
      ct = from
    }
    const canon: CanonEdge = {
      from: cf,
      to: ct,
      kind: escapeMermaidLabel(edge.kind ?? ''),
      dir: direction,
    }
    // JSON encoding, not a NUL-joined key: IDs/kinds may contain
    // NULs, and joined keys could collide across field boundaries.
    const key = JSON.stringify([canon.from, canon.to, canon.kind, canon.dir])
    if (seen.has(key)) continue
    seen.add(key)
    edges.push(canon)
  }
  edges.sort((a, b) => {
    const byFrom = compareIds(a.from, b.from)
    if (byFrom !== 0) return byFrom
    const byTo = compareIds(a.to, b.to)
    if (byTo !== 0) return byTo
    const byKind = compareIds(a.kind, b.kind)
    if (byKind !== 0) return byKind
    return compareIds(a.dir, b.dir)
  })

  let out = 'graph TD\n'
  for (const node of nodes) {
    const label = isBlankGoTrimSpace(node.label) ? node.id : node.label
    out += `  ${alias.get(node.id)}["${escapeMermaidLabel(label)}"]\n`
  }
  for (const edge of edges) {
    const arrow = edge.dir === MERMAID_DIRECTION_DIRECTED ? ' -->' : ' ---'
    const label = isBlankGoTrimSpace(edge.kind) ? '' : `|"${edge.kind}"|`
    out += `  ${alias.get(edge.from)}${arrow}${label} ${alias.get(edge.to)}\n`
  }
  return out
}

/** Structural slider shape (mirrors the explorer store's SliderPosition). */
export interface RelationshipSliderPosition {
  sceneId?: string | null
  chapter?: number | null
  index?: number | null
}

export interface RelationshipGraphInput {
  /** Scoped visible cast, in cast order. Only these IDs can appear. */
  characters: readonly { id: string; name: string }[]
  /** Scoped transitions (already through-filtered by the caller). */
  transitions?: readonly RelationTransition[]
  /** Pre-folded edges, used only when no transitions are supplied. */
  edges?: readonly RelationEdge[]
  scenes?: readonly RelationSceneRef[]
  slider?: RelationshipSliderPosition | null
}

export interface RelationshipGraphResult {
  graph: MermaidGraph
  visibleIds: string[]
  nodeCount: number
  edgeCount: number
  /** Advisory warning when above the small-graph thresholds. */
  warning: string
  /** Exported text, or null when the export was refused. */
  text: string | null
  /** Refusal message when `text` is null. */
  error: string | null
}

/**
 * Build the exportable graph from the currently visible relationship
 * picture: the scoped visible cast plus the edges folded at the
 * current slider position over the scoped transitions (the same
 * fold `Relationships.svelte` renders). With no slider (or a null
 * one) the latest fold is used, matching the relationships panel's
 * default. Pre-folded edges are validated against the visible cast
 * and scene set first, so a hidden endpoint is dropped here; the
 * pure `exportMermaid` core refuses one outright.
 */
export function buildRelationshipGraph(input: RelationshipGraphInput): RelationshipGraphResult {
  const characters = input.characters ?? []
  const transitions = input.transitions ?? []
  const scenes = input.scenes ?? []

  const nodes: MermaidNode[] = []
  const nodeIds = new Set<string>()
  for (const character of characters) {
    if (!character?.id || nodeIds.has(character.id)) continue
    nodeIds.add(character.id)
    nodes.push({ id: character.id, label: character.name ?? '' })
  }
  const visibleIds = [...nodeIds]

  // Slider points mirror Relationships.svelte exactly: scene points
  // when scenes exist, otherwise one point per transition chapter.
  const points = scenes.length
    ? sortedRelationScenes(scenes).map((scene) => ({
        sceneId: scene.id as string | undefined,
        chapter: scene.chapter ?? scene.start_chapter,
      }))
    : [...new Set(normalizeTransitions(transitions).map((t) => t.chapter))]
        .sort((a, b) => a - b)
        .map((chapter) => ({ sceneId: undefined as string | undefined, chapter }))
  const maxIndex = points.length

  let controlledIndex: number | null = null
  const slider = input.slider
  if (slider) {
    if (slider.index !== null && slider.index !== undefined) {
      controlledIndex = slider.index
    } else if (slider.sceneId) {
      const at = points.findIndex((p) => p.sceneId === slider.sceneId)
      controlledIndex = at >= 0 ? at + 1 : null
    } else if (slider.chapter !== null && slider.chapter !== undefined) {
      const chapter = slider.chapter
      controlledIndex = points.filter((p) => (p.chapter ?? 0) <= chapter).length
    }
  }
  const sliderIndex = Math.min(maxIndex, Math.max(0, controlledIndex ?? maxIndex))
  const currentPoint = sliderIndex > 0 ? points[sliderIndex - 1] : undefined

  const cleanTransitions = normalizeTransitions(transitions)
  const edgesOnly = cleanTransitions.length === 0 && (input.edges?.length ?? 0) > 0
  let visibleEdges: RelationEdge[] = []
  if (edgesOnly) {
    visibleEdges = validFoldEdges(input.edges ?? [], {
      characterIds: visibleIds,
      scenes: scenes.length ? scenes : undefined,
    })
  } else if (sliderIndex > 0 && cleanTransitions.length > 0) {
    visibleEdges = foldRelations(cleanTransitions, {
      sceneId: currentPoint?.sceneId ?? null,
      chapter: currentPoint?.sceneId ? null : (currentPoint?.chapter ?? null),
      scenes: scenes.length ? scenes : undefined,
      characterIds: visibleIds,
    })
  }

  const graph: MermaidGraph = {
    nodes,
    edges: visibleEdges.map((edge) => ({
      from: edge.from_character_id,
      to: edge.to_character_id,
      kind: edge.kind,
      direction: edge.direction,
      chapter: edge.chapter,
    })),
  }
  const warning = graphSizeWarning(graph.nodes.length, graph.edges.length)
  try {
    const text = exportMermaid(graph, visibleIds)
    return { graph, visibleIds, nodeCount: graph.nodes.length, edgeCount: graph.edges.length, warning, text, error: null }
  } catch (error) {
    if (error instanceof MermaidExportError) {
      return {
        graph,
        visibleIds,
        nodeCount: graph.nodes.length,
        edgeCount: graph.edges.length,
        warning,
        text: null,
        error: error.message,
      }
    }
    throw error
  }
}
