import { cleanup, fireEvent, render, screen, within } from '@testing-library/svelte'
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

it('groups the minor tail into one muted band that expands on request', async () => {
  const user = userEvent.setup()
  const view = render(Storyline, { data: denseStorylineData(30, 6) })
  expect(await screen.findByText(/16 of 30 characters shown/)).toBeTruthy()
  // Eight lanes rank below the leading eight; their names are listed
  // compactly instead of as eight separate gutter labels.
  const band = screen.getByRole('group', { name: 'Minor characters' })
  expect(band.textContent).toContain('Character 09')
  expect(band.textContent).toContain('Character 16')
  expect(view.container.querySelectorAll('text.lane-label')).toHaveLength(8)
  const show = screen.getByRole('button', { name: 'Show 8 more characters' })
  expect(show.getAttribute('aria-expanded')).toBe('false')
  await user.click(show)
  expect(screen.getByRole('button', { name: 'Collapse characters' })).toBeTruthy()
  expect(screen.getAllByRole('button', { name: /Character \d\d/ })).toHaveLength(8)
  expect(view.container.querySelectorAll('text.lane-label')).toHaveLength(16)
  // A chip is a real control: it selects its character like the list.
  await user.click(screen.getByRole('button', { name: 'Character 09' }))
  expect(screen.getByText(/Character 09 selected/)).toBeTruthy()
  expect(
    screen.getByRole('option', { name: /Character 09/ }).getAttribute('aria-selected'),
  ).toBe('true')
  await user.click(screen.getByRole('button', { name: 'Collapse characters' }))
  expect(screen.queryAllByRole('button', { name: /Character \d\d/ })).toHaveLength(0)
})

it('opens the band when a grouped character is selected from the list', async () => {
  const user = userEvent.setup()
  render(Storyline, { data: denseStorylineData(30, 6) })
  expect(await screen.findByText(/16 of 30 characters shown/)).toBeTruthy()
  expect(screen.getByRole('button', { name: 'Show 8 more characters' })).toBeTruthy()
  await user.click(screen.getByRole('option', { name: /Character 09/ }))
  expect(screen.getByRole('button', { name: 'Collapse characters' })).toBeTruthy()
  expect(screen.getByRole('button', { name: 'Character 09' })).toBeTruthy()
})

it('says one more character, not one more characters', async () => {
  render(Storyline, { data: denseStorylineData(9, 6) })
  expect(await screen.findByText(/9 of 9 characters shown/)).toBeTruthy()
  await fireEvent.click(screen.getByRole('button', { name: 'Show 1 more character' }))
  expect(screen.getByRole('button', { name: 'Collapse character' })).toBeTruthy()
})

it('names every lane where it first enters, not only in the left column', async () => {
  const view = render(Storyline, { data: denseStorylineData(30, 6) })
  expect(await screen.findByText(/16 of 30 characters shown/)).toBeTruthy()
  const inline = [...view.container.querySelectorAll('text.lane-inline')]
  expect(inline).toHaveLength(16)
  const xs = inline.map((el) => Number(el.getAttribute('x')))
  // Every label sits in the plot beside its first point, never at the
  // gutter's x=8.
  expect(Math.min(...xs)).toBeGreaterThan(150)
  expect(inline.map((el) => el.textContent?.trim())).toContain('Character 09')
  expect(Math.max(...xs)).toBeLessThan(720)
})

it('names only left-edge characters in the gutter, level with their own lines', async () => {
  const view = render(Storyline, { data: fixtureStorylineData() })
  expect(await screen.findByText(/5 of 5 characters shown/)).toBeTruthy()
  const gutter = [...view.container.querySelectorAll('text.lane-label')]
  // Only Mina and Wren are on a row at the left edge; Sana, Ivo and
  // Rue enter later, so the chart names them instead of the gutter.
  expect(gutter.map((el) => el.textContent?.trim())).toEqual(['Mina', 'Wren'])
  const ys = gutter.map((el) => Number(el.getAttribute('y')))
  expect(new Set(ys).size).toBe(ys.length)
  for (const el of gutter) {
    const id = el.getAttribute('data-character') as string
    const points = [...view.container.querySelectorAll(`circle[data-character="${id}"]`)].sort(
      (a, b) => Number(a.getAttribute('cx')) - Number(b.getAttribute('cx')),
    )
    expect(points.length).toBeGreaterThan(0)
    // The label baseline is the row centre + 4: it must sit on the
    // row of the line's leftmost point, never another row.
    expect(Number(el.getAttribute('y')) - 4).toBeCloseTo(Number(points[0].getAttribute('cy')), 5)
  }
  // Every lane still carries its in-chart name…
  const inline = [...view.container.querySelectorAll('text.lane-inline')].map((el) =>
    el.textContent?.trim(),
  )
  expect(inline).toEqual(expect.arrayContaining(['Mina', 'Wren', 'Sana', 'Ivo', 'Rue']))
  // …and the keyboard listbox still lists every character.
  const list = screen.getByRole('listbox', { name: 'Characters' })
  const options = within(list).getAllByRole('option')
  expect(options).toHaveLength(5)
  for (const name of ['Mina', 'Wren', 'Sana', 'Ivo', 'Rue'])
    expect(options.map((option) => option.textContent).join(' ')).toContain(name)
})

