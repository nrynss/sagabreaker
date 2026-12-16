/**
 * Indices for at most `cap` labels spread evenly over `count` items.
 *
 * The first and last item are included when they fit in the cap, and
 * every index is unique and ascending: a cap of 12 can never yield 13
 * ticks, however long the timeline. The caller may drop more (for
 * example when two ticks share a chapter or sit too close), never add.
 */
export function evenTickIndices(count: number, cap: number): number[] {
  const total = Number.isFinite(count) ? Math.max(0, Math.floor(count)) : 0
  const limit = Number.isFinite(cap) ? Math.max(1, Math.floor(cap)) : 1
  if (total === 0) return []
  if (total <= limit) return Array.from({ length: total }, (_, index) => index)
  if (limit === 1) return [0]
  const indices = new Set<number>()
  for (let i = 0; i < limit; i++) indices.add(Math.round((i * (total - 1)) / (limit - 1)))
  return [...indices].sort((a, b) => a - b)
}
