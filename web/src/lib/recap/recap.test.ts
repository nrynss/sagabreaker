import { cleanup, render, screen } from '@testing-library/svelte'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'
import Recap from './Recap.svelte'
import { fixtureRecap } from './fixtures'

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
})

it('renders restricted sections with mode, provenance and evidence buttons, and no future identity', async () => {
  const user = userEvent.setup()
  const onOpenPassage = vi.fn()
  const onSuggestion = vi.fn()
  const view = render(Recap, {
    recap: fixtureRecap('restricted'),
    lastSavedChapter: 2,
    totalChapters: 4,
    canEntireWork: false,
    onOpenPassage,
    onSuggestion,
  })
  expect(screen.getByText('Previously on')).toBeTruthy()
  expect(screen.getByText('Through chapter 2')).toBeTruthy()
  expect(screen.getByText('Recent events')).toBeTruthy()
  expect(screen.getByText('Last appearances')).toBeTruthy()
  expect(screen.getByText('Open threads')).toBeTruthy()
  expect(screen.getAllByText('From story map')).toHaveLength(3)
  expect(screen.getByText('Wren lifted the book to the light.')).toBeTruthy()
  expect(view.container.textContent).not.toContain('Lúcia')
  expect(view.container.textContent).not.toContain('seven')

  await user.click(screen.getAllByRole('button', { name: /Open passage in chapter 2/ })[0])
  expect(onOpenPassage).toHaveBeenCalledWith(
    expect.objectContaining({ chapter: 2, text: 'Mina read the last entry aloud.' }),
  )

  await user.click(screen.getByRole('button', { name: /What remains unresolved/ }))
  expect(onSuggestion).toHaveBeenCalledWith(expect.stringContaining('crossing'))
  expect(onSuggestion.mock.calls[0][0]).not.toContain('Lúcia')
})

it('labels entire-work recaps and hides the selector for whole-work sessions', async () => {
  const onSelectThrough = vi.fn()
  const view = render(Recap, {
    recap: fixtureRecap('entire_work'),
    lastSavedChapter: 4,
    totalChapters: 4,
    canEntireWork: true,
    onSelectThrough,
  })
  expect(screen.getAllByText('Entire work').length).toBeGreaterThan(0)
  expect(document.querySelector('[data-mode="entire_work"]')?.textContent).toBe('Entire work')
  expect(screen.getAllByText('My name is Lúcia Vale.').length).toBeGreaterThan(0)
  // lastSavedChapter === totalChapters: nothing to choose, no selector.
  expect(screen.queryByRole('combobox', { name: 'Recap through chapter' })).toBeNull()
  expect(onSelectThrough).not.toHaveBeenCalled()
  view.unmount()

  // A restricted stopping point keeps the selector, with spaced
  // "(2 of 4)" option copy.
  render(Recap, {
    recap: fixtureRecap('restricted'),
    lastSavedChapter: 2,
    totalChapters: 4,
    canEntireWork: false,
    onSelectThrough,
  })
  const select = screen.getByRole('combobox', { name: 'Recap through chapter' }) as HTMLSelectElement
  expect(select.value).toBe('2')
  expect(select.options[0].textContent).toBe('Last saved chapter (2 of 4)')
})

it('shows the empty state and generates on explicit request', async () => {
  const user = userEvent.setup()
  const onGenerate = vi.fn()
  render(Recap, { recap: null, lastSavedChapter: 2, totalChapters: 4, onGenerate })
  expect(screen.getByText('No recap yet for this stopping point.')).toBeTruthy()
  await user.click(screen.getByRole('button', { name: 'Generate recap' }))
  expect(onGenerate).toHaveBeenCalledTimes(1)
})

it('shows loading and error states with a keyboard-operable retry', async () => {
  const user = userEvent.setup()
  const onRetry = vi.fn()
  const loading = render(Recap, { recap: null, loading: true })
  expect(screen.getByRole('status').textContent).toContain('Preparing your recap')
  loading.unmount()

  render(Recap, { recap: null, error: 'Recap unavailable.', onRetry })
  expect(screen.getByRole('alert').textContent).toContain('Recap unavailable.')
  await user.click(screen.getByRole('button', { name: 'Retry' }))
  expect(onRetry).toHaveBeenCalledTimes(1)
})

it('renders empty sections honestly for a generated-but-empty recap', () => {
  render(Recap, { recap: fixtureRecap('empty'), lastSavedChapter: 2, totalChapters: 4 })
  expect(screen.getAllByText('Nothing recorded here yet.')).toHaveLength(3)
})
