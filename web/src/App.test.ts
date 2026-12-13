import { afterEach, expect, it, vi } from 'vitest'
import { cleanup, render, screen, within } from '@testing-library/svelte'
import userEvent from '@testing-library/user-event'
import { tick } from 'svelte'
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
  await user.selectOptions(screen.getByRole('combobox', { name: 'Select work' }), 'A Study in Scarlet')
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

it('syncs legacy sidebar and legend selection into the shared explorer', async () => {
  const user = userEvent.setup()
  render(App)
  await screen.findByRole('option', { name: /Mina/ })
  await user.click(screen.getByRole('button', { name: /^MMina$/ }))
  expect(screen.getAllByText(/Mina selected/).length).toBeGreaterThan(0)
  await user.click(screen.getByRole('button', { name: 'The brass token' }))
  expect(screen.getByText('Thread: The brass token')).toBeTruthy()
})

it('legend thread selection wins over a selected beat from another thread', async () => {
  const user = userEvent.setup()
  render(App)
  const beat = await screen.findByRole('option', { name: /A token changes hands/ })
  await user.click(beat)
  expect(screen.getByText('Thread: The brass token')).toBeTruthy()

  await user.click(screen.getByRole('button', { name: 'The ledger' }))
  expect(screen.getByText('Thread: The ledger')).toBeTruthy()
  expect(screen.queryByText('Thread: The brass token')).toBeNull()
  expect(document.body.textContent).not.toContain('A token changes hands · Chapter')

  await user.click(screen.getByRole('button', { name: 'The brass token' }))
  expect(screen.getByText('Thread: The brass token')).toBeTruthy()
  expect(screen.queryByText('Thread: The ledger')).toBeNull()
})

it('legend pressed state follows the explorer beat thread; toggle-off clears the beat', async () => {
  const user = userEvent.setup()
  render(App)
  const tokenLegend = () => screen.getByRole('button', { name: 'The brass token' })
  const ledgerLegend = () => screen.getByRole('button', { name: 'The ledger' })

  // Select Mina, then the token beat that belongs to her.
  await user.click(await screen.findByRole('option', { name: /Mina/ }))
  await user.click(screen.getByRole('option', { name: /A token changes hands/ }))
  expect(screen.getByText('Thread: The brass token')).toBeTruthy()
  // Legend follows the store in the beat→legend direction.
  expect(tokenLegend().getAttribute('aria-pressed')).toBe('true')
  expect(ledgerLegend().getAttribute('aria-pressed')).toBe('false')

  // Toggle the pressed legend off: beat and thread clear together,
  // announcement matches, character selection remains.
  await user.click(tokenLegend())
  expect(tokenLegend().getAttribute('aria-pressed')).toBe('false')
  expect(screen.queryByText('Thread: The brass token')).toBeNull()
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

it('generates the demo recap locally without a network error', async () => {
  const user = userEvent.setup()
  render(App)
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
  await user.click(screen.getByRole('button', { name: 'Generate recap' }))
  expect(
    (await screen.findAllByText('A woman in a green coat set down a brass token.')).length,
  ).toBeGreaterThan(0)
  await user.click(screen.getByRole('button', { name: /What remains unresolved/ }))
  expect(await screen.findByText('Thread: The crossing')).toBeTruthy()
})

it('selects Mina in the explorer from the character suggestion', async () => {
  const user = userEvent.setup()
  render(App)
  await user.click(screen.getByRole('button', { name: 'Generate recap' }))
  expect(
    (await screen.findAllByText('A woman in a green coat set down a brass token.')).length,
  ).toBeGreaterThan(0)
  await user.click(screen.getByRole('button', { name: /Ask about Mina/ }))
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
    expect(await screen.findByText('Stored recap statement.')).toBeTruthy()
    expect(recapFetches).toBeGreaterThan(0)
    const before = recapFetches
    const select = screen.getByRole('combobox', { name: 'Recap through chapter' }) as HTMLSelectElement
    await user.selectOptions(select, '0')
    await vi.waitFor(() => expect(recapFetches).toBeGreaterThan(before))
    expect(await screen.findByText('Stored recap statement.')).toBeTruthy()
    expect(document.body.textContent).not.toContain('A woman in a green coat set down a brass token.')
    expect(document.body.textContent).not.toContain('Wren lifted the book')
  } finally {
    globalThis.fetch = originalFetch
  }
})

it('does not resurrect a broader recap from a refetch that resolves after the scope narrows', async () => {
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
  let recapFetches = 0
  let resolveDelayed: () => void = () => {}
  const originalFetch = globalThis.fetch
  const fetchMock = vi.fn(async (input: unknown, init?: RequestInit) => {
    const url = String(input)
    if (url.includes('/recap')) {
      recapFetches++
      if (recapFetches === 2) {
        // The selector refetch: held open until the test releases it,
        // after the scope has already narrowed.
        return new Promise<Response>((resolve) => {
          resolveDelayed = () => resolve(Response.json(storedRecap))
        })
      }
      if (recapFetches === 1) return Response.json(storedRecap)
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
    expect(await screen.findByText('Stored recap statement.')).toBeTruthy()

    // Selector change starts a second fetch, held pending.
    const select = screen.getByRole('combobox', { name: 'Recap through chapter' }) as HTMLSelectElement
    await user.selectOptions(select, '0')
    expect(recapFetches).toBe(2)

    // The session limit narrows (reopen through chapter 2) while the
    // refetch is in flight: scope reset empties the panel and the new
    // scope's stored read answers 404.
    await user.click(screen.getByRole('button', { name: 'Open book' }))
    await user.type(screen.getByLabelText('Title'), 'Remote tale')
    await user.type(screen.getByLabelText(/Book text/), 'Stored text.')
    await user.type(screen.getByLabelText(/Read through chapter/), '2')
    await user.click(screen.getByRole('button', { name: 'Start reading' }))
    await vi.waitFor(() => expect(recapFetches).toBeGreaterThanOrEqual(3))
    expect(screen.getByRole('button', { name: 'Generate recap' })).toBeTruthy()

    // The stale broader refetch now resolves late. It must be
    // discarded: the panel stays in the new scope's empty state.
    resolveDelayed()
    await tick()
    expect(screen.queryByText('Stored recap statement.')).toBeNull()
    expect(screen.getByRole('button', { name: 'Generate recap' })).toBeTruthy()
  } finally {
    globalThis.fetch = originalFetch
  }
})
