import type { CameraPose } from './camera'
import { mulberry32, type ConstellationGraph } from './layout'

/**
 * Three.js scene construction (T7.4). This module never imports
 * three at runtime: the caller passes the dynamically imported
 * namespace in, so the 3D bundle stays code-split and this file is
 * unit-testable with a fake three. `import type` is erased.
 *
 * Only graph data handed in here can appear in the scene — nodes
 * are spheres at the seeded layout positions, edges are lines in
 * their relation-kind colour. Decorative stars come from a seeded
 * PRNG and carry no entities.
 */

export type ThreeNamespace = typeof import('three')

export interface ConstellationSceneHandle {
  renderAt: (pose: CameraPose) => void
  /**
   * Dispose geometries/materials/renderer. `forceContextLoss` is
   * opt-in and must only be set on final teardown (panel close /
   * unmount): a rebuild disposes WITHOUT it, because forcing loss
   * on a canvas poisons that canvas's context for any later
   * renderer — the caller remounts the canvas for rebuilds instead.
   */
  dispose: (options?: { forceContextLoss?: boolean }) => void
}

const STAR_COUNT = 320

function seededStars(seed: number, extent: number): [number, number, number][] {
  const random = mulberry32(seed ^ 0x5eed)
  const shell = Math.max(40, extent * 3)
  const stars: [number, number, number][] = []
  for (let i = 0; i < STAR_COUNT; i++) {
    const theta = random() * Math.PI * 2
    const phi = Math.acos(random() * 2 - 1)
    const r = shell * (0.75 + random() * 0.5)
    stars.push([
      r * Math.sin(phi) * Math.cos(theta),
      r * Math.cos(phi) * 0.6,
      r * Math.sin(phi) * Math.sin(theta),
    ])
  }
  return stars
}

/**
 * Build the scene on `canvas` and render one frame at `pose`.
 * Throws when WebGL/renderer creation fails — the caller falls
 * back to the static 2D view.
 */
export function buildConstellationScene(
  THREE: ThreeNamespace,
  canvas: HTMLCanvasElement,
  graph: ConstellationGraph,
  pose: CameraPose,
  size: { width: number; height: number },
): ConstellationSceneHandle {
  const scene = new THREE.Scene()
  const camera = new THREE.PerspectiveCamera(55, size.width / size.height, 0.1, 1000)
  const renderer = new THREE.WebGLRenderer({ canvas, antialias: true, alpha: true })
  renderer.setSize(size.width, size.height, false)
  renderer.setClearColor(0x000000, 0)

  const degree = new Map<string, number>()
  for (const edge of graph.edges) {
    degree.set(edge.from, (degree.get(edge.from) ?? 0) + 1)
    degree.set(edge.to, (degree.get(edge.to) ?? 0) + 1)
  }

  const sphere = new THREE.SphereGeometry(1, 20, 14)
  for (const node of graph.nodes) {
    const radius = 0.32 + Math.min(4, degree.get(node.id) ?? 0) * 0.07
    const mesh = new THREE.Mesh(
      sphere,
      new THREE.MeshBasicMaterial({ color: new THREE.Color('#6b6250') }),
    )
    mesh.position.set(node.x, node.y, node.z)
    mesh.scale.setScalar(radius)
    scene.add(mesh)
  }

  for (const edge of graph.edges) {
    const from = graph.nodes.find((n) => n.id === edge.from)
    const to = graph.nodes.find((n) => n.id === edge.to)
    if (!from || !to) continue
    const geometry = new THREE.BufferGeometry().setFromPoints([
      new THREE.Vector3(from.x, from.y, from.z),
      new THREE.Vector3(to.x, to.y, to.z),
    ])
    const line = new THREE.Line(
      geometry,
      new THREE.LineBasicMaterial({
        color: new THREE.Color(edge.color),
        transparent: true,
        opacity: 0.85,
      }),
    )
    scene.add(line)
  }

  const starGeometry = new THREE.BufferGeometry().setFromPoints(
    seededStars(graph.seed, graph.extent).map(([x, y, z]) => new THREE.Vector3(x, y, z)),
  )
  scene.add(
    new THREE.Points(
      starGeometry,
      new THREE.PointsMaterial({ color: new THREE.Color('#9a9584'), size: 0.7, sizeAttenuation: true }),
    ),
  )
  const renderAt = (next: CameraPose) => {
    camera.position.set(next.position[0], next.position[1], next.position[2])
    camera.lookAt(next.target[0], next.target[1], next.target[2])
    renderer.render(scene, camera)
  }
  renderAt(pose)

  let disposed = false
  return {
    renderAt,
    dispose: (options) => {
      if (disposed) return
      disposed = true
      scene.traverse((object) => {
        const renderable = object as {
          geometry?: { dispose?: () => void }
          material?: { dispose?: () => void }
        }
        renderable.geometry?.dispose?.()
        const material = renderable.material
        if (Array.isArray(material)) material.forEach((m) => m.dispose?.())
        else material?.dispose?.()
      })
      sphere.dispose()
      renderer.dispose()
      if (options?.forceContextLoss) renderer.forceContextLoss?.()
    },
  }
}
