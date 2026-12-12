import type { AtlasPassage } from '../storyline/api'

/**
 * Client-side mirror of the server relationship fold
 * (`internal/store/scenes.go` FoldRelations + RelationsAsOfScene /
 * RelationsAsOfChapter). Transitions are folded in telling order;
 * a `none` transition deletes its pair's edge, any other kind
 * replaces it. Scrubbing the slider backwards therefore restores
 * the earlier edge (or removes the later one) because the fold is
 * recomputed from the included prefix — never by mutating state.
 *
 * Edge keys: directed edges are ordered pairs, mutual edges are
 * unordered pairs. Mentor/subordinate are directed in the atlas
 * vocabulary; every asserted mutual kind may arrive from either
 * endpoint and folds onto the same edge.
 */

export interface RelationTransition {
  id?: string
  ordinal?: number
  from_character_id: string
  from_name?: string
  to_character_id: string
  to_name?: string
  kind: string
  direction: string
  scene_id?: string
  chapter: number
  quote?: string
  evidence_id?: string
  passage?: AtlasPassage
}

export interface RelationEdge {
  from_character_id: string
  from_name?: string
  to_character_id: string
  to_name?: string
  kind: string
  direction: string
  scene_id?: string
  chapter: number
  transition_id?: string
  evidence_id?: string
  quote?: string
  passage?: AtlasPassage
}

export interface RelationSceneRef {
  id: string
  ordinal?: number
  chapter?: number
  start_chapter?: number
  /** Explicit original offsets (mirror of scene start/end passages on AtlasScene). */
  start_offset?: number
  end_offset?: number
  start_passage?: { original?: { Start: number; End: number } }
  end_passage?: { original?: { Start: number; End: number } }
}

/** Scene start offset from its start passage (or explicit start_offset); undefined when unknown. */
export function sceneStartOffset(scene: RelationSceneRef | undefined): number | undefined {
  if (!scene) return undefined
  if (typeof scene.start_offset === 'number') return scene.start_offset
  return scene.start_passage?.original?.Start
}

/** Scene end offset (exclusive) from its end passage (or explicit end_offset). */
export function sceneEndOffset(scene: RelationSceneRef | undefined): number | undefined {
  if (!scene) return undefined
  if (typeof scene.end_offset === 'number') return scene.end_offset
  return scene.end_passage?.original?.End
}

/** Scenes in telling order: explicit ordinal wins, then ID (mirrors layout sorting). */
export function sortedRelationScenes(scenes: readonly RelationSceneRef[]): RelationSceneRef[] {
  return scenes
    .map((scene, index) => ({ scene, index }))
    .sort((a, b) => {
      const ao = a.scene.ordinal ?? a.index
      const bo = b.scene.ordinal ?? b.index
      if (ao !== bo) return ao - bo
      return a.scene.id < b.scene.id ? -1 : a.scene.id > b.scene.id ? 1 : a.index - b.index
    })
    .map(({ scene }) => scene)
}

const KINDS = new Set([
  'ally',
  'enemy',
  'kin',
  'romantic',
  'rival',
  'mentor',
  'subordinate',
  'estranged',
  'none',
])

/** Mirror of Go `ValidRelationKindDirection`: mentor/subordinate are directed-only, other asserted kinds mutual-only, `none` may close either form. */
export function isValidKindDirection(kind: string, direction: string): boolean {
  if (!KINDS.has(kind)) return false
  if (direction === 'mutual') return kind !== 'mentor' && kind !== 'subordinate'
  if (direction === 'directed') return kind === 'mentor' || kind === 'subordinate' || kind === 'none'
  return false
}

export function isValidTransition(t: RelationTransition | null | undefined): t is RelationTransition {
  return (
    !!t &&
    typeof t === 'object' &&
    typeof t.from_character_id === 'string' &&
    !!t.from_character_id &&
    typeof t.to_character_id === 'string' &&
    !!t.to_character_id &&
    t.from_character_id !== t.to_character_id &&
    isValidKindDirection(t.kind, t.direction) &&
    Number.isFinite(t.chapter)
  )
}

export function isValidEdge(e: RelationEdge | null | undefined): e is RelationEdge {
  return (
    !!e &&
    typeof e === 'object' &&
    typeof e.from_character_id === 'string' &&
    !!e.from_character_id &&
    typeof e.to_character_id === 'string' &&
    !!e.to_character_id &&
    e.from_character_id !== e.to_character_id &&
    isValidKindDirection(e.kind, e.direction) &&
    Number.isFinite(e.chapter)
  )
}

export interface FoldValidity {
  /** When provided, transitions/edges referencing cast outside this set are dropped. */
  characterIds?: ReadonlySet<string> | readonly string[]
  /** When provided (even empty), transitions/edges whose scene_id is not in it are dropped. */
  scenes?: readonly RelationSceneRef[]
}

