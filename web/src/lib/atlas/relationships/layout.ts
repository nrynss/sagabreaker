/**
 * Stable relationship node positions.
 *
 * Positions are seeded exactly once per visible cast: characters
 * keep cast order around a fixed ellipse, independent of edges,
 * selection and the time slider. Moving the slider therefore only
 * changes which edges are drawn — node coordinates are byte-
 * identical at every slider position (asserted in tests).
 */

export interface StablePosition {
  x: number
  y: number
}

export interface PositionCharacter {
  id: string
}

const round = (value: number) => Math.round(value * 10000) / 10000

export function computeStablePositions(
  characters: readonly PositionCharacter[],
  size: { width?: number; height?: number } = {},
): Map<string, StablePosition> {
  const width = size.width ?? 100
  const height = size.height ?? 64
  const positions = new Map<string, StablePosition>()
  const ids = characters.map((c) => c.id).filter((id, i, all) => !!id && all.indexOf(id) === i)
  const n = ids.length
  if (n === 0) return positions
  if (n === 1) {
    positions.set(ids[0], { x: round(width / 2), y: round(height / 2) })
    return positions
  }
  if (n === 2) {
    positions.set(ids[0], { x: round(width * 0.25), y: round(height / 2) })
    positions.set(ids[1], { x: round(width * 0.75), y: round(height / 2) })
    return positions
  }
  const cx = width / 2
  const cy = height / 2
  if (n > 12) {
    // Dense casts spread over two rings so adjacent centres keep a
    // usable minimum distance instead of crowding one ellipse.
    // Ring membership is by cast index, so positions stay stable
    // (and independent of edges/slider) as the slider moves.
    const outerCount = Math.ceil(n * 0.6)
    const innerCount = n - outerCount
    ids.forEach((id, i) => {
      const outer = i < outerCount
      const ringIndex = outer ? i : i - outerCount
      const ringCount = outer ? outerCount : innerCount
      const rx = width * (outer ? 0.45 : 0.23)
      const ry = height * (outer ? 0.44 : 0.23)
      const offset = outer ? 0 : Math.PI / Math.max(1, innerCount)
      const angle = -Math.PI / 2 + offset + (ringIndex * 2 * Math.PI) / ringCount
      positions.set(id, {
        x: round(cx + rx * Math.cos(angle)),
        y: round(cy + ry * Math.sin(angle)),
      })
    })
    return positions
  }
  const rx = width * 0.38
  const ry = height * 0.38
  ids.forEach((id, i) => {
    const angle = -Math.PI / 2 + (i * 2 * Math.PI) / n
    positions.set(id, {
      x: round(cx + rx * Math.cos(angle)),
      y: round(cy + ry * Math.sin(angle)),
    })
  })
  return positions
}
