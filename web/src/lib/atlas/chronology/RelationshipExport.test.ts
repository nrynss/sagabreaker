import { cleanup, render, screen } from '@testing-library/svelte'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'
import RelationshipExport from './RelationshipExport.svelte'
import { expectedFixtureMermaid } from './fixtures'
import { fixtureExplorerData } from '../explorer/fixtures'
import { visibleCastCharacters } from '../explorer/api'

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

const fixtureCharacters = [
  { id: 'mina', name: 'Mina' },
  { id: 'sana', name: 'Sana' },
  { id: 'wren', name: 'Wren' },
]
const fixtureEdges = [
  {
    from_character_id: 'sana',
    to_character_id: 'mina',
    kind: 'mentor',
    direction: 'directed',
    chapter: 2,
  },
  {
    from_character_id: 'wren',
    to_character_id: 'mina',
    kind: 'ally',
    direction: 'mutual',
    chapter: 1,
  },
]

function preview(): HTMLElement {
  return screen.getByLabelText('Mermaid graph text')
}

function previewText(): string {
  return preview().textContent ?? ''
}

it('previews the exact shared-fixture bytes and copies them', async () => {
  const user = userEvent.setup()
  const writeText = vi.fn(async () => {})
  Object.defineProperty(navigator, 'clipboard', {
    value: { writeText },
    configurable: true,
  })
  render(RelationshipExport, { characters: fixtureCharacters, edges: fixtureEdges, scenes: [] })
  expect(previewText()).toBe(expectedFixtureMermaid)

  await user.click(screen.getByRole('button', { name: 'Copy Mermaid' }))
  expect(writeText).toHaveBeenCalledWith(expectedFixtureMermaid)
  expect(await screen.findByText('Mermaid copied.')).toBeTruthy()
})

it('downloads the exact preview bytes as a .mmd blob', async () => {
  const user = userEvent.setup()
  let captured: Blob | undefined
  const createObjectURL = vi.fn((blob: Blob) => {
    captured = blob
    return 'blob:relationship-graph'
  })
  const revokeObjectURL = vi.fn()
  Object.defineProperty(URL, 'createObjectURL', { value: createObjectURL, configurable: true })
  Object.defineProperty(URL, 'revokeObjectURL', { value: revokeObjectURL, configurable: true })
  const click = vi
    .spyOn(HTMLAnchorElement.prototype, 'click')
    .mockImplementation(() => {})

  render(RelationshipExport, { characters: fixtureCharacters, edges: fixtureEdges, scenes: [] })
  await user.click(screen.getByRole('button', { name: 'Download Mermaid' }))

  expect(createObjectURL).toHaveBeenCalledTimes(1)
  expect(captured).toBeTruthy()
  expect(await captured!.text()).toBe(expectedFixtureMermaid)
  expect(click).toHaveBeenCalledTimes(1)
  expect(revokeObjectURL).toHaveBeenCalledWith('blob:relationship-graph')
  expect(await screen.findByText('Mermaid download started.')).toBeTruthy()
})

it('warns above the small-graph threshold but still exports under the cap', async () => {
  const characters = Array.from({ length: 26 }, (_, i) => ({
    id: `c${i}`,
    name: `Character ${i}`,
  }))
  render(RelationshipExport, { characters, transitions: [], scenes: [] })
  expect(await screen.findByText(/Warning: Large graph: 26 nodes/)).toBeTruthy()
  expect(previewText()).toContain('graph TD')
  expect((screen.getByRole('button', { name: 'Download Mermaid' }) as HTMLButtonElement).disabled).toBe(false)
})

it('refuses over-cap graphs: alert shown, buttons disabled, no preview text', async () => {
  const characters = Array.from({ length: 41 }, (_, i) => ({
    id: `c${i}`,
    name: `Character ${i}`,
  }))
  render(RelationshipExport, { characters, transitions: [] , scenes: [] })
  expect(await screen.findByRole('alert')).toBeTruthy()
  expect(screen.getByRole('alert').textContent).toContain('too large')
  expect(previewText()).toBe('')
  expect((screen.getByRole('button', { name: 'Download Mermaid' }) as HTMLButtonElement).disabled).toBe(true)
  expect((screen.getByRole('button', { name: 'Copy Mermaid' }) as HTMLButtonElement).disabled).toBe(true)
})

