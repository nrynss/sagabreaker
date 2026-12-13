import { expect, it } from 'vitest'
import { fixtureExplorerData } from '../explorer/fixtures'
import { visibleCastCharacters } from '../explorer/api'
import { buildConstellationGraph } from './layout'
import { interpolatePose, keyframesFor } from './camera'

function graph() {
  const data = fixtureExplorerData('whole')
  return buildConstellationGraph({
    characters: visibleCastCharacters(data),
    transitions: data.transitions,
    scenes: data.scenes,
    scopeKey: 'fixture:0:ready',
    seed: '42',
  })
}

it('same seed and graph give identical keyframes', () => {
  const g = graph()
  expect(keyframesFor(g.seed, g)).toEqual(keyframesFor(g.seed, g))
  expect(keyframesFor('42', g)).toEqual(keyframesFor('42', g))
  expect(keyframesFor('42', g)).not.toEqual(keyframesFor('7', g))
})

it('keyframes are evenly spaced from 0 to the flight duration', () => {
  const g = graph()
  const poses = keyframesFor('42', g, { count: 5, duration: 8 })
  expect(poses.map((p) => p.time)).toEqual([0, 2, 4, 6, 8])
  for (const pose of poses) {
    expect(pose.position.every(Number.isFinite)).toBe(true)
    expect(pose.target.every(Number.isFinite)).toBe(true)
  }
})

it('reduced motion collapses to a single static pose', () => {
  const g = graph()
  const poses = keyframesFor('42', g, { reducedMotion: true })
  expect(poses).toHaveLength(1)
  expect(poses[0].time).toBe(0)
  expect(poses[0]).toEqual(keyframesFor('42', g)[0])
})

it('camera radius grows with graph extent', () => {
  const g = graph()
  const far = keyframesFor('42', { ...g, extent: g.extent * 3, centroid: g.centroid })
  const near = keyframesFor('42', g)
  const dist = (p: (typeof near)[number]) =>
    Math.hypot(
      p.position[0] - g.centroid[0],
      p.position[1] - g.centroid[1],
      p.position[2] - g.centroid[2],
    )
  expect(dist(far[0])).toBeGreaterThan(dist(near[0]) * 2)
})

it('interpolatePose lerps between keyframes and clamps outside', () => {
  const poses = [
    { time: 0, position: [0, 0, 0] as [number, number, number], target: [0, 0, 0] as [number, number, number] },
    { time: 10, position: [10, 20, 30] as [number, number, number], target: [2, 4, 6] as [number, number, number] },
  ]
  expect(interpolatePose(poses, 5)).toEqual({
    time: 5,
    position: [5, 10, 15],
    target: [1, 2, 3],
  })
  expect(interpolatePose(poses, -3).position).toEqual([0, 0, 0])
  expect(interpolatePose(poses, 99).position).toEqual([10, 20, 30])
  expect(interpolatePose([], 3).position).toEqual([0, 14, 24])
})
