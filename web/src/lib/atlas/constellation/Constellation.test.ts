import { cleanup, fireEvent, render, screen } from '@testing-library/svelte'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import Constellation from './Constellation.svelte'
import { buildConstellationScene, type ThreeNamespace } from './scene'
import { buildConstellationGraph } from './layout'
import { keyframesFor } from './camera'
import { fixtureExplorerData } from '../explorer/fixtures'
import { visibleCastCharacters } from '../explorer/api'

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

/**
 * Minimal fake three namespace covering exactly what scene.ts uses.
 * Injecting it through the `loadThree` prop exercises the real
 * component paths (open → build → render/dispose, WebGL failure →
 * static fallback) without a WebGL context in jsdom.
 */
function fakeThree(fakeOptions: { failRenderer?: boolean } = {}) {
  const renders: { scene: unknown; camera: unknown }[] = []
  const counts = { renderer: 0, disposedRenderers: 0, geometries: 0, materials: 0, contextLoss: 0 }
  // Canvases whose context was force-lost: a real WebGLRenderer
  // created on one throws/no-ops — this reproduces the M1 rebuild
  // bug where dispose+forceContextLoss poisoned the reused canvas.
  const lostCanvases = new WeakSet<object>()

  class Color {
    constructor(public value: unknown) {}
  }
  class Vector3 {
    constructor(
      public x = 0,
      public y = 0,
      public z = 0,
    ) {}
  }
  class BufferGeometry {
    points: unknown[] = []
    setFromPoints(points: unknown[]) {
      this.points = points
      return this
    }
    dispose() {
      counts.geometries++
    }
  }
  class SphereGeometry extends BufferGeometry {}
  class Material {
    constructor(public params: Record<string, unknown>) {}
    dispose() {
      counts.materials++
    }
  }
  class MeshBasicMaterial extends Material {}
  class LineBasicMaterial extends Material {}
  class PointsMaterial extends Material {}
  class Object3D {
    position = {
      set: vi.fn(function (this: { x: number; y: number; z: number }, x: number, y: number, z: number) {
        this.x = x
        this.y = y
        this.z = z
      },),
    }
    scale = { setScalar: vi.fn() }
    children: Object3D[] = []
    geometry?: BufferGeometry
    material?: Material
    add(child: Object3D) {
      this.children.push(child)
    }
    traverse(callback: (o: Object3D) => void) {
      callback(this)
      for (const child of this.children) child.traverse(callback)
    }
  }
  class Mesh extends Object3D {
    constructor(
      geometry: BufferGeometry,
      material: Material,
    ) {
      super()
      this.geometry = geometry
      this.material = material
    }
  }
  class Line extends Mesh {}
  class Points extends Mesh {}
  class Scene extends Object3D {}
  class PerspectiveCamera extends Object3D {
    lookAt = vi.fn()
    constructor(
      public fov: number,
      public aspect: number,
      public near: number,
      public far: number,
    ) {
      super()
    }
  }
  class WebGLRenderer {
    setSize = vi.fn()
    setClearColor = vi.fn()
    forceContextLoss = vi.fn(() => {
      counts.contextLoss++
      const canvas = (this.options?.canvas ?? null) as object | null
      if (canvas) lostCanvases.add(canvas)
    })
    constructor(public options?: { failRenderer?: boolean; canvas?: object }) {
      counts.renderer++
      if (options?.failRenderer) throw new Error('no webgl')
      if (options?.canvas && lostCanvases.has(options.canvas)) {
        throw new Error('canvas context lost')
      }
    }
    render(scene: unknown, camera: unknown) {
      renders.push({ scene, camera })
    }
    dispose() {
      counts.disposedRenderers++
    }
  }

  const THREE = {
    Color,
    Vector3,
    BufferGeometry,
    SphereGeometry,
    MeshBasicMaterial,
    LineBasicMaterial,
    PointsMaterial,
    Mesh,
    Line,
    Points,
    Scene,
    PerspectiveCamera,
    WebGLRenderer: class extends WebGLRenderer {
      constructor(options?: { failRenderer?: boolean; canvas?: object }) {
        super(fakeOptions.failRenderer ? { ...options, failRenderer: true } : options)
      }
    },
  }
  return {
    three: THREE as unknown as ThreeNamespace,
    renders,
    counts,
    loader: vi.fn(async () => THREE as unknown as ThreeNamespace),
  }
}

