import type { AtlasBeat, StorylineData } from './api'

export interface VisibleBeat {
  beat: AtlasBeat
  depth: number
}

function byTellingOrder(a: AtlasBeat, b: AtlasBeat): number {
  const chapter = (a.chapter || 0) - (b.chapter || 0)
  if (chapter !== 0) return chapter
  return a.id < b.id ? -1 : a.id > b.id ? 1 : 0
}

/** Direct stored children of a beat, in telling order. */
export function beatChildren(data: Pick<StorylineData, 'detailBeats'>, beatId: string): AtlasBeat[] {
  return data.detailBeats
    .filter((beat) => beat.parent_id === beatId && beat.id)
    .sort(byTellingOrder)
}

export function hasStoredChildren(data: Pick<StorylineData, 'detailBeats'>, beatId: string): boolean {
  return data.detailBeats.some((beat) => beat.parent_id === beatId)
}

/** IDs of detail beats caught in a parent cycle (incl. self-parents). */
function cycleMemberIds(detailBeats: readonly AtlasBeat[]): Set<string> {
  const byId = new Map<string, AtlasBeat>()
  for (const beat of detailBeats) if (beat.id && !byId.has(beat.id)) byId.set(beat.id, beat)
  const members = new Set<string>()
  for (const start of byId.keys()) {
    const path: string[] = []
    const position = new Map<string, number>()
    let current: string | undefined = start
    while (current && byId.has(current)) {
      if (position.has(current)) {
        for (let i = position.get(current) as number; i < path.length; i++) members.add(path[i])
        break
      }
      if (members.has(current)) break
      position.set(current, path.length)
      path.push(current)
      current = byId.get(current)?.parent_id || undefined
    }
  }
  return members
}

/**
 * Beats at the current semantic zoom level: overview beats (plus
 * parentless stored detail beats, orphan detail beats whose named
 * parent is absent, and members of parent cycles/self-parents) as
 * roots, with the stored detail children of every expanded beat
 * spliced in after their parent, recursively. Each beat is emitted
 * at most once. Purely local — expanding costs no request, and no
 * stored beat is silently dropped.
 */
export function visibleBeats(
  beats: readonly AtlasBeat[],
  detailBeats: readonly AtlasBeat[],
  expandedIds: ReadonlySet<string> | readonly string[],
): VisibleBeat[] {
  const expanded = expandedIds instanceof Set ? expandedIds : new Set(expandedIds)
  const rootsById = new Map<string, AtlasBeat>()
  for (const beat of beats) if (beat.id) rootsById.set(beat.id, beat)
  for (const beat of detailBeats)
    if (beat.id && !beat.parent_id && !rootsById.has(beat.id)) rootsById.set(beat.id, beat)
  const childrenByParent = new Map<string, AtlasBeat[]>()
  for (const beat of detailBeats) {
    if (!beat.id || !beat.parent_id) continue
    const siblings = childrenByParent.get(beat.parent_id) ?? []
    siblings.push(beat)
    childrenByParent.set(beat.parent_id, siblings)
  }
  for (const siblings of childrenByParent.values()) siblings.sort(byTellingOrder)

  // Orphans: detail beats naming a parent that is not in the
  // picture at all. Surface them as roots (sorted in above) rather
  // than dropping stored beats unreachable from the overview.
  const knownIds = new Set<string>()
  for (const beat of beats) if (beat.id) knownIds.add(beat.id)
  for (const beat of detailBeats) if (beat.id) knownIds.add(beat.id)
  for (const beat of detailBeats) {
    if (beat.id && beat.parent_id && !knownIds.has(beat.parent_id) && !rootsById.has(beat.id))
      rootsById.set(beat.id, beat)
  }
  // Cycle members (incl. self-parents) have known parents, so the
  // orphan pass misses them and no root reaches them. Surface each
  // member as a root; the emitted-set in `visit` keeps the cycle
  // to one appearance each, and expansion still walks children.
  const cycleIds = cycleMemberIds(detailBeats)
  for (const beat of detailBeats) {
    if (beat.id && cycleIds.has(beat.id) && !rootsById.has(beat.id)) rootsById.set(beat.id, beat)
  }

  const visible: VisibleBeat[] = []
  const emitted = new Set<string>()
  const visit = (beat: AtlasBeat, depth: number, path: ReadonlySet<string>) => {
    if (path.has(beat.id) || emitted.has(beat.id)) return
    emitted.add(beat.id)
    visible.push({ beat, depth })
    if (!expanded.has(beat.id)) return
    const nextPath = new Set(path)
    nextPath.add(beat.id)
    for (const child of childrenByParent.get(beat.id) ?? []) visit(child, depth + 1, nextPath)
  }
  for (const root of [...rootsById.values()].sort(byTellingOrder)) visit(root, 0, new Set())
  return visible
}
