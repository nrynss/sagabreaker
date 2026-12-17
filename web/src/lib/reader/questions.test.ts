import * as chaaya from '@nrynss/chaaya/sse'
import { cleanup, fireEvent, render, screen, within } from '@testing-library/svelte'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'
import { followQuestion, savantScopeLine, type Answer } from '../api/questions'
import Questions from './Questions.svelte'

const work = {
  id: 'work',
  session: 'session',
  revision: 3,
  through: 2,
  title: 'Novel',
  ready: true,
  chapters: [1, 2].map((ordinal) => ({
    title: 'Chapter ' + ordinal,
    ordinal,
    start: 0,
    end: 100,
    uncertain: false,
  })),
}
const snapshot = {
  id: 'q',
  revision: 2,
  state: 'running',
  answer: '',
  input: { work_id: work.id, session_id: work.session, scope_revision: work.revision },
}
const exact = {
  status: 'exact',
  passage: { chapter: 2, original: { Start: 5, End: 21 }, highlight: 'A verified quote' },
}

function delayedResponse() {
  let resolve!: (response: Response) => void
  const promise = new Promise<Response>((complete) => {
    resolve = complete
  })
  return { promise, resolve }
}

function connection() {
  let send!: (value: string) => void
  let end!: () => void
  const response = new Response(
    new ReadableStream({
      start(controller) {
        send = (value) => controller.enqueue(new TextEncoder().encode(value))
        end = () => controller.close()
      },
    }),
    { headers: { 'Content-Type': 'text/event-stream' } },
  )
  return {
    response,
    end,
    emit(kind: string, revision: number, data = {}, id = revision) {
      send(
        'event: ' +
          kind +
          '\nid: ' +
          id +
          '\ndata: ' +
          JSON.stringify({ kind, revision, ...data }) +
          '\n\n',
      )
    },
  }
}

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
})

it('installs one snapshot, ignores the reset, and applies only newer buffered revisions', async () => {
  const live = connection()
  const gate = delayedResponse()
  const fetch = vi
    .spyOn(window, 'fetch')
    .mockResolvedValueOnce(live.response)
    .mockReturnValueOnce(gate.promise)
  const update = vi.fn()
  const lost = vi.fn()
  const detach = followQuestion(work, 'q', update, lost)
  await vi.waitFor(() => expect(fetch).toHaveBeenCalledTimes(2))
  live.emit('reset', 0)
  live.emit('text', 3, { text: 'A' })
  live.emit('text', 4, { text: 'B' })
  live.emit('text', 4, { text: 'B' }, 5)
  live.emit('complete', 5, { suggestions: ['Next?'] }, 6)
  await new Promise((resolve) => setTimeout(resolve, 0))
  expect(update).not.toHaveBeenCalled()
  gate.resolve(Response.json({ ...snapshot, revision: 3, answer: 'A' }))
  await vi.waitFor(() =>
    expect(update).toHaveBeenLastCalledWith(
      expect.objectContaining({
        answer: 'AB',
        state: 'complete',
        revision: 5,
        suggestions: ['Next?'],
      }),
    ),
  )
  expect(fetch.mock.calls.map(([url]) => url)).toEqual(['/questions/q/events', '/questions/q'])
  expect(lost).not.toHaveBeenCalled()
  detach()
})

it('reconnects across a broker reset and ignores an obsolete snapshot or disposed scope', async () => {
  const first = connection()
  const second = connection()
  const slow = delayedResponse()
  const fetch = vi
    .spyOn(window, 'fetch')
    .mockResolvedValueOnce(first.response)
    .mockReturnValueOnce(slow.promise)
    .mockResolvedValueOnce(second.response)
    .mockResolvedValueOnce(Response.json({ ...snapshot, revision: 3, answer: 'New' }))
  const update = vi.fn()
  const lost = vi.fn()
  const detach = followQuestion(work, 'q', update, lost)
  await vi.waitFor(() => expect(fetch).toHaveBeenCalledTimes(2))
  first.emit('reset', 0)
  first.emit('text', 3, { text: 'old' }, 99)
  first.end()
  await vi.waitFor(() => expect(update).toHaveBeenCalledTimes(1), { timeout: 3000 })
  expect(fetch.mock.calls[1][1]?.signal?.aborted).toBe(true)
  slow.resolve(Response.json({ ...snapshot, answer: 'late' }))
  second.emit('reset', 0)
  second.emit('text', 4, { text: ' book' }, 1)
  await vi.waitFor(() =>
    expect(update).toHaveBeenLastCalledWith(expect.objectContaining({ answer: 'New book' })),
  )
  detach()
  second.emit('text', 5, { text: 'invisible' }, 2)
  await new Promise((resolve) => setTimeout(resolve, 0))
  expect(update).toHaveBeenCalledTimes(2)
  expect(fetch).toHaveBeenCalledTimes(4)
  expect(lost).not.toHaveBeenCalled()
})

