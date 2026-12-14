import { afterEach, expect, it, vi } from 'vitest'
import { cleanup, render, screen } from '@testing-library/svelte'
import userEvent from '@testing-library/user-event'
import Landing from './Landing.svelte'
import App from '../../App.svelte'
import type { PublicWork } from '../ingest/client'

afterEach(() => {
  cleanup()
  window.history.replaceState({}, '', '/')
  vi.restoreAllMocks()
})

const shelfWorks = [
  { id: 'a'.repeat(32), title: 'The Count of Monte Cristo', size_bytes: 2_700_000, chapter_count: 117 },
  { id: 'b'.repeat(32), title: 'A Study in Scarlet', size_bytes: 243_514, chapter_count: 9 },
  { id: 'c'.repeat(32), title: 'Small Tale', size_bytes: 58_400, chapter_count: 2 },
  // Larger than one 4M call: an honest shelf card, never the hero showcase.
  { id: 'd'.repeat(32), title: 'The Holy Bible', size_bytes: 4_336_576, chapter_count: 1000 },
]

function mockShelf(works: unknown[]) {
  vi.stubGlobal(
    'fetch',
    vi.fn(async () => Response.json({ works })),
  )
}

function renderLanding(
  onOpenWork: (work: PublicWork) => Promise<void> | void = () => {},
  onOpenBundled: () => void = () => {},
) {
  return render(Landing, {
    props: { onOpenWork, onOpenBundled, bundledTitle: 'The Bell Book' },
  })
}

it('renders the hero, sections and calls to action', async () => {
  mockShelf(shelfWorks)
  renderLanding()
  expect(
    screen.getByRole('heading', { name: 'Ask a whole novel anything.' }),
  ).toBeTruthy()
  expect(screen.getByText(/A reader’s atlas for long stories/)).toBeTruthy()
  expect(screen.getByText(/whole book you are allowed to read/)).toBeTruthy()
  expect(screen.getByText(/through-your-chapter limit/)).toBeTruthy()
  expect(screen.getByRole('link', { name: /Browse the library/ }).getAttribute('href')).toBe(
    '#library',
  )
  expect(screen.getByRole('link', { name: /2-minute demo/ }).getAttribute('href')).toBe('#demo')
  expect(screen.getByRole('heading', { name: 'How it works' })).toBeTruthy()
  expect(screen.getByRole('heading', { name: 'See it on the live site' })).toBeTruthy()
  expect(screen.getByRole('heading', { name: 'The library shelf' })).toBeTruthy()
  expect(screen.getByRole('heading', { name: 'Your own books' })).toBeTruthy()
  expect(screen.getByRole('heading', { name: /What you can do once a book is open/ })).toBeTruthy()
  expect(screen.getByRole('link', { name: /Skip to the library/ }).getAttribute('href')).toBe(
    '#library',
  )
  // Honest scope notes: no scenes claimed for unextracted editions,
  // continuity framed as hypotheses.
  expect(screen.getByText(/instead of inventing detail/)).toBeTruthy()
  expect(screen.getByText(/hypotheses to check, not verdicts/)).toBeTruthy()
  // The demo film is present with poster + source, no autoplay.
  const video = document.querySelector('video')!
  expect(video.getAttribute('src')).toBe('/demo.mp4')
  expect(video.getAttribute('poster')).toBe('/posters/demo-poster.png')
  expect(video.hasAttribute('autoplay')).toBe(false)
  expect(video.hasAttribute('controls')).toBe(true)
  expect(screen.getByText(/Recorded on the live site with the Bell Book/)).toBeTruthy()
  await screen.findByRole('button', { name: 'Open The Count of Monte Cristo' })
})

it('computes the stat strip from shelf data instead of hardcoding it', async () => {
  mockShelf(shelfWorks)
  renderLanding()
  expect(await screen.findByText('4 public editions')).toBeTruthy()
  // Showcase is the largest edition within the oversize threshold —
  // the Bible (4.3M) must not headline as >100% of the 4M context.
  expect(screen.getByText(/The Count of Monte Cristo ≈ 2.7M tokens/)).toBeTruthy()
  expect(screen.getByText('68% of the 4M context')).toBeTruthy()
  expect(screen.queryByText(/The Holy Bible ≈ 4.3M tokens/)).toBeNull()
  expect(screen.getByText('Verified passages')).toBeTruthy()
  expect(screen.getByText('browse at zero inference')).toBeTruthy()
})

