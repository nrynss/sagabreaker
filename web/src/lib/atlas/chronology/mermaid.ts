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
 * - node aliases come from stable IDs via an injective escaping
 *   (`mermaidNodeId`), never from labels;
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

/**
 * Map a stable ID to a Mermaid-safe alias, mirroring Go `NodeID`:
 * alphanumerics pass through, "_" doubles, every other UTF-8 byte
 * becomes "_" + two lowercase hex digits. Injective.
 */
export function mermaidNodeId(id: string): string {
  let out = 'n_'
  const hex = '0123456789abcdef'
  for (const byte of encoder.encode(id)) {
    if (
      (byte >= 0x41 && byte <= 0x5a) ||
      (byte >= 0x61 && byte <= 0x7a) ||
      (byte >= 0x30 && byte <= 0x39)
    ) {
      out += String.fromCharCode(byte)
    } else if (byte === 0x5f) {
      out += '__'
    } else {
      out += '_' + hex[byte >> 4] + hex[byte & 0x0f]
    }
  }
  return out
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
  const nodes: MermaidNode[] = []
  for (const node of nodesIn) {
    const id = node?.id ?? ''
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
    alias.set(id, mermaidNodeId(id))
    nodes.push({ id, label: node.label ?? '' })
  }
  nodes.sort((a, b) => compareIds(a.id, b.id))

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
