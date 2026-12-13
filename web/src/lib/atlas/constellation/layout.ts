import {
  buildRelationshipGraph,
  type RelationshipGraphInput,
} from '../chronology/mermaid'
import type { MermaidEdge } from '../chronology/mermaid'

/**
 * Pure constellation graph + seeded layout (T7.4).
 *
 * Determinism contract: the same visible cast, scope key and seed
 * always produce byte-identical positions — no `Math.random`, no
 * wall clock, no input-order dependence (PRNG draws are assigned in
 * sorted-ID order). The seed is `hash(seed|scopeKey|sortedIds)`
 * (FNV-1a over UTF-8, then mulberry32), so changing scope re-seeds
 * the layout for the new cast instead of leaking old positions.
 *
 * Scope discipline: nodes come ONLY from the caller-supplied
 * visible cast and edges ONLY from the slider fold
 * (`buildRelationshipGraph`, the same fold the relationships panel
 * and Mermaid export render) — with `throughChapter` set, the
 * fold's inputs are first gated to chapters <= through, so no
 * edge past the telling limit can render at any slider position.
 * A hidden character can never appear because the fold validates
 * endpoints against the visible set, and names are taken from the
 * supplied cast entries alone.
 *
 * Narrative depth: a node's Z coordinate is its earliest telling
 * chapter mapped linearly to depth, plus a small seeded jitter so
 * same-chapter nodes do not coincide exactly. Later chapters sit
 * farther back. Earliest chapters derive ONLY from the cast's
 * `first_chapter` and from transitions that actually contributed
 * to the current folded edges (both endpoints visible, and not
 * beyond `throughChapter` when one is given) — a future transition
 * or a slider-0 fold can never pull a node to a hidden chapter.
 * Nodes with no known chapter sit at the neutral centroid depth
 * (mean of the known depths) instead of the front plane.
 *
 * Relation colours: the relationships view draws every edge in the
 * single `--accent` token and exports no shared per-kind palette,
 * so this module defines its own constants anchored to the
 * `style.css` tokens (teal `--teal`, gold `--gold`, rust `--rust`,
 * accent `--accent`, dim `--dim`). If the relationships view gains
 * per-kind colours, move this palette there and import it.
 */

export interface ConstellationCharacter {
  id: string
  name: string
  first_chapter?: number
}

export interface ConstellationNode {
  id: string
  name: string
  x: number
  y: number
  /** Narrative depth from the earliest telling chapter — see header. */
  z: number
  /** Earliest telling chapter used for depth (0 = unknown). */
  chapter: number
}

export interface ConstellationEdge {
  from: string
  to: string
  kind: string
  direction: string
  chapter: number
  /** CSS hex (`#rrggbb`) shared by the 3D lines, SVG fallback and legend. */
  color: string
}

export interface ConstellationGraph {
  /** Effective numeric seed after hashing seed + scope + sorted cast. */
  seed: number
  scopeKey: string
  nodes: ConstellationNode[]
  edges: ConstellationEdge[]
  centroid: [number, number, number]
  /** Max distance from centroid to any node (0 for an empty graph). */
  extent: number
  /** Stable signature of cast + edges + scope + seed input; rebuilds key on this. */
  key: string
}

export const RELATION_COLORS: Record<string, string> = {
  ally: '#37817d', // --teal
  enemy: '#ac472b', // --accent
  kin: '#bc9133', // --gold
  romantic: '#c25d37', // --rust
  rival: '#8a6d3b',
  mentor: '#5b7fa6',
  subordinate: '#7a7f8a',
  estranged: '#67685f', // --dim
}

export const DEFAULT_RELATION_COLOR = '#37817d'

export function colorForKind(kind: string): string {
  return RELATION_COLORS[kind] ?? DEFAULT_RELATION_COLOR
}

/** FNV-1a 32-bit hash over the UTF-8 bytes of `text`. */
export function hashString(text: string): number {
  let hash = 0x811c9dc5
  for (const byte of new TextEncoder().encode(text)) {
    hash ^= byte
    hash = Math.imul(hash, 0x01000193)
  }
  return hash >>> 0
}

