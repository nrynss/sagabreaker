import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { cleanup, render, screen, within } from '@testing-library/svelte'
import userEvent from '@testing-library/user-event'
import { tick } from 'svelte'
import App from './App.svelte'

// T9.8: a whole-book atlas peek must come from a SEPARATE session so
// the reader's limit (and Ask/recap/source) never moves. These mocks
// give the two sessions distinct ids and distinctly scoped atlases.
const id = 'b'.repeat(32)
const mainSession = 'c'.repeat(32)
const peekSession = 'd'.repeat(32)

function work(session: string, through: number, revision: number) {
  return {
    id,
    title: 'The Bell Book',
    session,
    revision,
    through,
    ready: true,
    chapters: [1, 2, 3, 4].map((ordinal) => ({
      ordinal,
      title: 'Chapter ' + ordinal,
      start: (ordinal - 1) * 100,
      end: ordinal * 100,
      uncertain: false,
    })),
  }
}

function atlas(session: string, through: number) {
  const whole = through === 0
  return {
    work_id: id,
    analysis_id: whole ? 'ana-peek' : 'ana-main',
    session_id: session,
    scope_revision: whole ? 1 : 2,
    through_chapter: through,
    through_resolved_chapter: through || 4,
    revision: 1,
    partial: false,
    overview: {
      through_chapter: through,
      // The limited scope never names the chapter-4 characters.
      characters: whole
        ? [
            { id: 'wren', name: 'Wren', aliases: [] },
            { id: 'lucia', name: 'Lúcia Vale', aliases: [] },
          ]
        : [{ id: 'wren', name: 'Wren', aliases: [] }],
      beats: [
        { id: 'beat-wren', title: 'Wren arrives', chapter: 1, character_ids: ['wren'], thread_ids: [] },
        ...(whole
          ? [
              {
                id: 'beat-lucia',
                title: 'The final secret',
                chapter: 4,
                character_ids: ['lucia'],
                thread_ids: ['final-thread'],
              },
            ]
          : []),
      ],
      threads: whole ? [{ id: 'final-thread', title: 'The closing chapter', chapter: 4 }] : [],
    },
    detail_beats: [],
    scenes: [
      {
        id: 'scene-wren',
        ordinal: 0,
        location: 'Ferry office',
        chapter: 1,
        start_chapter: 1,
        end_chapter: 1,
        participants: [{ character_id: 'wren', character_name: 'Wren', role: 'present' }],
      },
      ...(whole
        ? [
            {
              id: 'scene-lucia',
              ordinal: 1,
              location: 'The house',
              chapter: 4,
              start_chapter: 4,
              end_chapter: 4,
              participants: [{ character_id: 'lucia', character_name: 'Lúcia Vale', role: 'present' }],
            },
          ]
        : []),
    ],
    stages: [{ stage: 'overview', status: 'committed', through_chapter: through }],
  }
}

function mockPeek() {
  let current = work(mainSession, 0, 1)
  const limits: { revision: number; through: number }[] = []
  const questions: { revision: number; through: number; session: string }[] = []
  const peekRequests: string[] = []
  const fetch = vi.fn(async (input: unknown, init?: RequestInit) => {
    const url = String(input)
    const method = init?.method ?? 'GET'
    const isPeek = url.includes('/open?through=0') || url.includes('/sessions/' + peekSession + '/')
    if (isPeek) peekRequests.push(url)
    if (url.includes('/auth/session')) return Response.json({ email_enabled: false, account: null })
    if (url.includes('/analyses')) {
      const session = url.includes('/sessions/' + peekSession + '/') ? peekSession : mainSession
      return Response.json({
        analysis_id: session === peekSession ? 'ana-peek' : 'ana-main',
        work_id: id,
        session_id: session,
        created: true,
        extraction: 'committed',
      })
    }
    if (url.includes('/atlas/relations')) return Response.json({ transitions: [], edges: [] })
    if (url.includes('/atlas')) {
      const session = url.includes('/sessions/' + peekSession + '/') ? peekSession : mainSession
      return Response.json(atlas(session, session === peekSession ? 0 : current.through))
    }
    if (url.includes('/continuity')) return Response.json({ findings: [] })
    if (url.includes('/recap')) return Response.json({ error: { message: 'not found' } }, { status: 404 })
    if (url.includes('/source'))
      return Response.json({ before: 'Chapter source text.', highlight: '', after: '' })
    if (url.includes('/limit') && method === 'POST') {
      const body = JSON.parse(String(init?.body ?? '{}'))
      limits.push(body)
      const revision = body.through === current.through ? current.revision : current.revision + 1
      current = work(mainSession, body.through, revision)
      return Response.json(current)
    }
    if (url.includes('/questions') && method === 'POST') {
      const body = JSON.parse(String(init?.body ?? '{}'))
      questions.push({ revision: body.scope_revision, through: current.through, session: body.session_id })
      return Response.json({ id: 'q' })
    }
    if (url.startsWith('/questions/q/events'))
      return new Response('', { status: 200, headers: { 'content-type': 'text/event-stream' } })
    if (url.startsWith('/questions/q'))
      return Response.json({
        id: 'q',
        input: { work_id: id, session_id: mainSession, scope_revision: 2 },
        revision: 2,
        state: 'complete',
        answer: 'Wren waited by the ferry.',
        citations: [],
        suggestions: [],
      })
    if (url.includes('/open?through=0')) return Response.json(work(peekSession, 0, 1))
    if (url.startsWith('/works') && method === 'POST') {
      current = work(mainSession, 0, 1)
      return Response.json(current)
    }
    return Response.json({ error: { message: 'not found' } }, { status: 404 })
  })
  vi.stubGlobal('fetch', fetch)
  return { fetch, limits, questions, peekRequests, current: () => current }
}

