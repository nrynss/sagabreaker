import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, within } from '@testing-library/svelte'
import userEvent from '@testing-library/user-event'
import { tick } from 'svelte'
import App from './App.svelte'
import { books, examples, findPassage } from './lib/fixtures'

// T9.4: a fresh visit lands on the landing page with no work open.
// Reader suites open the bundled demo from its landing card first;
// deep-link renders (?state= / ?analysis_id=) already start in the
// reader, so the helper is a no-op there.
// T9.6: opening a book lands on the reading pane (the book text is
// the main surface, no popup); the atlas is one click away.
async function openBundledDemo(user?: ReturnType<typeof userEvent.setup>) {
  const button = screen.queryByRole('button', { name: /bundled demo/i })
  if (!button) return
  await (user ?? userEvent.setup()).click(button)
  expect(
    await screen.findByRole('heading', { name: books[0].chapters[0].title }),
  ).toBeTruthy()
  expect(screen.getByLabelText('Chapter text')).toBeTruthy()
  expect(document.querySelector('dialog.drawer')).toBeNull()
}

async function showAtlasPanel(user?: ReturnType<typeof userEvent.setup>) {
  const u = user ?? userEvent.setup()
  const tab = screen.queryByRole('tab', { name: 'Atlas' })
  if (tab) await u.click(tab)
  else await u.click(screen.getByRole('button', { name: 'Atlas' }))
  expect(await screen.findByRole('heading', { name: 'Story atlas' })).toBeTruthy()
}

function readingPane() {
  return screen.getByLabelText('Chapter text')
}

// Existing reader suites open remote books with a remembered
// whole-book choice so T9.7's first-open gate does not interrupt what
// they are testing. The opening suites below restore this spy to walk
// the fresh-first-open path.
const originalGetItem = window.localStorage.getItem.bind(window.localStorage)
function rememberWholeBook() {
  vi.spyOn(window.localStorage, 'getItem').mockImplementation((key: string) => {
    if (key.startsWith('sagabreaker:opening:'))
      return JSON.stringify({ choice: 'whole', through: 0 })
    return originalGetItem(key)
  })
}

beforeEach(rememberWholeBook)
afterEach(() => {
  cleanup()
  window.history.replaceState({}, '', '/')
  vi.restoreAllMocks()
})

it('names the Library control when its text is hidden on a phone', async () => {
  const user = userEvent.setup()
  render(App)
  await openBundledDemo(user)
  // <=720px hides the span, so aria-label is the only accessible name
  // (4.1.2 / axe button-name).
  const library = screen.getByRole('button', { name: 'Library' })
  expect(library.getAttribute('aria-label')).toBe('Library')
})

it('moves focus to the chapter heading when a book opens', async () => {
  const user = userEvent.setup()
  render(App)
  await openBundledDemo(user)
  await vi.waitFor(() =>
    expect(document.activeElement).toBe(
      within(readingPane()).getByRole('heading', { name: 'Chapter 01' }),
    ),
  )
})

it('reads the bundled demo story and returns literal excerpts', () => {
  // Only the hand-authored Bell fixture ships bundled (T9.3); real
  // editions such as Scarlet come from the server library shelf.
  expect(books.map((book) => book.chapters.length)).toEqual([4])
  expect(findPassage(books[0], 0, 'Where is Teo?')?.paragraph).toContain('Reykjavík')
  expect(findPassage(books[0], 2, 'Mind the step')?.index).toBe(2)
  expect(findPassage(books[0], 0, 'quux')).toBeUndefined()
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
    await openBundledDemo(user)
    await showAtlasPanel(user)
    expect(screen.getByRole('status').textContent).toBeTruthy()
    await user.type(screen.getByRole('textbox'), 'Where is Teo?{Enter}')
    expect(screen.getByRole('blockquote').textContent).toContain('Reykjavík')
    // The book text is already the main surface — no separate
    // "open the chapter" step (T9.6).
    expect(readingPane().textContent).toContain('Mina opened the ferry office')
    // Bundled-demo answers are canned local excerpts, never Savant
    // reads: no scope line may claim otherwise (T9.9).
    expect(screen.queryByText(/Savant read/)).toBeNull()
  },
)

it('slices the storyline to mapped chapters in partial state', async () => {
  window.history.replaceState({}, '', '/?state=partial')
  render(App)
    await openBundledDemo()
  await showAtlasPanel()
  expect(await screen.findByRole('option', { name: /A token changes hands/ })).toBeTruthy()
  expect(screen.queryByRole('option', { name: /The crossing turns/ })).toBeNull()
  expect(screen.queryByRole('option', { name: /Rue/ })).toBeNull()
})

it('opens the beat passage in the reading pane (no drawer) from the storyline', async () => {
  const user = userEvent.setup()
  Element.prototype.scrollIntoView = vi.fn()
  render(App)
    await openBundledDemo(user)
  await showAtlasPanel(user)
  const beat = await screen.findByRole('option', { name: /A token changes hands/ })
  beat.focus()
  await user.keyboard('{Enter}')
  await vi.waitFor(() =>
    expect(readingPane().querySelector('mark.highlight')?.textContent).toContain(
      'set down a brass token',
    ),
  )
  expect(document.querySelector('dialog.drawer')).toBeNull()
  expect(within(readingPane()).getByRole('heading', { name: books[0].chapters[0].title })).toBeTruthy()
  expect(readingPane().querySelectorAll('mark.highlight').length).toBeGreaterThan(0)
})

it('routes keyboard shortcuts outside the composer', async () => {
  const user = userEvent.setup()
  render(App)
    await openBundledDemo(user)
  await user.keyboard(']')
  expect(screen.getByRole('heading', { name: 'The empty chair' })).toBeTruthy()
  await user.keyboard('/')
  expect(document.activeElement).toBe(screen.getByRole('textbox'))
  await user.keyboard(']r')
  expect(screen.getByRole('heading', { name: 'The empty chair' })).toBeTruthy()
})

it('routes the mobile "/" shortcut to the Ask tab, not Atlas', async () => {
  const media = window.matchMedia('(max-width: 900px)')
  vi.spyOn(window, 'matchMedia').mockImplementation((query) =>
    query === media.media ? { ...media, matches: true } : media,
  )
  const user = userEvent.setup()
  render(App)
  await openBundledDemo(user)
  expect(screen.getByRole('tab', { name: 'Read' }).getAttribute('aria-selected')).toBe('true')
  await user.keyboard('/')
  const ask = screen.getByRole('tab', { name: 'Ask' })
  expect(ask.getAttribute('aria-selected')).toBe('true')
  expect(screen.getByRole('tab', { name: 'Atlas' }).getAttribute('aria-selected')).toBe('false')
  const input = screen.getByRole('textbox', { name: 'Ask a question' })
  expect(input.closest('[hidden]')).toBeNull()
  expect(document.activeElement).toBe(input)
})