it('keeps only the current answer through a long stream', async () => {
  const live = connection()
  vi.spyOn(window, 'fetch')
    .mockResolvedValueOnce(live.response)
    .mockResolvedValueOnce(Response.json(snapshot))
  const streams = vi.spyOn(chaaya, 'createEventStream')
  let current: Answer | undefined
  const detach = followQuestion(
    work,
    'q',
    (answer) => {
      current = answer
    },
    () => {
      throw new Error('lost')
    },
  )
  await vi.waitFor(() => expect(current?.revision).toBe(2))
  for (let i = 3; i < 2003; i++) live.emit('text', i, { text: 'x' })
  live.emit('complete', 2003)
  await vi.waitFor(() => expect(current?.state).toBe('complete'))
  expect(current?.answer).toBe('x'.repeat(2000))
  expect(streams.mock.results[0].value.events).toEqual([])
  detach()
})

it('rejects a snapshot from another scope and drops delayed work after detach', async () => {
  const live = connection()
  const delayed = connection()
  const slow = delayedResponse()
  const fetch = vi
    .spyOn(window, 'fetch')
    .mockResolvedValueOnce(live.response)
    .mockResolvedValueOnce(
      Response.json({ ...snapshot, input: { ...snapshot.input, scope_revision: 1 } }),
    )
    .mockResolvedValueOnce(delayed.response)
    .mockReturnValueOnce(slow.promise)
  const update = vi.fn()
  const lost = vi.fn()
  followQuestion(work, 'q', update, lost)
  await vi.waitFor(() => expect(lost).toHaveBeenCalledOnce())
  const detach = followQuestion(work, 'q', update, lost)
  await vi.waitFor(() => expect(fetch).toHaveBeenCalledTimes(4))
  detach()
  slow.resolve(Response.json(snapshot))
  await new Promise((resolve) => setTimeout(resolve, 0))
  expect(update).not.toHaveBeenCalled()
  expect(lost).toHaveBeenCalledOnce()
})

it('retries an uncertain POST under the original key and links only verified quotes by keyboard', async () => {
  const user = userEvent.setup()
  const live = connection()
  const read = vi.fn()
  const fetch = vi
    .spyOn(window, 'fetch')
    .mockRejectedValueOnce(new TypeError('offline'))
    .mockResolvedValueOnce(Response.json({ id: 'q' }))
    .mockResolvedValueOnce(live.response)
    .mockResolvedValueOnce(Response.json(snapshot))
  const view = render(Questions, { work, chapter: 0, read })
  await user.type(screen.getByRole('textbox'), 'Where is Teo?{Enter}')
  await view.rerender({ chapter: 1 })
  await user.click(await screen.findByRole('button', { name: 'Retry' }))
  expect(fetch.mock.calls[0][1]?.body).toEqual(fetch.mock.calls[1][1]?.body)
  const keys = fetch.mock.calls
    .slice(0, 2)
    .map(([, options]) => new Headers(options?.headers).get('Idempotency-Key'))
  expect(keys[0]).toBeTruthy()
  expect(keys[1]).toBe(keys[0])
  live.emit('citations', 3, { citations: [{ status: 'pending' }] })
  expect(await screen.findByText('Checking quote…')).toBeTruthy()
  live.emit('text', 4, { text: 'Partial answer' })
  expect(await screen.findByText('Partial answer')).toBeTruthy()
  live.emit('citations', 5, { citations: [exact, { status: 'rejected', passage: exact.passage }] })
  live.emit('complete', 6)
  const button = await screen.findByRole('button', { name: /Verified · Chapter 2/ })
  expect(screen.getByText('Quote unverified').tagName).toBe('P')
  button.focus()
  await user.keyboard('{Enter}')
  expect(read).toHaveBeenCalledWith(1, expect.objectContaining({ range: exact.passage.original }))
})

