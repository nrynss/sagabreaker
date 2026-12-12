import { afterEach, expect, it, vi } from 'vitest'
import { cleanup, render, screen } from '@testing-library/svelte'
import userEvent from '@testing-library/user-event'
import App from './App.svelte'
import { books, examples, findPassage } from './lib/fixtures'

afterEach(() => {
  cleanup()
  window.history.replaceState({}, '', '/')
  vi.restoreAllMocks()
})

it('reads both reviewed stories and returns literal excerpts', () => {
  expect(books.map((book) => book.chapters.length)).toEqual([4, 14])
  expect(books[1].chapters[6].text).not.toContain('PART II.')
  expect(findPassage(books[0], 0, 'Where is Teo?')?.paragraph).toContain('Reykjavík')
  expect(findPassage(books[0], 2, 'Mind the step')?.index).toBe(2)
  expect(findPassage(books[1], 0, 'quux')).toBeUndefined()
})

it('links each suggested question to a relevant source paragraph', () => {
  for (const book of books) {
    for (const [prompt, anchor] of Object.entries(examples[book.id])) {
      expect(findPassage(book, 0, prompt)?.paragraph).toContain(anchor)
    }
  }
})

it.each(['loading', 'partial', 'empty', 'failed'])(
  'keeps questions usable during %s analysis',
  async (state) => {
    window.history.replaceState({}, '', '/?state=' + state)
    const user = userEvent.setup()
    render(App)
    expect(screen.getByRole('status').textContent).toBeTruthy()
    await user.type(screen.getByRole('textbox'), 'Where is Teo?{Enter}')
    expect(screen.getByRole('blockquote').textContent).toContain('Reykjavík')
    expect(screen.getByRole('button', { name: 'Read chapter' })).toBeTruthy()
  },
)

it('routes keyboard shortcuts outside the composer and clears state on work change', async () => {
  const user = userEvent.setup()
  render(App)
  await user.keyboard(']')
  expect(screen.getByRole('heading', { name: 'The empty chair' })).toBeTruthy()
  await user.keyboard('/')
  expect(document.activeElement).toBe(screen.getByRole('textbox'))
  await user.keyboard(']r')
  expect(screen.getByRole('heading', { name: 'The empty chair' })).toBeTruthy()
  await user.selectOptions(screen.getByRole('combobox'), 'A Study in Scarlet')
  expect(screen.getByRole('heading', { name: 'MR. SHERLOCK HOLMES' })).toBeTruthy()
  expect((screen.getByRole('textbox') as HTMLInputElement).value).toBe('')
  expect(screen.queryByText('The brass token')).toBeNull()
})

it('retains selections and the question draft through mobile tabs', async () => {
  const media = window.matchMedia('(max-width: 900px)')
  vi.spyOn(window, 'matchMedia').mockImplementation((query) =>
    query === media.media ? { ...media, matches: true } : media,
  )
  const user = userEvent.setup()
  render(App)
  const tab = (name: string) => screen.getByRole('tab', { name })
  await user.click(tab('Contents'))
  await user.click(screen.getByRole('button', { name: /The crossing/ }))
  await user.click(tab('Contents'))
  await user.click(screen.getByRole('button', { name: /Mina/ }))
  await user.click(screen.getByRole('button', { name: 'The brass token' }))
  await user.click(tab('Atlas'))
  await user.keyboard('{ArrowRight}')
  expect(document.activeElement).toBe(tab('Ask'))
  await user.type(screen.getByRole('textbox'), 'token')
  await user.click(tab('Atlas'))
  expect(screen.getByText(/seventh passenger/)).toBeTruthy()
  expect(screen.getByText(/disc rings/)).toBeTruthy()
  await user.click(tab('Ask'))
  expect((screen.getByRole('textbox') as HTMLInputElement).value).toBe('token')
})