function toIdSet(ids: ReadonlySet<string> | readonly string[] | undefined): Set<string> | undefined {
  return ids ? new Set(ids) : undefined
}

/**
 * Mirror of Go `validFoldTransitions`: drop invalid kind/direction
 * pairings, dangling scene references (when a scene set is supplied)
 * and endpoints outside the supplied cast set. Dropping a corrupt
 * latest transition restores the earlier edge it would have replaced.
 */
export function validFoldTransitions(
  transitions: readonly RelationTransition[],
  validity: FoldValidity = {},
): RelationTransition[] {
  const cast = toIdSet(validity.characterIds)
  const sceneIds = validity.scenes ? new Set(validity.scenes.map((s) => s.id)) : undefined
  return transitions.filter(
    (t) =>
      isValidTransition(t) &&
      (!cast || (cast.has(t.from_character_id) && cast.has(t.to_character_id))) &&
      (!sceneIds || !t.scene_id || sceneIds.has(t.scene_id)),
  )
}

/** Same validity rules for pre-folded edges (edges-only callers). */
export function validFoldEdges(
  edges: readonly RelationEdge[],
  validity: FoldValidity = {},
): RelationEdge[] {
  const cast = toIdSet(validity.characterIds)
  const sceneIds = validity.scenes ? new Set(validity.scenes.map((s) => s.id)) : undefined
  return edges.filter(
    (e) =>
      isValidEdge(e) &&
      e.kind !== 'none' &&
      (!cast || (cast.has(e.from_character_id) && cast.has(e.to_character_id))) &&
      (!sceneIds || !e.scene_id || sceneIds.has(e.scene_id)),
  )
}

export function normalizeTransitions(raw: unknown): RelationTransition[] {
  if (!Array.isArray(raw)) return []
  return raw.filter(isValidTransition)
}

/** Directed edges keep endpoint order; mutual edges are normalised by ID. */
export function relationEdgeKey(
  fromId: string,
  toId: string,
  direction: string,
): string {
  if (direction === 'directed') return `d\u0000${fromId}\u0000${toId}`
  const [a, b] = toId < fromId ? [toId, fromId] : [fromId, toId]
  return `m\u0000${a}\u0000${b}`
}

/** Mirror of Go `relationEffectiveStart`: scene-linked transitions take their scene's start offset, scene-less ones their evidence passage start. */
export function transitionEffectiveStart(
  t: RelationTransition,
  sceneById: ReadonlyMap<string, RelationSceneRef>,
): number {
  if (t.scene_id) {
    const start = sceneStartOffset(sceneById.get(t.scene_id))
    if (start !== undefined) return start
  }
  return t.passage?.original?.Start ?? 0
}

function transitionOrder(
  a: RelationTransition,
  b: RelationTransition,
  sceneById: ReadonlyMap<string, RelationSceneRef>,
  sceneIndex: Map<string, number>,
): number {
  if (a.chapter !== b.chapter) return a.chapter - b.chapter
  const ea = transitionEffectiveStart(a, sceneById)
  const eb = transitionEffectiveStart(b, sceneById)
  if (ea !== eb) return ea - eb
  // Equal effective starts (e.g. two transitions in one scene, or
  // offsets unknown): fall back to scene order, then passage order.
  const sa = a.scene_id ? (sceneIndex.get(a.scene_id) ?? Number.MAX_SAFE_INTEGER) : -1
  const sb = b.scene_id ? (sceneIndex.get(b.scene_id) ?? Number.MAX_SAFE_INTEGER) : -1
  if (sa !== sb) return sa - sb
  const an = a.passage?.original?.Start ?? 0
  const bn = b.passage?.original?.Start ?? 0
  if (an !== bn) return an - bn
  const ao = a.ordinal ?? 0
  const bo = b.ordinal ?? 0
  if (ao !== bo) return ao - bo
  return (a.id ?? '') < (b.id ?? '') ? -1 : (a.id ?? '') > (b.id ?? '') ? 1 : 0
}

export interface FoldCutoff extends FoldValidity {
  /** Fold transitions effective in or before this chapter. */
  chapter?: number | null
  /** Fold transitions effective in or before this scene (needs `scenes` for scene-less ordering). */
  sceneId?: string | null
}