it('stops the current generation and uses a fresh key for an explicit new attempt', async () => {
  const user = userEvent.setup()
  const live = connection()
  const fetch = vi
    .spyOn(window, 'fetch')
    .mockResolvedValueOnce(Response.json({ id: 'q' }))
    .mockResolvedValueOnce(live.response)
    .mockResolvedValueOnce(Response.json(snapshot))
    .mockResolvedValueOnce(new Response(null, { status: 204 }))
    .mockResolvedValueOnce(Response.json({ id: 'q' }))
    .mockResolvedValueOnce(connection().response)
    .mockResolvedValueOnce(Response.json({ ...snapshot, state: 'complete', answer: 'New answer' }))
  render(Questions, { work, chapter: 0, read: vi.fn() })
  await user.type(screen.getByRole('textbox'), 'Where?{Enter}')
  await user.click(await screen.findByRole('button', { name: 'Stop' }))
  expect(fetch.mock.calls[3][0]).toBe('/questions/q/stop')
  live.emit('failed', 3)
  expect(await screen.findByText('Stopped.')).toBeTruthy()
  await user.click(screen.getByRole('button', { name: 'Retry as new question' }))
  expect(await screen.findByText('New answer')).toBeTruthy()
  expect(fetch.mock.calls[4][1]?.headers).not.toEqual(fetch.mock.calls[0][1]?.headers)
})

it('uses a passcode supplied by the host app on the first submit, with no prompt', async () => {
  const user = userEvent.setup()
  const fetch = vi
    .spyOn(window, 'fetch')
    .mockResolvedValueOnce(Response.json({ id: 'q' }))
    .mockResolvedValueOnce(connection().response)
    .mockResolvedValueOnce(Response.json({ ...snapshot, state: 'complete', answer: 'Unlocked answer' }))
  render(Questions, { work, chapter: 0, read: vi.fn(), passcode: 'shared-secret' })
  await user.type(screen.getByRole('textbox'), 'Where?{Enter}')
  expect(await screen.findByText('Unlocked answer')).toBeTruthy()
  const headers = new Headers(fetch.mock.calls[0][1]?.headers)
  expect(headers.get('X-Passcode')).toBe('shared-secret')
  expect(screen.queryByLabelText('Reader passcode')).toBeNull()
})

it('retains the original submission when retrying after a phrase search', async () => {
  const user = userEvent.setup()
  const fetch = vi.spyOn(window, 'fetch')
    .mockRejectedValueOnce(new TypeError('lost response'))
    .mockResolvedValueOnce(Response.json({ status: 'rejected' }))
    .mockResolvedValueOnce(Response.json({ id: 'q' }))
    .mockResolvedValueOnce(connection().response)
    .mockResolvedValueOnce(Response.json({ ...snapshot, state: 'complete', answer: 'Recovered' }))
  render(Questions, { work, chapter: 0, read: vi.fn() })
  await user.type(screen.getByRole('textbox'), 'Where?{Enter}')
  await user.click(screen.getByRole('button', { name: 'Find phrase' }))
  await user.type(screen.getByRole('textbox'), 'River{Enter}')
  await user.click(await screen.findByRole('button', { name: 'Retry' }))
  expect(await screen.findByText('Recovered')).toBeTruthy()
  expect(fetch.mock.calls[2]).toEqual(fetch.mock.calls[0])
})

