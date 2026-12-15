import { cleanup, render, screen } from '@testing-library/svelte'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'
import Storyline from './Storyline.svelte'
import { denseStorylineData, fixtureStorylineData } from './fixtures'
import type { StorylineData } from './api'

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
})

function deferred<T>() {
  let resolve!: (value: T) => void
  const promise = new Promise<T>((complete) => (resolve = complete))
  return { promise, resolve }
}

it('shows a loading state, then the storyline', async () => {
  const gate = deferred<StorylineData>()
  const load = vi.fn(() => gate.promise)
  render(Storyline, { source: { load } })
  expect(screen.getByText('Loading storyline…')).toBeTruthy()
  expect(document.querySelector('.skeleton')).toBeTruthy()
  gate.resolve(fixtureStorylineData())
  expect((await screen.findByRole('listbox', { name: 'Characters' })).tagName).toBe('DIV')
  expect(load).toHaveBeenCalledTimes(1)
})

it("shows the hasn't-run empty state from stage status", async () => {
  const data = fixtureStorylineData()
  data.scenes = []
  data.stages = [{ stage: 'scenes', status: 'pending', through_chapter: 4 }]
  const load = vi.fn(async () => data)
  render(Storyline, { source: { load } })
  expect(
    await screen.findByText(/Scene extraction hasn't run for this edition yet/),
  ).toBeTruthy()
  // Plain copy only: no cryptic stage-status parenthetical repeats it.
  expect(screen.queryByText(/Scene stage:/)).toBeNull()
  expect(screen.queryByText(/still building/)).toBeNull()
  expect(screen.queryByRole('listbox', { name: 'Characters' })).toBeNull()
})

it('shows an error state and retries without crashing', async () => {
  const user = userEvent.setup()
  const load = vi
    .fn()
    .mockRejectedValueOnce(new Error('Atlas unavailable.'))
    .mockResolvedValueOnce(fixtureStorylineData())
  render(Storyline, { source: { load } })
  expect(await screen.findByRole('alert')).toBeTruthy()
  expect(screen.getByText(/Atlas unavailable/)).toBeTruthy()
  await user.click(screen.getByRole('button', { name: 'Retry' }))
  expect(await screen.findByRole('listbox', { name: 'Characters' })).toBeTruthy()
  expect(load).toHaveBeenCalledTimes(2)
})

it('lets keyboard users select a person, navigate beats and open the source', async () => {
  const user = userEvent.setup()
  const load = vi.fn(async () => fixtureStorylineData())
  const onOpenSource = vi.fn()
  render(Storyline, { source: { load }, onOpenSource })
  const mina = await screen.findByRole('option', { name: /Mina/ })
  mina.focus()
  await user.keyboard('{ArrowDown}')
  // Selection follows focus: Wren is next by presence count.
  expect(document.activeElement?.textContent).toContain('Wren')
  expect(screen.getByText(/Wren selected/)).toBeTruthy()
  await user.keyboard('p')
  expect(screen.getByText(/Wren selected, pinned/)).toBeTruthy()

  const beat = await screen.findByRole('option', { name: /A token changes hands/ })
  beat.focus()
  await user.keyboard('{Enter}')
  expect(onOpenSource).toHaveBeenCalledWith(
    expect.objectContaining({ chapter: 1, beatId: 'beat-token' }),
  )
  // Mention-only Teo never appears as a selectable person.
  expect(screen.queryByRole('option', { name: /Teo/ })).toBeNull()
  expect(load).toHaveBeenCalledTimes(1)
})

it('expands stored beat levels locally with zero additional fetches', async () => {
  const user = userEvent.setup()
  const load = vi.fn(async () => fixtureStorylineData())
  render(Storyline, { source: { load } })
  const beat = await screen.findByRole('option', { name: /A token changes hands/ })
  beat.focus()
  await user.keyboard('e')
  expect(await screen.findByRole('option', { name: /Token arrives/ })).toBeTruthy()
  expect(screen.getByRole('option', { name: /Token is named/ })).toBeTruthy()
  // Expanding a detail beat reveals its own stored child.
  const named = screen.getByRole('option', { name: /Token is named/ })
  named.focus()
  await user.keyboard('e')
  expect(await screen.findByRole('option', { name: /Rim inscription/ })).toBeTruthy()
  expect(load).toHaveBeenCalledTimes(1)
})

it('keeps dense fixtures readable: capped lanes, all characters listed, pinning widens the cap', async () => {
  const user = userEvent.setup()
  const load = vi.fn(async () => denseStorylineData(30, 6))
  const view = render(Storyline, { source: { load } })
  expect(await screen.findByText(/16 of 30 characters shown/)).toBeTruthy()
  expect(view.container.querySelectorAll('path.lane')).toHaveLength(16)
  expect(screen.getAllByRole('option', { name: /Character/ })).toHaveLength(30)

  const last = screen.getByRole('option', { name: /Character 29/ })
  expect(last.textContent).toContain('not shown')
  last.focus()
  await user.keyboard('{Enter}')
  await user.click(screen.getByRole('button', { name: 'Pin selected character' }))
  expect(view.container.querySelectorAll('path.lane')).toHaveLength(17)
  expect(screen.getByText(/17 of 30 characters shown/)).toBeTruthy()
  expect(last.textContent).not.toContain('not shown')
})

it('honours initially pinned characters from either data prop or source', async () => {
  const bySource = render(Storyline, {
    source: { load: vi.fn(async () => denseStorylineData(30, 6)) },
    pinned: ['char-20'],
  })
  expect(await bySource.findByText(/17 of 30 characters shown/)).toBeTruthy()
  bySource.unmount()
  const byData = render(Storyline, { data: denseStorylineData(30, 6), pinned: ['char-25'] })
  expect(await byData.findByText(/17 of 30 characters shown/)).toBeTruthy()
})

it('zooms in at a beat, then zooming out past fit recenters every group', async () => {
  const user = userEvent.setup()
  const load = vi.fn(async () => fixtureStorylineData())
  const view = render(Storyline, { source: { load } })
  const beat = await screen.findByRole('option', { name: /A token changes hands/ })
  beat.focus()
  await user.click(screen.getByRole('button', { name: 'Zoom in' }))
  await user.click(screen.getByRole('button', { name: 'Zoom in' }))
  await user.click(screen.getByRole('button', { name: 'Zoom in' }))
  expect(view.container.querySelectorAll('.group-line').length).toBeLessThan(6)

  // Select the chapter-3 beat, then zoom out well past the fit density.
  const later = screen.getByRole('option', { name: /The crossing turns/ })
  later.focus()
  for (let i = 0; i < 6; i++) await user.click(screen.getByRole('button', { name: 'Zoom out' }))
  expect(view.container.querySelectorAll('.group-line')).toHaveLength(6)
  // Further zoom-out at fit is a safe no-op.
  await user.click(screen.getByRole('button', { name: 'Zoom out' }))
  expect(view.container.querySelectorAll('.group-line')).toHaveLength(6)
})

it('keeps beats keyboard-reachable after a character change filters them (M1)', async () => {
  const user = userEvent.setup()
  const load = vi.fn(async () => fixtureStorylineData())
  render(Storyline, { source: { load } })
  const beat = await screen.findByRole('option', { name: /A token changes hands/ })
  beat.focus()
  await user.keyboard('{Enter}')
  expect(screen.getByText(/A token changes hands\. Told in chapter 1/)).toBeTruthy()

  const rue = await screen.findByRole('option', { name: /Rue/ })
  rue.focus()
  await user.keyboard('{Enter}')
  // Rue's beats: only the crossing turns. Some option must carry
  // tabindex=0 (the fallback), and arrow navigation must still work.
  const rueBeat = await screen.findByRole('option', { name: /The crossing turns/ })
  expect(rueBeat.getAttribute('tabindex')).toBe('0')
  expect(document.querySelectorAll('[role="option"][tabindex="0"]')).toBeTruthy()
  rueBeat.focus()
  await user.keyboard('{ArrowDown}')
  expect(document.activeElement?.textContent).toContain('The crossing turns')
  expect(screen.getByText(/Rue selected/)).toBeTruthy()
  await user.keyboard('{Enter}')
})

it('unwinds Esc in the same order from both lists: beat, expand, zoom, character', async () => {
  const user = userEvent.setup()
  const load = vi.fn(async () => fixtureStorylineData())
  const view = render(Storyline, { source: { load } })
  await screen.findByRole('option', { name: /Mina/ })

  async function setup() {
    const beat = screen.getByRole('option', { name: /A token changes hands/ })
    beat.focus()
    await user.keyboard('e')
    await screen.findByRole('option', { name: /Token arrives/ })
    beat.focus()
    await user.click(screen.getByRole('button', { name: 'Zoom in' }))
    beat.focus()
  }

  async function unwind(getFocus: () => HTMLElement) {
    getFocus().focus()
    await user.keyboard('{Escape}')
    // 1: beat selection cleared; expanded detail and zoom remain.
    expect(screen.queryByText(/A token changes hands, chapter/)).toBeNull()
    expect(screen.getByRole('option', { name: /Token arrives/ })).toBeTruthy()
    expect(view.container.querySelectorAll('.group-line').length).toBeLessThan(6)
    getFocus().focus()
    await user.keyboard('{Escape}')
    // 2: expanded beats collapsed.
    expect(screen.queryByRole('option', { name: /Token arrives/ })).toBeNull()
    expect(view.container.querySelectorAll('.group-line').length).toBeLessThan(6)
    getFocus().focus()
    await user.keyboard('{Escape}')
    // 3: zoom reset.
    expect(view.container.querySelectorAll('.group-line')).toHaveLength(6)
    getFocus().focus()
    await user.keyboard('{Escape}')
    // 4: character selection cleared last (asserted by callers).
  }

  await setup()
  await unwind(() => screen.getByRole('option', { name: /A token changes hands/ }))

  // Beats-list pass: reselect everything, then unwind from Characters.
  // Wren (not Mina) so her filtered list includes the expanded
  // "Token arrives" detail beat throughout the chain.
  const wren = screen.getByRole('option', { name: /^Wren/ })
  wren.focus()
  await user.keyboard('{Enter}')
  await setup()
  await unwind(() => wren)
  // Final Esc in each pass cleared the character selection last:
  // after the characters pass the announcer is empty and beats unfilter.
  expect(screen.getByRole('option', { name: /The crossing turns/ })).toBeTruthy()
})

it('clears pinned characters when scopeKey changes', async () => {
  const user = userEvent.setup()
  const view = render(Storyline, { data: fixtureStorylineData(), scopeKey: 'whole' })
  const wren = await screen.findByRole('option', { name: /^Wren/ })
  wren.focus()
  await user.keyboard('p')
  expect(wren.textContent).toContain('pinned')
  await view.rerender({ scopeKey: 'restricted' })
  await vi.waitFor(() => expect(screen.getByRole('option', { name: /^Wren/ }).textContent).not.toContain('pinned'))
})

it("shows committed-empty copy, and hasn't-run copy without a stage entry", async () => {
  const committed = fixtureStorylineData()
  committed.scenes = []
  committed.stages = [{ stage: 'scenes', status: 'committed', through_chapter: 4 }]
  const first = render(Storyline, { source: { load: vi.fn(async () => committed) } })
  expect(await screen.findByText('No scenes recorded yet.')).toBeTruthy()
  expect(screen.queryByText(/hasn't run/)).toBeNull()
  first.unmount()

  const unstaged = fixtureStorylineData()
  unstaged.scenes = []
  unstaged.stages = []
  render(Storyline, { source: { load: vi.fn(async () => unstaged) } })
  expect(
    await screen.findByText(/Scene extraction hasn't run for this edition yet/),
  ).toBeTruthy()
})

it('excludes a pinned mention-only character from lanes and shown counts', async () => {
  const view = render(Storyline, { data: fixtureStorylineData(), pinned: ['teo'] })
  expect(await screen.findByText(/5 of 5 characters shown/)).toBeTruthy()
  expect(screen.queryByRole('option', { name: /Teo/ })).toBeNull()
  expect(view.container.querySelectorAll('path.lane').length).toBe(5)
})

it('slices to the mapped chapters when partial', async () => {
  const view = render(Storyline, {
    source: { load: vi.fn(async () => fixtureStorylineData()) },
    partial: true,
  })
  expect(await screen.findByText(/4 scenes/)).toBeTruthy()
  expect(screen.getByRole('option', { name: /A token changes hands/ })).toBeTruthy()
  expect(screen.getByRole('option', { name: /The ledger opens/ })).toBeTruthy()
  expect(screen.queryByRole('option', { name: /The crossing turns/ })).toBeNull()
  expect(screen.queryByRole('option', { name: /Rue/ })).toBeNull()
  expect(view.container.querySelectorAll('.group-line')).toHaveLength(4)
  // Fit uses the sliced count (4): scenes span the plot width rather
  // than huddling in its left portion at the unsliced fit density.
  const labelXs = [...view.container.querySelectorAll('.group-line')].map((el) =>
    Number(el.getAttribute('x1')),
  )
  expect(labelXs[0]).toBeGreaterThan(150)
  expect(labelXs.at(-1)).toBeGreaterThan(600)
})

it('reloads when the source prop identity changes', async () => {
  const fixtureLoad = vi.fn(async () => fixtureStorylineData())
  const denseLoad = vi.fn(async () => denseStorylineData(30, 6))
  const view = render(Storyline, { source: { load: fixtureLoad } })
  expect(await screen.findByText(/5 of 5 characters shown/)).toBeTruthy()
  expect(fixtureLoad).toHaveBeenCalledTimes(1)
  await view.rerender({ source: { load: denseLoad } })
  expect(await screen.findByText(/16 of 30 characters shown/)).toBeTruthy()
  expect(denseLoad).toHaveBeenCalledTimes(1)
  expect(fixtureLoad).toHaveBeenCalledTimes(1)
})

it('reloads when the data prop identity changes', async () => {
  const view = render(Storyline, { data: fixtureStorylineData() })
  expect(await screen.findByText(/6 scenes/)).toBeTruthy()
  await view.rerender({ data: denseStorylineData(30, 6) })
  expect(await screen.findByText(/16 of 30 characters shown/)).toBeTruthy()
})

it('never renders blank when zooming out from a far anchor (M2 sequence)', async () => {
  const user = userEvent.setup()
  const load = vi.fn(async () => fixtureStorylineData())
  const view = render(Storyline, { source: { load } })
  await screen.findByRole('option', { name: /Mina/ })
  // Zoom in x3 anchored at the chapter-3 beat.
  const later = screen.getByRole('option', { name: /The crossing turns/ })
  later.focus()
  for (let i = 0; i < 3; i++) await user.click(screen.getByRole('button', { name: 'Zoom in' }))
  expect(view.container.querySelectorAll('.group-line').length).toBeLessThan(6)
  // Select the chapter-1 beat, then zoom out repeatedly: every step
  // must render at least one scene group, ending at the fit view.
  const first = screen.getByRole('option', { name: /A token changes hands/ })
  first.focus()
  for (let i = 0; i < 8; i++) {
    await user.click(screen.getByRole('button', { name: 'Zoom out' }))
    expect(view.container.querySelectorAll('.group-line').length).toBeGreaterThanOrEqual(1)
  }
  expect(view.container.querySelectorAll('.group-line')).toHaveLength(6)
})

it('recomputes ready/empty when partial toggles, both directions', async () => {
  const late = fixtureStorylineData()
  late.scenes = late.scenes.filter((s) => s.chapter >= 3)
  late.beats = late.beats.filter((b) => b.chapter >= 3)
  late.detailBeats = late.detailBeats.filter((b) => b.chapter >= 3)
  const view = render(Storyline, { data: late, partial: true })
  // Sliced at load to zero scenes: empty state.
  expect(await screen.findByText('No scenes recorded yet.')).toBeTruthy()
  expect(screen.queryByRole('listbox', { name: 'Characters' })).toBeNull()
  // Toggle partial off: the same loaded data now shows its scenes.
  await view.rerender({ partial: false })
  expect(await screen.findByText(/2 scenes/)).toBeTruthy()
  expect(view.container.querySelectorAll('.group-line')).toHaveLength(2)
  // And back.
  await view.rerender({ partial: true })
  expect(await screen.findByText('No scenes recorded yet.')).toBeTruthy()
  expect(screen.queryByRole('listbox', { name: 'Characters' })).toBeNull()
  await view.rerender({ partial: false })
  expect(await screen.findByText(/2 scenes/)).toBeTruthy()
})

it('keeps lane names apart and labels each chapter once', async () => {
  const view = render(Storyline, { data: denseStorylineData(30, 6) })
  expect(await screen.findByText(/16 of 30 characters shown/)).toBeTruthy()
  const ys = [...view.container.querySelectorAll('text.lane-label')]
    .map((el) => Number(el.getAttribute('y')))
    .sort((a, b) => a - b)
  expect(ys.length).toBeGreaterThan(1)
  for (let i = 1; i < ys.length; i++) expect(ys[i] - ys[i - 1]).toBeGreaterThanOrEqual(14)
  const svg = view.container.querySelector('svg')!
  const height = Number(svg.getAttribute('viewBox')!.split(' ')[3])
  expect(ys.at(-1)!).toBeLessThan(height)
  const ticks = [...view.container.querySelectorAll('text.scene-label')]
  const labels = ticks.map((el) => el.textContent?.trim())
  expect(new Set(labels).size).toBe(labels.length)
  const xs = ticks.map((el) => Number(el.getAttribute('x')))
  for (let i = 1; i < xs.length; i++) expect(xs[i] - xs[i - 1]).toBeGreaterThanOrEqual(34)
})