it('retains selections and the question draft through mobile tabs', async () => {
  const media = window.matchMedia('(max-width: 900px)')
  vi.spyOn(window, 'matchMedia').mockImplementation((query) =>
    query === media.media ? { ...media, matches: true } : media,
  )
  const user = userEvent.setup()
  render(App)
    await openBundledDemo(user)
  const tab = (name: string) => screen.getByRole('tab', { name })
  await user.click(tab('Contents'))
  await user.click(screen.getByRole('button', { name: /The crossing/ }))
  // Picking a chapter in Contents now lands on the book text (T9.6).
  expect(document.activeElement).toBe(tab('Read'))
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

it('syncs legacy sidebar and legend selection into the shared explorer', async () => {
  const user = userEvent.setup()
  render(App)
    await openBundledDemo(user)
  await showAtlasPanel(user)
  await screen.findByRole('option', { name: /Mina/ })
  await user.click(screen.getByRole('button', { name: /^MMina$/ }))
  expect(screen.getAllByText(/Mina selected/).length).toBeGreaterThan(0)
  await user.click(screen.getByRole('button', { name: 'The brass token' }))
  expect(screen.getByText('Story thread: The brass token')).toBeTruthy()
})

it('legend thread selection wins over a selected beat from another thread', async () => {
  const user = userEvent.setup()
  render(App)
    await openBundledDemo(user)
  await showAtlasPanel(user)
  const beat = await screen.findByRole('option', { name: /A token changes hands/ })
  await user.click(beat)
  expect(screen.getByText('Story thread: The brass token')).toBeTruthy()

  await user.click(screen.getByRole('button', { name: 'The ledger' }))
  expect(screen.getByText('Story thread: The ledger')).toBeTruthy()
  expect(screen.queryByText('Story thread: The brass token')).toBeNull()
  expect(document.body.textContent).not.toContain('A token changes hands · Chapter')

  await user.click(screen.getByRole('button', { name: 'The brass token' }))
  expect(screen.getByText('Story thread: The brass token')).toBeTruthy()
  expect(screen.queryByText('Story thread: The ledger')).toBeNull()
})

it('legend pressed state follows the explorer beat thread; toggle-off clears the beat', async () => {
  const user = userEvent.setup()
  render(App)
    await openBundledDemo(user)
  await showAtlasPanel(user)
  const tokenLegend = () => screen.getByRole('button', { name: 'The brass token' })
  const ledgerLegend = () => screen.getByRole('button', { name: 'The ledger' })

  // Select Mina, then the token beat that belongs to her.
  await user.click(await screen.findByRole('option', { name: /Mina/ }))
  await user.click(screen.getByRole('option', { name: /A token changes hands/ }))
  expect(screen.getByText('Story thread: The brass token')).toBeTruthy()
  // Legend follows the store in the beat→legend direction.
  expect(tokenLegend().getAttribute('aria-pressed')).toBe('true')
  expect(ledgerLegend().getAttribute('aria-pressed')).toBe('false')

  // Toggle the pressed legend off: beat and thread clear together,
  // announcement matches, character selection remains.
  await user.click(tokenLegend())
  expect(tokenLegend().getAttribute('aria-pressed')).toBe('false')
  expect(screen.queryByText('Story thread: The brass token')).toBeNull()
  expect(document.body.textContent).not.toContain('A token changes hands · Chapter')
  expect(screen.getAllByText(/Selection cleared/).length).toBeGreaterThan(0)
  const mina = await screen.findByRole('option', { name: /Mina/ })
  expect(mina.getAttribute('aria-selected')).toBe('true')
  expect(screen.getAllByText(/Mina selected/).length).toBeGreaterThan(0)

  // Selecting the beat again re-presses the token legend.
  await user.click(screen.getByRole('option', { name: /A token changes hands/ }))
  expect(tokenLegend().getAttribute('aria-pressed')).toBe('true')
  expect(ledgerLegend().getAttribute('aria-pressed')).toBe('false')
})

it('focus paragraph follows explorer thread: toggle-off hides it, beat change moves it', async () => {
  const user = userEvent.setup()
  render(App)
    await openBundledDemo(user)
  await showAtlasPanel(user)
  const tokenLegend = () => screen.getByRole('button', { name: 'The brass token' })
  const ledgerLegend = () => screen.getByRole('button', { name: 'The ledger' })

  await user.click(await screen.findByRole('option', { name: /Mina/ }))
  await user.click(screen.getByRole('option', { name: /A token changes hands/ }))
  // Token beat → store thread → paragraph shows the token thread entry.
  expect(screen.getByText(/stranger sets a brass token/)).toBeTruthy()
  expect(tokenLegend().getAttribute('aria-pressed')).toBe('true')

  // Toggle the token legend off: paragraph absent, legend unpressed.
  await user.click(tokenLegend())
  expect(tokenLegend().getAttribute('aria-pressed')).toBe('false')
  expect(screen.queryByText(/stranger sets a brass token/)).toBeNull()

  // Legend on again: paragraph present matching the token thread.
  await user.click(tokenLegend())
  expect(screen.getByText(/stranger sets a brass token/)).toBeTruthy()

  // Storyline beat change moves the paragraph (and legend) to ledger.
  await user.click(screen.getByRole('option', { name: /The ledger opens/ }))
  expect(screen.getByText(/old record of crossings/)).toBeTruthy()
  expect(screen.queryByText(/stranger sets a brass token/)).toBeNull()
  expect(ledgerLegend().getAttribute('aria-pressed')).toBe('true')
  expect(tokenLegend().getAttribute('aria-pressed')).toBe('false')
})

it('character focus-paragraph clear also clears the explorer selection', async () => {
  const user = userEvent.setup()
  render(App)
    await openBundledDemo(user)
  // Sidebar selection syncs both legacy state and the explorer store.
  await user.click(await screen.findByRole('button', { name: /^MMina$/ }))
  expect(await screen.findByRole('option', { name: /Mina/ })).toBeTruthy()
  expect(screen.getByRole('option', { name: /Mina/ }).getAttribute('aria-selected')).toBe('true')
  expect(screen.getByText(/Reopens the ferry office/)).toBeTruthy()

  await user.click(screen.getByRole('button', { name: 'Clear Mina' }))

  expect(screen.queryByText(/Reopens the ferry office/)).toBeNull()
  expect(screen.getByRole('option', { name: /Mina/ }).getAttribute('aria-selected')).toBe('false')
  expect(screen.getByRole('button', { name: 'Select Mina in the atlas' }).getAttribute('aria-pressed')).toBe('false')
  expect(screen.queryByText(/Mina selected/)).toBeNull()
  expect(screen.queryByRole('heading', { name: 'Mina' })).toBeNull()
})

it('returns focus to Read on chapter shortcuts and clears citation highlights on navigation', async () => {
  const media = window.matchMedia('(max-width: 900px)')
  vi.spyOn(window, 'matchMedia').mockImplementation((query) =>
    query === media.media ? { ...media, matches: true } : media,
  )
  Element.prototype.scrollIntoView = vi.fn()
  const user = userEvent.setup()
  render(App)
    await openBundledDemo(user)
  const read = screen.getByRole('tab', { name: 'Read' })
  const ask = screen.getByRole('tab', { name: 'Ask' })
  await user.click(ask)
  await user.keyboard(']')
  expect(document.activeElement).toBe(read)
  await user.click(ask)
  await user.click(screen.getByRole('button', { name: 'Where is Teo?' }))
  await user.click(screen.getByRole('button', { name: 'Chapter 2' }))
  expect(document.activeElement).toBe(read)
  expect(readingPane().querySelector('mark.highlight')?.textContent).toContain('Reykjavík')
  expect(document.querySelector('dialog.drawer')).toBeNull()
  await user.click(within(readingPane()).getByRole('button', { name: 'Next chapter' }))
  expect(readingPane().querySelector('mark.highlight')).toBeNull()
  expect(within(readingPane()).getByRole('heading', { name: books[0].chapters[2].title })).toBeTruthy()
})

it('shows the book text on open with the atlas one click away, and prev/next navigate', async () => {
  const user = userEvent.setup()
  render(App)
  await openBundledDemo(user)
  // Atlas is not the opening surface, but one click away.
  expect(screen.queryByRole('heading', { name: 'Story atlas' })).toBeNull()
  await user.click(screen.getByRole('button', { name: 'Atlas' }))
  expect(await screen.findByRole('heading', { name: 'Story atlas' })).toBeTruthy()
  await user.click(screen.getByRole('button', { name: 'Read' }))
  expect(within(readingPane()).getByRole('heading', { name: books[0].chapters[0].title })).toBeTruthy()
  await user.click(within(readingPane()).getByRole('button', { name: 'Next chapter' }))
  expect(within(readingPane()).getByRole('heading', { name: books[0].chapters[1].title })).toBeTruthy()
  await user.click(within(readingPane()).getByRole('button', { name: 'Previous chapter' }))
  expect(within(readingPane()).getByRole('heading', { name: books[0].chapters[0].title })).toBeTruthy()
  // Chapter navigation from the contents list lands on the text.
  await user.click(screen.getByRole('button', { name: /The crossing/ }))
  expect(within(readingPane()).getByRole('heading', { name: books[0].chapters[2].title })).toBeTruthy()
  expect(document.querySelector('dialog.drawer')).toBeNull()
})

it('keeps Ask in the column and shows the recap as an action, not an empty block, on a whole-book reading (T9.30)', async () => {
  const user = userEvent.setup()
  render(App)
  await openBundledDemo(user)
  const column = screen.getByRole('complementary', { name: 'Ask' })
  // Ask owns the column: its heading, prompts and composer are there.
  expect(within(column).getByRole('heading', { name: 'Ask the book' })).toBeTruthy()
  expect(within(column).getByRole('button', { name: 'Where is Teo?' })).toBeTruthy()
  expect(within(column).getByRole('textbox', { name: 'Ask a question' })).toBeTruthy()
  // Whole-book reading: a small recap action, never the empty block.
  expect(within(column).queryByRole('heading', { name: 'Previously on' })).toBeNull()
  const action = within(column).getByRole('button', { name: 'Previously on…' })
  expect(action.getAttribute('aria-expanded')).toBe('false')
  await user.click(action)
  expect(within(column).getByRole('heading', { name: 'Previously on' })).toBeTruthy()
  await user.click(within(column).getByRole('button', { name: 'Hide previously on' }))
  expect(within(column).queryByRole('heading', { name: 'Previously on' })).toBeNull()
  // Nothing opens a continuity list until there is something to review.
  expect(within(column).queryByText('Hypotheses to check, not verdicts')).toBeNull()
})

it('puts continuity findings one click away and still opens their passages (T9.30)', async () => {
  const user = userEvent.setup()
  render(App)
  await openBundledDemo(user)
  const column = screen.getByRole('complementary', { name: 'Ask' })
  const line = within(column).getByRole('button', { name: '1 possible continuity issue' })
  expect(line.getAttribute('aria-expanded')).toBe('false')
  await user.click(line)
  expect(line.getAttribute('aria-expanded')).toBe('true')
  expect(within(column).getByText('Hypotheses to check, not verdicts')).toBeTruthy()
  await user.click(within(column).getByRole('button', { name: /Open passage A in chapter 2/ }))
  expect(
    within(readingPane()).getByRole('heading', { name: books[0].chapters[1].title }),
  ).toBeTruthy()
  await vi.waitFor(() =>
    expect(readingPane().querySelector('mark.highlight')?.textContent).toContain(
      'exactly six passengers',
    ),
  )
})

it('preserves the reading place across Ask on a phone', async () => {
  const media = window.matchMedia('(max-width: 900px)')
  vi.spyOn(window, 'matchMedia').mockImplementation((query) =>
    query === media.media ? { ...media, matches: true } : media,
  )
  Element.prototype.scrollIntoView = vi.fn()
  const user = userEvent.setup()
  render(App)
  await openBundledDemo(user)
  const pane = readingPane()
  pane.scrollTop = 321
  fireEvent.scroll(pane)
  // A browser may drop scrollTop while the pane is display:none;
  // the saved place must be what comes back.
  pane.scrollTop = 0
  await user.click(screen.getByRole('tab', { name: 'Ask' }))
  await user.click(screen.getByRole('tab', { name: 'Read' }))
  await vi.waitFor(() => expect(readingPane().scrollTop).toBe(321))
  expect(
    within(readingPane()).getByRole('heading', { name: books[0].chapters[0].title }),
  ).toBeTruthy()
})

it('restores the reading place across Ask even with a citation highlighted', async () => {
  const media = window.matchMedia('(max-width: 900px)')
  vi.spyOn(window, 'matchMedia').mockImplementation((query) =>
    query === media.media ? { ...media, matches: true } : media,
  )
  Element.prototype.scrollIntoView = vi.fn()
  const user = userEvent.setup()
  render(App)
  await openBundledDemo(user)
  // A verified citation opens in the pane and centres its highlight.
  await user.click(screen.getByRole('tab', { name: 'Ask' }))
  await user.click(screen.getByRole('button', { name: 'Where is Teo?' }))
  await user.click(screen.getByRole('button', { name: /^Chapter 2$/ }))
  const pane = readingPane()
  expect(pane.querySelector('mark.highlight')?.textContent).toContain('Reykjavík')
  pane.scrollTop = 250
  fireEvent.scroll(pane)
  // A browser may clear scrollTop while the pane is display:none.
  pane.scrollTop = 0
  await user.click(screen.getByRole('tab', { name: 'Ask' }))
  await user.click(screen.getByRole('tab', { name: 'Read' }))
  // Returning to Read restores the saved place — it does not jump
  // back to the citation highlight (T9.6 r2).
  expect(readingPane().scrollTop).toBe(250)
  expect(readingPane().querySelector('mark.highlight')).toBeTruthy()
})

it('generates the demo recap locally without a network error', async () => {
  const user = userEvent.setup()
  render(App)
    await openBundledDemo(user)
  // Whole-book reading: the recap is a small action, not an empty block.
  expect(screen.queryByRole('heading', { name: 'Previously on' })).toBeNull()
  await user.click(screen.getByRole('button', { name: 'Previously on…' }))
  await user.click(screen.getByRole('button', { name: 'Generate recap' }))
  expect(
    (await screen.findAllByText('A woman in a green coat set down a brass token.')).length,
  ).toBeGreaterThan(0)
  expect(screen.queryByRole('alert')).toBeNull()
  expect(screen.getAllByText('Entire work').length).toBeGreaterThan(0)
})

it('selects the crossing thread in the explorer from a recap suggestion', async () => {
  const user = userEvent.setup()
  render(App)
    await openBundledDemo(user)
  await user.click(screen.getByRole('button', { name: 'Previously on…' }))
  await user.click(screen.getByRole('button', { name: 'Generate recap' }))
  expect(
    (await screen.findAllByText('A woman in a green coat set down a brass token.')).length,
  ).toBeGreaterThan(0)
  await user.click(screen.getByRole('button', { name: /What remains unresolved/ }))
  expect(await screen.findByText('Story thread: The crossing')).toBeTruthy()
})

it('selects Mina in the explorer from the character suggestion', async () => {
  const user = userEvent.setup()
  render(App)
    await openBundledDemo(user)
  await user.click(screen.getByRole('button', { name: 'Previously on…' }))
  await user.click(screen.getByRole('button', { name: 'Generate recap' }))
  expect(
    (await screen.findAllByText('A woman in a green coat set down a brass token.')).length,
  ).toBeGreaterThan(0)
  await user.click(screen.getByRole('button', { name: /Ask about Mina/ }))
  await showAtlasPanel(user)
  const region = await screen.findByRole('region', { name: 'Selected in atlas' })
  expect(within(region).getAllByText('Mina').length).toBeGreaterThan(0)
})

it('refetches the stored recap on selector change in real-API mode, never fixture data', async () => {
  window.history.replaceState({}, '', '/?analysis_id=ana1')
  const user = userEvent.setup()
  let recapFetches = 0
  const storedRecap = {
    mode: 'chapter',
    through_chapter: 2,
    through_resolved_chapter: 2,
    last_saved_chapter: 2,
    recent_events: [
      {
        text: 'Stored recap statement.',
        chapter: 1,
        quote: 'Stored text.',
        character_ids: [],
        thread_ids: [],
        beat_ids: [],
        passage: {
          chapter: 1,
          original: { Start: 5, End: 17 },
          normalized: { Start: 5, End: 17 },
          before: '',
          highlight: 'Stored text.',
          after: '',
        },
      },
    ],
    last_appearances: [],
    open_threads: [],
    suggestions: [],
    provenance: {
      recent_events: 'projection',
      last_appearances: 'projection',
      open_threads: 'projection',
    },
  }
  const workPayload = {
    id: 'w1',
    title: 'Remote tale',
    session: 's1',
    revision: 1,
    through: 0,
    ready: true,
    chapters: [
      { ordinal: 1, title: 'Chapter 1', start: 0, end: 20, uncertain: false },
      { ordinal: 2, title: 'Chapter 2', start: 20, end: 40, uncertain: false },
    ],
  }
  const originalFetch = globalThis.fetch
  const fetchMock = vi.fn(async (input: unknown, init?: RequestInit) => {
    const url = String(input)
    if (url.includes('/recap')) {
      recapFetches++
      return Response.json(storedRecap)
    }
    if (url.includes('/source')) return Response.json({ before: 'Stored text.', highlight: '', after: '' })
    if (url.startsWith('/works') && init?.method === 'POST') return Response.json(workPayload)
    return Response.json({ error: { message: 'not found' } }, { status: 404 })
  })
  vi.stubGlobal('fetch', fetchMock)
  try {
    render(App)
    await openBundledDemo(user)
    document.querySelectorAll('dialog').forEach((d) => {
      d.showModal = () => {
        d.open = true
      }
      d.close = () => {
        d.open = false
      }
    })
    await user.click(screen.getByRole('button', { name: 'Open book' }))
    await user.type(screen.getByLabelText('Title'), 'Remote tale')
    await user.type(screen.getByLabelText(/Book text/), 'Stored text.')
    await user.click(screen.getByRole('button', { name: 'Start reading' }))
    await showAtlasPanel(user)
    await user.click(screen.getByRole('button', { name: 'Previously on…' }))
    expect(await screen.findByText('Stored recap statement.')).toBeTruthy()
    expect(recapFetches).toBeGreaterThan(0)
    // Whole-work remote session: the recap selector is hidden (T9.3)
    // because there is only one stopping point to recap through.
    expect(screen.queryByRole('combobox', { name: 'Recap through chapter' })).toBeNull()
    expect(document.body.textContent).not.toContain('A woman in a green coat set down a brass token.')
    expect(document.body.textContent).not.toContain('Wren lifted the book')
  } finally {
    globalThis.fetch = originalFetch
  }
})

it('provisions a session-bound analysis for a remote work and uses it for atlas and recap', async () => {
  window.history.replaceState({}, '', '/')
  const user = userEvent.setup()
  const storedRecap = {
    mode: 'chapter',
    through_chapter: 2,
    through_resolved_chapter: 2,
    last_saved_chapter: 2,
    recent_events: [
      {
        text: 'Provisioned recap statement.',
        chapter: 1,
        quote: 'Stored text.',
        character_ids: [],
        thread_ids: [],
        beat_ids: [],
        passage: {
          chapter: 1,
          original: { Start: 5, End: 17 },
          normalized: { Start: 5, End: 17 },
          before: '',
          highlight: 'Stored text.',
          after: '',
        },
      },
    ],
    last_appearances: [],
    open_threads: [],
    suggestions: [],
    provenance: {
      recent_events: 'projection',
      last_appearances: 'projection',
      open_threads: 'projection',
    },
  }
  const workPayload = {
    id: 'w-prov',
    title: 'Remote tale',
    session: 's-prov',
    revision: 1,
    through: 0,
    ready: true,
    public: false,
    chapters: [
      { ordinal: 1, title: 'Chapter 1', start: 0, end: 20, uncertain: false },
      { ordinal: 2, title: 'Chapter 2', start: 20, end: 40, uncertain: false },
    ],
  }
  const provisionBodies: unknown[] = []
  const urls: string[] = []
  const originalFetch = globalThis.fetch
  const fetchMock = vi.fn(async (input: unknown, init?: RequestInit) => {
    const url = String(input)
    urls.push(url)
    if (url.includes('/analyses')) {
      provisionBodies.push(JSON.parse(String(init?.body ?? '{}')))
      return Response.json({
        analysis_id: 'ana-prov',
        work_id: 'w-prov',
        session_id: 's-prov',
        created: true,
        extraction: 'started',
      })
    }
    if (url.includes('/atlas')) {
      return Response.json({
        work_id: 'w-prov',
        analysis_id: 'ana-prov',
        session_id: 's-prov',
        scope_revision: 1,
        through_chapter: 0,
        through_resolved_chapter: 2,
        revision: 1,
        partial: false,
        overview: {
          through_chapter: 0,
          characters: [{ id: 'mina-prov', name: 'Provisioned Mina', aliases: [] }],
          beats: [],
          threads: [{ id: 'thread-prov', title: 'Provisioned thread', chapter: 1 }],
        },
        detail_beats: [],
        scenes: [],
        stages: [{ stage: 'overview', status: 'committed', through_chapter: 0 }],
      })
    }
    if (url.includes('/continuity')) return Response.json({ findings: [] })
    if (url.includes('/recap')) return Response.json(storedRecap)
    if (url.includes('/source')) return Response.json({ before: 'Stored text.', highlight: '', after: '' })
    if (url.startsWith('/works') && init?.method === 'POST') return Response.json(workPayload)
    return Response.json({ error: { message: 'not found' } }, { status: 404 })
  })
  vi.stubGlobal('fetch', fetchMock)
  try {
    render(App)
    await openBundledDemo(user)
    document.querySelectorAll('dialog').forEach((d) => {
      d.showModal = () => {
        d.open = true
      }
      d.close = () => {
        d.open = false
      }
    })
    await user.click(screen.getByRole('button', { name: 'Open book' }))
    await user.type(screen.getByLabelText('Title'), 'Remote tale')
    await user.type(screen.getByLabelText(/Book text/), 'Stored text.')
    await user.click(screen.getByRole('button', { name: 'Start reading' }))
    await showAtlasPanel(user)
    // The provisioned id (no URL parameter in this test) drives both
    // the storyline overview load and the stored recap read.
    await user.click(screen.getByRole('button', { name: 'Previously on…' }))
    expect(await screen.findByText('Provisioned recap statement.')).toBeTruthy()
    await vi.waitFor(() => expect(provisionBodies.length).toBeGreaterThan(0))
    // Opening a PRIVATE work provisions start:false only (T9.4):
    // never a surprise extraction dispatch from merely opening a
    // book (public works auto-start instead, T9.5 — see the shelf
    // test). Opening over the bundled demo also stays silent: no
    // scope-change announcement for an open-time switch.
    expect(provisionBodies.every((b) => JSON.stringify(b) === '{"start":false}')).toBe(true)
    expect(screen.queryByText(/Scope changed\. Selection cleared\./)).toBeNull()
    expect(urls.some((u) => u.includes('/analyses'))).toBe(true)
    expect(urls.some((u) => u.includes('/atlas?analysis_id=ana-prov'))).toBe(true)
    expect(urls.some((u) => u.includes('/recap?analysis_id=ana-prov'))).toBe(true)
  } finally {
    globalThis.fetch = originalFetch
  }
})

it('polls the storyline while extraction runs and stops at the committed stage', async () => {
  window.history.replaceState({}, '', '/')
  const user = userEvent.setup()
  const workPayload = {
    id: 'w-poll',
    title: 'Polling tale',
    session: 's-poll',
    revision: 1,
    through: 0,
    ready: true,
    chapters: [{ ordinal: 1, title: 'Chapter 1', start: 0, end: 20, uncertain: false }],
  }
  let atlasGets = 0
  const originalFetch = globalThis.fetch
  const fetchMock = vi.fn(async (input: unknown, init?: RequestInit) => {
    const url = String(input)
    if (url.includes('/analyses')) {
      return Response.json({
        analysis_id: 'ana-poll',
        work_id: 'w-poll',
        session_id: 's-poll',
        created: true,
        extraction: 'started',
      })
    }
    if (url.includes('/atlas')) {
      atlasGets++
      if (atlasGets <= 2) {
        return Response.json({
          work_id: 'w-poll',
          analysis_id: 'ana-poll',
          session_id: 's-poll',
          scope_revision: 1,
          through_chapter: 0,
          through_resolved_chapter: 1,
          revision: 0,
          partial: true,
          overview: null,
          detail_beats: [],
          scenes: [],
          stages: [{ stage: 'overview', status: 'running', through_chapter: 0 }],
        })
      }
      return Response.json({
        work_id: 'w-poll',
        analysis_id: 'ana-poll',
        session_id: 's-poll',
        scope_revision: 1,
        through_chapter: 0,
        through_resolved_chapter: 1,
        revision: 1,
        partial: false,
        overview: {
          through_chapter: 0,
          characters: [{ id: 'mina-poll', name: 'Polled Mina', aliases: [] }],
          beats: [],
          threads: [],
        },
        detail_beats: [],
        scenes: [
          {
            id: 'scene-1',
            ordinal: 0,
            location: 'Office',
            chapter: 1,
            start_chapter: 1,
            end_chapter: 1,
            participants: [{ character_id: 'mina-poll', character_name: 'Polled Mina', role: 'present' }],
          },
        ],
        stages: [{ stage: 'overview', status: 'committed', through_chapter: 0 }],
      })
    }
    if (url.includes('/continuity')) return Response.json({ findings: [] })
    if (url.includes('/recap')) return Response.json({ error: { message: 'not found' } }, { status: 404 })
    if (url.includes('/source')) return Response.json({ before: 'Stored text.', highlight: '', after: '' })
    if (url.startsWith('/works') && init?.method === 'POST') return Response.json(workPayload)
    return Response.json({ error: { message: 'not found' } }, { status: 404 })
  })
  vi.stubGlobal('fetch', fetchMock)
  try {
    render(App)
    await openBundledDemo(user)
    document.querySelectorAll('dialog').forEach((d) => {
      d.showModal = () => {
        d.open = true
      }
      d.close = () => {
        d.open = false
      }
    })
    await user.click(screen.getByRole('button', { name: 'Open book' }))
    await user.type(screen.getByLabelText('Title'), 'Polling tale')
    await user.type(screen.getByLabelText(/Book text/), 'Stored text.')
    await user.click(screen.getByRole('button', { name: 'Start reading' }))
    await showAtlasPanel(user)
    // Early loads are the running partial picture; the bounded poll
    // (1s first backoff) lands the committed cast with no remount
    // and no work switch.
    expect(await screen.findByText(/Overview stage: committed/, undefined, { timeout: 8000 })).toBeTruthy()
    expect(atlasGets).toBeGreaterThanOrEqual(2)
    // Terminal stage stops polling: the GET count stays stable
    // across another backoff interval.
    const settled = atlasGets
    await new Promise((resolve) => setTimeout(resolve, 1300))
    expect(atlasGets).toBe(settled)
  } finally {
    globalThis.fetch = originalFetch
  }
}, 60000)

// A whole-book chain runs illustrations, scenes, beats, continuity. Scenes
// was missing from the poll condition, so a fresh reader stayed on
// "Scenes stage: running" while the server had committed every stage.
it('keeps polling while only the scenes stage runs, then through the rest of the chain', async () => {
  window.history.replaceState({}, '', '/')
  const user = userEvent.setup()
  const workPayload = {
    id: 'w-chain',
    title: 'Chained tale',
    session: 's-chain',
    revision: 1,
    through: 0,
    ready: true,
    chapters: [{ ordinal: 1, title: 'Chapter 1', start: 0, end: 20, uncertain: false }],
  }
  let atlasGets = 0
  let relationReads = 0
  const originalFetch = globalThis.fetch
  const fetchMock = vi.fn(async (input: unknown, init?: RequestInit) => {
    const url = String(input)
    if (url.includes('/analyses')) {
      return Response.json({
        analysis_id: 'ana-chain',
        work_id: 'w-chain',
        session_id: 's-chain',
        created: true,
        extraction: 'started',
      })
    }
    if (url.includes('/relations')) {
      relationReads++
      return Response.json({ transitions: [] })
    }
    if (url.includes('/continuity')) return Response.json({ findings: [] })
    if (url.includes('/illustrations'))
      return Response.json({ through_chapter: 0, scenes: [], portraits: [] })
    if (url.includes('/atlas')) {
      atlasGets++
      // Overview and drawings are committed; the chain then moves
      // scenes -> beats -> continuity, one running stage at a time.
      const step = atlasGets <= 2 ? 0 : atlasGets === 3 ? 1 : atlasGets === 4 ? 2 : 3
      const chain = ['scenes', 'beats', 'continuity']
      const stages = [
        { stage: 'overview', status: 'committed', through_chapter: 0 },
        { stage: 'illustrations', status: 'committed', through_chapter: 0 },
        ...chain
          .slice(0, step + 1)
          .map((stage, i) => ({ stage, status: i < step ? 'committed' : 'running', through_chapter: 0 })),
      ]
      return Response.json({
        work_id: 'w-chain',
        analysis_id: 'ana-chain',
        session_id: 's-chain',
        scope_revision: 1,
        through_chapter: 0,
        through_resolved_chapter: 1,
        revision: 1,
        partial: false,
        overview: {
          through_chapter: 0,
          characters: [{ id: 'mina-chain', name: 'Chained Mina', aliases: [] }],
          beats: [],
          threads: [],
        },
        detail_beats: [],
        scenes: [],
        stages,
      })
    }
    if (url.includes('/recap')) return Response.json({ error: { message: 'not found' } }, { status: 404 })
    if (url.includes('/source')) return Response.json({ before: 'Stored text.', highlight: '', after: '' })
    if (url.startsWith('/works') && init?.method === 'POST') return Response.json(workPayload)
    return Response.json({ error: { message: 'not found' } }, { status: 404 })
  })
  vi.stubGlobal('fetch', fetchMock)
  try {
    render(App)
    await openBundledDemo(user)
    document.querySelectorAll('dialog').forEach((d) => {
      d.showModal = () => {
        d.open = true
      }
      d.close = () => {
        d.open = false
      }
    })
    await user.click(screen.getByRole('button', { name: 'Open book' }))
    await user.type(screen.getByLabelText('Title'), 'Chained tale')
    await user.type(screen.getByLabelText(/Book text/), 'Stored text.')
    await user.click(screen.getByRole('button', { name: 'Start reading' }))
    await showAtlasPanel(user)
    expect(
      await screen.findByText('Continuity stage: committed', undefined, { timeout: 20000 }),
    ).toBeTruthy()
    expect(screen.getByText('Scenes stage: committed')).toBeTruthy()
    expect(screen.getByText('Beats stage: committed')).toBeTruthy()
    // One read when the cast lands and one when scenes commit, not one
    // per poll.
    expect(relationReads).toBe(2)
    // Terminal stage stops polling: the GET count stays stable
    // across another backoff interval.
    const settled = atlasGets
    await new Promise((resolve) => setTimeout(resolve, 5500))
    expect(atlasGets).toBe(settled)
  } finally {
    globalThis.fetch = originalFetch
  }
}, 60000)

// #139 makes the illustrations stage part of the normal whole-book chain,
// so a fresh reader's first drawings GET runs while that stage is still
// running and returns nothing. The stage status from the storyline load is
// a dependency of the GET: when the chain commits the drawings they appear
// with no reload and no remount.
it('refetches whole-book illustrations when the chain commits them', async () => {
  window.history.replaceState({}, '', '/')
  const user = userEvent.setup()
  const workPayload = {
    id: 'w-draw',
    title: 'Drawing tale',
    session: 's-draw',
    revision: 1,
    through: 0,
    ready: true,
    chapters: [{ ordinal: 1, title: 'Chapter 1', start: 0, end: 20, uncertain: false }],
  }
  const scene = {
    id: 'il-1',
    ordinal: 0,
    kind: 'scene',
    chapter: 1,
    caption: 'Scene one',
    svg: '<svg xmlns="http://www.w3.org/2000/svg"><rect width="8" height="8"/></svg>',
    quote: 'Stored text.',
    passage: {
      chapter: 1,
      original: { Start: 0, End: 11 },
      normalized: { Start: 0, End: 11 },
      before: '',
      highlight: 'Stored text.',
      after: '',
    },
  }
  let atlasGets = 0
  let committedSeen = false
  let illustrationReads = 0
  let readsAfterCommit = 0
  const originalFetch = globalThis.fetch
  const fetchMock = vi.fn(async (input: unknown, init?: RequestInit) => {
    const url = String(input)
    if (url.includes('/illustrations')) {
      illustrationReads++
      if (committedSeen) readsAfterCommit++
      // Nothing is stored until the stage commits; afterwards the scene
      // is served from the stored drawings.
      return Response.json(
        committedSeen
          ? { through_chapter: 0, scenes: [scene], portraits: [] }
          : { through_chapter: 0, scenes: [], portraits: [] },
      )
    }
    if (url.includes('/analyses')) {
      return Response.json({
        analysis_id: 'ana-draw',
        work_id: 'w-draw',
        session_id: 's-draw',
        created: true,
        extraction: 'started',
      })
    }
    if (url.includes('/atlas')) {
      atlasGets++
      if (atlasGets >= 2) committedSeen = true
      return Response.json({
        work_id: 'w-draw',
        analysis_id: 'ana-draw',
        session_id: 's-draw',
        scope_revision: 1,
        through_chapter: 0,
        through_resolved_chapter: 1,
        revision: 1,
        partial: false,
        overview: {
          through_chapter: 0,
          characters: [{ id: 'mina-draw', name: 'Drawn Mina', aliases: [] }],
          beats: [],
          threads: [],
        },
        detail_beats: [],
        scenes: [],
        stages: [
          { stage: 'overview', status: 'committed', through_chapter: 0 },
          { stage: 'illustrations', status: committedSeen ? 'committed' : 'running', through_chapter: 0 },
        ],
      })
    }
    if (url.includes('/continuity')) return Response.json({ findings: [] })
    if (url.includes('/recap')) return Response.json({ error: { message: 'not found' } }, { status: 404 })
    if (url.includes('/source')) return Response.json({ before: 'Stored text.', highlight: '', after: '' })
    if (url.startsWith('/works') && init?.method === 'POST') return Response.json(workPayload)
    return Response.json({ error: { message: 'not found' } }, { status: 404 })
  })
  vi.stubGlobal('fetch', fetchMock)
  try {
    render(App)
    await openBundledDemo(user)
    document.querySelectorAll('dialog').forEach((d) => {
      d.showModal = () => {
        d.open = true
      }
      d.close = () => {
        d.open = false
      }
    })
    await user.click(screen.getByRole('button', { name: 'Open book' }))
    await user.type(screen.getByLabelText('Title'), 'Drawing tale')
    await user.type(screen.getByLabelText(/Book text/), 'Stored text.')
    await user.click(screen.getByRole('button', { name: 'Start reading' }))
    await showAtlasPanel(user)
    // The stage moves running -> committed in the polled storyline.
    expect(
      await screen.findByText('Illustrations stage: committed', undefined, { timeout: 8000 }),
    ).toBeTruthy()
    // The commit re-ran the stored GET, and the scene rendered in place.
    expect(await screen.findByRole('region', { name: 'Scene for chapter 1' })).toBeTruthy()
    expect(illustrationReads).toBeGreaterThan(1)
    expect(readsAfterCommit).toBeGreaterThan(0)
  } finally {
    globalThis.fetch = originalFetch
  }
}, 60000)

it('keeps polling past the old 60s budget until a late commit lands', async () => {
  window.history.replaceState({}, '', '/')
  vi.useFakeTimers()
  const user = userEvent.setup({
    advanceTimers: (delay) => {
      vi.advanceTimersByTime(delay)
    },
    delay: null,
  })
  const workPayload = {
    id: 'w-late',
    title: 'Late tale',
    session: 's-late',
    revision: 1,
    through: 0,
    ready: true,
    chapters: [{ ordinal: 1, title: 'Chapter 1', start: 0, end: 20, uncertain: false }],
  }
  let atlasGets = 0
  let committed = false
  const atlasResponse = () =>
    committed
      ? {
          work_id: 'w-late',
          analysis_id: 'ana-late',
          session_id: 's-late',
          scope_revision: 1,
          through_chapter: 0,
          through_resolved_chapter: 1,
          revision: 1,
          partial: false,
          overview: {
            through_chapter: 0,
            characters: [{ id: 'mina-late', name: 'Late Mina', aliases: [] }],
            beats: [],
            threads: [],
          },
          detail_beats: [],
          scenes: [
            {
              id: 'scene-1',
              ordinal: 0,
              location: 'Office',
              chapter: 1,
              start_chapter: 1,
              end_chapter: 1,
              participants: [{ character_id: 'mina-late', character_name: 'Late Mina', role: 'present' }],
            },
          ],
          stages: [{ stage: 'overview', status: 'committed', through_chapter: 0 }],
        }
      : {
          work_id: 'w-late',
          analysis_id: 'ana-late',
          session_id: 's-late',
          scope_revision: 1,
          through_chapter: 0,
          through_resolved_chapter: 1,
          revision: 0,
          partial: true,
          overview: null,
          detail_beats: [],
          scenes: [],
          stages: [{ stage: 'overview', status: 'running', through_chapter: 0 }],
        }
  const originalFetch = globalThis.fetch
  const fetchMock = vi.fn(async (input: unknown, init?: RequestInit) => {
    const url = String(input)
    if (url.includes('/analyses')) {
      return Response.json({
        analysis_id: 'ana-late',
        work_id: 'w-late',
        session_id: 's-late',
        created: true,
        extraction: 'started',
      })
    }
    if (url.includes('/atlas')) {
      atlasGets++
      return Response.json(atlasResponse())
    }
    if (url.includes('/continuity')) return Response.json({ findings: [] })
    if (url.includes('/recap')) return Response.json({ error: { message: 'not found' } }, { status: 404 })
    if (url.includes('/source')) return Response.json({ before: 'Stored text.', highlight: '', after: '' })
    if (url.startsWith('/works') && init?.method === 'POST') return Response.json(workPayload)
    return Response.json({ error: { message: 'not found' } }, { status: 404 })
  })
  vi.stubGlobal('fetch', fetchMock)
  try {
    render(App)
    await openBundledDemo(user)
    document.querySelectorAll('dialog').forEach((d) => {
      d.showModal = () => {
        d.open = true
      }
      d.close = () => {
        d.open = false
      }
    })
    await user.click(screen.getByRole('button', { name: 'Open book' }))
    await user.type(screen.getByLabelText('Title'), 'Late tale')
    await user.type(screen.getByLabelText(/Book text/), 'Stored text.')
    await user.click(screen.getByRole('button', { name: 'Start reading' }))
    await showAtlasPanel(user)
    await vi.advanceTimersByTimeAsync(0)
    await tick()
    expect(screen.queryByText(/Overview stage: running/)).toBeTruthy()
    expect(atlasGets).toBeGreaterThanOrEqual(1)

    // Advance well past the old ~60s budget (1s, 2s, then 5s-capped
    // delays ≈ 15 polls): polling must still be alive.
    await vi.advanceTimersByTimeAsync(61000)
    const pastBudget = atlasGets
    expect(pastBudget).toBeGreaterThan(10)
    await vi.advanceTimersByTimeAsync(10000)
    expect(atlasGets).toBeGreaterThan(pastBudget)
    expect(screen.queryByText(/Overview stage: committed/)).toBeNull()

    // The late commit lands on the next poll and the cast appears
    // with no remount; polling then stops for good.
    committed = true
    await vi.advanceTimersByTimeAsync(5000)
    await tick()
    expect(screen.queryByText(/Overview stage: committed/)).toBeTruthy()
    const settled = atlasGets
    await vi.advanceTimersByTimeAsync(10000)
    expect(atlasGets).toBe(settled)
  } finally {
    globalThis.fetch = originalFetch
    vi.useRealTimers()
  }
}, 60000)

it('never carries the previous work analysis id into a switched work requests', async () => {
  window.history.replaceState({}, '', '/')
  const user = userEvent.setup()
  const mkWork = (suffix: string, title: string) => ({
    id: 'w' + suffix,
    title,
    session: 's' + suffix,
    revision: 1,
    through: 0,
    ready: true,
    chapters: [{ ordinal: 1, title: 'Chapter 1', start: 0, end: 20, uncertain: false }],
  })
  let worksCreated = 0
  const urls: string[] = []
  const storedRecapFor = (analysisId: string) => ({
    mode: 'chapter',
    through_chapter: 1,
    through_resolved_chapter: 1,
    last_saved_chapter: 1,
    recent_events: [
      {
        text: 'Recap for ' + analysisId + '.',
        chapter: 1,
        quote: 'Stored text.',
        character_ids: [],
        thread_ids: [],
        beat_ids: [],
        passage: {
          chapter: 1,
          original: { Start: 5, End: 17 },
          normalized: { Start: 5, End: 17 },
          before: '',
          highlight: 'Stored text.',
          after: '',
        },
      },
    ],
    last_appearances: [],
    open_threads: [],
    suggestions: [],
    provenance: { recent_events: 'projection', last_appearances: 'projection', open_threads: 'projection' },
  })
  const originalFetch = globalThis.fetch
  const fetchMock = vi.fn(async (input: unknown, init?: RequestInit) => {
    const url = String(input)
    urls.push(url)
    if (url.includes('/analyses')) {
      const analysisId = url.includes('/sA/') ? 'ana-A' : 'ana-B'
      return Response.json({ analysis_id: analysisId, created: true, extraction: 'committed' })
    }
    if (url.includes('/atlas')) {
      return Response.json({
        work_id: 'w',
        analysis_id: 'ana',
        session_id: 's',
        scope_revision: 1,
        through_chapter: 0,
        through_resolved_chapter: 1,
        revision: 1,
        partial: false,
        overview: { through_chapter: 0, characters: [], beats: [], threads: [] },
        detail_beats: [],
        scenes: [],
        stages: [{ stage: 'overview', status: 'committed', through_chapter: 0 }],
      })
    }
    if (url.includes('/continuity')) return Response.json({ findings: [] })
    if (url.includes('/recap')) {
      const id = new URLSearchParams(url.split('?')[1] ?? '').get('analysis_id') ?? ''
      return Response.json(storedRecapFor(id))
    }
    if (url.includes('/source')) return Response.json({ before: 'Stored text.', highlight: '', after: '' })
    if (url.startsWith('/works') && init?.method === 'POST') {
      worksCreated++
      return Response.json(worksCreated === 1 ? mkWork('A', 'Tale A') : mkWork('B', 'Tale B'))
    }
    return Response.json({ error: { message: 'not found' } }, { status: 404 })
  })
  vi.stubGlobal('fetch', fetchMock)
  try {
    render(App)
    await openBundledDemo(user)
    document.querySelectorAll('dialog').forEach((d) => {
      d.showModal = () => {
        d.open = true
      }
      d.close = () => {
        d.open = false
      }
    })
    await user.click(screen.getByRole('button', { name: 'Open book' }))
    await user.type(screen.getByLabelText('Title'), 'Tale A')
    await user.type(screen.getByLabelText(/Book text/), 'Stored text.')
    await user.click(screen.getByRole('button', { name: 'Start reading' }))
    await showAtlasPanel(user)
    await user.click(screen.getByRole('button', { name: 'Previously on…' }))
    expect(await screen.findByText('Recap for ana-A.')).toBeTruthy()

    const mark = urls.length
    await user.click(screen.getByRole('button', { name: 'Open book' }))
    await user.type(screen.getByLabelText('Title'), 'Tale B')
    await user.type(screen.getByLabelText(/Book text/), 'Stored text.')
    await user.click(screen.getByRole('button', { name: 'Start reading' }))
    await showAtlasPanel(user)
    await user.click(screen.getByRole('button', { name: 'Previously on…' }))
    expect(await screen.findByText('Recap for ana-B.')).toBeTruthy()
    // From the switch onward, no request for work B carries A's id.
    const afterSwitch = urls.slice(mark)
    expect(afterSwitch.some((u) => u.includes('ana-B'))).toBe(true)
    expect(afterSwitch.filter((u) => u.includes('/wB/') && u.includes('ana-A'))).toEqual([])
    expect(afterSwitch.filter((u) => u.includes('ana-A'))).toEqual([])
  } finally {
    globalThis.fetch = originalFetch
  }
})

it('shows no fixture recap, continuity or cast strings after a failed provision', async () => {
  window.history.replaceState({}, '', '/')
  const user = userEvent.setup()
  const workPayload = {
    id: 'w-fail',
    title: 'Failing tale',
    session: 's-fail',
    revision: 1,
    through: 0,
    ready: true,
    chapters: [{ ordinal: 1, title: 'Chapter 1', start: 0, end: 20, uncertain: false }],
  }
  const originalFetch = globalThis.fetch
  const fetchMock = vi.fn(async (input: unknown, init?: RequestInit) => {
    const url = String(input)
    if (url.includes('/analyses')) {
      return Response.json({ error: { message: 'Book or session unavailable.' } }, { status: 404 })
    }
    if (url.includes('/source')) return Response.json({ before: 'Stored text.', highlight: '', after: '' })
    if (url.startsWith('/works') && init?.method === 'POST') return Response.json(workPayload)
    return Response.json({ error: { message: 'not found' } }, { status: 404 })
  })
  vi.stubGlobal('fetch', fetchMock)
  try {
    render(App)
    await openBundledDemo(user)
    document.querySelectorAll('dialog').forEach((d) => {
      d.showModal = () => {
        d.open = true
      }
      d.close = () => {
        d.open = false
      }
    })
    await user.click(screen.getByRole('button', { name: 'Open book' }))
    await user.type(screen.getByLabelText('Title'), 'Failing tale')
    await user.type(screen.getByLabelText(/Book text/), 'Stored text.')
    await user.click(screen.getByRole('button', { name: 'Start reading' }))
    await showAtlasPanel(user)
    expect(await screen.findByText('Atlas preparation unavailable.')).toBeTruthy()

    // Generate is gated until provisioning succeeds (T9.3): the
    // button is disabled with the opening label, clicking it does
    // nothing, and no bell-book fixture surface (recap, continuity
    // claim, fixture cast/legend) may appear for this real book.
    await user.click(screen.getByRole('button', { name: 'Previously on…' }))
    const gated = screen.getByRole('button', { name: 'Opening the atlas…' }) as HTMLButtonElement
    expect(gated.disabled).toBe(true)
    await user.click(gated)
    expect(screen.queryByText('Recap unavailable.')).toBeNull()
    const body = document.body.textContent ?? ''
    expect(body).not.toContain('green coat set down a brass token')
    expect(body).not.toContain('exactly six passengers came home and exactly seven')
    expect(body).not.toContain('The brass token')
    expect(body).not.toContain('Wren lifted the book')
  } finally {
    globalThis.fetch = originalFetch
  }
})

it('does not resurrect a broader recap from a generate that resolves after the scope narrows', async () => {
  window.history.replaceState({}, '', '/?analysis_id=ana1')
  const user = userEvent.setup()
  const storedRecap = {
    mode: 'entire_work',
    through_chapter: 0,
    through_resolved_chapter: 2,
    last_saved_chapter: 2,
    recent_events: [
      {
        text: 'Stored recap statement.',
        chapter: 1,
        quote: 'Stored text.',
        character_ids: [],
        thread_ids: [],
        beat_ids: [],
        passage: {
          chapter: 1,
          original: { Start: 5, End: 17 },
          normalized: { Start: 5, End: 17 },
          before: '',
          highlight: 'Stored text.',
          after: '',
        },
      },
    ],
    last_appearances: [],
    open_threads: [],
    suggestions: [],
    provenance: {
      recent_events: 'projection',
      last_appearances: 'projection',
      open_threads: 'projection',
    },
  }
  const chapters = [
    { ordinal: 1, title: 'Chapter 1', start: 0, end: 20, uncertain: false },
    { ordinal: 2, title: 'Chapter 2', start: 20, end: 40, uncertain: false },
  ]
  const wholeWork = {
    id: 'w1',
    title: 'Remote tale',
    session: 's1',
    revision: 1,
    through: 0,
    ready: true,
    chapters,
  }
  const limitedWork = { ...wholeWork, revision: 2, through: 2 }
  let generateStarted = false
  let resolveDelayed: () => void = () => {}
  const originalFetch = globalThis.fetch
  const fetchMock = vi.fn(async (input: unknown, init?: RequestInit) => {
    const url = String(input)
    if (url.includes('/recap')) {
      if (init?.method === 'POST') {
        // The generate request: held open until the test releases
        // it, after the scope has already narrowed.
        generateStarted = true
        return new Promise<Response>((resolve) => {
          resolveDelayed = () => resolve(Response.json(storedRecap))
        })
      }
      // Stored reads: nothing generated for either scope yet.
      return Response.json({ error: { message: 'not found' } }, { status: 404 })
    }
    if (url.includes('/source')) return Response.json({ before: 'Stored text.', highlight: '', after: '' })
    if (url.startsWith('/works') && init?.method === 'POST') {
      return Response.json(url.includes('through=2') ? limitedWork : wholeWork)
    }
    return Response.json({ error: { message: 'not found' } }, { status: 404 })
  })
  vi.stubGlobal('fetch', fetchMock)
  try {
    render(App)
    await openBundledDemo(user)
    document.querySelectorAll('dialog').forEach((d) => {
      d.showModal = () => {
        d.open = true
      }
      d.close = () => {
        d.open = false
      }
    })
    await user.click(screen.getByRole('button', { name: 'Open book' }))
    await user.type(screen.getByLabelText('Title'), 'Remote tale')
    await user.type(screen.getByLabelText(/Book text/), 'Stored text.')
    await user.click(screen.getByRole('button', { name: 'Start reading' }))
    await showAtlasPanel(user)
    // Whole-book reading: open the recap action before generating.
    await user.click(screen.getByRole('button', { name: 'Previously on…' }))
    expect(await screen.findByRole('button', { name: 'Generate recap' })).toBeTruthy()

    // Generate starts a request that is held pending.
    await user.click(screen.getByRole('button', { name: 'Generate recap' }))
    await vi.waitFor(() => expect(generateStarted).toBe(true))

    // The session limit narrows (reopen through chapter 2) while the
    // generate is in flight: scope reset empties the panel and the
    // new scope's stored read answers 404.
    await user.click(screen.getByRole('button', { name: 'Open book' }))
    await user.type(screen.getByLabelText('Title'), 'Remote tale')
    await user.type(screen.getByLabelText(/Book text/), 'Stored text.')
    await user.type(screen.getByLabelText(/Read through chapter/), '2')
    await user.click(screen.getByRole('button', { name: 'Start reading' }))
    await showAtlasPanel(user)
    await user.click(screen.getByRole('button', { name: 'Previously on…' }))
    expect(await screen.findByRole('button', { name: 'Generate recap' })).toBeTruthy()

    // The stale broader generate now resolves late. It must be
    // discarded: the panel stays in the new scope's empty state.
    resolveDelayed()
    await tick()
    expect(screen.queryByText('Stored recap statement.')).toBeNull()
    expect(screen.getByRole('button', { name: 'Generate recap' })).toBeTruthy()
  } finally {
    globalThis.fetch = originalFetch
  }
})

it('unlocks extraction start after a passcode_required refusal and retries with the header (T9.4)', async () => {
  window.history.replaceState({}, '', '/')
  const user = userEvent.setup()
  const workPayload = {
    id: 'w-unlock',
    title: 'Unlock tale',
    session: 's-unlock',
    revision: 1,
    through: 0,
    ready: true,
    chapters: [{ ordinal: 1, title: 'Chapter 1', start: 0, end: 20, uncertain: false }],
  }
  const storedRecap = {
    mode: 'entire_work',
    through_chapter: 0,
    through_resolved_chapter: 1,
    last_saved_chapter: 1,
    recent_events: [],
    last_appearances: [],
    open_threads: [],
    suggestions: [],
    provenance: {},
  }
  const provisionPasscodes: (string | null)[] = []
  const provisionStarts: boolean[] = []
  let extractionStarted = false
  const originalFetch = globalThis.fetch
  const fetchMock = vi.fn(async (input: unknown, init?: RequestInit) => {
    const url = String(input)
    if (url.includes('/analyses')) {
      const header = new Headers(init?.headers).get('X-Passcode')
      const parsed = JSON.parse(String(init?.body ?? '{}'))
      provisionPasscodes.push(header)
      provisionStarts.push(parsed.start === true)
      if (parsed.start === true && header !== 's3cret') {
        return Response.json(
          { error: { code: 'passcode_required', message: 'a shared passcode is required' } },
          { status: 403 },
        )
      }
      if (parsed.start === true) extractionStarted = true
      return Response.json({
        analysis_id: 'ana-unlock',
        work_id: 'w-unlock',
        session_id: 's-unlock',
        created: true,
        extraction: parsed.start === true ? 'committed' : 'not_requested',
      })
    }
    if (url.includes('/atlas/relations')) return Response.json({ transitions: [], edges: [] })
    if (url.includes('/atlas')) {
      return Response.json({
        work_id: 'w-unlock',
        analysis_id: 'ana-unlock',
        session_id: 's-unlock',
        scope_revision: 1,
        through_chapter: 0,
        through_resolved_chapter: 1,
        revision: 1,
        partial: false,
        overview: {
          through_chapter: 0,
          characters: [{ id: 'mina-unlock', name: 'Unlocked Mina', aliases: [] }],
          beats: [],
          threads: [],
        },
        detail_beats: [],
        scenes: [],
        stages: [
          {
            stage: 'overview',
            status: extractionStarted ? 'committed' : 'pending',
            through_chapter: 0,
          },
        ],
      })
    }
    if (url.includes('/continuity')) return Response.json({ findings: [] })
    if (url.includes('/recap')) return Response.json(storedRecap)
    if (url.includes('/source')) return Response.json({ before: 'Stored text.', highlight: '', after: '' })
    if (url.startsWith('/works') && init?.method === 'POST') return Response.json(workPayload)
    return Response.json({ error: { message: 'not found' } }, { status: 404 })
  })
  vi.stubGlobal('fetch', fetchMock)
  try {
    render(App)
    await openBundledDemo(user)
    document.querySelectorAll('dialog').forEach((d) => {
      d.showModal = () => {
        d.open = true
      }
      d.close = () => {
        d.open = false
      }
    })
    await user.click(screen.getByRole('button', { name: 'Open book' }))
    await user.type(screen.getByLabelText('Title'), 'Unlock tale')
    await user.type(screen.getByLabelText(/Book text/), 'Stored text.')
    await user.click(screen.getByRole('button', { name: 'Start reading' }))
    await showAtlasPanel(user)
    // Browsing provision (start:false) lands with NO unlock prompt;
    // the overview is pending until extraction is explicitly started.
    expect(await screen.findByText(/Overview stage: not run yet/)).toBeTruthy()
    expect(screen.queryByLabelText('Unlock passcode')).toBeNull()
    expect(screen.queryByText('Atlas preparation unavailable.')).toBeNull()
    await user.click(screen.getByRole('button', { name: 'Start atlas extraction' }))
    // The gated start refusal prompts instead of dead-ending.
    const passInput = await screen.findByLabelText('Unlock passcode')
    expect(await screen.findByRole('button', { name: 'Unlock' })).toBeTruthy()
    expect(screen.getByText(/Live questions on private books need the owner session/)).toBeTruthy()
    expect(passInput.getAttribute('type')).toBe('password')
    // A wrong passcode is refused again, with an honest hint.
    await user.type(passInput, 'wrong')
    await user.click(screen.getByRole('button', { name: 'Unlock' }))
    expect(await screen.findByText('Passcode not accepted. Try again.')).toBeTruthy()
    // The correct passcode retries the extraction start with the
    // header. (Re-query: the retry re-rendered the prompt, so the
    // first reference may be detached.)
    const retryInput = await screen.findByLabelText('Unlock passcode')
    await user.clear(retryInput)
    await user.type(retryInput, 's3cret')
    await user.click(screen.getByRole('button', { name: 'Unlock' }))
    expect(await screen.findByText('Overview stage: committed')).toBeTruthy()
    expect(provisionStarts).toEqual([false, true, true, true])
    expect(provisionPasscodes).toEqual([null, null, 'wrong', 's3cret'])
    expect(screen.queryByText('Atlas preparation unavailable.')).toBeNull()
    expect(screen.queryByRole('button', { name: 'Unlock' })).toBeNull()
  } finally {
    globalThis.fetch = originalFetch
  }
})

it('feeds fetched relationship transitions into the remote explorer slider (T8.7 F2)', async () => {
  window.history.replaceState({}, '', '/')
  const user = userEvent.setup()
  const workPayload = {
    id: 'w-rel',
    title: 'Relations tale',
    session: 's-rel',
    revision: 1,
    through: 0,
    ready: true,
    chapters: [
      { ordinal: 1, title: 'Chapter 1', start: 0, end: 20, uncertain: false },
      { ordinal: 2, title: 'Chapter 2', start: 20, end: 40, uncertain: false },
    ],
  }
  let relationsGets = 0
  const originalFetch = globalThis.fetch
  const fetchMock = vi.fn(async (input: unknown, init?: RequestInit) => {
    const url = String(input)
    if (url.includes('/analyses')) {
      return Response.json({
        analysis_id: 'ana-rel',
        work_id: 'w-rel',
        session_id: 's-rel',
        created: true,
        extraction: 'committed',
      })
    }
    if (url.includes('/atlas/relations')) {
      relationsGets++
      return Response.json({
        through_chapter: 0,
        transitions: [
          {
            id: 'rel-1',
            from_character_id: 'mina-rel',
            from_name: 'Relations Mina',
            to_character_id: 'wren-rel',
            to_name: 'Relations Wren',
            kind: 'ally',
            direction: 'mutual',
            chapter: 1,
            quote: 'Stored text.',
          },
          {
            id: 'rel-2',
            from_character_id: 'mina-rel',
            from_name: 'Relations Mina',
            to_character_id: 'teo-rel',
            to_name: 'Relations Teo',
            kind: 'ally',
            direction: 'mutual',
            chapter: 2,
            quote: 'Stored text.',
          },
        ],
        edges: [],
      })
    }
    if (url.includes('/atlas')) {
      return Response.json({
        work_id: 'w-rel',
        analysis_id: 'ana-rel',
        session_id: 's-rel',
        scope_revision: 1,
        through_chapter: 0,
        through_resolved_chapter: 2,
        revision: 1,
        partial: false,
        overview: {
          through_chapter: 0,
          characters: [
            { id: 'mina-rel', name: 'Relations Mina', aliases: [] },
            { id: 'wren-rel', name: 'Relations Wren', aliases: [] },
            { id: 'teo-rel', name: 'Relations Teo', aliases: [] },
          ],
          beats: [],
          threads: [],
        },
        detail_beats: [],
        scenes: [],
        stages: [{ stage: 'overview', status: 'committed', through_chapter: 0 }],
      })
    }
    if (url.includes('/continuity')) return Response.json({ findings: [] })
    if (url.includes('/recap')) return Response.json({ error: { message: 'not found' } }, { status: 404 })
    if (url.includes('/source')) return Response.json({ before: 'Stored text.', highlight: '', after: '' })
    if (url.startsWith('/works') && init?.method === 'POST') return Response.json(workPayload)
    return Response.json({ error: { message: 'not found' } }, { status: 404 })
  })
  vi.stubGlobal('fetch', fetchMock)
  try {
    render(App)
    await openBundledDemo(user)
    document.querySelectorAll('dialog').forEach((d) => {
      d.showModal = () => {
        d.open = true
      }
      d.close = () => {
        d.open = false
      }
    })
    await user.click(screen.getByRole('button', { name: 'Open book' }))
    await user.type(screen.getByLabelText('Title'), 'Relations tale')
    await user.type(screen.getByLabelText(/Book text/), 'Stored text.')
    await user.click(screen.getByRole('button', { name: 'Start reading' }))
    await showAtlasPanel(user)
    // The fetched transitions (not the hard-wired []) drive the
    // slider: both edges at the end, scrubbing back drops them.
    const slider = (await screen.findByRole('slider', {
      name: 'Relationship time',
    })) as HTMLInputElement
    await vi.waitFor(() => expect(relationsGets).toBeGreaterThan(0))
    const expectEdges = async (re: RegExp) =>
      vi.waitFor(() => expect(screen.getAllByText(re).length).toBeGreaterThan(0))
    await expectEdges(/2 edges/)
    expect(screen.queryByText(/No relationships recorded yet/)).toBeNull()
    slider.focus()
    await user.keyboard('{Home}')
    await expectEdges(/0 edges/)
    await user.keyboard('{ArrowRight}')
    await expectEdges(/1 edge\b/)
    await user.keyboard('{End}')
    await expectEdges(/2 edges/)
    // Remote data only: the fetched transitions drive the edge list,
    // and no bell-book fixture recap/cast copy leaks in — including
    // the legacy fixture chart/legend, which Atlas now renders only
    // for the bundled demo (T9.3).
    const body = document.body.textContent ?? ''
    expect(body).toContain('Relations Mina')
    expect(body).toContain('ally ↔ Relations Wren · mutual · Chapter 1')
    expect(body).toContain('ally ↔ Relations Teo · mutual · Chapter 2')
    expect(body).not.toContain('green coat set down a brass token')
  } finally {
    globalThis.fetch = originalFetch
  }
})

it('clears a recap-triggered unlock prompt in host analysis mode after unlock and successful retry (T8.7 round 3)', async () => {
  window.history.replaceState({}, '', '/?analysis_id=ana1')
  const user = userEvent.setup()
  const workPayload = {
    id: 'w-host',
    title: 'Host tale',
    session: 's-host',
    revision: 1,
    through: 0,
    ready: true,
    chapters: [{ ordinal: 1, title: 'Chapter 1', start: 0, end: 20, uncertain: false }],
  }
  const unlockedRecap = {
    mode: 'entire_work',
    through_chapter: 0,
    through_resolved_chapter: 1,
    last_saved_chapter: 1,
    recent_events: [
      {
        text: 'Unlocked recap statement.',
        chapter: 1,
        quote: 'Stored text.',
        character_ids: [],
        thread_ids: [],
        beat_ids: [],
        passage: {
          chapter: 1,
          original: { Start: 5, End: 17 },
          normalized: { Start: 5, End: 17 },
          before: '',
          highlight: 'Stored text.',
          after: '',
        },
      },
    ],
    last_appearances: [],
    open_threads: [],
    suggestions: [],
    provenance: { recent_events: 'fallback_qa', last_appearances: 'fallback_qa', open_threads: 'fallback_qa' },
  }
  const recapPasscodes: (string | null)[] = []
  const originalFetch = globalThis.fetch
  const fetchMock = vi.fn(async (input: unknown, init?: RequestInit) => {
    const url = String(input)
    if (url.includes('/recap') && init?.method === 'POST') {
      const header = new Headers(init?.headers).get('X-Passcode')
      recapPasscodes.push(header)
      if (header !== 's3cret') {
        return Response.json(
          { error: { code: 'passcode_required', message: 'a shared passcode is required' } },
          { status: 403 },
        )
      }
      return Response.json(unlockedRecap)
    }
    if (url.includes('/recap')) {
      return Response.json({ error: { message: 'not found' } }, { status: 404 })
    }
    if (url.includes('/atlas')) {
      return Response.json({
        work_id: 'w-host',
        analysis_id: 'ana1',
        session_id: 's-host',
        scope_revision: 1,
        through_chapter: 0,
        through_resolved_chapter: 1,
        revision: 1,
        partial: false,
        overview: { through_chapter: 0, characters: [], beats: [], threads: [] },
        detail_beats: [],
        scenes: [],
        stages: [{ stage: 'overview', status: 'committed', through_chapter: 0 }],
      })
    }
    if (url.includes('/continuity')) return Response.json({ findings: [] })
    if (url.includes('/source')) return Response.json({ before: 'Stored text.', highlight: '', after: '' })
    if (url.startsWith('/works') && init?.method === 'POST') return Response.json(workPayload)
    return Response.json({ error: { message: 'not found' } }, { status: 404 })
  })
  vi.stubGlobal('fetch', fetchMock)
  try {
    render(App)
    await openBundledDemo(user)
    document.querySelectorAll('dialog').forEach((d) => {
      d.showModal = () => {
        d.open = true
      }
      d.close = () => {
        d.open = false
      }
    })
    await user.click(screen.getByRole('button', { name: 'Open book' }))
    await user.type(screen.getByLabelText('Title'), 'Host tale')
    await user.type(screen.getByLabelText(/Book text/), 'Stored text.')
    await user.click(screen.getByRole('button', { name: 'Start reading' }))
    await showAtlasPanel(user)
    // Host-analysis mode: stored recap GET 404s to the empty state;
    // Generate without a passcode is refused by the gate.
    await user.click(screen.getByRole('button', { name: 'Previously on…' }))
    await user.click(await screen.findByRole('button', { name: 'Generate recap' }))
    expect(await screen.findByText('Recap unavailable.')).toBeTruthy()
    const passInput = await screen.findByLabelText('Unlock passcode')
    expect(await screen.findByRole('button', { name: 'Unlock' })).toBeTruthy()
    // Unlock with the correct passcode: the refused generate retries
    // automatically with the passcode sent (in host mode the
    // provision effect early-returns, so the retry must come from
    // the unlock action itself — round-3 fix, now via unlockRetry).
    await user.type(passInput, 's3cret')
    await user.click(screen.getByRole('button', { name: 'Unlock' }))
    expect(await screen.findByText('Unlocked recap statement.')).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Unlock' })).toBeNull()
    expect(recapPasscodes).toEqual([null, 's3cret'])
  } finally {
    globalThis.fetch = originalFetch
  }
})

it('hides sign-in when the session endpoint reports email disabled (T9.1)', async () => {
  const originalFetch = globalThis.fetch
  vi.stubGlobal(
    'fetch',
    vi.fn(async (input: unknown) => {
      if (String(input).includes('/auth/session'))
        return Response.json({ email_enabled: false, account: null })
      return Response.json({ error: { message: 'not found' } }, { status: 404 })
    }),
  )
  try {
    render(App)
    await openBundledDemo()
    await tick()
    expect(screen.queryByRole('button', { name: 'Sign in with email' })).toBeNull()
  } finally {
    globalThis.fetch = originalFetch
  }
})

it('signs in by email code, shows the account chip, and signs out (T9.1)', async () => {
  window.history.replaceState({}, '', '/')
  const user = userEvent.setup()
  let signedIn = false
  const calls: { url: string; body: unknown }[] = []
  const originalFetch = globalThis.fetch
  const fetchMock = vi.fn(async (input: unknown, init?: RequestInit) => {
    const url = String(input)
    calls.push({ url, body: init?.body ? JSON.parse(String(init.body)) : undefined })
    if (url.includes('/auth/session')) {
      return Response.json({
        email_enabled: true,
        account: signedIn ? { email: 'reader@example.com' } : null,
      })
    }
    if (url.includes('/auth/email/start')) return Response.json({ ok: true })
    if (url.includes('/auth/email/verify')) {
      signedIn = true
      return Response.json({ email: 'reader@example.com' })
    }
    if (url.includes('/auth/logout')) {
      signedIn = false
      return Response.json({ ok: true })
    }
    // Any other endpoint (e.g. /works from effects) is not expected
    // in this test; answer the shared JSON 404.
    return Response.json({ error: { message: 'not found' } }, { status: 404 })
  })
  vi.stubGlobal('fetch', fetchMock)
  try {
    render(App)
    await openBundledDemo(user)
    await user.click(await screen.findByRole('button', { name: 'Sign in with email' }))
    await user.type(screen.getByLabelText('Email'), 'reader@example.com')
    await user.click(screen.getByRole('button', { name: 'Send code' }))
    await user.type(await screen.findByLabelText('Sign-in code'), '123456')
    await user.click(screen.getByRole('button', { name: 'Verify code' }))
    // The chip replaces the sign-in affordance.
    expect(await screen.findByText('reader@example.com')).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Sign in with email' })).toBeNull()
    expect(
      calls.filter((c) => c.url.includes('/auth/email/start')).map((c) => c.body),
    ).toEqual([{ email: 'reader@example.com' }])
    expect(
      calls.filter((c) => c.url.includes('/auth/email/verify')).map((c) => c.body),
    ).toEqual([{ email: 'reader@example.com', code: '123456' }])

    await user.click(screen.getByRole('button', { name: 'Sign out' }))
    await vi.waitFor(() => expect(screen.queryByText('reader@example.com')).toBeNull())
    expect(await screen.findByRole('button', { name: 'Sign in with email' })).toBeTruthy()
  } finally {
    globalThis.fetch = originalFetch
  }
})

it('provisions a signed-in account reader without any passcode header (T9.1)', async () => {
  window.history.replaceState({}, '', '/')
  const user = userEvent.setup()
  const workPayload = {
    id: 'w-acct',
    title: 'Account tale',
    session: 's-acct',
    revision: 1,
    through: 0,
    ready: true,
    chapters: [{ ordinal: 1, title: 'Chapter 1', start: 0, end: 20, uncertain: false }],
  }
  const provisionPasscodes: (string | null)[] = []
  const originalFetch = globalThis.fetch
  const fetchMock = vi.fn(async (input: unknown, init?: RequestInit) => {
    const url = String(input)
    if (url.includes('/auth/session')) {
      return Response.json({
        email_enabled: true,
        account: { email: 'reader@example.com' },
      })
    }
    if (url.includes('/analyses')) {
      provisionPasscodes.push(new Headers(init?.headers).get('X-Passcode'))
      return Response.json({
        analysis_id: 'ana-acct',
        work_id: 'w-acct',
        session_id: 's-acct',
        created: true,
        extraction: 'committed',
      })
    }
    if (url.includes('/atlas')) {
      return Response.json({
        work_id: 'w-acct',
        analysis_id: 'ana-acct',
        session_id: 's-acct',
        scope_revision: 1,
        through_chapter: 0,
        through_resolved_chapter: 1,
        revision: 1,
        partial: false,
        overview: {
          through_chapter: 0,
          characters: [{ id: 'mina-acct', name: 'Account Mina', aliases: [] }],
          beats: [],
          threads: [],
        },
        detail_beats: [],
        scenes: [],
        stages: [{ stage: 'overview', status: 'committed', through_chapter: 0 }],
      })
    }
    if (url.includes('/continuity')) return Response.json({ findings: [] })
    if (url.includes('/recap')) return Response.json({ error: { message: 'not found' } }, { status: 404 })
    if (url.includes('/source')) return Response.json({ before: 'Stored text.', highlight: '', after: '' })
    if (url.startsWith('/works') && init?.method === 'POST') return Response.json(workPayload)
    return Response.json({ error: { message: 'not found' } }, { status: 404 })
  })
  vi.stubGlobal('fetch', fetchMock)
  try {
    render(App)
    await openBundledDemo(user)
    document.querySelectorAll('dialog').forEach((d) => {
      d.showModal = () => {
        d.open = true
      }
      d.close = () => {
        d.open = false
      }
    })
    // The account chip from the session load is present before any
    // book is opened.
    expect(await screen.findByText('reader@example.com')).toBeTruthy()
    await user.click(screen.getByRole('button', { name: 'Open book' }))
    await user.type(screen.getByLabelText('Title'), 'Account tale')
    await user.type(screen.getByLabelText(/Book text/), 'Stored text.')
    await user.click(screen.getByRole('button', { name: 'Start reading' }))
    await showAtlasPanel(user)
    expect(await screen.findByText('Overview stage: committed')).toBeTruthy()
    // Provisioning ran with NO X-Passcode header at all: the account
    // session satisfied the gate server-side, and no unlock prompt
    // ever appeared.
    await vi.waitFor(() => expect(provisionPasscodes.length).toBeGreaterThan(0))
    expect(provisionPasscodes.every((p) => p === null)).toBe(true)
    expect(screen.queryByRole('button', { name: 'Unlock' })).toBeNull()
    expect(screen.queryByLabelText('Unlock passcode')).toBeNull()
  } finally {
    globalThis.fetch = originalFetch
  }
})

it('keeps the account chip and shows an error when sign-out cannot reach the server (T9.1 m4)', async () => {
  window.history.replaceState({}, '', '/')
  const user = userEvent.setup()
  const originalFetch = globalThis.fetch
  const fetchMock = vi.fn(async (input: unknown, init?: RequestInit) => {
    const url = String(input)
    if (url.includes('/auth/session')) {
      return Response.json({
        email_enabled: true,
        account: { email: 'reader@example.com' },
      })
    }
    if (url.includes('/auth/logout')) {
      throw new TypeError('network unreachable')
    }
    void init
    return Response.json({ error: { message: 'not found' } }, { status: 404 })
  })
  vi.stubGlobal('fetch', fetchMock)
  try {
    render(App)
    await openBundledDemo(user)
    expect(await screen.findByText('reader@example.com')).toBeTruthy()
    await user.click(screen.getByRole('button', { name: 'Sign out' }))
    // The chip stays (the server session is still live) and the
    // failure is shown rather than silently signing out locally.
    expect(
      await screen.findByText('Sign-out did not reach the server. You are still signed in.'),
    ).toBeTruthy()
    expect(screen.getByText('reader@example.com')).toBeTruthy()
    expect(screen.getByRole('button', { name: 'Sign out' })).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Sign in with email' })).toBeNull()
  } finally {
    globalThis.fetch = originalFetch
  }
})

it('opens a shelf edition from the landing with no unlock prompt, and wires chapter detail (T9.3/T9.4/T9.5)', async () => {
  window.history.replaceState({}, '', '/')
  const user = userEvent.setup()
  const shelfId = 'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa'
  const workPayload = {
    id: shelfId,
    title: 'Shelf Tale',
    session: 's-shelf',
    revision: 1,
    through: 0,
    ready: true,
    public: true,
    size_bytes: 58400,
    // The server's script-aware estimate wins over the byte-based fallback.
    estimated_tokens: 52000,
    chapters: [
      { ordinal: 1, title: 'Chapter 1', start: 0, end: 20, uncertain: false },
      { ordinal: 2, title: 'Chapter 2', start: 20, end: 40, uncertain: false },
    ],
  }
  const detailCalls: { passcode: string | null; key: string | null; body: unknown }[] = []
  const provisionPasscodes: (string | null)[] = []
  const provisionStarts: boolean[] = []
  const originalFetch = globalThis.fetch
  const fetchMock = vi.fn(async (input: unknown, init?: RequestInit) => {
    const url = String(input)
    if (url === '/works/public') {
      return Response.json({
        works: [{ id: shelfId, title: 'Shelf Tale', size_bytes: 58400, chapter_count: 2 }],
      })
    }
    if (url.includes('/auth/session')) {
      return Response.json({ email_enabled: true, account: null, operator: false })
    }
    if (url.includes('/analyses')) {
      const header = new Headers(init?.headers).get('X-Passcode')
      const parsed = JSON.parse(String(init?.body ?? '{}'))
      provisionPasscodes.push(header)
      provisionStarts.push(parsed.start === true)
      // This is a PUBLIC work: provision start:true is ungated
      // (rate limit alone, T9.4 policy), so no passcode is needed
      // or sent on the open-time auto-start (T9.5).
      return Response.json({
        analysis_id: 'ana-shelf',
        work_id: shelfId,
        session_id: 's-shelf',
        created: true,
        extraction: parsed.start === true ? 'committed' : 'not_requested',
      })
    }
    if (url.includes('/atlas/detail') && init?.method === 'POST') {
      const header = new Headers(init?.headers).get('X-Passcode')
      if (header !== 's3cret') {
        return Response.json(
          { error: { code: 'passcode_required', message: 'a shared passcode is required' } },
          { status: 403 },
        )
      }
      detailCalls.push({
        passcode: header,
        key: new Headers(init?.headers).get('Idempotency-Key'),
        body: JSON.parse(String(init?.body ?? '{}')),
      })
      return Response.json({ id: 'job-1', status: 'running' }, { status: 202 })
    }
    if (url.includes('/atlas/detail/')) {
      return Response.json({ id: 'job-1', status: 'committed', chapter: 1 })
    }
    if (url.includes('/atlas/relations')) return Response.json({ transitions: [], edges: [] })
    if (url.includes('/atlas')) {
      return Response.json({
        work_id: shelfId,
        analysis_id: 'ana-shelf',
        session_id: 's-shelf',
        scope_revision: 1,
        through_chapter: 0,
        through_resolved_chapter: 2,
        revision: 1,
        partial: false,
        overview: {
          through_chapter: 0,
          characters: [{ id: 'mina-shelf', name: 'Shelf Mina', aliases: [] }],
          beats: [],
          threads: [],
        },
        detail_beats: [],
        scenes: [],
        stages: [
          { stage: 'overview', status: 'committed', through_chapter: 0 },
          { stage: 'continuity', status: 'pending', through_chapter: 0 },
        ],
      })
    }
    if (url.includes('/continuity')) return Response.json({ findings: [] })
    if (url.includes('/recap')) {
      return Response.json({ error: { message: 'not found' } }, { status: 404 })
    }
    if (url.includes('/source')) return Response.json({ before: 'Stored text.', highlight: '', after: '' })
    if (url.includes('/open')) return Response.json(workPayload)
    return Response.json({ error: { message: 'not found' } }, { status: 404 })
  })
  vi.stubGlobal('fetch', fetchMock)
  try {
    render(App)
    document.querySelectorAll('dialog').forEach((d) => {
      d.showModal = () => {
        d.open = true
      }
      d.close = () => {
        d.open = false
      }
    })
    // Landing first: hero, the labelled bundled card and the shelf —
    // no one-item work dropdown anywhere in the first-run path.
    expect(
      await screen.findByRole('heading', { name: 'Ask a whole novel anything.' }),
    ).toBeTruthy()
    expect(screen.getByText(/Bundled demo, hand-authored atlas/)).toBeTruthy()
    expect(screen.queryByRole('combobox', { name: 'Select work' })).toBeNull()
    const shelfButton = await screen.findByRole('button', { name: 'Open Shelf Tale' })
    await user.click(shelfButton)
    await showAtlasPanel(user)
    expect(await screen.findByText(/58,400 bytes ≈ 52,000 tokens, estimated \(1\.3% of 4M\)/)).toBeTruthy()
    // Fixture bleed is gone for the remote book: no demo chip, no
    // legacy Bell chart legend.
    await vi.waitFor(() => expect(screen.queryByText(/Bundled demo text/)).toBeNull())
    expect(screen.queryByRole('button', { name: 'The brass token' })).toBeNull()
    // Public auto-start provision (start:true, T9.5) needs no
    // unlock: no prompt, the atlas renders, recap generation and
    // Ask are live, and the landing→open scope switch stays
    // silent (no "Scope changed" announcement on open).
    expect(await screen.findByText(/Continuity stage: not run yet/)).toBeTruthy()
    expect(screen.queryByLabelText('Unlock passcode')).toBeNull()
    expect(screen.queryByText(/Scope changed\. Selection cleared\./)).toBeNull()
    // Continuity has no findings and its stage has not run: the column
    // shows no continuity block at all (T9.30).
    expect(screen.queryByText(/Continuity check hasn't run for this edition/)).toBeNull()
    expect(screen.queryByRole('region', { name: 'Possible continuity issues' })).toBeNull()
    expect(screen.queryByText(/Scene extraction hasn't run/)).toBeNull()
    expect(screen.queryByText(/Relationship extraction hasn't run/)).toBeNull()
    expect(screen.queryByRole('slider', { name: 'Relationship time' })).toBeNull()
    expect(provisionStarts).toEqual([true])
    expect(provisionPasscodes).toEqual([null])
    await user.click(screen.getByRole('button', { name: 'Previously on…' }))
    const generate = screen.getByRole('button', { name: 'Generate recap' }) as HTMLButtonElement
    expect(generate.disabled).toBe(false)
    const askInput = screen.getByLabelText('Ask a question')
    await user.type(askInput, 'Who is Shelf Mina?')
    const sendAsk = screen.getByRole('button', { name: 'Send question' }) as HTMLButtonElement
    expect(sendAsk.disabled).toBe(false)
    await user.click(screen.getByRole('button', { name: 'Find phrase' }))
    const sendFind = screen.getByRole('button', { name: 'Find passage' }) as HTMLButtonElement
    expect(sendFind.disabled).toBe(false)
    await user.click(screen.getByRole('button', { name: 'Ask' }))
    // Chapter detail is a live action: the anonymous attempt is
    // refused and the single unlock prompt appears; unlocking
    // retries the detail POST with the passcode header.
    await user.click(await screen.findByRole('button', { name: 'Request chapter detail' }))
    const passInput = await screen.findByLabelText('Unlock passcode')
    expect(screen.getByText(/Live questions on private books need the owner session/)).toBeTruthy()
    await user.type(passInput, 's3cret')
    await user.click(screen.getByRole('button', { name: 'Unlock' }))
    await vi.waitFor(() => expect(detailCalls).toHaveLength(1))
    expect(detailCalls[0].passcode).toBe('s3cret')
    expect(detailCalls[0].key).toMatch(/^detail-/)
    expect(detailCalls[0].body).toMatchObject({
      analysis_id: 'ana-shelf',
      scope_revision: 1,
      chapter: 1,
    })
  } finally {
    globalThis.fetch = originalFetch
  }
})

it('polls the detail job to committed and surfaces detail beats without remount (T9.3 r2)', async () => {
  window.history.replaceState({}, '', '/?analysis_id=ana-det')
  const user = userEvent.setup()
  const workPayload = {
    id: 'w-det',
    title: 'Detail tale',
    session: 's-det',
    revision: 1,
    through: 0,
    ready: true,
    size_bytes: 2000,
    chapters: [
      { ordinal: 1, title: 'Chapter 1', start: 0, end: 20, uncertain: false },
      { ordinal: 2, title: 'Chapter 2', start: 20, end: 40, uncertain: false },
    ],
  }
  const detailBeat = {
    id: 'detail-1',
    source: 'detail',
    title: 'Detail beat appears',
    kind: 'turning_point',
    chapter: 1,
    reveal_chapter: 1,
    character_ids: ['mina-det'],
    thread_ids: [],
    quote: 'Stored text.',
    passage: {
      chapter: 1,
      original: { Start: 0, End: 12 },
      normalized: { Start: 0, End: 12 },
      before: '',
      highlight: 'Stored text.',
      after: '',
    },
  }
  let detailAvailable = false
  let detailPosts = 0
  let jobGets = 0
  let atlasGets = 0
  const originalFetch = globalThis.fetch
  const fetchMock = vi.fn(async (input: unknown, init?: RequestInit) => {
    const url = String(input)
    if (url.includes('/atlas/detail') && init?.method === 'POST') {
      detailPosts++
      return Response.json({ id: 'job-1', status: 'running', chapter: 1 }, { status: 202 })
    }
    if (url.includes('/atlas/detail/job-1')) {
      jobGets++
      if (jobGets === 1) return Response.json({ id: 'job-1', status: 'running', chapter: 1 })
      detailAvailable = true
      return Response.json({ id: 'job-1', status: 'committed', chapter: 1 })
    }
    if (url.includes('/atlas/relations')) return Response.json({ transitions: [], edges: [] })
    if (url.includes('/atlas')) {
      atlasGets++
      return Response.json({
        work_id: 'w-det',
        analysis_id: 'ana-det',
        session_id: 's-det',
        scope_revision: 1,
        through_chapter: 0,
        through_resolved_chapter: 2,
        revision: 1,
        partial: false,
        overview: {
          through_chapter: 0,
          characters: [{ id: 'mina-det', name: 'Remote Mina', aliases: [] }],
          beats: [],
          threads: [],
        },
        detail_beats: detailAvailable ? [detailBeat] : [],
        scenes: [],
        stages: [{ stage: 'overview', status: 'committed', through_chapter: 0 }],
      })
    }
    if (url.includes('/continuity')) return Response.json({ findings: [] })
    if (url.includes('/recap')) {
      return Response.json({ error: { message: 'not found' } }, { status: 404 })
    }
    if (url.includes('/source')) return Response.json({ before: 'Stored text.', highlight: '', after: '' })
    if (url.startsWith('/works') && init?.method === 'POST') return Response.json(workPayload)
    return Response.json({ error: { message: 'not found' } }, { status: 404 })
  })
  vi.stubGlobal('fetch', fetchMock)
  try {
    render(App)
    await openBundledDemo(user)
    document.querySelectorAll('dialog').forEach((d) => {
      d.showModal = () => {
        d.open = true
      }
      d.close = () => {
        d.open = false
      }
    })
    await user.click(screen.getByRole('button', { name: 'Open book' }))
    await user.type(screen.getByLabelText('Title'), 'Detail tale')
    await user.type(screen.getByLabelText(/Book text/), 'Stored text.')
    await user.click(screen.getByRole('button', { name: 'Start reading' }))
    await showAtlasPanel(user)
    expect(await screen.findByText(/Overview stage: committed/)).toBeTruthy()
    expect(screen.queryByText('Detail beat appears')).toBeNull()

    await user.click(screen.getByRole('button', { name: 'Request chapter detail' }))
    // Busy while the job polls (1s, then 2s backoff).
    expect(await screen.findByRole('button', { name: /Requesting detail/ })).toBeTruthy()
    // Committed detail beats surface with no remount/reload.
    expect(
      await screen.findByText('Detail beat appears', undefined, { timeout: 10000 }),
    ).toBeTruthy()
    await vi.waitFor(() =>
      expect(
        (screen.getByRole('button', { name: 'Request chapter detail' }) as HTMLButtonElement)
          .disabled,
      ).toBe(false),
    )
    expect(detailPosts).toBe(1)
    expect(jobGets).toBeGreaterThanOrEqual(2)
    // Terminal: polling stops for good. Sample until the counts
    // settle (a reload-triggered refetch may still be landing),
    // then prove they stay stopped across a full backoff window.
    let settledJobs = jobGets
    let settledAtlas = atlasGets
    for (let i = 0; i < 20; i++) {
      await new Promise((resolve) => setTimeout(resolve, 300))
      if (jobGets === settledJobs && atlasGets === settledAtlas) break
      settledJobs = jobGets
      settledAtlas = atlasGets
    }
    await new Promise((resolve) => setTimeout(resolve, 2600))
    expect(jobGets).toBe(settledJobs)
    expect(atlasGets).toBe(settledAtlas)
  } finally {
    globalThis.fetch = originalFetch
  }
}, 60000)

it('discards detail polling after a work switch (T9.3 r2)', async () => {
  window.history.replaceState({}, '', '/?analysis_id=ana-det2')
  const user = userEvent.setup()
  const workPayload = {
    id: 'w-det2',
    title: 'Detail tale',
    session: 's-det2',
    revision: 1,
    through: 0,
    ready: true,
    size_bytes: 2000,
    chapters: [{ ordinal: 1, title: 'Chapter 1', start: 0, end: 20, uncertain: false }],
  }
  let jobGets = 0
  const originalFetch = globalThis.fetch
  const fetchMock = vi.fn(async (input: unknown, init?: RequestInit) => {
    const url = String(input)
    if (url.includes('/atlas/detail') && init?.method === 'POST') {
      return Response.json({ id: 'job-1', status: 'running', chapter: 1 }, { status: 202 })
    }
    if (url.includes('/atlas/detail/job-1')) {
      jobGets++
      return Response.json({ id: 'job-1', status: 'running', chapter: 1 })
    }
    if (url.includes('/atlas/relations')) return Response.json({ transitions: [], edges: [] })
    if (url.includes('/atlas')) {
      return Response.json({
        work_id: 'w-det2',
        analysis_id: 'ana-det2',
        session_id: 's-det2',
        scope_revision: 1,
        through_chapter: 0,
        through_resolved_chapter: 1,
        revision: 1,
        partial: false,
        overview: {
          through_chapter: 0,
          characters: [{ id: 'mina-det2', name: 'Remote Mina', aliases: [] }],
          beats: [],
          threads: [],
        },
        detail_beats: [],
        scenes: [],
        stages: [{ stage: 'overview', status: 'committed', through_chapter: 0 }],
      })
    }
    if (url.includes('/continuity')) return Response.json({ findings: [] })
    if (url.includes('/recap')) {
      return Response.json({ error: { message: 'not found' } }, { status: 404 })
    }
    if (url.includes('/source')) return Response.json({ before: 'Stored text.', highlight: '', after: '' })
    if (url.startsWith('/works') && init?.method === 'POST') return Response.json(workPayload)
    return Response.json({ error: { message: 'not found' } }, { status: 404 })
  })
  vi.stubGlobal('fetch', fetchMock)
  try {
    render(App)
    await openBundledDemo(user)
    document.querySelectorAll('dialog').forEach((d) => {
      d.showModal = () => {
        d.open = true
      }
      d.close = () => {
        d.open = false
      }
    })
    await user.click(screen.getByRole('button', { name: 'Open book' }))
    await user.type(screen.getByLabelText('Title'), 'Detail tale')
    await user.type(screen.getByLabelText(/Book text/), 'Stored text.')
    await user.click(screen.getByRole('button', { name: 'Start reading' }))
    await showAtlasPanel(user)
    expect(await screen.findByText(/Overview stage: committed/)).toBeTruthy()
    await user.click(screen.getByRole('button', { name: 'Request chapter detail' }))
    expect(await screen.findByRole('button', { name: /Requesting detail/ })).toBeTruthy()
    await vi.waitFor(() => expect(jobGets).toBeGreaterThanOrEqual(1))

    // Switch back to the bundled demo while the job is running:
    // brand/Library returns to the landing (no work dropdown, T9.4),
    // then the bundled card reopens the demo.
    await user.click(screen.getByRole('button', { name: 'Sagabreaker home' }))
    await user.click(await screen.findByRole('button', { name: /Open the bundled demo/ }))
    await showAtlasPanel(user)
    expect(await screen.findByText(/Bundled demo text/)).toBeTruthy()
    const settledJobs = jobGets
    // Past the next backoff tick: the stale poll must not fire again.
    await new Promise((resolve) => setTimeout(resolve, 3200))
    expect(jobGets).toBe(settledJobs)
  } finally {
    globalThis.fetch = originalFetch
  }
}, 60000)

it('stops detail polling on unmount (T9.3 r3)', async () => {
  window.history.replaceState({}, '', '/?analysis_id=ana-det3')
  const user = userEvent.setup()
  const workPayload = {
    id: 'w-det3',
    title: 'Detail tale',
    session: 's-det3',
    revision: 1,
    through: 0,
    ready: true,
    size_bytes: 2000,
    chapters: [{ ordinal: 1, title: 'Chapter 1', start: 0, end: 20, uncertain: false }],
  }
  let jobGets = 0
  const originalFetch = globalThis.fetch
  const fetchMock = vi.fn(async (input: unknown, init?: RequestInit) => {
    const url = String(input)
    if (url.includes('/atlas/detail') && init?.method === 'POST') {
      return Response.json({ id: 'job-1', status: 'running', chapter: 1 }, { status: 202 })
    }
    if (url.includes('/atlas/detail/job-1')) {
      jobGets++
      return Response.json({ id: 'job-1', status: 'running', chapter: 1 })
    }
    if (url.includes('/atlas/relations')) return Response.json({ transitions: [], edges: [] })
    if (url.includes('/atlas')) {
      return Response.json({
        work_id: 'w-det3',
        analysis_id: 'ana-det3',
        session_id: 's-det3',
        scope_revision: 1,
        through_chapter: 0,
        through_resolved_chapter: 1,
        revision: 1,
        partial: false,
        overview: {
          through_chapter: 0,
          characters: [{ id: 'mina-det3', name: 'Remote Mina', aliases: [] }],
          beats: [],
          threads: [],
        },
        detail_beats: [],
        scenes: [],
        stages: [{ stage: 'overview', status: 'committed', through_chapter: 0 }],
      })
    }
    if (url.includes('/continuity')) return Response.json({ findings: [] })
    if (url.includes('/recap')) {
      return Response.json({ error: { message: 'not found' } }, { status: 404 })
    }
    if (url.includes('/source')) return Response.json({ before: 'Stored text.', highlight: '', after: '' })
    if (url.startsWith('/works') && init?.method === 'POST') return Response.json(workPayload)
    return Response.json({ error: { message: 'not found' } }, { status: 404 })
  })
  vi.stubGlobal('fetch', fetchMock)
  try {
    const view = render(App)
    await openBundledDemo(user)
    document.querySelectorAll('dialog').forEach((d) => {
      d.showModal = () => {
        d.open = true
      }
      d.close = () => {
        d.open = false
      }
    })
    await user.click(screen.getByRole('button', { name: 'Open book' }))
    await user.type(screen.getByLabelText('Title'), 'Detail tale')
    await user.type(screen.getByLabelText(/Book text/), 'Stored text.')
    await user.click(screen.getByRole('button', { name: 'Start reading' }))
    await showAtlasPanel(user)
    expect(await screen.findByText(/Overview stage: committed/)).toBeTruthy()
    await user.click(screen.getByRole('button', { name: 'Request chapter detail' }))
    expect(await screen.findByRole('button', { name: /Requesting detail/ })).toBeTruthy()
    await vi.waitFor(() => expect(jobGets).toBeGreaterThanOrEqual(1))

    view.unmount()
    const settled = jobGets
    // Past the next backoff tick: the aborted poll must not fire
    // another job GET into this (or a later test's) fetch surface.
    await new Promise((resolve) => setTimeout(resolve, 3200))
    expect(jobGets).toBe(settled)
  } finally {
    globalThis.fetch = originalFetch
  }
}, 60000)

it('continues polling while beats or continuity run after overview commits and reloads continuity on commit', async () => {
  const user = userEvent.setup()
  const originalFetch = globalThis.fetch
  const shelfId = 'pub-extra-poll'
  const workPayload = {
    id: shelfId,
    title: 'Extra Poll Tale',
    session: 's-extra',
    revision: 1,
    through: 0,
    size_bytes: 1200,
    chapters: [{ ordinal: 1, title: 'Chapter 1', start: 0, end: 20, uncertain: false }],
    ready: true,
    public: true,
  }
  let atlasGets = 0
  let atlasBusySent = false
  let continuityGets = 0
  const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = typeof input === 'string' ? input : input.toString()
    if (url.includes('/auth/session')) {
      return Response.json({ email_enabled: false, signed_in: false, operator: false })
    }
    if (url.endsWith('/works/public')) {
      return Response.json({
        works: [{ id: shelfId, title: 'Extra Poll Tale', chapter_count: 1, size_bytes: 1200 }],
      })
    }
    if (url.includes('/analyses')) {
      return Response.json({
        analysis_id: 'ana-extra',
        work_id: shelfId,
        session_id: 's-extra',
        created: false,
        extraction: 'committed',
      })
    }
    if (url.includes('/atlas/relations')) return Response.json({ transitions: [], edges: [] })
    if (url.includes('/atlas/continuity')) {
      continuityGets++
      if (atlasGets >= 3) {
        return Response.json({
          findings: [
            {
              id: 'k1',
              ordinal: 0,
              kind: 'object',
              status: 'tentative',
              claim: 'The bell rang once and twice.',
              character_ids: ['mina-extra'],
              character_names: ['Mina'],
              evidence_a: { chapter: 1, quote: 'The bell rang once.' },
              evidence_b: { chapter: 1, quote: 'The bell rang twice.' },
            },
          ],
        })
      }
      return Response.json({ findings: [] })
    }
    if (url.includes('/atlas')) {
      if (!atlasBusySent) {
        atlasBusySent = true
        return Response.json(
          { error: { code: 'busy', message: 'Atlas changed while loading; retry.' } },
          { status: 503 },
        )
      }
      atlasGets++
      const stagePhase = atlasGets === 1 ? 'beats-running' : atlasGets === 2 ? 'cont-running' : 'done'
      return Response.json({
        work_id: shelfId,
        analysis_id: 'ana-extra',
        session_id: 's-extra',
        scope_revision: 1,
        through_chapter: 0,
        through_resolved_chapter: 1,
        revision: atlasGets,
        partial: stagePhase !== 'done',
        overview: {
          through_chapter: 0,
          characters: [{ id: 'mina-extra', name: 'Mina', aliases: [] }],
          beats: [],
          threads: [],
        },
        detail_beats: [],
        scenes: [],
        stages: [
          { stage: 'overview', status: 'committed', through_chapter: 0 },
          { stage: 'beats', status: stagePhase === 'beats-running' ? 'running' : 'committed', through_chapter: 0 },
          { stage: 'scenes', status: 'pending', through_chapter: 0 },
          {
            stage: 'continuity',
            status:
              stagePhase === 'beats-running'
                ? 'pending'
                : stagePhase === 'cont-running'
                  ? 'running'
                  : 'committed',
            through_chapter: 0,
          },
        ],
      })
    }
    if (url.includes('/recap')) {
      return Response.json({ error: { message: 'not found' } }, { status: 404 })
    }
    if (url.includes('/source')) return Response.json({ before: 'Stored text.', highlight: '', after: '' })
    if (url.includes('/open')) return Response.json(workPayload)
    return Response.json({ error: { message: 'not found' } }, { status: 404 })
  })
  vi.stubGlobal('fetch', fetchMock)
  try {
    render(App)
    const shelfButton = await screen.findByRole('button', { name: 'Open Extra Poll Tale' })
    await user.click(shelfButton)
    await showAtlasPanel(user)
    expect(
      await screen.findByText('Continuity stage: committed', undefined, { timeout: 8000 }),
    ).toBeTruthy()
    // Findings arrive on the compact line; the list opens on request.
    await user.click(
      await screen.findByRole('button', { name: /possible continuity issue/ }, { timeout: 8000 }),
    )
    expect(
      await screen.findByText('The bell rang once and twice.', undefined, { timeout: 8000 }),
    ).toBeTruthy()
    expect(atlasGets).toBe(3)
    expect(continuityGets).toBeGreaterThanOrEqual(2)

    const settled = atlasGets
    await new Promise((resolve) => setTimeout(resolve, 1500))
    expect(atlasGets).toBe(settled)
  } finally {
    globalThis.fetch = originalFetch
  }
}, 20000)