it('reconnects to an older question with GET and stops that question after a phrase search', async () => {
  const user = userEvent.setup()
  const live = connection()
  const fetch = vi.spyOn(window, 'fetch')
    .mockResolvedValueOnce(Response.json({ id: 'q' }))
    .mockResolvedValueOnce(connection().response)
    .mockResolvedValueOnce(new Response(null, { status: 503 }))
    .mockResolvedValueOnce(Response.json({ status: 'rejected' }))
    .mockResolvedValueOnce(live.response)
    .mockResolvedValueOnce(Response.json(snapshot))
    .mockResolvedValueOnce(new Response(null, { status: 204 }))
  render(Questions, { work, chapter: 0, read: vi.fn() })
  await user.type(screen.getByRole('textbox'), 'Where?{Enter}')
  await screen.findByRole('button', { name: 'Reconnect' })
  await user.click(screen.getByRole('button', { name: 'Find phrase' }))
  await user.type(screen.getByRole('textbox'), 'River{Enter}')
  await user.click(await screen.findByRole('button', { name: 'Reconnect' }))
  await vi.waitFor(() => expect(fetch).toHaveBeenCalledTimes(6))
  expect(fetch.mock.calls.slice(4).map(([url, init]) => [url, init?.method ?? 'GET'])).toEqual([
    ['/questions/q/events', 'GET'],
    ['/questions/q', 'GET'],
  ])
  await user.click(screen.getByRole('button', { name: 'Stop' }))
  expect(fetch.mock.calls[6][0]).toBe('/questions/q/stop')
  live.emit('failed', 3)
  expect(await screen.findByText('Stopped.')).toBeTruthy()
})

it('formats the Savant scope line for whole, single and limited scopes', () => {
  expect(savantScopeLine(0)).toBe('Savant read the whole book for this answer')
  expect(savantScopeLine(1)).toBe('Savant read chapter 1 for this answer')
  expect(savantScopeLine(12)).toBe('Savant read chapters 1 to 12 for this answer')
  expect(savantScopeLine(undefined)).toBe('')
})

it('says when a long text was read in parts and what is missing', () => {
  expect(savantScopeLine(0, { parts: 3 })).toBe('Savant read the whole book in 3 parts for this answer')
  expect(savantScopeLine(40, { parts: 2, missing: [] })).toBe(
    'Savant read chapters 1 to 40 in 2 parts for this answer',
  )
  const line = savantScopeLine(0, { parts: 3, missing: [{ from: 11, to: 20 }] })
  expect(line).toContain('chapters 11 to 20 could not be read')
  expect(line).not.toContain('whole book')
})

function mockLiveAsk(snapshotPayload: unknown) {
  const live = connection()
  vi.spyOn(window, 'fetch')
    .mockResolvedValueOnce(Response.json({ id: 'q' }))
    .mockResolvedValueOnce(live.response)
    .mockResolvedValueOnce(Response.json(snapshotPayload))
  return live
}

function completeSnapshot(w: typeof work) {
  return {
    id: 'q',
    revision: 2,
    state: 'complete',
    answer: 'An answer',
    input: { work_id: w.id, session_id: w.session, scope_revision: w.revision },
  }
}

it('states the submitted scope and freezes it when the limit later changes', async () => {
  const user = userEvent.setup()
  const submitted = {
    ...work,
    through: 12,
    chapters: Array.from({ length: 12 }, (_, i) => ({
      title: 'Chapter ' + (i + 1),
      ordinal: i + 1,
      start: 0,
      end: 100,
      uncertain: false,
    })),
  }
  mockLiveAsk(completeSnapshot(submitted))
  const view = render(Questions, { work: submitted, chapter: 0, read: vi.fn() })
  await user.type(screen.getByRole('textbox'), 'Where?{Enter}')
  expect(await screen.findByText('Savant read chapters 1 to 12 for this answer')).toBeTruthy()
  // The limit later widens to the whole book (new revision): the
  // answer line still reflects the scope sent for that answer.
  await view.rerender({
    work: { ...submitted, through: 0, revision: 4 },
    chapter: 0,
    read: vi.fn(),
  })
  expect(screen.getByText('Savant read chapters 1 to 12 for this answer')).toBeTruthy()
  expect(screen.queryByText('Savant read the whole book for this answer')).toBeNull()
})

it('renders no scope-line element at all for an invalid frozen through', async () => {
  const user = userEvent.setup()
  const invalid = { ...work, through: -1 }
  mockLiveAsk(completeSnapshot(invalid))
  render(Questions, { work: invalid, chapter: 0, read: vi.fn() })
  await user.type(screen.getByRole('textbox'), 'Where?{Enter}')
  expect(await screen.findByText('An answer')).toBeTruthy()
  expect(document.querySelector('.scope-line')).toBeNull()
})

