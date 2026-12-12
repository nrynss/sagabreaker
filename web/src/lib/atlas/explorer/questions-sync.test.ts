import { cleanup, render, screen } from '@testing-library/svelte'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'
import Questions from '../../reader/Questions.svelte'
import { createExplorerStore } from './store.svelte'
import { resolveMentionsLocal, visibleCastCharacters } from './api'
import { fixtureExplorerData } from './fixtures'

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
  passage: { chapter: 1, original: { Start: 5, End: 21 }, highlight: 'A verified quote' },
}

function connection() {
  let send!: (value: string) => void
  const response = new Response(
    new ReadableStream({
      start(controller) {
        send = (value) => controller.enqueue(new TextEncoder().encode(value))
      },
    }),
    { headers: { 'Content-Type': 'text/event-stream' } },
  )
  return {
    response,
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

it('answer mentions select in the shared store and verified citations highlight it', async () => {
  const user = userEvent.setup()
  const live = connection()
  vi.spyOn(window, 'fetch')
    .mockResolvedValueOnce(Response.json({ id: 'q' }))
    .mockResolvedValueOnce(live.response)
    .mockResolvedValueOnce(Response.json(snapshot))
  const store = createExplorerStore('whole')
  const read = vi.fn()
  const cast = visibleCastCharacters(fixtureExplorerData('whole'))
  render(Questions, {
    work,
    chapter: 0,
    read,
    explorer: store,
    resolveMentions: (text: string) => resolveMentionsLocal(text, cast),
  })
  await user.type(screen.getByRole('textbox'), 'Who met whom?{Enter}')
  live.emit('text', 3, { text: 'Mina met the Captain and Wren smiled.' })
  live.emit('citations', 4, { citations: [exact] })
  live.emit('complete', 5, { suggestions: ['Ask about the token?'] })

  // Resolved mentions are buttons; the ambiguous Captain is inert.
  const mina = await screen.findByRole('button', { name: 'Select Mina from the answer' })
  expect(screen.getByText('Captain')).toBeTruthy()
  expect(screen.queryByRole('button', { name: /Captain/ })).toBeNull()
  await user.click(mina)
  expect(store.selectedCharacterId).toBe('mina')
  expect(store.suggestions).toEqual(['Ask about the token?'])

  const citation = screen.getByRole('button', { name: /Verified · Chapter 1/ })
  await user.click(citation)
  expect(read).toHaveBeenCalledWith(0, expect.objectContaining({ range: exact.passage.original }))
  expect(store.highlightedPassage).toMatchObject({ chapter: 1, quote: 'A verified quote' })
  expect(store.chapter).toBe(1)
})