it('uses the compact coordinate space and short names on phones', async () => {
  vi.spyOn(window, 'matchMedia').mockImplementation(
    (query: string) =>
      ({
        matches: query === '(max-width: 640px)',
        media: query,
        onchange: null,
        addEventListener: vi.fn(),
        removeEventListener: vi.fn(),
        addListener: vi.fn(),
        removeListener: vi.fn(),
        dispatchEvent: vi.fn(),
      }) as unknown as MediaQueryList,
  )
  // jsdom does no layout, so feed the width the chart would measure on a
  // 390 px phone (358 px of content); the viewBox clamps it to 360.
  vi.spyOn(Element.prototype, 'clientWidth', 'get').mockReturnValue(358)
  const view = render(Storyline, { data: denseStorylineData(30, 6) })
  expect(await screen.findByText(/16 of 30 characters shown/)).toBeTruthy()
  const svg = view.container.querySelector('svg')!
  const [, , width] = svg.getAttribute('viewBox')!.split(' ').map(Number)
  expect(width).toBe(360)
  const texts = [...svg.querySelectorAll('text.lane-inline, text.lane-label, text.scene-label')]
  expect(texts.length).toBeGreaterThan(0)
  for (const el of texts) {
    const x = Number(el.getAttribute('x'))
    expect(x).toBeGreaterThanOrEqual(0)
    expect(x).toBeLessThanOrEqual(width)
  }
  // Compact names are capped at ten characters (ellipsis included).
  for (const el of svg.querySelectorAll('text.lane-inline, text.lane-label'))
    expect((el.textContent ?? '').trim().length).toBeLessThanOrEqual(10)
  // The fit uses the compact plot width, not the desktop one.
  const tickXs = [...svg.querySelectorAll('text.scene-label')].map((el) => Number(el.getAttribute('x')))
  expect(Math.max(...tickXs)).toBeGreaterThan(300)
})

it('caps chapter ticks at twelve on a 500-scene timeline', async () => {
  const view = render(Storyline, { data: denseStorylineData(30, 500) })
  expect(await screen.findByText(/16 of 30 characters shown/)).toBeTruthy()
  expect(view.container.querySelectorAll('text.scene-label')).toHaveLength(12)
})

it('highlights one whole line from the list, and from an inline name', async () => {
  const view = render(Storyline, { data: denseStorylineData(30, 6) })
  expect(await screen.findByText(/16 of 30 characters shown/)).toBeTruthy()
  const option = screen.getByRole('option', { name: /Character 03/ })
  await fireEvent.focus(option)
  expect(option.className).toContain('emphasized')
  const paths = [...view.container.querySelectorAll('path.lane')]
  expect(paths.filter((el) => el.classList.contains('emphasized'))).toHaveLength(1)
  expect(view.container.querySelectorAll('text.lane-inline.emphasized')).toHaveLength(1)
  // Emphasis is not colour alone: a wide dashed overlay marks the line.
  expect(view.container.querySelectorAll('path.lane-focus')).toHaveLength(1)
  expect(
    paths
      .filter((el) => !el.classList.contains('emphasized'))
      .every((el) => Number(el.getAttribute('opacity')) <= 0.08),
  ).toBe(true)
  await fireEvent.blur(option)
  expect(view.container.querySelectorAll('path.lane.emphasized')).toHaveLength(0)

  // Hovering the in-line name drives the same shared emphasis.
  const label = [...view.container.querySelectorAll('text.lane-inline')].find(
    (el) => el.textContent?.trim() === 'Character 03',
  ) as SVGTextElement
  await fireEvent.mouseEnter(label)
  expect(view.container.querySelectorAll('path.lane.emphasized')).toHaveLength(1)
  await fireEvent.mouseLeave(label)
  expect(view.container.querySelectorAll('path.lane.emphasized')).toHaveLength(0)

  // The band's chips join the same emphasis once expanded.
  await fireEvent.click(screen.getByRole('button', { name: 'Show 8 more characters' }))
  const chip = screen.getByRole('button', { name: 'Character 09' })
  await fireEvent.focus(chip)
  expect(view.container.querySelectorAll('path.lane.emphasized')).toHaveLength(1)
  await fireEvent.blur(chip)
  expect(view.container.querySelectorAll('path.lane.emphasized')).toHaveLength(0)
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