it('shows the whole-book line once first text arrives, and not while pending or failed', async () => {
  const user = userEvent.setup()
  const whole = { ...work, through: 0 }
  const live = mockLiveAsk({ ...completeSnapshot(whole), state: 'running', answer: '' })
  render(Questions, { work: whole, chapter: 0, read: vi.fn() })
  await user.type(screen.getByRole('textbox'), 'Where?{Enter}')
  await screen.findByText('Checking the visible text…')
  expect(screen.queryByText(/Savant read/)).toBeNull()
  live.emit('text', 3, { text: 'Whole answer' })
  expect(await screen.findByText('Savant read the whole book for this answer')).toBeTruthy()
  live.emit('failed', 4)
  await screen.findByText('The answer could not be completed.')
  expect(screen.queryByText(/Savant read/)).toBeNull()
})

it('shows no Savant line on offline Find-phrase results', async () => {
  const user = userEvent.setup()
  vi.spyOn(window, 'fetch').mockResolvedValueOnce(
    Response.json({
      status: 'exact',
      passage: {
        chapter: 1,
        before: '',
        highlight: 'River runs deep',
        after: '',
        original: { Start: 0, End: 15 },
      },
    }),
  )
  render(Questions, { work, chapter: 0, read: vi.fn() })
  await user.click(screen.getByRole('button', { name: 'Find phrase' }))
  await user.type(screen.getByRole('textbox'), 'River runs deep{Enter}')
  expect((await screen.findByRole('blockquote')).textContent).toContain('River runs deep')
  expect(screen.queryByText(/Savant read/)).toBeNull()
})

it('lists several find matches with chapters, snippets and the beyond-limit count', async () => {
  const user = userEvent.setup()
  const read = vi.fn()
  vi.spyOn(window, 'fetch').mockResolvedValueOnce(
    Response.json({
      status: 'ambiguous',
      matches: [
        { chapter: 1, title: 'Arrival', snippet: 'Mina at the door', original: { Start: 3, End: 7 } },
        { chapter: 2, title: 'Crossing', snippet: 'Mina again', original: { Start: 20, End: 24 } },
      ],
      total: 3,
      beyond_count: 2,
    }),
  )
  render(Questions, { work, chapter: 0, read })
  await user.click(screen.getByRole('button', { name: 'Find phrase' }))
  await user.type(screen.getByRole('textbox'), 'Mina{Enter}')
  const list = await screen.findByRole('list', { name: 'Matching passages' })
  expect(within(list).getAllByRole('button')).toHaveLength(2)
  expect(screen.getByRole('status').textContent).toContain('3 matches found.')
  expect(screen.getByRole('status').textContent).toContain('2 more beyond your chapter limit.')
  expect(screen.getByText('2 more matches beyond your chapter limit')).toBeTruthy()
  await user.click(within(list).getByRole('button', { name: /Chapter 2/ }))
  expect(read).toHaveBeenCalledWith(1, {
    index: 1,
    paragraph: 'Mina again',
    range: { Start: 20, End: 24 },
  })
})

it('caps the listed matches and says how many of the total are shown', async () => {
  const user = userEvent.setup()
  const matches = Array.from({ length: 50 }, (_, i) => ({
    chapter: (i % 2) + 1,
    snippet: `Snippet ${i}`,
    original: { Start: i * 10, End: i * 10 + 4 },
  }))
  vi.spyOn(window, 'fetch').mockResolvedValueOnce(
    Response.json({ status: 'ambiguous', matches, total: 60 }),
  )
  render(Questions, { work, chapter: 0, read: vi.fn() })
  await user.click(screen.getByRole('button', { name: 'Find phrase' }))
  await user.type(screen.getByRole('textbox'), 'Mina{Enter}')
  expect(await screen.findByText('60 matches, showing the first 50.')).toBeTruthy()
  expect(screen.getByRole('status').textContent).toContain('60 matches found.')
})

it('counts matches beyond the reading limit without showing any of them', async () => {
  const user = userEvent.setup()
  vi.spyOn(window, 'fetch').mockResolvedValueOnce(
    Response.json({ status: 'rejected', beyond_count: 2 }),
  )
  render(Questions, { work, chapter: 0, read: vi.fn() })
  await user.click(screen.getByRole('button', { name: 'Find phrase' }))
  await user.type(screen.getByRole('textbox'), 'Mina{Enter}')
  expect(screen.getByRole('status').textContent).toContain(
    '2 more matches beyond your chapter limit.',
  )
  expect(screen.queryByRole('list', { name: 'Matching passages' })).toBeNull()
  expect(screen.queryByRole('blockquote')).toBeNull()
  expect(screen.queryByRole('alert')).toBeNull()
})

