import { describe, expect, it } from 'vitest'
import { evenTickIndices } from './ticks'

describe('evenTickIndices', () => {
  it('caps 500 scenes at exactly twelve ticks, both ends included', () => {
    const indices = evenTickIndices(500, 12)
    expect(indices).toHaveLength(12)
    expect(indices[0]).toBe(0)
    expect(indices.at(-1)).toBe(499)
    expect(new Set(indices).size).toBe(12)
    for (let i = 1; i < indices.length; i++) expect(indices[i]).toBeGreaterThan(indices[i - 1])
  })

  it('keeps every index when the count already fits the cap', () => {
    expect(evenTickIndices(4, 12)).toEqual([0, 1, 2, 3])
  })

  it('handles degenerate counts and caps', () => {
    expect(evenTickIndices(0, 12)).toEqual([])
    expect(evenTickIndices(500, 1)).toEqual([0])
    expect(evenTickIndices(Number.NaN, 12)).toEqual([])
    expect(evenTickIndices(7, Number.NaN)).toEqual([0])
  })
})