function rememberLimited() {
  localStorage.setItem(
    'sagabreaker:opening:' + id,
    JSON.stringify({ choice: 'returning', through: 2 }),
  )
}

function patchDialogs() {
  const proto = (window as unknown as { HTMLDialogElement?: { prototype: Record<string, unknown> } })
    .HTMLDialogElement?.prototype
  if (proto) {
    proto.showModal = function (this: HTMLDialogElement) {
      this.open = true
    }
    proto.close = function (this: HTMLDialogElement) {
      this.open = false
    }
  }
  document.querySelectorAll('dialog').forEach((dialog) => {
    dialog.showModal = () => {
      dialog.open = true
    }
    dialog.close = () => {
      dialog.open = false
    }
  })
}

async function openPasted(user: ReturnType<typeof userEvent.setup>) {
  patchDialogs()
  await user.click(screen.getByRole('button', { name: 'Open book' }))
  await user.type(screen.getByLabelText('Title'), 'The Bell Book')
  await user.type(screen.getByLabelText(/Book text/), 'Chapter source text.')
  await user.click(screen.getByRole('button', { name: 'Start reading' }))
}

async function showAtlasPanel(user: ReturnType<typeof userEvent.setup>) {
  const tab = screen.queryByRole('tab', { name: 'Atlas' })
  if (tab) await user.click(tab)
  else await user.click(screen.getByRole('button', { name: 'Atlas' }))
  expect(await screen.findByRole('heading', { name: 'Story atlas' })).toBeTruthy()
}

async function openLimitedBell(user: ReturnType<typeof userEvent.setup>, bell: ReturnType<typeof mockPeek>) {
  rememberLimited()
  await openPasted(user)
  // The mock survives a reload in the close/reload test, so check the
  // latest limit change rather than the total count.
  await vi.waitFor(() => expect(bell.limits.at(-1)).toEqual({ revision: 1, through: 2 }))
  await showAtlasPanel(user)
}

async function confirmPeek(user: ReturnType<typeof userEvent.setup>) {
  await user.click(screen.getByRole('button', { name: 'Show everything' }))
  const dialog = await screen.findByRole('dialog', { name: 'Show the whole-book atlas' })
  await user.click(within(dialog).getByRole('button', { name: 'Show everything' }))
  expect(await screen.findByText('Showing the whole book')).toBeTruthy()
}

beforeEach(() => {
  localStorage.clear()
  patchDialogs()
})
afterEach(() => {
  cleanup()
  window.history.replaceState({}, '', '/')
  vi.restoreAllMocks()
})

it('warns before any whole-work request and declines without fetching or revealing', async () => {
  const user = userEvent.setup()
  const bell = mockPeek()
  render(App)
  await openLimitedBell(user, bell)

  expect(screen.getByText('Viewing through chapter 2.')).toBeTruthy()
  expect(document.body.textContent).not.toContain('Lúcia Vale')
  expect(document.body.textContent).not.toContain('The final secret')
  expect(bell.peekRequests).toEqual([])

  await user.click(screen.getByRole('button', { name: 'Show everything' }))
  const dialog = await screen.findByRole('dialog', { name: 'Show the whole-book atlas' })
  expect(within(dialog).getByText(/gives away the ending/)).toBeTruthy()
  expect(within(dialog).getByText(/only the atlas will change/i)).toBeTruthy()
  // The warning names only the limit the reader already knows.
  expect(dialog.textContent).not.toContain('Lúcia')
  expect(dialog.textContent).not.toContain('The final secret')
  expect(bell.peekRequests).toEqual([])

  await user.click(within(dialog).getByRole('button', { name: 'Keep to chapter 2' }))
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(bell.peekRequests).toEqual([])
  expect(document.body.textContent).not.toContain('Lúcia Vale')
  expect(screen.queryByText('Showing the whole book')).toBeNull()
})

