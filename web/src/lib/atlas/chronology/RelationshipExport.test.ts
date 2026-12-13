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