it.each(['complete', 'failed'])('clears a failed stop once the answer is %s', async (state) => {
  const user = userEvent.setup()
  const live = connection()
  vi.spyOn(window, 'fetch')
    .mockResolvedValueOnce(Response.json({ id: 'q' }))
    .mockResolvedValueOnce(live.response)
    .mockResolvedValueOnce(Response.json(snapshot))
    .mockResolvedValueOnce(new Response(null, { status: 503 }))
  render(Questions, { work, chapter: 0, read: vi.fn() })
  await user.type(screen.getByRole('textbox'), 'Where?{Enter}')
  await user.click(await screen.findByRole('button', { name: 'Stop' }))
  expect(await screen.findByRole('alert')).toBeTruthy()
  live.emit(state, 3)
  await screen.findByText(
    state === 'failed' ? 'The answer could not be completed.' : /Answer ready\./,
  )
  expect(screen.queryByRole('alert')).toBeNull()
  expect(screen.queryByRole('button', { name: 'Reconnect' })).toBeNull()
})

const limited = {
  ...work,
  chapters: [1, 2, 3].map((ordinal) => ({
    title: 'Chapter ' + ordinal,
    ordinal,
    start: 0,
    end: 100,
    uncertain: ordinal === 3,
  })),
}

it('turns the limit line into a control and refuses uncertain chapters', async () => {
  const user = userEvent.setup()
  const onLimitChange = vi.fn()
  const error = 'That chapter has an uncertain boundary and cannot be a limit.'
  const props = { work: limited, chapter: 0, read: vi.fn(), onLimitChange, limitError: error }
  const view = render(Questions, props)
  const select = screen.getByRole('combobox', { name: 'Savant reads through chapter' })
  expect([...select.querySelectorAll('option')].map((o) => o.value)).toEqual(['0', '1', '2'])
  fireEvent.change(select, { target: { value: '0' } })
  expect(onLimitChange).toHaveBeenLastCalledWith(0)
  // The host applies the change and passes back the updated work.
  await view.rerender({ ...props, work: { ...limited, through: 0 } })
  fireEvent.change(screen.getByRole('combobox', { name: 'Savant reads through chapter' }), {
    target: { value: '2' },
  })
  expect(onLimitChange).toHaveBeenLastCalledWith(2)
  expect((await screen.findByRole('alert')).textContent).toContain('uncertain boundary')
})

it('announces a finished answer with its citation count but never streams tokens', async () => {
  const user = userEvent.setup()
  const live = mockLiveAsk({ ...completeSnapshot(work), state: 'running', answer: '' })
  render(Questions, { work, chapter: 0, read: vi.fn() })
  await user.type(screen.getByRole('textbox'), 'Where?{Enter}')
  const status = screen.getByRole('status')
  expect(status.getAttribute('aria-live')).toBe('polite')
  expect(status.textContent).toContain('Checking the visible text…')
  live.emit('text', 3, { text: 'Streaming token' })
  expect(await screen.findByText('Streaming token')).toBeTruthy()
  // The token is visible, but the live region stays quiet until terminal.
  expect(status.textContent).toContain('Checking the visible text…')
  expect(status.textContent).not.toContain('Streaming token')
  live.emit('citations', 4, { citations: [exact, exact] })
  live.emit('complete', 5)
  await vi.waitFor(() => expect(status.textContent).toBe('Answer ready. 2 verified citations.'))
})

it('keeps a single live status region on a failed answer, carrying the new announcement', async () => {
  const user = userEvent.setup()
  const live = mockLiveAsk({ ...completeSnapshot(work), state: 'running', answer: '' })
  render(Questions, { work, chapter: 0, read: vi.fn() })
  await user.type(screen.getByRole('textbox'), 'Where?{Enter}')
  live.emit('failed', 3)
  // Wait for the terminal render, not just the first (busy) status node.
  expect(await screen.findByText('The answer could not be completed.')).toBeTruthy()
  const statuses = screen.getAllByRole('status')
  expect(statuses).toHaveLength(1)
  expect(statuses[0].textContent).toBe('Answer could not be completed.')
})

