import { cleanup, fireEvent, render, screen } from '@testing-library/svelte'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'
import Relationships from './Relationships.svelte'
import { fixtureExplorerData } from '../explorer/fixtures'
import { visibleCastCharacters } from '../explorer/api'

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
})

function setup(props: Record<string, unknown> = {}) {
  const data = fixtureExplorerData('whole')
  return render(Relationships, {
    characters: visibleCastCharacters(data),
    transitions: data.transitions,
    scenes: data.scenes,
    ...props,
  })
}

function nodePositions(container: HTMLElement) {
  return Object.fromEntries(
    [...container.querySelectorAll<HTMLButtonElement>('button.node')].map((el) => [
      el.dataset.characterId,
      [el.dataset.x, el.dataset.y],
    ]),
  )
}

it('shows the latest fold by default, with directed and mutual labels', async () => {
  const view = setup()
  expect(await screen.findByText(/estranged ↔ .* · mutual/)).toBeTruthy()
  expect(screen.getByText(/Sana mentor → Mina · directed/)).toBeTruthy()
  expect(view.container.textContent).not.toContain('ally')
  expect(screen.getByText(/As of scene 6 · Chapter 4 · 3 edges/)).toBeTruthy()
})

it('scrubs backward to restore ally and clear later edges, then forward again', async () => {
  const view = setup()
  await screen.findByText(/estranged ↔ .* · mutual/)
  const before = nodePositions(view.container)
  const slider = screen.getByRole('slider', { name: 'Relationship time' })

  await fireEvent.input(slider, { target: { value: '1' } })
  expect(await screen.findByText(/Mina ally ↔ (Lúcia Vale|Wren) · mutual/)).toBeTruthy()
  expect(screen.queryByText(/estranged/)).toBeNull()
  expect(screen.queryByText(/mentor/)).toBeNull()
  expect(screen.getByText(/As of scene 1 · Chapter 1 · 1 edge/)).toBeTruthy()
  // Node positions never move when only edges change.
  expect(nodePositions(view.container)).toEqual(before)

  await fireEvent.input(slider, { target: { value: '0' } })
  expect(await screen.findByText('No relationships recorded yet at this point.')).toBeTruthy()
  expect(nodePositions(view.container)).toEqual(before)

  await fireEvent.input(slider, { target: { value: '6' } })
  expect(await screen.findByText(/estranged ↔ .* · mutual/)).toBeTruthy()
  expect(view.container.textContent).not.toContain('ally')
  expect(nodePositions(view.container)).toEqual(before)
})

it('slider is keyboard operable and reports its position', async () => {
  const user = userEvent.setup()
  setup()
  await screen.findByText(/estranged ↔ .* · mutual/)
  const slider = screen.getByRole('slider', { name: 'Relationship time' }) as HTMLInputElement
  expect(slider.getAttribute('aria-valuetext')).toContain('scene 6')
  slider.focus()
  await user.keyboard('{ArrowLeft}')
  await vi.waitFor(() => expect((screen.getByRole('slider') as HTMLInputElement).value).toBe('5'))
  expect(screen.getByText(/As of scene 5 · Chapter 3/)).toBeTruthy()
  expect(screen.getByRole('slider').getAttribute('aria-valuetext')).toContain('scene 5')
})

it('node buttons are keyboard operable and report selection', async () => {
  const user = userEvent.setup()
  const onSelectCharacter = vi.fn()
  setup({ onSelectCharacter })
  const mina = await screen.findByRole('button', { name: 'Select Mina in the atlas' })
  mina.focus()
  await user.keyboard('{Enter}')
  expect(onSelectCharacter).toHaveBeenCalledWith('mina')
  // Controlled selection reflects back onto the node.
  expect(mina.getAttribute('aria-pressed')).toBe('true')
})

it('controlled slider position wins and reports changes', async () => {
  const onSliderChange = vi.fn()
  setup({ slider: { index: 1, sceneId: 'scene-1', chapter: 1 }, onSliderChange })
  expect(await screen.findByText(/ally ↔ .* · mutual/)).toBeTruthy()
  const slider = screen.getByRole('slider', { name: 'Relationship time' }) as HTMLInputElement
  expect(slider.value).toBe('1')
  await fireEvent.input(slider, { target: { value: '3' } })
  expect(onSliderChange).toHaveBeenCalledWith(
    expect.objectContaining({ index: 3, sceneId: 'scene-3', chapter: 2 }),
  )
})

