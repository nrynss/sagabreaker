import { afterEach, expect, it, vi } from 'vitest'
import { cleanup, render, screen, within } from '@testing-library/svelte'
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

it('slices the storyline to mapped chapters in partial state', async () => {
  window.history.replaceState({}, '', '/?state=partial')
  render(App)
  expect(await screen.findByRole('option', { name: /A token changes hands/ })).toBeTruthy()
  expect(screen.queryByRole('option', { name: /The crossing turns/ })).toBeNull()
  expect(screen.queryByRole('option', { name: /Rue/ })).toBeNull()
})

it('opens the passage drawer at the beat chapter from the storyline', async () => {
  const user = userEvent.setup()
  render(App)
  const drawer = document.querySelector<HTMLDialogElement>('dialog.drawer')!
  drawer.showModal = () => {
    drawer.open = true
  }
  for (const paragraph of drawer.querySelectorAll('p')) paragraph.scrollIntoView = vi.fn()
  const beat = await screen.findByRole('option', { name: /A token changes hands/ })
  beat.focus()
  await user.keyboard('{Enter}')
  await vi.waitFor(() => expect(drawer.open).toBe(true))
  expect(drawer.querySelector('h2')?.textContent).toBe(books[0].chapters[0].title)
  // The fixture beat's quote is a verbatim book sentence, so the
  // drawer actually highlights a paragraph.
  expect(drawer.querySelectorAll('p.highlight').length).toBeGreaterThan(0)
})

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
  expect(document.activeElement).toBe(tab('Atlas'))
  await user.click(tab('Contents'))
  await user.click(screen.getByRole('button', { name: /Mina/ }))
  expect(document.activeElement).toBe(tab('Atlas'))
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

it('returns focus to Atlas on chapter shortcuts and clears citation highlights on navigation', async () => {
  const media = window.matchMedia('(max-width: 900px)')
  vi.spyOn(window, 'matchMedia').mockImplementation((query) =>
    query === media.media ? { ...media, matches: true } : media,
  )
  const user = userEvent.setup()
  render(App)
  const atlas = screen.getByRole('tab', { name: 'Atlas' })
  const ask = screen.getByRole('tab', { name: 'Ask' })
  await user.click(ask)
  await user.keyboard(']')
  expect(document.activeElement).toBe(atlas)
  await user.click(ask)
  await user.click(screen.getByRole('button', { name: 'Where is Teo?' }))
  // jsdom does not implement modal focus restoration or scrolling.
  const drawer = document.querySelector<HTMLDialogElement>('dialog.drawer')!
  drawer.showModal = () => { drawer.open = true }
  for (const paragraph of drawer.querySelectorAll('p')) paragraph.scrollIntoView = vi.fn()
  await user.click(screen.getByRole('button', { name: 'Chapter 2' }))
  expect(document.activeElement).toBe(atlas)
  expect(drawer.querySelector('.highlight')?.textContent).toContain('Reykjavík')
  await user.click(within(drawer).getByRole('button', { name: 'Next chapter' }))
  expect(drawer.querySelector('.highlight')).toBeNull()
})
