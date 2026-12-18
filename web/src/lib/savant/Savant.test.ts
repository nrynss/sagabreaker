import { afterEach, expect, it, vi } from 'vitest'
import { cleanup, render, screen, within } from '@testing-library/svelte'
import Savant from './Savant.svelte'
import App from '../../App.svelte'
import Landing from '../landing/Landing.svelte'
import { books, stages, totals } from './data'

afterEach(() => {
  cleanup()
  window.history.replaceState({}, '', '/')
  vi.restoreAllMocks()
})

it('shows the totals, the stage runs and every public book', () => {
  render(Savant)
  expect(screen.getByRole('heading', { name: 'What Savant did on the live site' })).toBeTruthy()
  const tiles = screen.getByRole('list', { name: 'Totals' })
  expect(within(tiles).getByText('417')).toBeTruthy()
  expect(within(tiles).getByText('3.63M')).toBeTruthy()
  expect(within(tiles).getByText('4,212')).toBeTruthy()
  expect(within(tiles).getByText('80%')).toBeTruthy()
  expect(within(tiles).getByText('586')).toBeTruthy()

  const stageTable = screen.getByRole('table', { name: /Stage runs that called Savant/ })
  expect(within(stageTable).getAllByRole('row')).toHaveLength(stages.length + 1)
  const bookTable = screen.getByRole('table', { name: /Atlas contents per public book/ })
  expect(within(bookTable).getAllByRole('row')).toHaveLength(books.length + 1)
})

it('keeps the snapshot internally consistent', () => {
  for (const s of stages) expect(s.committed + s.refused + s.unknown).toBe(s.runs)
  expect(books).toHaveLength(19)
  expect(books.reduce((sum, b) => sum + b.sceneDrawings, 0)).toBe(totals.sceneDrawings)
  // 20 portraits from earlier readings count in the total but not in any current reading.
  expect(totals.portraitDrawings - books.reduce((sum, b) => sum + b.portraits, 0)).toBe(20)
  expect(totals.stageResultsCalled).toBeLessThan(totals.stageResults)
})

it('serves the page at /savant and links it from the landing page', async () => {
  vi.stubGlobal('fetch', vi.fn(async () => Response.json({ works: [] })))
  window.history.replaceState({}, '', '/savant')
  render(App)
  expect(screen.getByRole('heading', { name: 'What Savant did on the live site' })).toBeTruthy()
  expect(screen.queryByRole('heading', { name: 'Ask a whole novel anything.' })).toBeNull()
  expect(screen.queryByLabelText('Chapter text')).toBeNull()
  cleanup()

  render(Landing, { props: { bundledTitle: null, onOpenWork: () => {}, onOpenBundled: () => {} } })
  const links = screen.getAllByRole('link', { name: 'Savant in numbers' })
  expect(links.length).toBe(2)
  for (const link of links) expect(link.getAttribute('href')).toBe('/savant')
})
