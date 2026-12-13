import { hashString, mulberry32, type ConstellationGraph } from './layout'

/**
 * Deterministic camera keyframes (T7.4). Pure: the same seed and
 * graph extent/centroid always yield identical poses, so capture
 * frames and interactive flythroughs agree byte-for-byte.
 *
 * The orbit is seeded once (start angle, sweep direction, radius
 * breathing, target drift), then swept around the graph centroid.
 * Radius derives from graph extent so small and dense casts frame
 * alike. Reduced motion collapses the flight to the single first
 * pose — callers must not animate when that is returned.
 */

export interface CameraPose {
  /** Seconds from flight start; keyframes are evenly spaced. */
  time: number
  position: [number, number, number]
  target: [number, number, number]
}

const round = (value: number) => Math.round(value * 10000) / 10000

export interface KeyframesOptions {
  /** Number of keyframe poses (>= 2 unless reduced motion). */
  count?: number
  /** Total flight duration in seconds. */
  duration?: number
  reducedMotion?: boolean
}

export const DEFAULT_KEYFRAME_COUNT = 9
export const DEFAULT_FLIGHT_DURATION = 8

/**
 * Ordered camera poses for `graph` under `seed`. `seed` should be the
 * graph's effective seed (or any stable caller seed — it is hashed
 * before use, so string capture seeds like "42" work directly).
 */
export function keyframesFor(
  seed: string | number,
  graph: Pick<ConstellationGraph, 'centroid' | 'extent' | 'nodes'>,
  options: KeyframesOptions = {},
): CameraPose[] {
  const count = Math.max(2, Math.floor(options.count ?? DEFAULT_KEYFRAME_COUNT))
  const duration = options.duration ?? DEFAULT_FLIGHT_DURATION
  const [cx, cy, cz] = graph.centroid
  const baseRadius = Math.max(12, graph.extent * 1.7 + 5)
  const random = mulberry32(hashString(`camera|${seed}|${graph.nodes.length}|${graph.extent}`))

  const startAngle = random() * Math.PI * 2
  const sweep = (Math.PI * (1.2 + random() * 0.6)) * (random() < 0.5 ? 1 : -1)
  const baseElevation = 0.32 + random() * 0.25
  const driftX = (random() - 0.5) * graph.extent * 0.3
  const driftY = (random() - 0.5) * graph.extent * 0.3

  const poses: CameraPose[] = []
  for (let i = 0; i < count; i++) {
    const f = count === 1 ? 0 : i / (count - 1)
    const angle = startAngle + sweep * f
    const breathing = 1 + 0.12 * Math.sin(f * Math.PI * 2 + startAngle)
    const radius = baseRadius * breathing
    const elevation = baseElevation + 0.14 * Math.sin(f * Math.PI)
    const horizontal = radius * Math.cos(elevation)
    poses.push({
      time: round(f * duration),
      position: [
        round(cx + horizontal * Math.cos(angle)),
        round(cy + radius * Math.sin(elevation)),
        round(cz + horizontal * Math.sin(angle)),
      ],
      target: [round(cx + driftX * Math.sin(f * Math.PI)), round(cy + driftY * f), round(cz)],
    })
  }
  if (options.reducedMotion) return poses.slice(0, 1)
  return poses
}

/** Pose at time `t` (seconds), linear between surrounding keyframes. */
export function interpolatePose(keyframes: readonly CameraPose[], t: number): CameraPose {
  if (keyframes.length === 0) {
    return { time: 0, position: [0, 14, 24], target: [0, 0, 0] }
  }
  const first = keyframes[0]
  const last = keyframes[keyframes.length - 1]
  const clamped = Math.min(last.time, Math.max(first.time, t))
  if (keyframes.length === 1 || clamped <= first.time) return { ...first, time: clamped }
  if (clamped >= last.time) return { ...last, time: clamped }
  let i = 0
  while (i < keyframes.length - 2 && keyframes[i + 1].time < clamped) i++
  const a = keyframes[i]
  const b = keyframes[i + 1]
  const span = b.time - a.time
  const f = span > 0 ? (clamped - a.time) / span : 0
  const lerp = (from: number, to: number) => from + (to - from) * f
  return {
    time: round(clamped),
    position: [
      round(lerp(a.position[0], b.position[0])),
      round(lerp(a.position[1], b.position[1])),
      round(lerp(a.position[2], b.position[2])),
    ],
    target: [
      round(lerp(a.target[0], b.target[0])),
      round(lerp(a.target[1], b.target[1])),
      round(lerp(a.target[2], b.target[2])),
    ],
  }
}