/** mulberry32: small deterministic PRNG; same seed → same stream. */
export function mulberry32(seed: number): () => number {
  let state = seed >>> 0
  return () => {
    state = (state + 0x6d2b79f5) >>> 0
    let t = state
    t = Math.imul(t ^ (t >>> 15), t | 1)
    t ^= t + Math.imul(t ^ (t >>> 7), t | 61)
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296
  }
}

/**
 * Graph seed from the caller seed, scope key and sorted visible IDs.
 * Sorted IDs make the layout independent of cast input order.
 */
export function seedForGraph(
  seed: string | number,
  scopeKey: string,
  visibleIds: readonly string[],
): number {
  const sorted = [...new Set(visibleIds)].sort()
  return hashString(`${seed}|${scopeKey}|${sorted.join('\u0000')}`)
}

const round = (value: number) => Math.round(value * 10000) / 10000

const DEPTH_PER_CHAPTER = 4
const DISC_RADIUS = 10
const DEPTH_JITTER = 0.5

/**
 * Earliest telling chapters from `first_chapter` plus the folded
 * edges actually in the graph (their winning transitions), gated
 * by `throughChapter` (0 = no limit). Folded edges already have
 * both endpoints in the visible cast, so no hidden endpoint can
 * contribute a chapter.
 */
function earliestChapters(
  characters: readonly ConstellationCharacter[],
  foldedEdges: readonly MermaidEdge[],
  through: number,
): Map<string, number> {
  const earliest = new Map<string, number>()
  const note = (id: string, chapter: number | undefined) => {
    if (!id || chapter === undefined || !Number.isFinite(chapter) || chapter <= 0) return
    if (through > 0 && chapter > through) return
    const prev = earliest.get(id)
    if (prev === undefined || chapter < prev) earliest.set(id, chapter)
  }
  for (const c of characters) note(c.id, c.first_chapter)
  for (const edge of foldedEdges) {
    note(edge.from, edge.chapter)
    note(edge.to, edge.chapter)
  }
  return earliest
}

/** Dedupe cast entries by ID, first occurrence wins (mirrors buildRelationshipGraph). */
function dedupeCast(
  characters: readonly ConstellationCharacter[],
): ConstellationCharacter[] {
  const seen = new Set<string>()
  const out: ConstellationCharacter[] = []
  for (const c of characters) {
    if (!c?.id || seen.has(c.id)) continue
    seen.add(c.id)
    out.push(c)
  }
  return out
}

export interface ConstellationGraphInput extends RelationshipGraphInput {
  /** Scoped visible cast, optionally carrying first telling chapter. */
  characters: readonly ConstellationCharacter[]
  /** Caller seed (capture uses a fixed one); hashed with scope + cast. */
  seed?: string | number
  scopeKey?: string
  /**
   * Defensive telling limit: cast entries whose `first_chapter` is
   * beyond it are dropped before layout, and transitions/edges
   * beyond it are excluded from the fold itself — the effective
   * fold is (slider position AND chapter <= throughChapter).
   * 0/undefined = whole work, unchanged. Callers normally pass an
   * already-scoped cast; this mirrors the chronology view's gating.
   */
  throughChapter?: number
}

/**
 * Build the constellation graph from scoped atlas inputs. The fold
 * is `buildRelationshipGraph`'s (slider-aware, scope-validated);
 * positions/depth/colours are then derived deterministically.
 */