it('dangerous character names cannot inject directives into the preview', () => {
  render(RelationshipExport, {
    characters: [
      { id: 'mina', name: '%%{init: {"theme":"dark"}}%% Evil' },
      { id: 'wren', name: 'A" --x --> B' },
    ],
    edges: [],
    scenes: [],
  })
  const text = previewText()
  expect(text).not.toContain('%%')
  expect(text.trim().split('\n')).toHaveLength(3)
  expect(text).not.toContain('--x -->')
})

it('respects the relationship slider from the explorer store shape', async () => {
  const data = fixtureExplorerData('whole')
  render(RelationshipExport, {
    characters: visibleCastCharacters(data),
    transitions: data.transitions,
    scenes: data.scenes,
    slider: { index: 1, sceneId: 'scene-1', chapter: 1 },
  })
  expect(previewText()).toContain('"ally"')
  expect(previewText()).not.toContain('estranged')
  await screen.findByText(/1 edge/)
})

it('scope switch clears copy status and rebuilds from the new scoped cast', async () => {
  const user = userEvent.setup()
  const writeText = vi.fn(async () => {})
  Object.defineProperty(navigator, 'clipboard', {
    value: { writeText },
    configurable: true,
  })
  const view = render(RelationshipExport, {
    characters: fixtureCharacters,
    edges: fixtureEdges,
    scenes: [],
    scopeKey: 'whole',
  })
  await user.click(screen.getByRole('button', { name: 'Copy Mermaid' }))
  expect(await screen.findByText('Mermaid copied.')).toBeTruthy()

  await view.rerender({
    characters: [{ id: 'mina', name: 'Mina' }],
    edges: [],
    scenes: [],
    scopeKey: 'restricted',
  })
  expect(screen.queryByText('Mermaid copied.')).toBeNull()
  expect(previewText()).toBe('graph TD\n  n_mina["Mina"]\n')
})

// --- Rendered preview (T9.2): lazy loader, sanitised SVG, fallbacks ---

type FakeIoEntry = { isIntersecting: boolean }
class FakeIntersectionObserver {
  static instances: FakeIntersectionObserver[] = []
  callback: (entries: FakeIoEntry[]) => void
  observed: Element[] = []
  constructor(callback: (entries: FakeIoEntry[]) => void) {
    this.callback = callback
    FakeIntersectionObserver.instances.push(this)
  }
  observe(el: Element) {
    this.observed.push(el)
  }
  disconnect() {}
  trigger() {
    this.callback([{ isIntersecting: true }])
  }
}

function installFakeIo() {
  FakeIntersectionObserver.instances = []
  vi.stubGlobal('IntersectionObserver', FakeIntersectionObserver)
  return () => FakeIntersectionObserver.instances[0]?.trigger()
}

function fakeMermaid(
  renderImpl: (id: string, text: string) => Promise<{ svg: string }>,
) {
  const inits: unknown[] = []
  const renders: { id: string; text: string }[] = []
  const loader = vi.fn(async () => ({
    initialize: (config: unknown) => {
      inits.push(config)
    },
    render: (id: string, text: string) => {
      renders.push({ id, text })
      return renderImpl(id, text)
    },
  }))
  return { loader, inits, renders }
}

it('does not load Mermaid on mount; loads and sanitises on first visibility', async () => {
  const trigger = installFakeIo()
  const { loader, inits, renders } = fakeMermaid(async () => ({
    svg:
      '<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script>' +
      '<text onclick="alert(2)">Mina</text></svg>',
  }))
  render(RelationshipExport, {
    characters: fixtureCharacters,
    edges: fixtureEdges,
    scenes: [],
    loadMermaid: loader,
  })
  // Mount alone never touches the loader.
  expect(loader).not.toHaveBeenCalled()
  expect(screen.queryByTestId('mermaid-preview')?.querySelector('svg')).toBeNull()

  trigger()
  const diagram = await screen.findByRole('img', { name: /Relationship diagram preview/ })
  expect(loader).toHaveBeenCalledTimes(1)
  expect(inits).toEqual([
    {
      startOnLoad: false,
      securityLevel: 'strict',
      theme: 'default',
      htmlLabels: false,
      flowchart: { htmlLabels: false, wrap: false },
    },
  ])
  expect(renders).toHaveLength(1)
  expect(renders[0]?.text).toBe(expectedFixtureMermaid)
  expect(renders[0]?.id).toMatch(/^mermaid-preview-/)
  // Sanitised: the script and the handler are gone, the label stays.
  expect(diagram.querySelector('script')).toBeNull()
  expect(diagram.textContent).toContain('Mina')
  // The code preview is still there below the diagram.
  expect(previewText()).toBe(expectedFixtureMermaid)
})

