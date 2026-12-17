import { createEventStream } from '@nrynss/chaaya/sse'
import type { Match, Work } from '../ingest/client'

export interface Citation {
  status: 'pending' | 'exact' | 'ambiguous' | 'rejected'
  passage?: { chapter: number; original: NonNullable<Match['range']>; highlight: string }
}

export interface Answer {
  revision: number
  state: 'queued' | 'running' | 'complete' | 'failed'
  answer: string
  citations?: Citation[]
  suggestions?: string[]
  /** On a failed answer: "too_long" when the request was refused as too large (usually the book is too long). */
  reason?: string
  /** Set when the text was too long for one call and was read in parts. */
  reading?: Reading
  /**
   * Characters of opaque reasoning seen so far. Only the count is kept:
   * reasoning text is never stored, shown or announced. Absent unless the
   * server forwards reasoning deltas (it does not today).
   */
  reasoning?: number
}

/** `missing` lists the chapters of parts that could not be read (inclusive, whole-book numbers). */
export interface Reading {
  parts: number
  missing?: { from: number; to: number }[]
}

interface Snapshot extends Answer {
  id: string
  input: { work_id: string; session_id: string; scope_revision: number }
}

/**
 * Scope line for a live answer: what Savant was actually sent for
 * that answer. `through` is the frozen submission-time limit
 * (0 = whole work), never the reader's current limit.
 */
export function savantScopeLine(through: number | undefined, reading?: Reading): string {
  if (through === undefined || !Number.isSafeInteger(through) || through < 0) return ''
  const what = through === 0 ? 'the whole book' : chapterRange(1, through)
  if (!reading) return `Savant read ${what} for this answer`
  const missing = reading.missing ?? []
  if (!missing.length) return `Savant read ${what} in ${reading.parts} parts for this answer`
  return `Savant read this in ${reading.parts} parts, but ${missingChapters(missing)} could not be read. This answer does not cover ${missing.length === 1 && missing[0].from === missing[0].to ? 'it' : 'them'}. Ask again to retry only what is missing.`
}

export function chapterRange(from: number, to: number): string {
  return from === to ? `chapter ${from}` : `chapters ${from} to ${to}`
}

export function missingChapters(missing: { from: number; to: number }[]): string {
  return missing.map((m) => chapterRange(m.from, m.to)).join(' and ')
}

interface Delta {
  revision: number
  kind: 'running' | 'reading' | 'reasoning' | 'text' | 'citations' | 'complete' | 'failed'
  text?: string
  citations?: Citation[]
  suggestions?: string[]
  reason?: string
  reading?: Reading
}

export function submission(work: Work, chapter: number, question: string) {
  return {
    key: Array.from(crypto.getRandomValues(new Uint8Array(16)), (byte) =>
      byte.toString(16).padStart(2, '0'),
    ).join(''),
    url: '/works/' + encodeURIComponent(work.id) + '/questions',
    body: JSON.stringify({
      session_id: work.session,
      scope_revision: work.revision,
      question,
      chapter: chapter + 1,
    }),
  }
}

export class QuestionError extends Error {
  constructor(
    message: string,
    readonly status: number,
  ) {
    super(message)
  }
}

export async function createQuestion(
  request: ReturnType<typeof submission>,
  signal: AbortSignal,
  passcode: string,
): Promise<string> {
  const response = await fetch(request.url, {
    method: 'POST',
    headers: {
      'Content-Type': 'application/json',
      'Idempotency-Key': request.key,
      ...(passcode ? { 'X-Passcode': passcode } : {}),
    },
    body: request.body,
    signal,
  })
  const data = await response.json()
  if (!response.ok)
    throw new QuestionError(data.error?.message ?? 'Question unavailable.', response.status)
  if (typeof data.id !== 'string' || !data.id) throw new Error('Missing question ID')
  return data.id
}

const endpoint = (id: string) => '/questions/' + encodeURIComponent(id)

export async function stopQuestion(id: string, signal: AbortSignal) {
  const response = await fetch(endpoint(id) + '/stop', { method: 'POST', signal })
  if (!response.ok) throw new QuestionError('Could not confirm stop.', response.status)
}

function apply(current: Answer, delta: Delta): Answer {
  if (delta.revision <= current.revision) return current
  if (delta.revision !== current.revision + 1) throw new Error('Missing revision')
  const next = { ...current, revision: delta.revision }
  switch (delta.kind) {
    case 'running':
      return { ...next, state: 'running' }
    case 'reading':
      return { ...next, reading: delta.reading }
    case 'reasoning':
      // Opaque reasoning is counted and dropped, never kept as text.
      return { ...next, reasoning: (current.reasoning ?? 0) + (delta.text?.length ?? 0) }
    case 'text':
      return { ...next, answer: current.answer + delta.text }
    case 'citations':
      return { ...next, citations: delta.citations }
    case 'complete':
      return { ...next, state: 'complete', suggestions: delta.suggestions }
    case 'failed':
      return { revision: delta.revision, state: 'failed', answer: '', reason: delta.reason, reading: current.reading }
  }
}

// An open SSE subscription and its single snapshot form one generation.
// Chaaya owns the transport cursor. Only durable revisions advance the answer.
export function followQuestion(
  work: Work,
  id: string,
  update: (answer: Answer) => void,
  lost: () => void,
) {
  const url = endpoint(id)
  let loading: AbortController | undefined
  let buffered: Delta[] = []
  let current: Answer | undefined
  let closed = false

  function close() {
    if (closed) return
    closed = true
    loading?.abort()
    buffered = []
    unsubscribe()
    stream.close()
  }

  function fail() {
    if (closed) return
    close()
    lost()
  }

  function install(answer: Answer) {
    current = answer
    update(answer)
    if (answer.state === 'complete' || answer.state === 'failed') close()
  }

  const stream = createEventStream(url + '/events', {
    maxEvents: 0,
    events: ['reset', 'running', 'reading', 'reasoning', 'text', 'citations', 'complete', 'failed'],
    terminal: ['complete', 'failed'],
    requestInit: { cache: 'no-store' },
    async catchUp() {
      if (closed) return
      loading?.abort()
      const controller = new AbortController()
      loading = controller
      buffered = []
      try {
        const response = await fetch(url, { cache: 'no-store', signal: controller.signal })
        if (!response.ok) throw new Error('Snapshot unavailable')
        const snapshot: Snapshot = await response.json()
        if (controller.signal.aborted) return
        const input = snapshot.input
        if (
          snapshot.id !== id ||
          input.work_id !== work.id ||
          input.session_id !== work.session ||
          input.scope_revision !== work.revision ||
          !Number.isSafeInteger(snapshot.revision) ||
          snapshot.revision < (current?.revision ?? 1)
        )
          throw new Error('Snapshot outside this reading session')
        const answer = buffered.reduce<Answer>(apply, snapshot)
        loading = undefined
        buffered = []
        install(answer)
      } catch {
        if (!controller.signal.aborted) fail()
      }
    },
    onFrame(frame) {
      if (closed || frame.name === 'reset') return
      try {
        const delta: Delta = JSON.parse(frame.data)
        if (delta.kind !== frame.name || !Number.isSafeInteger(delta.revision))
          throw new Error('Invalid update')
        if (loading) buffered.push(delta)
        else if (current && delta.revision > current.revision) install(apply(current, delta))
      } catch {
        fail()
      }
    },
  })
  const unsubscribe = stream.subscribe(() => {
    if (stream.connection === 'failed') fail()
    if (stream.connection === 'paused' || stream.connection === 'reconnecting') {
      loading?.abort()
      buffered = []
    }
  })
  stream.attach()
  return close
}