export function buildConstellationGraph(input: ConstellationGraphInput): ConstellationGraph {
  const scopeKey = input.scopeKey ?? ''
  const seedInput = input.seed ?? 'constellation'
  const through = input.throughChapter ?? 0
  const characters = dedupeCast(
    (input.characters ?? []).filter(
      (c) =>
        !!c?.id &&
        !(through > 0 && typeof c.first_chapter === 'number' && c.first_chapter > through),
    ),
  )
  const scenes = input.scenes ?? []
  // Gate the fold itself by the telling limit (not just node
  // chapters): transitions (and pre-folded edges) beyond
  // `through` never reach the fold, so no edge can render with a
  // chapter past the limit. Slider semantics are preserved on the
  // gated set — the effective fold is slider position AND
  // chapter <= through. Whole-work (through=0) passes inputs
  // through untouched.
  const withinThrough = <T extends { chapter?: number }>(items: readonly T[]): readonly T[] =>
    through > 0 ? items.filter((item) => !(item?.chapter !== undefined && item.chapter > through)) : items
  const transitions = withinThrough(input.transitions ?? [])
  const gatedEdges = withinThrough(input.edges ?? [])

  const folded = buildRelationshipGraph({ ...input, characters, transitions, edges: gatedEdges, scenes })
  const visibleIds = folded.visibleIds
  // First occurrence wins for duplicate IDs (the dedupe above
  // already guarantees it; keep the guard so this stays correct
  // if the cast source changes).
  const nameById = new Map<string, string>()
  for (const c of characters) {
    if (!nameById.has(c.id)) nameById.set(c.id, c.name ?? c.id)
  }
  const earliest = earliestChapters(characters, folded.graph.edges, through)

  const seed = seedForGraph(seedInput, scopeKey, visibleIds)
  const random = mulberry32(seed)
  const knownChapters = visibleIds
    .map((id) => earliest.get(id) ?? 0)
    .filter((ch) => ch > 0)
  const minChapter = knownChapters.length ? Math.min(...knownChapters) : 0
  const knownDepths = knownChapters.map((ch) => -(ch - minChapter) * DEPTH_PER_CHAPTER)
  // Unknown-chapter nodes sit at the neutral centroid depth, not
  // on the front plane with the earliest chapter.
  const neutralDepth = knownDepths.length
    ? knownDepths.reduce((s, d) => s + d, 0) / knownDepths.length
    : 0

  // PRNG draws in sorted-ID order: input cast order cannot change positions.
  const raw = new Map<string, { angle: number; radius: number; jitter: number }>()
  for (const id of [...visibleIds].sort()) {
    raw.set(id, {
      angle: random() * Math.PI * 2,
      radius: DISC_RADIUS * 0.85 * Math.sqrt(random()),
      jitter: (random() - 0.5) * 2 * DEPTH_JITTER,
    })
  }

  const nodes: ConstellationNode[] = visibleIds.map((id) => {
    const draw = raw.get(id)!
    const chapter = earliest.get(id) ?? 0
    const depth =
      chapter > 0 && minChapter > 0
        ? -(chapter - minChapter) * DEPTH_PER_CHAPTER
        : neutralDepth
    return {
      id,
      name: nameById.get(id) ?? id,
      x: round(Math.cos(draw.angle) * draw.radius),
      y: round(Math.sin(draw.angle) * draw.radius),
      z: round(depth + draw.jitter),
      chapter,
    }
  })

  const edges: ConstellationEdge[] = folded.graph.edges.map((edge) => ({
    from: edge.from,
    to: edge.to,
    kind: edge.kind,
    direction: edge.direction,
    // The folded edge's own (winning transition) chapter.
    chapter: edge.chapter ?? 0,
    color: colorForKind(edge.kind),
  }))

  const centroid: [number, number, number] =
    nodes.length === 0
      ? [0, 0, 0]
      : [
          round(nodes.reduce((s, n) => s + n.x, 0) / nodes.length),
          round(nodes.reduce((s, n) => s + n.y, 0) / nodes.length),
          round(nodes.reduce((s, n) => s + n.z, 0) / nodes.length),
        ]
  const extent =
    nodes.length === 0
      ? 0
      : round(
          Math.max(
            ...nodes.map(
              (n) =>
                Math.hypot(n.x - centroid[0], n.y - centroid[1], n.z - centroid[2]),
            ),
          ),
        )

  // Sorted copies: the signature is input-order invariant even
  // though `nodes` itself stays in cast order.
  const byId = (a: { id: string }, b: { id: string }) =>
    a.id < b.id ? -1 : a.id > b.id ? 1 : 0
  const key = JSON.stringify([
    String(seedInput),
    scopeKey,
    [...nodes].sort(byId).map((n) => [n.id, n.name, n.x, n.y, n.z, n.chapter]),
    edges.map((e) => [e.from, e.to, e.kind, e.direction, e.chapter]),
  ])

  return { seed, scopeKey, nodes, edges, centroid, extent, key }
}
