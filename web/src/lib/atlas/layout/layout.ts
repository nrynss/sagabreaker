import { createAxis, zoomAxis, type Axis } from '@nrynss/chaaya/timeline'

/**
 * Pure, deterministic storyline layout.
 *
 * Input scenes are in telling order (an explicit `ordinal` wins when
 * present). Only participants whose role is exactly `present` create a
 * point, a lane segment or a scene group; `mention`, `recollection`
 * and any unknown role never join a scene, even though they stay in
 * the raw input.
 *
 * Selection: characters with at least one present appearance are
 * ranked by scene presence count (descending), then API cast order
 * (the order of the `characters` array), then character ID. The
 * top `maxVisible` (default 16, clamped to 1..20) start visible;
 * pinned present characters are always visible, even beyond that
 * cap. Pinning a zero-presence (mention-only) character never
 * creates a lane: they have no scene to join.
 *
 * Minor band: a visible lane is `minor` when it ranks below the first
 * `majorKeep` (default 8) present characters by importance, unless it
 * is pinned. The cut is relative on purpose: "few scenes" means little
 * next to the rest of the cast, and an absolute scene count means very
 * different things in a six-scene story and a 117-chapter novel.
 * Pinning always lifts a character out of the band, because the reader
 * asked for that line by name. The band is a display grouping only:
 * every visible lane keeps its points and its selectable list entry.
 *
 * Ordering: each scene is seeded in cast order (cast index, then
 * character ID) restricted to its visible present participants, so
 * permuting a scene's participant array cannot change the layout.
 * The cast array's own order is semantic API input and does affect
 * ranking. Because every seed order is a subsequence of one global
 * cast order (scene-only characters are appended to that order by
 * ID in `collectCandidates`), cast seeding already guarantees zero
 * adjacent crossings (`seedCrossings` is 0 by construction). The
 * forward/backward barycentre sweeps below are therefore a
 * defensive refinement only — provably identity under the current
 * seeding, retained so ordering stays crossing-reducing if seeding
 * ever becomes non-global. Ties break by prior rank, then character
 * ID. A fixed number of sweep cycles runs, so the same input
 * always yields byte-identical geometry.
 */

export const DEFAULT_MAX_VISIBLE = 16
export const MAX_VISIBLE_LIMIT = 20
// Lanes ranked below the first DEFAULT_MAJOR_KEEP present characters
// join the minor band (unless pinned). See the header comment.
export const DEFAULT_MAJOR_KEEP = 8

export interface LayoutParticipantInput {
  character_id: string
  character_name?: string
  role: string
}

export interface LayoutSceneInput {
  id: string
  ordinal?: number
  chapter?: number
  start_chapter?: number
  location?: string
  participants: readonly LayoutParticipantInput[]
}

export interface LayoutCharacterInput {
  id: string
  name: string
}

export interface LayoutInput {
  characters: readonly LayoutCharacterInput[]
  scenes: readonly LayoutSceneInput[]
}

export interface LayoutOptions {
  maxVisible?: number
  pinned?: readonly string[]
  sweeps?: number
  /** Present characters kept out of the minor band, best first. */
  majorKeep?: number
}

export interface RankedCharacter {
  characterId: string
  name: string
  castOrder: number
  presenceCount: number
  firstSceneIndex: number | null
}

export interface SelectableCharacter extends RankedCharacter {
  visible: boolean
  pinned: boolean
}

export interface LayoutPoint {
  characterId: string
  sceneId: string
  sceneIndex: number
  unit: number
  rank: number
}

export interface LayoutLane {
  characterId: string
  name: string
  castOrder: number
  presenceCount: number
  pinned: boolean
  importanceRank: number
  /** Grouped into the muted band (see the header comment). */
  minor: boolean
  points: LayoutPoint[]
}

export interface LayoutScene {
  id: string
  index: number
  unit: number
  ordinal: number
  chapter?: number
  location?: string
  presentAllIds: string[]
  presentVisibleIds: string[]
}