function wholeProps(extra: Record<string, unknown> = {}) {
  const data = fixtureExplorerData('whole')
  return {
    characters: visibleCastCharacters(data),
    transitions: data.transitions,
    scenes: data.scenes,
    scopeKey: 'fixture:0:ready',
    ...extra,
  }
}

describe('scene builder (fake three)', () => {
  it('builds one mesh per scoped node, lines per edge, and disposes', () => {
    const fake = fakeThree()
    const graph = buildConstellationGraph({
      characters: [
        { id: 'wren', name: 'Wren' },
        { id: 'mina', name: 'Mina' },
        { id: 'sana', name: 'Sana' },
      ],
      transitions: [
        {
          id: 't1',
          from_character_id: 'mina',
          to_character_id: 'wren',
          kind: 'ally',
          direction: 'mutual',
          chapter: 1,
        },
        {
          id: 't2',
          from_character_id: 'sana',
          to_character_id: 'mina',
          kind: 'mentor',
          direction: 'directed',
          chapter: 2,
        },
      ],
      scopeKey: 's',
      seed: '42',
    })
    const handle = buildConstellationScene(
      fake.three,
      document.createElement('canvas'),
      graph,
      keyframesFor(graph.seed, graph)[0],
      { width: 800, height: 500 },
    )
    expect(fake.renders).toHaveLength(1)
    handle.dispose()
    expect(fake.counts.disposedRenderers).toBe(1)
    expect(fake.counts.geometries).toBeGreaterThan(0)
    // Plain dispose must NOT force context loss (rebuild path).
    expect(fake.counts.contextLoss).toBe(0)
  })
})