it('falls back to the code preview when rendering throws', async () => {
  const { loader } = fakeMermaid(async () => {
    throw new Error('parse error')
  })
  render(RelationshipExport, {
    characters: fixtureCharacters,
    edges: fixtureEdges,
    scenes: [],
    loadMermaid: loader,
  })
  const user = userEvent.setup()
  await user.click(screen.getByRole('button', { name: 'Render diagram preview' }))
  expect(await screen.findByText('Diagram preview unavailable — copy the code below.')).toBeTruthy()
  expect(previewText()).toBe(expectedFixtureMermaid)
  expect(screen.queryByTestId('mermaid-preview')?.querySelector('svg')).toBeNull()
})

it('falls back to the code preview when the library fails to load', async () => {
  const loader = vi.fn(async () => {
    throw new Error('chunk failed')
  })
  render(RelationshipExport, {
    characters: fixtureCharacters,
    edges: fixtureEdges,
    scenes: [],
    loadMermaid: loader,
  })
  const user = userEvent.setup()
  await user.click(screen.getByRole('button', { name: 'Render diagram preview' }))
  expect(await screen.findByText('Diagram preview unavailable — copy the code below.')).toBeTruthy()
  expect(previewText()).toBe(expectedFixtureMermaid)
})

it('re-renders when the export text changes and loads the library once', async () => {
  const trigger = installFakeIo()
  const { loader, renders } = fakeMermaid(async (_id, text) => ({
    svg: `<svg xmlns="http://www.w3.org/2000/svg"><text>${text.includes('Sana') ? 'with-sana' : 'mina-only'}</text></svg>`,
  }))
  const view = render(RelationshipExport, {
    characters: fixtureCharacters,
    edges: fixtureEdges,
    scenes: [],
    loadMermaid: loader,
  })
  trigger()
  expect(await screen.findByText('with-sana')).toBeTruthy()

  await view.rerender({
    characters: [{ id: 'mina', name: 'Mina' }],
    edges: [],
    scenes: [],
  })
  expect(await screen.findByText('mina-only')).toBeTruthy()
  expect(loader).toHaveBeenCalledTimes(1)
  expect(renders).toHaveLength(2)
  expect(renders[1]?.text).toBe('graph TD\n  n_mina["Mina"]\n')
})

it('makes no render attempt for an empty graph', async () => {
  const trigger = installFakeIo()
  const { loader, renders } = fakeMermaid(async () => ({
    svg: '<svg xmlns="http://www.w3.org/2000/svg"><text>x</text></svg>',
  }))
  render(RelationshipExport, { characters: [], transitions: [], scenes: [], loadMermaid: loader })
  trigger()
  expect(await screen.findByText(/no diagram to preview/i)).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Render diagram preview' })).toBeNull()
  expect(loader).not.toHaveBeenCalled()
  expect(renders).toHaveLength(0)
})

it('hands Mermaid decoded-then-re-escaped labels; code preview keeps exporter entities', async () => {
  const trigger = installFakeIo()
  let captured = ''
  const { loader } = fakeMermaid(async (_id, text) => {
    captured = text
    return {
      svg: '<svg xmlns="http://www.w3.org/2000/svg"><text>diagram</text></svg>',
    }
  })
  render(RelationshipExport, {
    characters: [
      { id: 'mina', name: 'A" [bracket] <script>alert(1)</script> %%{init}%%' },
      { id: 'wren', name: 'Wren | pipe ; semi' },
    ],
    edges: [],
    scenes: [],
    loadMermaid: loader,
  })
  trigger()
  expect(await screen.findByRole('img', { name: /Relationship diagram preview/ })).toBeTruthy()
  // The code preview still shows the original exporter entities…
  expect(previewText()).toContain('#quot;')
  expect(previewText()).toContain('#91;')
  expect(previewText()).toContain('#60;')
  expect(previewText()).not.toContain('<script>')
  expect(previewText()).not.toContain('%%')
  // …while Mermaid receives the decoded render form: literal
  // brackets/pipes/semicolons, &lt; for angle brackets, &#34; for
  // quotes (never a raw `<script>` or a bare `"` inside the label).
  expect(captured).not.toContain('#quot;')
  expect(captured).not.toContain('#91;')
  expect(captured).not.toContain('<script>')
  expect(captured).toContain('A&#34; [bracket] &lt;script&gt;alert(1)&lt;/script&gt;')
  expect(captured).toContain('Wren | pipe ; semi')
})

// --- Stale preview invalidation (T9.2 remediation) ---------------------