export interface LayoutGroup {
  id: string
  sceneId: string
  sceneIndex: number
  unit: number
  chapter?: number
  location?: string
  characterIds: string[]
}

export interface StorylineLayout {
  scenes: LayoutScene[]
  lanes: LayoutLane[]
  groups: LayoutGroup[]
  orders: string[][]
  seedOrders: string[][]
  selectableCharacters: SelectableCharacter[]
  presentCharacterCount: number
  hiddenCharacterIds: string[]
  // Crossings in the cast-seeded orders; 0 by construction (see header).
  seedCrossings: number
  crossings: number
  maxGroupSize: number
}

/** Present participants of one scene, de-duplicated, in input order. */
export function presentCharacterIds(scene: LayoutSceneInput): string[] {
  const seen = new Set<string>()
  const ids: string[] = []
  for (const participant of scene?.participants ?? []) {
    // Defensive: malformed payloads may carry null/non-object entries
    // or entries with a missing role. They simply never join a scene.
    if (!participant || typeof participant !== 'object') continue
    if (participant.role !== 'present' || !participant.character_id) continue
    if (seen.has(participant.character_id)) continue
    seen.add(participant.character_id)
    ids.push(participant.character_id)
  }
  return ids
}

function sortedScenes(scenes: readonly LayoutSceneInput[]): LayoutSceneInput[] {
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

interface Candidate {
  id: string
  name: string
  castOrder: number
  presenceCount: number
  firstSceneIndex: number | null
}

function collectCandidates(input: LayoutInput, scenes: LayoutSceneInput[]): Map<string, Candidate> {
  const candidates = new Map<string, Candidate>()
  ;(input.characters ?? []).forEach((character, index) => {
    if (!character || typeof character !== 'object' || !character.id || candidates.has(character.id)) return
    candidates.set(character.id, {
      id: character.id,
      name: character.name || character.id,
      castOrder: index,
      presenceCount: 0,
      firstSceneIndex: null,
    })
  })

  const unknownNames = new Map<string, Set<string>>()
  scenes.forEach((scene, sceneIndex) => {
    for (const id of presentCharacterIds(scene)) {
      const known = candidates.get(id)
      if (known) {
        known.presenceCount += 1
        known.firstSceneIndex ??= sceneIndex
      } else {
        let names = unknownNames.get(id)
        if (!names) unknownNames.set(id, (names = new Set()))
        const named = (scene.participants ?? []).find(
          (p) => p && p.character_id === id && p.role === 'present' && p.character_name,
        )?.character_name
        if (named) names.add(named)
      }
    }
  })

  // Characters seen only in scenes slot after the API cast, in ID
  // order, so participant order can never change their rank.
  const unknownIds = [...unknownNames.keys()].sort()
  const unknownBase = candidates.size
  unknownIds.forEach((id, offset) => {
    let presenceCount = 0
    let firstSceneIndex: number | null = null
    scenes.forEach((scene, sceneIndex) => {
      if (presentCharacterIds(scene).includes(id)) {
        presenceCount += 1
        firstSceneIndex ??= sceneIndex
      }
    })
    const names = [...(unknownNames.get(id) ?? [])].sort()
    candidates.set(id, {
      id,
      name: names[0] ?? id,
      castOrder: unknownBase + offset,
      presenceCount,
      firstSceneIndex,
    })
  })
  return candidates
}

function byImportance(a: Candidate, b: Candidate): number {
  if (a.presenceCount !== b.presenceCount) return b.presenceCount - a.presenceCount
  if (a.castOrder !== b.castOrder) return a.castOrder - b.castOrder
  return a.id < b.id ? -1 : a.id > b.id ? 1 : 0
}

function byCastOrder(a: Candidate, b: Candidate): number {
  if (a.castOrder !== b.castOrder) return a.castOrder - b.castOrder
  return a.id < b.id ? -1 : a.id > b.id ? 1 : 0
}

/** All characters taking part in layout, important ones first. */
export function rankCharacters(input: LayoutInput): RankedCharacter[] {
  const scenes = sortedScenes(input.scenes)
  const candidates = collectCandidates(input, scenes)
  const present = [...candidates.values()].filter((c) => c.presenceCount > 0).sort(byImportance)
  const absent = [...candidates.values()].filter((c) => c.presenceCount === 0).sort(byCastOrder)
  return [...present, ...absent].map((c) => ({
    characterId: c.id,
    name: c.name,
    castOrder: c.castOrder,
    presenceCount: c.presenceCount,
    firstSceneIndex: c.firstSceneIndex,
  }))
}

/** Adjacent crossings: co-present pairs whose relative order flips. */
export function countCrossings(orders: readonly (readonly string[])[]): number {
  let crossings = 0
  for (let i = 1; i < orders.length; i++) {
    const prev = new Map(orders[i - 1].map((id, rank) => [id, rank] as const))
    const current = orders[i]
    for (let a = 0; a < current.length; a++) {
      const pa = prev.get(current[a])
      if (pa === undefined) continue
      for (let b = a + 1; b < current.length; b++) {
        const pb = prev.get(current[b])
        if (pb !== undefined && pa > pb) crossings += 1
      }
    }
  }
  return crossings
}

function reorderByNeighbour(current: string[], reference: readonly string[]): string[] {
  const refPos = new Map(reference.map((id, rank) => [id, rank] as const))
  const ownPos = new Map(current.map((id, rank) => [id, rank] as const))
  // People also present in the neighbour scene anchor the new order,
  // sorted by their neighbour rank (ties: prior rank here, then ID).
  const anchored = current
    .filter((id) => refPos.has(id))
    .sort((a, b) => {
      const byRef = (refPos.get(a) as number) - (refPos.get(b) as number)
      if (byRef !== 0) return byRef
      const byPrior = (ownPos.get(a) as number) - (ownPos.get(b) as number)
      if (byPrior !== 0) return byPrior
      return a < b ? -1 : a > b ? 1 : 0
    })
  const result = [...anchored]
  // Newcomers keep their seeded place relative to the anchored people:
  // after the preceding person in this scene, else before the next.
  for (const id of current) {
    if (refPos.has(id)) continue
    const at = ownPos.get(id) as number
    let insertAt = -1
    for (let i = at - 1; i >= 0; i--) {
      const placed = result.indexOf(current[i])
      if (placed >= 0) insertAt = Math.max(insertAt, placed + 1)
    }
    if (insertAt < 0) {
      for (let i = at + 1; i < current.length; i++) {
        const placed = result.indexOf(current[i])
        if (placed >= 0) insertAt = insertAt < 0 ? placed : Math.min(insertAt, placed)
      }
    }
    if (insertAt < 0) result.push(id)
    else result.splice(insertAt, 0, id)
  }
  return result
}

function clampMaxVisible(value: number | undefined): number {
  if (value === undefined || !Number.isFinite(value)) return DEFAULT_MAX_VISIBLE
  return Math.min(MAX_VISIBLE_LIMIT, Math.max(1, Math.floor(value)))
}

function clampMajorKeep(value: number | undefined): number {
  if (value === undefined || !Number.isFinite(value)) return DEFAULT_MAJOR_KEEP
  return Math.max(1, Math.floor(value))
}

/** Compute the full deterministic storyline geometry for one input. */
export function computeStorylineLayout(input: LayoutInput, options: LayoutOptions = {}): StorylineLayout {
  const scenes = sortedScenes(input.scenes)
  const candidates = collectCandidates(input, scenes)
  const eligible = [...candidates.values()].filter((c) => c.presenceCount > 0).sort(byImportance)
  // Only present characters can be pinned into a lane. A pinned
  // zero-presence character is ignored entirely — no lane, not
  // selectable, and never counted in the shown numerator.
  const eligibleIds = new Set(eligible.map((c) => c.id))
  const pinnedIds = new Set((options.pinned ?? []).filter((id) => eligibleIds.has(id)))
  const cap = clampMaxVisible(options.maxVisible)
  const majorKeep = clampMajorKeep(options.majorKeep)

  const visibleIds = new Set<string>()
  for (const candidate of eligible.slice(0, cap)) visibleIds.add(candidate.id)
  for (const id of pinnedIds) visibleIds.add(id)

  const importanceRank = new Map(eligible.map((c, rank) => [c.id, rank] as const))

  const lanesOrdered = eligible.filter((c) => visibleIds.has(c.id))
  const hiddenCharacterIds = eligible.filter((c) => !visibleIds.has(c.id)).map((c) => c.id)

  const selectableCharacters: SelectableCharacter[] = eligible.map((c) => ({
    ...ranked(c),
    visible: visibleIds.has(c.id),
    pinned: pinnedIds.has(c.id),
  }))

  const rawPresent = scenes.map(presentCharacterIds)
  // Seed each scene in cast order, never raw participant order, so a
  // participant permutation cannot change any geometry downstream.
  const seedOrders = rawPresent.map((ids) =>
    ids
      .filter((id) => visibleIds.has(id))
      .sort((a, b) => byCastOrder(candidate(a), candidate(b))),
  )
  const orders = seedOrders.map((ids) => [...ids])

  const sweeps = options.sweeps === undefined || !Number.isFinite(options.sweeps)
    ? 2
    : Math.max(0, Math.floor(options.sweeps))
  for (let cycle = 0; cycle < sweeps; cycle++) {
    for (let i = 1; i < orders.length; i++) orders[i] = reorderByNeighbour(orders[i], orders[i - 1])
    for (let i = orders.length - 2; i >= 0; i--) orders[i] = reorderByNeighbour(orders[i], orders[i + 1])
  }

  const layoutScenes: LayoutScene[] = scenes.map((scene, index) => ({
    id: scene.id,
    index,
    unit: index,
    ordinal: scene.ordinal ?? index,
    chapter: scene.chapter ?? scene.start_chapter,
    location: scene.location,
    presentAllIds: [...rawPresent[index]].sort((a, b) => byCastOrder(candidate(a), candidate(b))),
    presentVisibleIds: [...orders[index]],
  }))

  function candidate(id: string): Candidate {
    // Every present id was collected above, so this always resolves.
    return candidates.get(id) as Candidate
  }

  const lanes: LayoutLane[] = lanesOrdered.map((c) => {
    const points: LayoutPoint[] = []
    orders.forEach((order, sceneIndex) => {
      const rank = order.indexOf(c.id)
      if (rank >= 0)
        points.push({ characterId: c.id, sceneId: scenes[sceneIndex].id, sceneIndex, unit: sceneIndex, rank })
    })
    const rank = importanceRank.get(c.id) ?? eligible.length
    return {
      characterId: c.id,
      name: c.name,
      castOrder: c.castOrder,
      presenceCount: c.presenceCount,
      pinned: pinnedIds.has(c.id),
      importanceRank: rank,
      minor: !pinnedIds.has(c.id) && rank >= majorKeep,
      points,
    }
  })

  const groups: LayoutGroup[] = scenes.map((scene, index) => ({
    id: scene.id,
    sceneId: scene.id,
    sceneIndex: index,
    unit: index,
    chapter: scene.chapter ?? scene.start_chapter,
    location: scene.location,
    characterIds: [...orders[index]],
  }))

  return {
    scenes: layoutScenes,
    lanes,
    groups,
    orders,
    seedOrders,
    selectableCharacters,
    presentCharacterCount: eligible.length,
    hiddenCharacterIds,
    seedCrossings: countCrossings(seedOrders),
    crossings: countCrossings(orders),
    maxGroupSize: orders.reduce((max, order) => Math.max(max, order.length), 0),
  }
}

function ranked(c: Candidate): RankedCharacter {
  return {
    characterId: c.id,
    name: c.name,
    castOrder: c.castOrder,
    presenceCount: c.presenceCount,
    firstSceneIndex: c.firstSceneIndex,
  }
}

/**
 * Map a telling chapter onto scene units, interpolating between the
 * dated scenes around it and clamping to the first/last dated scene.
 */
export function chapterToUnit(
  chapter: number,
  scenes: readonly { unit: number; chapter?: number; start_chapter?: number }[],
): number | undefined {
  const dated = scenes
    .map((s) => ({ unit: s.unit, chapter: s.chapter ?? s.start_chapter }))
    .filter((s): s is { unit: number; chapter: number } => s.chapter !== undefined)
    .sort((a, b) => a.unit - b.unit)
  if (dated.length === 0) return undefined
  if (chapter <= dated[0].chapter) return dated[0].unit
  const last = dated[dated.length - 1]
  if (chapter >= last.chapter) return last.unit
  for (let i = 1; i < dated.length; i++) {
    const next = dated[i]
    if (chapter <= next.chapter) {
      const prev = dated[i - 1]
      if (next.chapter === prev.chapter) return prev.unit
      const fraction = (chapter - prev.chapter) / (next.chapter - prev.chapter)
      return prev.unit + fraction * (next.unit - prev.unit)
    }
  }
  return last.unit
}

export const DEFAULT_PLOT_WIDTH = 520

function safeSceneCount(sceneCount: number): number {
  return Number.isFinite(sceneCount) && sceneCount > 0 ? Math.max(1, Math.floor(sceneCount)) : 1
}

function safePlotWidth(plotWidth: number): number {
  return Number.isFinite(plotWidth) && plotWidth > 0 ? plotWidth : DEFAULT_PLOT_WIDTH
}

/** An axis fitting every scene unit into `plotWidth` pixels. Invalid
 * counts/widths fall back to safe defaults instead of throwing. */
export function fitAxis(sceneCount: number, plotWidth: number): Axis {
  const count = safeSceneCount(sceneCount)
  const width = safePlotWidth(plotWidth)
  return createAxis(width / count, -0.5)
}

/**
 * Zoom about an anchor unit, clamped so the density stays between
 * the fit density and ten times it. The anchor unit keeps its pixel
 * (see `zoomAxis`) except at the fit clamp: zooming out to (or past)
 * the fit density returns the fit axis itself, recentering the
 * viewport so every scene is visible again instead of stranding it
 * around the anchor. On zoom-out above the fit density the origin
 * is additionally clamped into [-0.5, count - 1], so the last
 * scene unit always stays at or right of the left edge. A non-finite
 * anchor (or an invalid factor/axis) leaves the axis unchanged.
 */
export function zoomAxisClamped(
  axis: Axis,
  factor: number,
  anchor: number,
  plotWidth: number,
  sceneCount: number,
): Axis {
  if (!Number.isFinite(factor) || factor <= 0) return axis
  if (!Number.isFinite(anchor)) return axis
  if (
    !axis ||
    !Number.isFinite(axis.pixelsPerUnit) ||
    axis.pixelsPerUnit <= 0 ||
    !Number.isFinite(axis.origin)
  )
    return fitAxis(sceneCount, plotWidth)
  const count = safeSceneCount(sceneCount)
  const fit = fitAxis(count, plotWidth)
  const minDensity = fit.pixelsPerUnit
  const maxDensity = fit.pixelsPerUnit * 10
  const clamped = Math.min(maxDensity, Math.max(minDensity, axis.pixelsPerUnit * factor))
  if (clamped <= minDensity) return fit
  const effective = clamped / axis.pixelsPerUnit
  if (effective === 1) return axis
  const zoomed = zoomAxis(axis, effective, anchor)
  if (factor < 1) {
    const origin = Math.min(Math.max(zoomed.origin, -0.5), count - 1)
    if (origin !== zoomed.origin) return createAxis(zoomed.pixelsPerUnit, origin)
  }
  return zoomed
}
