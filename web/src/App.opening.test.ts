import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { cleanup, render, screen, within } from '@testing-library/svelte'
import userEvent from '@testing-library/user-event'
import { tick } from 'svelte'
import App from './App.svelte'
import { fixtureContinuityForThrough } from './lib/continuity/fixtures'
import { fixtureRecapForThrough } from './lib/recap/fixtures'

const id = 'b'.repeat(32)
const session = 'c'.repeat(32)

function work(through: number, revision: number, uncertain: number[] = []) {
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
      uncertain: uncertain.includes(ordinal),
    })),
  }
}

function atlas(through: number) {
  return {
    work_id: id,
    analysis_id: 'ana',
    session_id: session,
    scope_revision: through === 0 ? 1 : 2,
    through_chapter: through,
    through_resolved_chapter: through || 4,
    revision: 1,
    partial: false,
    overview: {
      through_chapter: through,
      // A limited scope knows Wren only by that name; the chapter-4
      // identity never appears here.
      characters: [{ id: 'wren', name: 'Wren', aliases: [] }],
      beats: [],
      threads: [],
    },
    detail_beats: [],
    scenes: [],
    stages: [{ stage: 'overview', status: 'committed', through_chapter: through }],
  }
}

/** A remote book whose limit changes go through the real client call. */
function mockBell(uncertain: number[] = []) {
  let current = work(0, 1, uncertain)
  const limits: { revision: number; through: number }[] = []
  const questions: { revision: number; through: number }[] = []
  let questionResolve: ((response: Response) => void) | undefined
  const fetch = vi.fn(async (input: unknown, init?: RequestInit) => {
    const url = String(input)
    const method = init?.method ?? 'GET'
    if (url.includes('/analyses'))
      return Response.json({
        analysis_id: 'ana',
        work_id: id,
        session_id: session,
        created: true,
        extraction: 'committed',
      })
    if (url.includes('/atlas')) return Response.json(atlas(current.through))
    if (url.includes('/continuity')) return Response.json(fixtureContinuityForThrough(current.through))
    if (url.includes('/recap')) return Response.json(fixtureRecapForThrough(current.through, 4))
    if (url.includes('/source'))
      return Response.json({ before: 'Chapter source text.', highlight: '', after: '' })
    if (url.includes('/limit') && method === 'POST') {
      const body = JSON.parse(String(init?.body ?? '{}'))
      limits.push(body)
      if (uncertain.includes(body.through))
        return Response.json(
          { error: { message: 'Check the request and chapter limit.' } },
          { status: 400 },
        )
      const revision = body.through === current.through ? current.revision : current.revision + 1
      current = work(body.through, revision, uncertain)
      return Response.json(current)
    }
    if (url.includes('/questions') && method === 'POST') {
      const body = JSON.parse(String(init?.body ?? '{}'))
      questions.push({ revision: body.scope_revision, through: current.through })
      if (questionResolve)
        return new Promise<Response>((resolve) => {
          questionResolve = resolve
        })
      return Response.json({ id: 'q' })
    }
    if (url.startsWith('/works') && method === 'POST') {
      current = work(0, 1, uncertain)
      return Response.json(current)
    }
    return Response.json({ error: { message: 'not found' } }, { status: 404 })
  })
  vi.stubGlobal('fetch', fetch)
  return {
    fetch,
    limits,
    questions,
    current: () => current,
    holdNextQuestion() {
      questionResolve = () => {}
    },
    releaseQuestion() {
      questionResolve?.(Response.json({ id: 'q' }))
      questionResolve = undefined
    },
  }
}

function remember(choice: 'starting' | 'returning' | 'whole' | 'looking', through: number, workId = id) {
  localStorage.setItem(
    'sagabreaker:opening:' + workId,
    JSON.stringify({ choice, through }),
  )
}