it('lists shelf cards with size, tokens and context share, and opens by id', async () => {
  mockShelf(shelfWorks)
  const onOpenWork = vi.fn()
  const user = userEvent.setup()
  renderLanding(onOpenWork)
  const scarlet = await screen.findByRole('button', { name: 'Open A Study in Scarlet' })
  expect(screen.getByText(/243,514 bytes/)).toBeTruthy()
  expect(screen.getByText(/~243,514 tokens \(6\.1% of 4M\)/)).toBeTruthy()
  expect(screen.getByText(/9 chapters/)).toBeTruthy()
  // The oversize edition's card says so honestly on its token line.
  expect(screen.getByText(/larger than a single 4M call — read & search work, atlas building/)).toBeTruthy()
  await user.click(scarlet)
  expect(onOpenWork).toHaveBeenCalledTimes(1)
  expect(onOpenWork.mock.calls[0][0]).toMatchObject({ id: 'b'.repeat(32), title: 'A Study in Scarlet' })
})

it('shows the bundled demo as a distinct labelled card', async () => {
  mockShelf([])
  const onOpenBundled = vi.fn()
  const user = userEvent.setup()
  renderLanding(vi.fn(), onOpenBundled)
  expect(screen.getByText(/Bundled demo — hand-authored atlas/)).toBeTruthy()
  expect(screen.getByText('The Bell Book')).toBeTruthy()
  await user.click(screen.getByRole('button', { name: /Open the bundled demo/ }))
  expect(onOpenBundled).toHaveBeenCalledTimes(1)
  // Empty shelf still explains itself rather than rendering nothing.
  expect(await screen.findByText(/No public editions on the shelf right now/)).toBeTruthy()
})

it('shows loading then an error state with retry for the shelf', async () => {
  let calls = 0
  vi.stubGlobal(
    'fetch',
    vi.fn(async () => {
      calls++
      if (calls === 1) return new Promise<Response>(() => {})
      return Response.json({ works: shelfWorks.slice(0, 1) })
    }),
  )
  render(Landing, { props: { onOpenWork: vi.fn(), onOpenBundled: vi.fn(), bundledTitle: null } })
  expect(screen.getByRole('status').textContent).toContain('Loading the shelf')
  cleanup()
  vi.restoreAllMocks()

  vi.stubGlobal(
    'fetch',
    vi.fn(async () => Response.json({ error: { message: 'down' } }, { status: 503 })),
  )
  const user = userEvent.setup()
  render(Landing, { props: { onOpenWork: vi.fn(), onOpenBundled: vi.fn(), bundledTitle: null } })
  expect(await screen.findByRole('alert')).toBeTruthy()
  expect(screen.getByText(/could not be loaded/)).toBeTruthy()
  expect(screen.queryByRole('button', { name: /Open the bundled demo/ })).toBeNull()
  await user.click(screen.getByRole('button', { name: 'Try again' }))
  expect(await screen.findByRole('alert')).toBeTruthy()
})

it('surfaces an open failure on the shelf without leaving the page', async () => {
  mockShelf(shelfWorks)
  const user = userEvent.setup()
  renderLanding(async () => {
    throw new Error('This edition could not be opened.')
  })
  await user.click(await screen.findByRole('button', { name: 'Open Small Tale' }))
  expect(await screen.findByRole('alert')).toBeTruthy()
  expect(screen.getByText('This edition could not be opened.')).toBeTruthy()
})

it('brand click returns from an open work to the landing (App wiring)', async () => {
  window.history.replaceState({}, '', '/')
  const user = userEvent.setup()
  mockShelf(shelfWorks)
  render(App)
  // Fresh visit: landing, no work-open dropdown anywhere.
  expect(
    await screen.findByRole('heading', { name: 'Ask a whole novel anything.' }),
  ).toBeTruthy()
  expect(screen.queryByRole('combobox', { name: 'Select work' })).toBeNull()
  // Open the bundled demo from its landing card. Opening lands on
  // the book text itself (T9.6), with the atlas one click away.
  await user.click(screen.getByRole('button', { name: /Open the bundled demo/ }))
  expect(await screen.findByLabelText('Chapter text')).toBeTruthy()
  expect(document.querySelector('dialog.drawer')).toBeNull()
  expect(screen.queryByRole('combobox', { name: 'Select work' })).toBeNull()
  expect(screen.getByText('The Bell Book')).toBeTruthy()
  // Brand and Library both return to the landing.
  await user.click(screen.getByRole('button', { name: 'Sagabreaker home' }))
  expect(
    await screen.findByRole('heading', { name: 'Ask a whole novel anything.' }),
  ).toBeTruthy()
  expect(screen.queryByRole('heading', { name: 'Story atlas' })).toBeNull()
})