it('keeps a single live status region on a stopped answer, carrying the new announcement', async () => {
  const user = userEvent.setup()
  const live = connection()
  vi.spyOn(window, 'fetch')
    .mockResolvedValueOnce(Response.json({ id: 'q' }))
    .mockResolvedValueOnce(live.response)
    .mockResolvedValueOnce(Response.json(snapshot))
    .mockResolvedValueOnce(new Response(null, { status: 204 }))
  render(Questions, { work, chapter: 0, read: vi.fn() })
  await user.type(screen.getByRole('textbox'), 'Where?{Enter}')
  await user.click(await screen.findByRole('button', { name: 'Stop' }))
  live.emit('failed', 3)
  expect(await screen.findByText('Stopped.')).toBeTruthy()
  const statuses = screen.getAllByRole('status')
  expect(statuses).toHaveLength(1)
  expect(statuses[0].textContent).toBe('Answer stopped.')

  // The visible outcome remains in the history, just not as a live region.
  expect(screen.getByText('Stopped.').getAttribute('role')).toBeNull()
})

it('announces a short ready message when an answer has no verified citations', async () => {
  const user = userEvent.setup()
  mockLiveAsk(completeSnapshot(work))
  render(Questions, { work, chapter: 0, read: vi.fn() })
  await user.type(screen.getByRole('textbox'), 'Where?{Enter}')
  await vi.waitFor(() => expect(screen.getByRole('status').textContent).toBe('Answer ready.'))
})

it('aborts an in-flight question and shows none of its answer after a limit remount', async () => {
  const user = userEvent.setup()
  let resolve!: (response: Response) => void
  const pending = new Promise<Response>((complete) => {
    resolve = complete
  })
  const fetch = vi.spyOn(window, 'fetch').mockReturnValueOnce(pending)
  const view = render(Questions, {
    work,
    chapter: 0,
    read: vi.fn(),
    onLimitChange: vi.fn(),
  })
  await user.type(screen.getByRole('textbox'), 'Where is Teo?{Enter}')
  await vi.waitFor(() => expect(fetch).toHaveBeenCalledTimes(1))
  // The host bumps the scope revision on the limit POST; the keyed
  // block destroys this component before the late POST can resolve.
  view.unmount()
  render(Questions, {
    work: { ...work, revision: work.revision + 1, through: 1 },
    chapter: 0,
    read: vi.fn(),
    onLimitChange: vi.fn(),
  })
  resolve(Response.json({ id: 'q' }))
  await new Promise((done) => setTimeout(done, 0))
  expect(fetch.mock.calls[0][1]?.signal?.aborted).toBe(true)
  expect(screen.queryByText('Where is Teo?')).toBeNull()
  expect(fetch).toHaveBeenCalledTimes(1)
})

it('follows a reading in parts and names the chapters that failed', async () => {
  const live = connection()
  vi.spyOn(window, 'fetch')
    .mockResolvedValueOnce(live.response)
    .mockResolvedValueOnce(Response.json(snapshot))
  const update = vi.fn()
  const lost = vi.fn()
  followQuestion(work, 'q', update, lost)
  await vi.waitFor(() => expect(update).toHaveBeenCalledTimes(1))
  const reading = { parts: 3, missing: [{ from: 2, to: 2 }] }
  live.emit('reading', 3, { reading: { parts: 3 } })
  live.emit('reading', 4, { reading })
  live.emit('text', 5, { text: 'A' })
  live.emit('complete', 6)
  await vi.waitFor(() => expect(update.mock.lastCall?.[0].state).toBe('complete'))
  expect(update.mock.lastCall?.[0]).toMatchObject({ answer: 'A', reading })
  expect(lost).not.toHaveBeenCalled()
})

it('keeps the unread chapters when the whole answer fails', async () => {
  const live = connection()
  vi.spyOn(window, 'fetch')
    .mockResolvedValueOnce(live.response)
    .mockResolvedValueOnce(Response.json(snapshot))
  const update = vi.fn()
  followQuestion(work, 'q', update, vi.fn())
  await vi.waitFor(() => expect(update).toHaveBeenCalledTimes(1))
  const reading = { parts: 2, missing: [{ from: 1, to: 2 }] }
  live.emit('reading', 3, { reading })
  live.emit('failed', 4)
  await vi.waitFor(() => expect(update.mock.lastCall?.[0].state).toBe('failed'))
  expect(update.mock.lastCall?.[0].reading).toEqual(reading)
})

