import { createAxis, unitsToPixels, visibleAxisRange } from '@nrynss/chaaya/timeline'
import { describe, expect, it } from 'vitest'
import {
  chapterToUnit,
  computeStorylineLayout,
  fitAxis,
  presentCharacterIds,
  rankCharacters,
  zoomAxisClamped,
  type LayoutInput,
} from './layout'
import { denseStorylineData, fixtureStorylineData } from '../storyline/fixtures'
import type { StorylineData } from '../storyline/api'

function inputFrom(data: StorylineData): LayoutInput {
  return { characters: data.characters, scenes: data.scenes }
}

const cast = ['a', 'b', 'c', 'd'].map((id) => ({ id, name: id.toUpperCase() }))

function scene(id: string, ordinal: number, present: string[], extra: { id: string; role: string }[] = []) {
  return {
    id,
    ordinal,
    chapter: ordinal + 1,
    participants: [
      ...present.map((character_id) => ({ character_id, role: 'present' })),
      ...extra.map((p) => ({ character_id: p.id, role: p.role })),
    ],
  }
}

describe('storyline layout', () => {
  it('produces byte-identical geometry for repeated and scene-shuffled input', () => {
    const input: LayoutInput = {
      characters: cast,
      scenes: [
        scene('s0', 0, ['a', 'b', 'c']),
        scene('s1', 1, ['c', 'b', 'a', 'd']),
        scene('s2', 2, ['d', 'a', 'c']),
      ],
    }
    const first = computeStorylineLayout(input)
    const second = computeStorylineLayout(input)
    expect(second).toEqual(first)
    const shuffledScenes = computeStorylineLayout({ ...input, scenes: [...input.scenes].reverse() })
    expect(shuffledScenes).toEqual(first)
    expect(JSON.stringify(shuffledScenes.lanes)).toBe(JSON.stringify(first.lanes))
  })

  it('never lets mention or recollection roles join a scene', () => {
    const input: LayoutInput = {
      characters: [...cast, { id: 'teo', name: 'Teo' }],
      scenes: [
        scene('s0', 0, ['a', 'b'], [
          { id: 'teo', role: 'mention' },
          { id: 'c', role: 'recollection' },
          { id: 'd', role: 'mentioned' },
        ]),
        scene('s1', 1, ['a', 'c'], [{ id: 'teo', role: 'recollection' }]),
      ],
    }
    expect(presentCharacterIds(input.scenes[0])).toEqual(['a', 'b'])
    const layout = computeStorylineLayout(input)
    expect(layout.lanes.map((l) => l.characterId)).not.toContain('teo')
    expect(layout.selectableCharacters.map((c) => c.characterId)).not.toContain('teo')
    expect(layout.groups.every((g) => !g.characterIds.includes('teo'))).toBe(true)
    expect(rankCharacters(input).find((c) => c.characterId === 'teo')?.presenceCount).toBe(0)
    // C is recollected in s0, so her only point is in s1.
    const cLane = layout.lanes.find((l) => l.characterId === 'c')
    expect(cLane?.points.map((p) => p.sceneId)).toEqual(['s1'])
  })

  it('de-duplicates a character listed present and mentioned in one scene', () => {
    const input: LayoutInput = {
      characters: cast,
      scenes: [scene('s0', 0, ['a', 'a', 'b'], [{ id: 'a', role: 'mention' }])],
    }
    const layout = computeStorylineLayout(input)
    expect(layout.groups[0].characterIds).toEqual(['a', 'b'])
    expect(layout.lanes.find((l) => l.characterId === 'a')?.points).toHaveLength(1)
  })

  it('seeds cast order with zero crossings by construction; sweeps are a defensive no-op', () => {
    const input: LayoutInput = {
      characters: cast,
      scenes: [
        scene('s0', 0, ['a', 'b', 'c', 'd']),
        scene('s1', 1, ['d', 'c', 'b', 'a']),
        scene('s2', 2, ['a', 'b', 'c', 'd']),
        scene('s3', 3, ['d', 'c', 'b', 'a']),
      ],
    }
    const layout = computeStorylineLayout(input)
    // Cast-seeded orders are a global order restricted per scene, so
    // adjacent crossings start (and stay) at zero under the sweeps.
    expect(layout.seedCrossings).toBe(0)
    expect(layout.crossings).toBe(0)
    expect(layout.orders).toEqual([
      ['a', 'b', 'c', 'd'],
      ['a', 'b', 'c', 'd'],
      ['a', 'b', 'c', 'd'],
      ['a', 'b', 'c', 'd'],
    ])
    expect(computeStorylineLayout(input, { sweeps: 6 }).orders).toEqual(layout.orders)
    // The sweeps change nothing under cast seeding (0 or 6 cycles
    // give identical orders) — they are retained defensively only.
    expect(computeStorylineLayout(input, { sweeps: 0 }).orders).toEqual(layout.orders)
  })

  it('is invariant to participant permutation in single, disjoint and overlapping scenes', () => {
    const single = (ids: string[]): LayoutInput => ({
      characters: cast,
      scenes: [scene('s0', 0, ids)],
    })
    expect(computeStorylineLayout(single(['c', 'b', 'a']))).toEqual(
      computeStorylineLayout(single(['a', 'b', 'c'])),
    )
    expect(computeStorylineLayout(single(['a', 'b', 'c'])).orders).toEqual([['a', 'b', 'c']])

    const disjoint = (first: string[], second: string[]): LayoutInput => ({
      characters: cast,
      scenes: [scene('s0', 0, first), scene('s1', 1, second)],
    })
    expect(computeStorylineLayout(disjoint(['b', 'a'], ['d', 'c']))).toEqual(
      computeStorylineLayout(disjoint(['a', 'b'], ['c', 'd'])),
    )

    const overlapping = (a: string[], b: string[], c: string[]): LayoutInput => ({
      characters: cast,
      scenes: [scene('s0', 0, a), scene('s1', 1, b), scene('s2', 2, c)],
    })
    const base = computeStorylineLayout(overlapping(['a', 'b', 'c'], ['b', 'c', 'd'], ['a', 'd']))
    const shuffled = computeStorylineLayout(overlapping(['c', 'a', 'b'], ['d', 'b', 'c'], ['d', 'a']))
    expect(shuffled).toEqual(base)
  })

  it('ignores a pinned mention-only character entirely: no lane, no count', () => {
    const input: LayoutInput = {
      characters: [...cast, { id: 'teo', name: 'Teo' }],
      scenes: [scene('s0', 0, ['a', 'b'], [{ id: 'teo', role: 'mention' }])],
    }
    const layout = computeStorylineLayout(input, { pinned: ['teo'] })
    expect(layout.lanes.map((l) => l.characterId)).toEqual(['a', 'b'])
    expect(layout.selectableCharacters.map((c) => c.characterId)).not.toContain('teo')
    expect(layout.presentCharacterCount).toBe(2)
    expect(layout.lanes.length).toBeLessThanOrEqual(layout.presentCharacterCount)
  })

  it('tolerates malformed participant entries without throwing', () => {
    const input = {
      characters: cast,
      scenes: [
        {
          id: 's0',
          ordinal: 0,
          chapter: 1,
          participants: [null, undefined, 42, {}, { character_id: 'b' }, { character_id: 'a', role: 'present' }],
        },
      ],
    } as unknown as LayoutInput
    expect(() => computeStorylineLayout(input)).not.toThrow()
    expect(computeStorylineLayout(input).groups[0].characterIds).toEqual(['a'])
  })

  it('preserves prior relative order for co-present people', () => {
    const input: LayoutInput = {
      characters: cast,
      scenes: [scene('s0', 0, ['b', 'a', 'c']), scene('s1', 1, ['a', 'b', 'd'])],
    }
    const { orders } = computeStorylineLayout(input)
    // Cast order seeds both scenes: A ahead of B in s0 and s1, and
    // the newcomer D (last in cast order) lands last in s1.
    expect(orders[0]).toEqual(['a', 'b', 'c'])
    expect(orders[1]).toEqual(['a', 'b', 'd'])
  })

  it('caps dense casts at the default visible count and always shows pinned lanes', () => {
    const dense = denseStorylineData(30, 6)
    const layout = computeStorylineLayout(inputFrom(dense))
    expect(layout.lanes).toHaveLength(16)
    expect(layout.presentCharacterCount).toBe(30)
    expect(layout.hiddenCharacterIds).toHaveLength(14)
    expect(layout.selectableCharacters).toHaveLength(30)

    const pinned = computeStorylineLayout(inputFrom(dense), { pinned: ['char-30'] })
    expect(pinned.lanes).toHaveLength(17)
    expect(pinned.lanes.some((l) => l.characterId === 'char-30' && l.pinned)).toBe(true)
    expect(pinned.groups[0].characterIds).toContain('char-30')
  })

  it('groups the long tail below the first eight by importance, except pinned lanes', () => {
    const dense = denseStorylineData(30, 6)
    const layout = computeStorylineLayout(inputFrom(dense))
    expect(layout.lanes).toHaveLength(16)
    expect(layout.lanes.filter((l) => l.minor)).toHaveLength(8)
    expect(layout.lanes.filter((l) => !l.minor).map((l) => l.characterId)).toEqual(
      Array.from({ length: 8 }, (_, i) => `char-${String(i + 1).padStart(2, '0')}`),
    )
    // Grouping is display-only: a minor lane keeps every one of its points.
    for (const lane of layout.lanes.filter((l) => l.minor)) {
      expect(lane.points.length).toBe(lane.presenceCount)
    }
    // Pinning lifts a character out of the band, however low it ranks.
    const pinned = computeStorylineLayout(inputFrom(dense), { pinned: ['char-30'] })
    expect(pinned.lanes.find((l) => l.characterId === 'char-30')?.minor).toBe(false)
    // The cut is relative, and a small cast has no tail at all.
    expect(computeStorylineLayout(inputFrom(dense), { majorKeep: 3 }).lanes.filter((l) => l.minor)).toHaveLength(13)
    expect(computeStorylineLayout(inputFrom(fixtureStorylineData())).lanes.every((l) => !l.minor)).toBe(true)
  })

  it('clamps the visible cap to twenty', () => {
    const dense = denseStorylineData(30, 6)
    expect(computeStorylineLayout(inputFrom(dense), { maxVisible: 99 }).lanes).toHaveLength(20)
    expect(computeStorylineLayout(inputFrom(dense), { maxVisible: 12 }).lanes).toHaveLength(12)
  })

  it('keeps the anchor unit at the same pixel when zooming', () => {
    const axis = fitAxis(6, 520)
    const anchor = 2.5
    const zoomed = zoomAxisClamped(axis, 2, anchor, 520, 6)
    expect(unitsToPixels(anchor, zoomed)).toBeCloseTo(unitsToPixels(anchor, axis), 9)
    const zoomedOut = zoomAxisClamped(zoomed, 0.5, anchor, 520, 6)
    expect(unitsToPixels(anchor, zoomedOut)).toBeCloseTo(unitsToPixels(anchor, zoomed), 9)
    // Zooming out past the fit density returns the fit axis.
    expect(zoomAxisClamped(axis, 0.1, anchor, 520, 6)).toEqual(axis)
  })

  it('recenters to the fit axis when zooming out past fit, wherever the anchor was', () => {
    const axis = fitAxis(6, 520)
    const zoomedIn = zoomAxisClamped(axis, 2, 1, 520, 6)
    const back = zoomAxisClamped(zoomedIn, 0.01, 4, 520, 6)
    expect(back).toEqual(fitAxis(6, 520))
    const range = visibleAxisRange(back, 520)
    expect(range.start).toBeLessThanOrEqual(0)
    expect(range.end).toBeGreaterThanOrEqual(5)
    // Zooming out again from fit is a safe no-op.
    expect(zoomAxisClamped(back, 0.5, 3, 520, 6)).toEqual(back)
    // On zoom-out above fit density, a stranded origin clamps into
    // [-0.5, count - 1] so the last unit stays visible at the edge
    // (count - 0.5 would exclude every scene unit).
    const stranded = zoomAxisClamped(createAxis(200, 10), 0.5, 4, 520, 6)
    expect(stranded.origin).toBeLessThanOrEqual(5)
    expect(stranded.pixelsPerUnit).toBe(100)
    const strandedRange = visibleAxisRange(stranded, 520)
    expect(strandedRange.start).toBeLessThanOrEqual(5)
    expect(strandedRange.end).toBeGreaterThanOrEqual(5)
  })

  it('guards invalid widths, counts and anchors instead of throwing', () => {
    expect(fitAxis(6, 0)).toEqual(fitAxis(6, 520))
    expect(fitAxis(6, Number.NaN)).toEqual(fitAxis(6, 520))
    expect(fitAxis(0, 520).pixelsPerUnit).toBeGreaterThan(0)
    expect(fitAxis(Number.NaN, Number.NaN).pixelsPerUnit).toBeGreaterThan(0)
    const axis = fitAxis(6, 520)
    expect(zoomAxisClamped(axis, 2, Number.NaN, 520, 6)).toBe(axis)
    expect(zoomAxisClamped(axis, 2, 2, 0, 6).pixelsPerUnit).toBeCloseTo(axis.pixelsPerUnit * 2, 9)
  })

  it('maps chapters onto scene units by interpolation', () => {
    const scenes = [
      { unit: 0, chapter: 1 },
      { unit: 2, chapter: 3 },
      { unit: 3, chapter: 4 },
    ]
    expect(chapterToUnit(1, scenes)).toBe(0)
    expect(chapterToUnit(2, scenes)).toBe(1)
    expect(chapterToUnit(4, scenes)).toBe(3)
    expect(chapterToUnit(9, scenes)).toBe(3)
    expect(chapterToUnit(1, [])).toBeUndefined()
  })

  it('groups co-present visible people per scene in final order', () => {
    const input: LayoutInput = {
      characters: cast,
      scenes: [scene('s0', 0, ['c', 'a', 'b']), scene('s1', 1, ['b', 'd'])],
    }
    const layout = computeStorylineLayout(input)
    expect(layout.groups.map((g) => g.characterIds)).toEqual([
      ['a', 'b', 'c'],
      ['b', 'd'],
    ])
    expect(layout.maxGroupSize).toBe(3)
  })
})