describe('Constellation panel', () => {
  it('never loads three on mount; loads once on explicit open', async () => {
    const user = userEvent.setup()
    const fake = fakeThree()
    render(Constellation, wholeProps({ loadThree: fake.loader }))
    expect(fake.loader).not.toHaveBeenCalled()
    expect(screen.queryByTestId('constellation-canvas')).toBeNull()

    await user.click(screen.getByRole('button', { name: 'Open 3D constellation' }))
    expect(fake.loader).toHaveBeenCalledTimes(1)
    expect(await screen.findByTestId('constellation-canvas')).toBeTruthy()
    expect(fake.renders.length).toBeGreaterThan(0)
    // Text alternative is always rendered alongside the canvas.
    expect(screen.getByText(/Characters and relationships in this view/)).toBeTruthy()
    expect(screen.getByLabelText('Visible relationships')).toBeTruthy()
    // Focus moved into the panel.
    expect(document.activeElement?.textContent).toContain('Close constellation')
  })

  it('Esc closes the panel and returns focus to the invoker', async () => {
    const user = userEvent.setup()
    const fake = fakeThree()
    render(Constellation, wholeProps({ loadThree: fake.loader }))
    const invoker = screen.getByRole('button', { name: 'Open 3D constellation' })
    await user.click(invoker)
    await screen.findByTestId('constellation-canvas')

    await user.keyboard('{Escape}')
    expect(screen.queryByTestId('constellation-canvas')).toBeNull()
    // The invoker remounts in the closed branch; focus must land on it.
    const reopened = screen.getByRole('button', { name: 'Open 3D constellation' })
    await vi.waitFor(() => expect(document.activeElement).toBe(reopened))
    void invoker
    expect(fake.counts.disposedRenderers).toBe(1)
    // Final close is the one path allowed to force context loss.
    expect(fake.counts.contextLoss).toBe(1)
  })

  it('WebGL renderer failure falls back to the static 2D view', async () => {
    const user = userEvent.setup()
    const fake = fakeThree({ failRenderer: true })
    render(Constellation, wholeProps({ loadThree: fake.loader }))
    await user.click(screen.getByRole('button', { name: 'Open 3D constellation' }))
    const stage = await screen.findByTestId('constellation-static')
    expect(await screen.findByText(/Static 2D view/)).toBeTruthy()
    expect(stage.querySelectorAll('circle').length).toBeGreaterThan(0)
    expect(screen.queryByTestId('constellation-canvas')).toBeNull()
    expect(screen.getByLabelText('Visible relationships')).toBeTruthy()
  })

  it('three load failure also falls back to the static view', async () => {
    const user = userEvent.setup()
    const loader = vi.fn(async () => {
      throw new Error('chunk failed')
    })
    render(Constellation, wholeProps({ loadThree: loader }))
    await user.click(screen.getByRole('button', { name: 'Open 3D constellation' }))
    expect(await screen.findByTestId('constellation-static')).toBeTruthy()
    expect(screen.getByText(/library could not be loaded/)).toBeTruthy()
  })

  it('reduced motion renders one static pose and hides flythrough controls', async () => {
    const user = userEvent.setup()
    vi.stubGlobal('matchMedia', (query: string) => ({
      matches: query.includes('prefers-reduced-motion'),
      media: query,
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
    }))
    const fake = fakeThree()
    render(Constellation, wholeProps({ loadThree: fake.loader }))
    await user.click(screen.getByRole('button', { name: 'Open 3D constellation' }))
    await screen.findByTestId('constellation-canvas')
    expect(await screen.findByText(/Camera motion reduced/)).toBeTruthy()
    expect(screen.queryByRole('button', { name: /flythrough/ })).toBeNull()
    expect(screen.queryByLabelText('Flythrough position')).toBeNull()
    // Exactly the initial static frame — no animation loop ran.
    expect(fake.renders).toHaveLength(1)
  })

  it('scope switch rebuilds the scene with only the new scope cast', async () => {
    const user = userEvent.setup()
    const fake = fakeThree()
    const whole = fixtureExplorerData('whole')
    const view = render(
      Constellation,
      wholeProps({ loadThree: fake.loader }),
    )
    await user.click(screen.getByRole('button', { name: 'Open 3D constellation' }))
    await screen.findByTestId('constellation-canvas')
    expect(view.container.textContent).toContain('Rue')

    const restricted = fixtureExplorerData('restricted')
    await view.rerender({
      characters: visibleCastCharacters(restricted),
      // Whole transitions on purpose: the chapter-4 Rue edge must be gated out.
      transitions: whole.transitions,
      scenes: restricted.scenes,
      scopeKey: 'fixture:0:partial',
      loadThree: fake.loader,
    })
    // Give the rebuild effect a tick to run.
    await vi.waitFor(() => {
      expect(view.container.textContent).not.toContain('Lúcia Vale')
    })
    expect(view.container.textContent).not.toContain('Rue')
    expect(view.container.textContent).toContain('Wren')
    expect(fake.counts.renderer).toBeGreaterThanOrEqual(2)
    expect(fake.counts.disposedRenderers).toBeGreaterThanOrEqual(1)
    // Rebuild dispose must not force context loss.
    expect(fake.counts.contextLoss).toBe(0)
  })

  it('M1 regression: slider Home while open rebuilds on a fresh canvas, stays WebGL', async () => {
    const user = userEvent.setup()
    const fake = fakeThree()
    const view = render(Constellation, wholeProps({ loadThree: fake.loader }))
    await user.click(screen.getByRole('button', { name: 'Open 3D constellation' }))
    await screen.findByTestId('constellation-canvas')
    const rendersBefore = fake.renders.length

    // Reviewer sequence: scrub the relationship slider to Home.
    await view.rerender({ ...wholeProps({ loadThree: fake.loader }), slider: { index: 0 } })
    await vi.waitFor(() => expect(fake.counts.renderer).toBeGreaterThanOrEqual(2))
    expect(await screen.findByTestId('constellation-canvas')).toBeTruthy()
    expect(screen.queryByTestId('constellation-static')).toBeNull()
    expect(screen.queryByText(/Static 2D view/)).toBeNull()
    expect(fake.renders.length).toBeGreaterThan(rendersBefore)
    expect(fake.counts.contextLoss).toBe(0)
  })

  it('empty and error states render without an open button', async () => {
    render(Constellation, { characters: [] })
    expect(await screen.findByText('No characters in this scope yet.')).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Open 3D constellation' })).toBeNull()
    cleanup()

    const onRetry = vi.fn()
    render(Constellation, {
      characters: [{ id: 'mina', name: 'Mina' }],
      status: 'error',
      error: 'Constellation unavailable.',
      onRetry,
    })
    expect(screen.getByRole('alert').textContent).toContain('Constellation unavailable.')
    await userEvent.setup().click(screen.getByRole('button', { name: 'Retry' }))
    expect(onRetry).toHaveBeenCalledTimes(1)
    cleanup()

    render(Constellation, { characters: [], status: 'loading' })
    expect(screen.getByText('Loading constellation…')).toBeTruthy()
  })

  // Controllable prefers-reduced-motion stub with a captured
  // 'change' listener, for tri-state override tests.
  function stubMotionMedia(initial: boolean) {
    let listener: ((event: { matches: boolean }) => void) | null = null
    const mql = {
      matches: initial,
      media: '(prefers-reduced-motion: reduce)',
      addEventListener: vi.fn((_type: string, fn: (e: { matches: boolean }) => void) => {
        listener = fn
      }),
      removeEventListener: vi.fn(),
    }
    vi.stubGlobal('matchMedia', (query: string) =>
      query.includes('prefers-reduced-motion')
        ? mql
        : { ...mql, matches: false, media: query },
    )
    return {
      flip: (matches: boolean) => {
        mql.matches = matches
        listener?.({ matches })
      },
    }
  }

  it('tri-state: auto override follows an OS flip to reduce (static, loop stops)', async () => {
    const user = userEvent.setup()
    const media = stubMotionMedia(false)
    const fake = fakeThree()
    render(Constellation, wholeProps({ loadThree: fake.loader }))
    await user.click(screen.getByRole('button', { name: 'Open 3D constellation' }))
    await screen.findByTestId('constellation-canvas')
    await user.click(screen.getByRole('button', { name: 'Play flythrough' }))
    await vi.waitFor(() => expect(fake.renders.length).toBeGreaterThan(2))

    media.flip(true)
    expect(await screen.findByText(/Camera motion reduced/)).toBeTruthy()
    expect(screen.queryByRole('button', { name: /flythrough/ })).toBeNull()
    const settled = fake.renders.length
    await new Promise((r) => setTimeout(r, 80))
    expect(fake.renders.length).toBe(settled)
  })

  it('tri-state: force-motion override keeps playing through an OS reduce flip', async () => {
    const user = userEvent.setup()
    const media = stubMotionMedia(true)
    const fake = fakeThree()
    render(Constellation, wholeProps({ loadThree: fake.loader }))
    await user.click(screen.getByRole('button', { name: 'Open 3D constellation' }))
    await screen.findByTestId('constellation-canvas')
    expect(await screen.findByText(/Camera motion reduced/)).toBeTruthy()

    // Opt OUT of the OS reduction: override=false (force motion).
    await user.click(screen.getByRole('button', { name: 'Reduce motion' }))
    await user.click(await screen.findByRole('button', { name: 'Play flythrough' }))
    await vi.waitFor(() => expect(fake.renders.length).toBeGreaterThan(2))
    const beforeFlip = fake.renders.length

    media.flip(true)
    media.flip(false)
    media.flip(true)
    // Still playing: pause button present, no reduced-motion note, frames advance.
    expect(screen.getByRole('button', { name: 'Pause flythrough' })).toBeTruthy()
    expect(screen.queryByText(/Camera motion reduced/)).toBeNull()
    await vi.waitFor(() => expect(fake.renders.length).toBeGreaterThan(beforeFlip + 1))
  })

  it('seek slider moves the camera deterministically (render per seek)', async () => {
    const user = userEvent.setup()
    const fake = fakeThree()
    render(Constellation, wholeProps({ loadThree: fake.loader }))
    await user.click(screen.getByRole('button', { name: 'Open 3D constellation' }))
    await screen.findByTestId('constellation-canvas')
    const before = fake.renders.length
    const slider = screen.getByLabelText('Flythrough position')
    await fireEvent.input(slider, { target: { value: '4' } })
    expect(fake.renders.length).toBeGreaterThan(before)
  })
})