function previewSvgEl(): Element | null {
  return screen.getByTestId('mermaid-preview').querySelector('svg')
}

it('clears a ready diagram when the graph becomes empty', async () => {
  const trigger = installFakeIo()
  const { loader } = fakeMermaid(async () => ({
    svg: '<svg xmlns="http://www.w3.org/2000/svg"><text>ready-diagram</text></svg>',
  }))
  const view = render(RelationshipExport, {
    characters: fixtureCharacters,
    edges: fixtureEdges,
    scenes: [],
    loadMermaid: loader,
  })
  trigger()
  expect(await screen.findByText('ready-diagram')).toBeTruthy()

  await view.rerender({ characters: [], transitions: [], edges: [], scenes: [] })
  expect(await screen.findByText(/no diagram to preview/i)).toBeTruthy()
  expect(previewSvgEl()).toBeNull()
})

it('discards a mid-render result that resolves after the graph empties', async () => {
  const trigger = installFakeIo()
  let resolveRender: ((v: { svg: string }) => void) | null = null
  const { loader, renders } = fakeMermaid(
    () =>
      new Promise<{ svg: string }>((resolve) => {
        resolveRender = resolve
      }),
  )
  const view = render(RelationshipExport, {
    characters: fixtureCharacters,
    edges: fixtureEdges,
    scenes: [],
    loadMermaid: loader,
  })
  trigger()
  // Render is in flight (deferred) when the scope empties.
  await vi.waitFor(() => expect(renders).toHaveLength(1))
  await view.rerender({ characters: [], transitions: [], edges: [], scenes: [] })
  expect(await screen.findByText(/no diagram to preview/i)).toBeTruthy()

  resolveRender!({
    svg: '<svg xmlns="http://www.w3.org/2000/svg"><text>stale-diagram</text></svg>',
  })
  // Give the stale continuation its chance to (not) apply.
  await new Promise((r) => setTimeout(r, 20))
  expect(previewSvgEl()).toBeNull()
  expect(screen.queryByText('stale-diagram')).toBeNull()
})

it('clears the preview DOM on scope switch', async () => {
  const trigger = installFakeIo()
  let deferred = false
  let resolveRender: ((v: { svg: string }) => void) | null = null
  const { loader } = fakeMermaid(async () => {
    if (!deferred) {
      return { svg: '<svg xmlns="http://www.w3.org/2000/svg"><text>first-scope</text></svg>' }
    }
    return new Promise<{ svg: string }>((resolve) => {
      resolveRender = resolve
    })
  })
  const view = render(RelationshipExport, {
    characters: fixtureCharacters,
    edges: fixtureEdges,
    scenes: [],
    scopeKey: 'whole',
    loadMermaid: loader,
  })
  trigger()
  expect(await screen.findByText('first-scope')).toBeTruthy()

  deferred = true
  await view.rerender({
    characters: fixtureCharacters,
    edges: fixtureEdges,
    scenes: [],
    scopeKey: 'restricted',
    loadMermaid: loader,
  })
  // The scope clear removed the old diagram synchronously; the new
  // scope's render is still in flight.
  await vi.waitFor(() => expect(previewSvgEl()).toBeNull())
  expect(screen.queryByText('first-scope')).toBeNull()

  resolveRender!({
    svg: '<svg xmlns="http://www.w3.org/2000/svg"><text>second-scope</text></svg>',
  })
  expect(await screen.findByText('second-scope')).toBeTruthy()
})

it('re-renders in the dark theme when data-theme changes', async () => {
  const trigger = installFakeIo()
  const { loader, inits, renders } = fakeMermaid(async () => ({
    svg: '<svg xmlns="http://www.w3.org/2000/svg"><text>themed</text></svg>',
  }))
  try {
    render(RelationshipExport, {
      characters: fixtureCharacters,
      edges: fixtureEdges,
      scenes: [],
      loadMermaid: loader,
    })
    trigger()
    expect(await screen.findByText('themed')).toBeTruthy()
    expect(inits).toEqual([
      expect.objectContaining({ theme: 'default' }),
    ])

    document.documentElement.setAttribute('data-theme', 'dark')
    await vi.waitFor(() => {
      expect(inits).toContainEqual(expect.objectContaining({ theme: 'dark' }))
    })
    expect(await screen.findByText('themed')).toBeTruthy()
    // The dark render used a different key (theme is part of it).
    expect(renders.length).toBeGreaterThanOrEqual(2)
    expect(renders[1]?.id).not.toBe(renders[0]?.id)
  } finally {
    document.documentElement.removeAttribute('data-theme')
  }
})
