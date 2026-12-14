export interface Work {
  id: string
  title: string
  session: string
  revision: number
  through: number
  ready: boolean
  /** True for a public edition (server-echoed on index/open, T9.5). */
  public?: boolean
  /** Stored source size in bytes (server-echoed on index/open). */
  size_bytes?: number
  chapters: { ordinal: number; title: string; start: number; end: number; uncertain: boolean }[]
}

/** One public-library shelf row (`GET /works/public`, T9.3). */
export interface PublicWork {
  id: string
  title: string
  size_bytes: number
  chapter_count: number
}

/** Savant's context size the upload estimates are percentages of. */
export const SAVANT_CONTEXT_TOKENS = 4_000_000
/** Token estimate at/above which uploads get the oversize warning. */
export const OVERSIZE_TOKEN_ESTIMATE = 3_900_000

const numberFormat = new Intl.NumberFormat('en-US')

/** Whole-number rendering for byte/token counts in estimate copy. */
export function formatCount(n: number): string {
  return numberFormat.format(Math.round(n))
}

/** Upper-bound token estimate for a byte count: 1 token ≈ 1 byte. */
export function estimateTokens(bytes: number): number {
  return Math.max(0, Math.round(bytes))
}

/** Percentage of Savant's 4M-token context a byte estimate implies. */
export function tokenContextPercent(bytes: number): number {
  return (bytes / SAVANT_CONTEXT_TOKENS) * 100
}

/**
 * Compact percent-of-4M for estimate copy, shared by the upload
 * estimate, post-import status line and library shelf: below 0.1%
 * renders `<0.1%`, under 10% one decimal (`1.5%`, `9.96 → 10.0%`),
 * at/above 10% an integer (`65%`, `130%`).
 */
export function formatTokenPercent(bytes: number): string {
  const pct = tokenContextPercent(bytes)
  if (pct < 0.1) return '<0.1%'
  if (pct < 10) return `${pct.toFixed(1)}%`
  return `${Math.round(pct)}%`
}
export interface Segments {
  before: string
  highlight: string
  after: string
}
export interface Match {
  index: number
  paragraph: string
  range?: { Start: number; End: number }
}

export type PublishFetch = (input: string, init?: RequestInit) => Promise<Response>

async function request<T>(
  url: string,
  options: RequestInit,
  fetchFn?: PublishFetch,
): Promise<T> {
  const doFetch: PublishFetch = fetchFn ?? ((input, init) => fetch(input, init))
  const response = await doFetch(url, { ...options, cache: 'no-store' })
  if (!response.headers.get('content-type')?.includes('application/json')) {
    throw new Error('Start the Sagabreaker service to open your own book.')
  }
  const data = await response.json()
  if (!response.ok) throw new Error(data.error?.message ?? 'The library is unavailable.')
  return data
}

export type ImportSource = { file: File } | { text: string; title: string } | { id: string }
export function openWork(source: ImportSource, through: number, signal: AbortSignal) {
  let path = '/works'
  let body: BodyInit | undefined
  if ('id' in source) {
    path += '/' + encodeURIComponent(source.id.trim()) + '/open'
  } else {
    const picked =
      'file' in source
        ? source.file
        : new File([source.text], (source.title.trim() || 'Untitled') + '.txt', { type: 'text/plain' })
    if (!picked.size) throw new Error('Choose a file with some text.')
    if (picked.size > 5 * 1024 * 1024) throw new Error('Choose a file of 5 MiB or less.')
    const lowerName = picked.name.toLowerCase()
    const isEPUB = lowerName.endsWith('.epub')
    if (!isEPUB && !lowerName.endsWith('.txt')) throw new Error('Choose a UTF-8 .txt or .epub file.')
    // Browsers label .epub files inconsistently; the API expects an
    // epub (or octet-stream) multipart part, so normalize the type.
    const file = isEPUB
      ? new File([picked], picked.name, { type: 'application/epub+zip' })
      : picked
    body = new FormData()
    body.set('file', file)
  }
  return request<Work>(path + '?through=' + through, { method: 'POST', body, signal })
}

/** Public library shelf (T9.3): live public editions, title-ordered. */
export async function fetchPublicWorks(
  signal?: AbortSignal,
  fetchFn?: PublishFetch,
): Promise<PublicWork[]> {
  const data = await request<{ works?: PublicWork[] }>(
    '/works/public',
    { method: 'GET', headers: { Accept: 'application/json' }, signal },
    fetchFn,
  )
  return Array.isArray(data.works) ? data.works : []
}

function session(work: Work) {
  return '/works/' + work.id + '/sessions/' + work.session
}

/**
 * Change the single reading limit (0 = whole book, N = through chapter N)
 * for this session. The response is the same session index as open: a new
 * scope revision and through value, with the scoped chapter list. The
 * server rejects an uncertain boundary or a stale revision; callers must
 * keep the returned work so subsequent questions carry its revision.
 */
export async function changeLimit(work: Work, through: number, signal?: AbortSignal): Promise<Work> {
  const response = await fetch(session(work) + '/limit', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ revision: work.revision, through }),
    signal,
  })
  const data = await response.json()
  if (!response.ok) {
    if (response.status === 409)
      throw new Error('The reading limit changed elsewhere. Reopen the book to continue.')
    throw new Error(data.error?.message ?? 'Check the chapter limit and try again.')
  }
  if (!data || !Number.isSafeInteger(data.revision) || !Number.isSafeInteger(data.through)) {
    throw new Error('Limit update unavailable.')
  }
  return data as Work
}

export function readChapter(work: Work, index: number, signal: AbortSignal, range?: Match['range']) {
  const url = session(work) + '/source?revision=' + work.revision + '&chapter=' + (index + 1)
  return request<Segments>(url + (range ? '&start=' + range.Start + '&end=' + range.End : ''), {
    signal,
  })
}

export interface PublishReceipt {
  public: boolean
  already: boolean
  work_id: string
}

/**
 * Publish one of the signed-in operator's own uploads (T9.2).
 * Every refusal is the server's shared generic 404, surfaced here
 * as that same message — the client never learns whether the caller
 * was a non-operator, the work was foreign, or it did not exist.
 */
export async function publishWork(workId: string, fetchFn?: PublishFetch): Promise<PublishReceipt> {
  const receipt = await request<PublishReceipt>(
    '/works/' + encodeURIComponent(workId) + '/publish',
    { method: 'POST', headers: { Accept: 'application/json' } },
    fetchFn,
  )
  if (!receipt || receipt.public !== true || typeof receipt.already !== 'boolean') {
    throw new Error('Publish unavailable.')
  }
  return receipt
}

export async function find(work: Work, quote: string, signal: AbortSignal): Promise<Match | undefined> {
  const result = await request<{
    status: string
    passage?: Segments & { chapter: number; original: Match['range'] }
  }>(session(work) + '/find?revision=' + work.revision, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ quote }),
    signal,
  })
  if (result.status === 'ambiguous') throw new Error('More than one match. Try a longer phrase.')
  const p = result.passage
  if (p) return { index: p.chapter - 1, paragraph: p.before + p.highlight + p.after, range: p.original }
}