function patchDialogs() {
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

async function openById(user: ReturnType<typeof userEvent.setup>) {
  patchDialogs()
  await user.click(screen.getByRole('button', { name: 'Open book' }))
  await user.click(screen.getByRole('button', { name: 'Book ID' }))
  await user.type(screen.getByLabelText(/book ID/i), id)
  await user.click(screen.getByRole('button', { name: 'Start reading' }))
}

async function chooseOpening(user: ReturnType<typeof userEvent.setup>, name: RegExp) {
  const dialog = await screen.findByRole('dialog', { name: /What brings you/ })
  await user.click(within(dialog).getByRole('button', { name }))
}

beforeEach(() => {
  // jsdom has no dialog.showModal; OpeningQuestion catches that and
  // opens the dialog directly, which is what these tests exercise.
  localStorage.clear()
})
afterEach(() => {
  cleanup()
  window.history.replaceState({}, '', '/')
  vi.restoreAllMocks()
})

it('asks before showing any spoiler surface and starts at chapter 1 when starting', async () => {
  const user = userEvent.setup()
  const bell = mockBell()
  render(App)
  await openPasted(user)
  expect(await screen.findByRole('heading', { name: /What brings you to this book/ })).toBeTruthy()
  expect(screen.queryByLabelText('Ask a question')).toBeNull()
  expect(screen.queryByRole('button', { name: 'Generate recap' })).toBeNull()
  expect(bell.limits).toHaveLength(0)
  await chooseOpening(user, /Starting it/)
  await vi.waitFor(() => expect(bell.limits).toEqual([{ revision: 1, through: 1 }]))
  expect((await screen.findByLabelText('Chapter text')).textContent).toContain('Chapter source text.')
  expect(screen.getByText(/Through chapter 1 · Source-based answers/)).toBeTruthy()
})

it('asks which chapter was reached on a return, then shows recap and that chapter', async () => {
  const user = userEvent.setup()
  const bell = mockBell()
  render(App)
  await openPasted(user)
  await chooseOpening(user, /Coming back to it/)
  const dialog = await screen.findByRole('dialog')
  await user.click(within(dialog).getByRole('button', { name: /Chapter 2/ }))
  await user.click(within(dialog).getByRole('button', { name: /Recap from chapter 2/ }))
  await vi.waitFor(() => expect(bell.limits).toEqual([{ revision: 1, through: 2 }]))
  expect((await screen.findAllByText('A woman in a green coat set down a brass token.')).length).toBeGreaterThan(0)
  // A limited reader (coming back) gets the recap block itself, open.
  expect(screen.getByRole('heading', { name: 'Previously on' })).toBeTruthy()
  expect(screen.queryByText(/Lúcia Vale/)).toBeNull()
  expect((await screen.findByLabelText('Chapter text')).textContent).toContain('Chapter source text.')
})

it('opens the whole-book atlas without a silent default when spoilers are chosen', async () => {
  const user = userEvent.setup()
  const bell = mockBell()
  render(App)
  await openPasted(user)
  await chooseOpening(user, /Read it, or don't mind spoilers/)
  await vi.waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  expect(bell.limits).toHaveLength(0)
  expect(screen.getByRole('button', { name: 'Atlas' }).getAttribute('aria-pressed')).toBe('true')
})

it('opens text with Ask focused for a reader just looking around', async () => {
  const user = userEvent.setup()
  const bell = mockBell()
  render(App)
  await openPasted(user)
  await chooseOpening(user, /Just looking around/)
  await vi.waitFor(() => expect(bell.limits).toEqual([{ revision: 1, through: 1 }]))
  const ask = await screen.findByLabelText('Ask a question')
  await vi.waitFor(() => expect(document.activeElement).toBe(ask))
  expect(screen.getByRole('button', { name: 'Read' }).getAttribute('aria-pressed')).toBe('true')
})

it('remembers the answer per work id for a later Book ID open', async () => {
  const user = userEvent.setup()
  const bell = mockBell()
  const view = render(App)
  await openPasted(user)
  await chooseOpening(user, /Starting it/)
  await vi.waitFor(() => expect(bell.limits).toEqual([{ revision: 1, through: 1 }]))
  expect(JSON.parse(localStorage.getItem('sagabreaker:opening:' + id) ?? '{}')).toEqual({
    choice: 'starting',
    through: 1,
  })
  await user.click(screen.getByRole('button', { name: /Library/ }))
  await view.unmount()
  render(App)
  await openById(user)
  expect(screen.queryByRole('dialog')).toBeNull()
  await vi.waitFor(() =>
    expect(bell.limits).toEqual([
      { revision: 1, through: 1 },
      { revision: 1, through: 1 },
    ]),
  )
})

it('changes the one limit both ways from Ask and updates every panel', async () => {
  const user = userEvent.setup()
  remember('returning', 2)
  const bell = mockBell()
  render(App)
  await openPasted(user)
  await vi.waitFor(() => expect(bell.limits).toEqual([{ revision: 1, through: 2 }]))
  const select = await screen.findByRole('combobox', { name: 'Savant reads through chapter' })
  await user.selectOptions(select, '0')
  await vi.waitFor(() => expect(bell.limits[1]).toEqual({ revision: 2, through: 0 }))
  // Whole-book reading: the recap is a small action; open it to read
  // the mode it reports.
  await user.click(await screen.findByRole('button', { name: 'Previously on…' }))
  expect(await screen.findByText('Entire work', { selector: '.mode' })).toBeTruthy()
  await user.selectOptions(
    await screen.findByRole('combobox', { name: 'Savant reads through chapter' }),
    '2',
  )
  await vi.waitFor(() => expect(bell.limits[2]).toEqual({ revision: 3, through: 2 }))
  expect(await screen.findByText('Through chapter 2', { selector: '.mode' })).toBeTruthy()
  expect(localStorage.getItem('sagabreaker:opening:' + id)).toContain('"through":2')
})

it('offers a past-limit update without moving the limit silently', async () => {
  const user = userEvent.setup()
  remember('returning', 2)
  const bell = mockBell()
  render(App)
  await openPasted(user)
  await vi.waitFor(() => expect(bell.limits).toEqual([{ revision: 1, through: 2 }]))
  await user.click(screen.getByRole('button', { name: 'Next chapter' }))
  expect(await screen.findByText(/past the chapter 2 limit/)).toBeTruthy()
  expect(bell.limits).toHaveLength(1)
  await user.click(screen.getByRole('button', { name: 'Read through chapter 3' }))
  await vi.waitFor(() => expect(bell.limits[1]).toEqual({ revision: 2, through: 3 }))
  await user.click(screen.getByRole('button', { name: 'Next chapter' }))
  await user.click(screen.getByRole('button', { name: 'Keep chapter 3' }))
  await tick()
  expect(bell.limits).toHaveLength(2)
})

it('never offers an uncertain chapter as a limit', async () => {
  const user = userEvent.setup()
  remember('returning', 2)
  const bell = mockBell([3])
  render(App)
  await openPasted(user)
  await vi.waitFor(() => expect(bell.limits).toEqual([{ revision: 1, through: 2 }]))
  const select = await screen.findByRole('combobox', { name: 'Savant reads through chapter' })
  expect([...select.querySelectorAll('option')].map((o) => o.value)).toEqual(['0', '1', '2', '4'])
  await user.click(screen.getByRole('button', { name: 'Next chapter' }))
  expect(await screen.findByText(/past the chapter 2 limit/)).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Read through chapter 3' })).toBeNull()
  // Certain chapters still work as limits; the uncertain one is absent.
  await user.selectOptions(select, '4')
  await vi.waitFor(() => expect(bell.limits.at(-1)).toEqual({ revision: 2, through: 4 }))
})

it('shows no chapter-4 reveal in the Bell Book at chapter 2, and clears stale answers', async () => {
  const user = userEvent.setup()
  remember('returning', 2)
  const bell = mockBell()
  bell.holdNextQuestion()
  render(App)
  await openPasted(user)
  await vi.waitFor(() => expect(bell.limits).toEqual([{ revision: 1, through: 2 }]))
  await user.type(await screen.findByLabelText('Ask a question'), 'Who is Wren?{Enter}')
  await vi.waitFor(() => expect(bell.questions).toHaveLength(1))
  expect(bell.questions[0]).toEqual({ revision: 2, through: 2 })
  expect(document.body.textContent).not.toContain('Lúcia Vale')
  // A limit change while the question is in flight remounts Ask and
  // aborts the request: the old answer cannot land in the new scope.
  // The past-limit offer stays available while a question is busy.
  await user.click(screen.getByRole('button', { name: 'Next chapter' }))
  await user.click(await screen.findByRole('button', { name: 'Read through chapter 3' }))
  await vi.waitFor(() => expect(bell.limits[1]).toEqual({ revision: 2, through: 3 }))
  bell.releaseQuestion()
  await tick()
  expect(screen.queryByText('Who is Wren?')).toBeNull()
  expect(document.body.textContent).not.toContain('Lúcia Vale')
})

it.each([
  ['lifts it to the whole book', '0', 0],
  ['moves it to another chapter', '3', 3],
])('prepares the atlas again when a public reader %s', async (_name, option, through) => {
  const user = userEvent.setup()
  remember('returning', 2)
  mockBell()
  // A public edition whose atlas stays pending, limit by limit, until
  // extraction is requested at that limit; chapter 2 ends uncertain.
  const bellFetch = globalThis.fetch
  const started: number[] = []
  let revision = 1
  let limit = 0
  vi.stubGlobal(
    'fetch',
    vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input)
      const at = limit
      if (url.includes('/analyses')) {
        if (JSON.parse(String(init?.body ?? '{}')).start === true) started.push(at)
        return Response.json({
          analysis_id: 'ana',
          work_id: id,
          session_id: session,
          created: started.length === 1,
          extraction: at === 2 ? 'uncertain' : 'committed',
        })
      }
      if (url.includes('/atlas') && !url.includes('/atlas/')) {
        const done = started.includes(at) && at !== 2
        const status = at === 2 ? 'uncertain' : done ? 'committed' : 'pending'
        return Response.json({
          ...atlas(at),
          scope_revision: revision,
          partial: !done,
          overview: done ? atlas(at).overview : null,
          stages: [{ stage: 'overview', status, through_chapter: at }],
        })
      }
      const response = await bellFetch(input, init)
      if (init?.method !== 'POST' || !response.ok || url.includes('/questions')) return response
      const body = await response.json()
      if (typeof body.through !== 'number') return Response.json(body)
      revision = body.revision
      limit = body.through
      return Response.json({ ...body, public: true })
    }),
  )
  render(App)
  await openPasted(user)
  await vi.waitFor(() => expect(started).toEqual([2]))
  await user.click(await screen.findByRole('button', { name: 'Atlas' }))
  expect(await screen.findByText(/Overview stage: uncertain/)).toBeTruthy()
  await user.selectOptions(
    await screen.findByRole('combobox', { name: 'Savant reads through chapter' }),
    option,
  )
  await vi.waitFor(() => expect(started).toEqual([2, through]))
  await vi.waitFor(() => expect(screen.queryByText(/Overview stage: (pending|uncertain)/)).toBeNull())
  // Whole-book reading keeps the recap behind its small action; open
  // it so the scope's Wren naming is inspectable (limited scopes know
  // Wren only by that name).
  if (through === 0) await user.click(screen.getByRole('button', { name: 'Previously on…' }))
  expect((await screen.findAllByRole('button', { name: /Wren/ })).length).toBeGreaterThan(0)
})