it('shows the whole book on confirm, labels the peek and restores the limit on close', async () => {
  const user = userEvent.setup()
  const bell = mockPeek()
  const view = render(App)
  await openLimitedBell(user, bell)
  await confirmPeek(user)

  expect(bell.peekRequests.length).toBeGreaterThan(0)
  expect(screen.getAllByText('Lúcia Vale').length).toBeGreaterThan(0)
  expect(screen.getAllByText('The final secret').length).toBeGreaterThan(0)
  expect(screen.getByText('Showing the whole book')).toBeTruthy()
  // The warning has served its purpose and is gone.
  expect(screen.queryByRole('dialog')).toBeNull()

  await user.click(screen.getByRole('button', { name: 'Read' }))
  expect(screen.queryByText('Showing the whole book')).toBeNull()
  await user.click(screen.getByRole('button', { name: 'Atlas' }))
  expect(document.body.textContent).not.toContain('Lúcia Vale')
  expect(document.body.textContent).not.toContain('The final secret')

  // A reload never resumes a peek: no persistent peek state exists.
  view.unmount()
  render(App)
  await openLimitedBell(user, bell)
  expect(screen.queryByText('Showing the whole book')).toBeNull()
  expect(document.body.textContent).not.toContain('Lúcia Vale')
})

it('keeps questions inside the reader limit while a peek is active', async () => {
  const user = userEvent.setup()
  const bell = mockPeek()
  render(App)
  await openLimitedBell(user, bell)
  await confirmPeek(user)

  expect(screen.getByText(/Ask still reads through chapter 2/)).toBeTruthy()
  await user.type(await screen.findByLabelText('Ask a question'), 'Who is Wren?{Enter}')
  await vi.waitFor(() => expect(bell.questions).toHaveLength(1))
  expect(bell.questions[0]).toEqual({ revision: 2, through: 2, session: mainSession })
  // The whole-book cast is visible in the atlas, but nothing about it
  // leaks into the Ask answer or its suggestions.
  expect(screen.getByRole('complementary', { name: 'Ask' }).textContent).not.toContain('Lúcia Vale')
  // The peek session is never used for a question submission.
  expect(bell.questions.every((q) => q.session === mainSession)).toBe(true)
})

it('offers the reader the limit control during a peek but never changes it silently', async () => {
  const user = userEvent.setup()
  const bell = mockPeek()
  render(App)
  await openLimitedBell(user, bell)
  await confirmPeek(user)

  // The offer does not move the limit on its own.
  expect(bell.limits).toHaveLength(1)
  expect(screen.getByText('Showing the whole book')).toBeTruthy()

  await user.click(screen.getByRole('button', { name: 'Let Savant read the whole book' }))
  await vi.waitFor(() => expect(bell.limits[1]).toEqual({ revision: 2, through: 0 }))
  expect(screen.queryByText('Showing the whole book')).toBeNull()
  // An answer submitted after the explicit change reads the whole book.
  await user.type(await screen.findByLabelText('Ask a question'), 'Who is Wren?{Enter}')
  await vi.waitFor(() => expect(bell.questions.at(-1)?.through).toBe(0))
})

it('lets a phone reader ask during a peek and ends it on the Read tab', async () => {
  const media = window.matchMedia('(max-width: 900px)')
  vi.spyOn(window, 'matchMedia').mockImplementation((query) =>
    query === media.media ? { ...media, matches: true } : media,
  )
  const user = userEvent.setup()
  const bell = mockPeek()
  render(App)
  await openLimitedBell(user, bell)
  await confirmPeek(user)

  await user.click(screen.getByRole('tab', { name: 'Ask' }))
  expect(screen.getByText(/Ask still reads through chapter 2/)).toBeTruthy()
  await user.click(screen.getByRole('tab', { name: 'Atlas' }))
  expect(screen.getByText('Showing the whole book')).toBeTruthy()

  await user.click(screen.getByRole('tab', { name: 'Read' }))
  expect(screen.queryByText('Showing the whole book')).toBeNull()
  await user.click(screen.getByRole('tab', { name: 'Atlas' }))
  expect(document.body.textContent).not.toContain('Lúcia Vale')
  await tick()
})