it('edge buttons open their cited passage', async () => {
  const user = userEvent.setup()
  const onOpenSource = vi.fn()
  setup({ onOpenSource, slider: { index: 1, sceneId: 'scene-1', chapter: 1 } })
  await screen.findByText(/ally ↔ .* · mutual/)
  await user.click(screen.getByRole('button', { name: /ally ↔ .* · mutual/ }))
  expect(onOpenSource).toHaveBeenCalledWith(
    expect.objectContaining({ chapter: 1, quote: 'A woman in a green coat set down a brass token.' }),
  )
})

it('controlled slider (including null) ignores internal index entirely', async () => {
  const data = fixtureExplorerData('whole')
  const onSliderChange = vi.fn()
  const props = {
    characters: visibleCastCharacters(data),
    transitions: data.transitions,
    scenes: data.scenes,
    onSliderChange,
    slider: { index: 2, sceneId: 'scene-2', chapter: 1 },
  }
  const view = render(Relationships, props)
  const slider = (await screen.findByRole('slider', { name: 'Relationship time' })) as HTMLInputElement
  expect(slider.value).toBe('2')
  await fireEvent.input(slider, { target: { value: '1' } })
  expect(onSliderChange).toHaveBeenCalledWith(expect.objectContaining({ index: 1 }))

  // Host clears the controlled slider (scope change): the display
  // must fall to the latest position, never the stale internal 1.
  await view.rerender({ ...props, slider: null })
  const cleared = screen.getByRole('slider', { name: 'Relationship time' }) as HTMLInputElement
  expect(cleared.value).toBe('6')
  expect(cleared.getAttribute('aria-valuetext')).toContain('scene 6')
})

it('edges-only data renders the latest fold with an honest scrub note', async () => {
  const data = fixtureExplorerData('whole')
  render(Relationships, {
    characters: visibleCastCharacters(data),
    transitions: [],
    edges: [
      {
        from_character_id: 'mina',
        to_character_id: 'wren',
        kind: 'ally',
        direction: 'mutual',
        chapter: 1,
        transition_id: 'rel-ally',
      },
    ],
    scenes: data.scenes,
  })
  expect(
    await screen.findByText('showing latest recorded relationships (scrub unavailable for pre-folded data)'),
  ).toBeTruthy()
  expect(screen.getByText(/ally ↔ .* · mutual/)).toBeTruthy()
  expect((screen.getByRole('slider', { name: 'Relationship time' }) as HTMLInputElement).disabled).toBe(true)
})

it('dense casts spread over rings: labels truncated, centres keep spacing', async () => {
  const characters = Array.from({ length: 30 }, (_, i) => ({
    id: `char-${i + 1}`,
    name: `Character Number ${String(i + 1).padStart(2, '0')}`,
  }))
  const view = render(Relationships, { characters, transitions: [], scenes: [] })
  const nodes = [...view.container.querySelectorAll<HTMLButtonElement>('button.node')]
  expect(nodes).toHaveLength(30)
  expect(view.container.querySelector('.graph.dense')).toBeTruthy()
  const labels = [...view.container.querySelectorAll('.node-label')].map((el) => el.textContent ?? '')
  expect(labels).toHaveLength(30)
  expect(labels.some((label) => label.endsWith('…'))).toBe(true)
  // Full names remain the buttons' accessible names.
  expect(screen.getByRole('button', { name: 'Select Character Number 07 in the atlas' })).toBeTruthy()

  const points = nodes.map((el) => ({
    x: Number(el.dataset.x),
    y: Number(el.dataset.y),
  }))
  let min = Infinity
  for (let i = 0; i < points.length; i++) {
    for (let j = i + 1; j < points.length; j++) {
      min = Math.min(min, Math.hypot(points[i].x - points[j].x, points[i].y - points[j].y))
    }
  }
  expect(min).toBeGreaterThan(5)
})

it('shows an empty state with nodes but no edges, and no nodes without cast', async () => {
  const data = fixtureExplorerData('whole')
  const view = render(Relationships, {
    characters: visibleCastCharacters(data),
    transitions: [],
    scenes: data.scenes,
  })
  expect(await screen.findByText('No relationships recorded yet at this point.')).toBeTruthy()
  expect(view.container.querySelectorAll('button.node').length).toBeGreaterThan(0)
  view.unmount()
  render(Relationships, { characters: [], transitions: [], scenes: [] })
  expect(await screen.findByText('No characters in this scope yet.')).toBeTruthy()
})