function includedByScene(
  t: RelationTransition,
  cutoffScene: RelationSceneRef | undefined,
  cutoffSceneIndex: number,
  sceneById: ReadonlyMap<string, RelationSceneRef>,
  sceneIndex: Map<string, number>,
): boolean {
  if (t.scene_id) {
    const scene = sceneById.get(t.scene_id)
    if (!scene) return false
    const start = sceneStartOffset(scene)
    const cutoffStart = sceneStartOffset(cutoffScene)
    if (start !== undefined && cutoffStart !== undefined) return start <= cutoffStart
    const idx = sceneIndex.get(t.scene_id)
    return idx !== undefined && idx <= cutoffSceneIndex
  }
  // Scene-less transitions (mirror RelationsAsOfScene): included
  // when their evidence passage starts before the cutoff scene ends.
  // Without offsets, fall back to the evidence chapter.
  const end = sceneEndOffset(cutoffScene)
  if (t.passage && end !== undefined) return t.passage.original.Start < end
  if (end !== undefined) return false
  const cutoffChapter = cutoffScene?.chapter ?? cutoffScene?.start_chapter
  const chapter = t.passage?.chapter ?? t.chapter
  return cutoffChapter !== undefined ? chapter <= cutoffChapter : true
}

/** Fold transitions at a cutoff into the visible edges, in deterministic order. */
export function foldRelations(
  transitions: readonly RelationTransition[],
  cutoff: FoldCutoff = {},
): RelationEdge[] {
  const scenes = cutoff.scenes ? sortedRelationScenes(cutoff.scenes) : []
  const sceneById = new Map(scenes.map((s) => [s.id, s] as const))
  const sceneIndex = new Map(scenes.map((s, i) => [s.id, i] as const))
  const valid = validFoldTransitions(transitions, {
    characterIds: cutoff.characterIds,
    // Dangling-scene filtering only applies when a scene set was
    // actually supplied; chapter-only folds may omit scenes.
    scenes: cutoff.scenes,
  })
  let included = valid
  if (cutoff.sceneId) {
    const idx = sceneIndex.get(cutoff.sceneId)
    const cutoffScene = idx !== undefined ? scenes[idx] : undefined
    included = valid.filter((t) => includedByScene(t, cutoffScene, idx ?? -1, sceneById, sceneIndex))
    // An unknown scene folds nothing rather than guessing forward.
    if (idx === undefined && cutoff.scenes && cutoff.scenes.length > 0) included = []
  } else if (cutoff.chapter !== null && cutoff.chapter !== undefined) {
    const chapter = cutoff.chapter
    included = valid.filter(
      (t) => t.chapter <= chapter && (t.passage?.chapter ?? t.chapter) <= chapter,
    )
  }

  const ordered = [...included].sort((a, b) => transitionOrder(a, b, sceneById, sceneIndex))
  const state = new Map<string, RelationEdge>()
  for (const t of ordered) {
    const key = relationEdgeKey(t.from_character_id, t.to_character_id, t.direction)
    if (t.kind === 'none') {
      state.delete(key)
      continue
    }
    let from = t.from_character_id
    let to = t.to_character_id
    let fromName = t.from_name
    let toName = t.to_name
    if (t.direction !== 'directed' && to < from) {
      ;[from, to] = [to, from]
      ;[fromName, toName] = [toName, fromName]
    }
    state.set(key, {
      from_character_id: from,
      from_name: fromName,
      to_character_id: to,
      to_name: toName,
      kind: t.kind,
      direction: t.direction,
      scene_id: t.scene_id || undefined,
      chapter: t.chapter,
      transition_id: t.id,
      evidence_id: t.evidence_id,
      quote: t.quote ?? t.passage?.highlight,
      passage: t.passage,
    })
  }
  return [...state.values()].sort((a, b) => {
    if (a.from_character_id !== b.from_character_id)
      return a.from_character_id < b.from_character_id ? -1 : 1
    if (a.to_character_id !== b.to_character_id)
      return a.to_character_id < b.to_character_id ? -1 : 1
    if (a.kind !== b.kind) return a.kind < b.kind ? -1 : 1
    return (a.transition_id ?? '') < (b.transition_id ?? '') ? -1 : 1
  })
}

export function foldRelationsAsOfChapter(
  transitions: readonly RelationTransition[],
  chapter: number,
  validity: FoldValidity = {},
): RelationEdge[] {
  return foldRelations(transitions, { chapter, ...validity })
}

export function foldRelationsAsOfScene(
  transitions: readonly RelationTransition[],
  scenes: readonly RelationSceneRef[],
  sceneId: string,
  characterIds?: FoldValidity['characterIds'],
): RelationEdge[] {
  return foldRelations(transitions, { sceneId, scenes, characterIds })
}

/** Human label respecting direction: directed arrows read from→to, mutual kinds say so. */
export function describeEdge(
  edge: RelationEdge,
  names?: ReadonlyMap<string, string>,
): string {
  const from = edge.from_name ?? names?.get(edge.from_character_id) ?? edge.from_character_id
  const to = edge.to_name ?? names?.get(edge.to_character_id) ?? edge.to_character_id
  return edge.direction === 'directed'
    ? `${from} ${edge.kind} → ${to} · directed`
    : `${from} — ${edge.kind} · mutual — ${to}`
}