it('ticks the elapsed wait outside the live region and drops it when done', async () => {
  vi.useFakeTimers()
  try {
    const live = connection()
    vi.spyOn(window, 'fetch')
      .mockResolvedValueOnce(Response.json({ id: 'q' }))
      .mockResolvedValueOnce(live.response)
      .mockResolvedValueOnce(Response.json(snapshot))
    render(Questions, {
      work: { ...work, through: 0, estimated_tokens: 3_600_000 },
      chapter: 0,
      read: vi.fn(),
    })
    const textbox = screen.getByRole('textbox')
    await fireEvent.input(textbox, { target: { value: 'Where?' } })
    await fireEvent.submit(textbox.closest('form')!)
    expect(await screen.findByText('0:00')).toBeTruthy()
    await vi.advanceTimersByTimeAsync(65_000)
    const clock = screen.getByText('1:05')
    expect(clock.getAttribute('aria-hidden')).toBe('true')
    // The status region carries the stable estimate once, never the clock.
    const status = screen.getByRole('status')
    expect(status.textContent).toContain(
      'Savant is reading ~3.6M tokens. This usually takes 2–3 minutes.',
    )
    expect(status.textContent).not.toContain('1:05')
    live.emit('complete', 3)
    await vi.advanceTimersByTimeAsync(1)
    expect(screen.queryByText('1:05')).toBeNull()
  } finally {
    vi.useRealTimers()
  }
})

it('suggests Find phrase during a long question and searches beside it', async () => {
  const user = userEvent.setup()
  const live = connection()
  const fetch = vi
    .spyOn(window, 'fetch')
    .mockResolvedValueOnce(Response.json({ id: 'q' }))
    .mockResolvedValueOnce(live.response)
    .mockResolvedValueOnce(Response.json(snapshot))
    .mockResolvedValueOnce(
      Response.json({
        status: 'exact',
        passage: {
          chapter: 1,
          before: '',
          highlight: 'River runs deep',
          after: '',
          original: { Start: 0, End: 15 },
        },
      }),
    )
  render(Questions, {
    work: { ...work, through: 0, estimated_tokens: 3_600_000 },
    chapter: 0,
    read: vi.fn(),
  })
  await user.type(screen.getByRole('textbox'), 'Where?{Enter}')
  await user.click(await screen.findByRole('button', { name: 'Find phrase in the visible text' }))
  const textbox = screen.getByRole('textbox')
  expect(document.activeElement).toBe(textbox)
  expect(textbox.getAttribute('placeholder')).toBe('Find an exact phrase…')
  await user.type(textbox, 'River runs deep{Enter}')
  expect((await screen.findByRole('blockquote')).textContent).toContain('River runs deep')
  expect(fetch.mock.calls[3][0]).toContain('/find?revision=3')
  live.emit('complete', 3)
})

it('keeps the Find phrase hint off a short book', async () => {
  const user = userEvent.setup()
  mockLiveAsk({ ...completeSnapshot(work), state: 'running', answer: '' })
  render(Questions, { work, chapter: 0, read: vi.fn() })
  await user.type(screen.getByRole('textbox'), 'Where?{Enter}')
  await screen.findByText('Checking the visible text…')
  expect(
    screen.queryByRole('button', { name: 'Find phrase in the visible text' }),
  ).toBeNull()
})

it('shows reasoning progress by count only, outside the live region', async () => {
  const user = userEvent.setup()
  const live = mockLiveAsk({ ...completeSnapshot(work), state: 'running', answer: '' })
  render(Questions, { work, chapter: 0, read: vi.fn() })
  await user.type(screen.getByRole('textbox'), 'Where?{Enter}')
  await screen.findByText('Checking the visible text…')
  live.emit('reasoning', 3, { text: 'pondering the question' })
  const detail = await screen.findByText(/Reasoning · 22 characters/)
  expect(detail.getAttribute('role')).toBeNull()
  const status = screen.getByRole('status')
  expect(status.textContent).not.toContain('Reasoning')
  expect(status.textContent).not.toContain('pondering')
  live.emit('reasoning', 4, { text: ' again' })
  expect(await screen.findByText(/Reasoning · 28 characters/)).toBeTruthy()
  live.emit('complete', 5)
})
