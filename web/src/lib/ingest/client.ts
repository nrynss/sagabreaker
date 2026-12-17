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
  /**
   * The server's token estimate for the whole book, script aware (index/open).
   * An estimate, not a count. Absent from older servers; fall back to bytes.
   */
  estimated_tokens?: number
  chapters: { ordinal: number; title: string; start: number; end: number; uncertain: boolean }[]
}

/** One public-library shelf row (`GET /works/public`, T9.3). */
export interface PublicWork {
  id: string
  title: string
  size_bytes: number
  chapter_count: number
  /** Savant's own token count for the edition, when it has been measured. */
  measured_tokens?: number
}

/** Savant's context size the upload estimates are percentages of. */
export const SAVANT_CONTEXT_TOKENS = 4_000_000
/** Token estimate at/above which uploads get the oversize warning. */
export const OVERSIZE_TOKEN_ESTIMATE = 3_900_000

/** Reader-facing text when a book does not fit Savant's window (mirrors savant.ReaderMessage). */
export const TOO_LONG_MESSAGE =
  'The request was refused as too large. This book may be too long to read in one go: Savant reads up to about 4 million tokens at once, and the text, the question and the reply have to fit. Nothing was cut.'

const numberFormat = new Intl.NumberFormat('en-US')

/** Whole-number rendering for byte/token counts in estimate copy. */
export function formatCount(n: number): string {
  return numberFormat.format(Math.round(n))
}

// Realistic token estimate with a deliberate margin, mirroring
// internal/savant/tokens.go (pinned by testdata/tokens/estimate_cases.json).
// Live Savant counts for English prose were 3.66 (Alice), 3.82 (Dracula) and
// 4.14 (Frankenstein) bytes per token, so Latin-script text is counted at
// 3.0 bytes per token, about 22% more tokens than the worst measurement.
// Text outside Latin script has no measurement and tokenizers spend far more
// tokens per byte on it, so it is counted at 1 byte per token. So are ASCII
// digits, which a tokenizer splits into very short pieces. Remaining limit:
// other dense ASCII such as base64 or hex can also approach one token per byte
// and is still counted at 3 bytes per token; it is not detected.
export const LATIN_BYTES_PER_TOKEN = 3
export const OTHER_BYTES_PER_TOKEN = 1

/** Basic Latin to Latin Extended-B, Latin Extended Additional, general punctuation; not ASCII digits. */
function isLatin(cp: number): boolean {
  if (cp >= 0x30 && cp <= 0x39) return false
  return cp <= 0x24f || (cp >= 0x1e00 && cp <= 0x1eff) || (cp >= 0x2000 && cp <= 0x206f)
}

/** Split the UTF-8 length of `text` into Latin-script bytes and other bytes (non-Latin script and ASCII digits). */
export function scriptBytes(text: string): { latin: number; other: number } {
  let latin = 0
  let other = 0
  for (const ch of text) {
    const cp = ch.codePointAt(0)!
    const n = cp < 0x80 ? 1 : cp < 0x800 ? 2 : cp < 0x10000 ? 3 : 4
    if (isLatin(cp)) latin += n
    else other += n
  }
  return { latin, other }
}

/**
 * Estimated tokens for `bytes` of text, of which `otherBytes` are known to be
 * outside Latin script. With only a byte count (the library shelf) the text is
 * assumed to be Latin script. This is an estimate, not a measurement.
 */
export function estimateTokens(bytes: number, otherBytes = 0): number {
  const other = Math.min(Math.max(0, Math.round(otherBytes)), Math.max(0, Math.round(bytes)))
  const latin = Math.max(0, Math.round(bytes)) - other
  return Math.ceil(latin / LATIN_BYTES_PER_TOKEN) + Math.ceil(other / OTHER_BYTES_PER_TOKEN)
}

/** Estimated percentage of Savant's 4M-token context. */
export function tokenContextPercent(bytes: number, otherBytes = 0): number {
  return (estimateTokens(bytes, otherBytes) / SAVANT_CONTEXT_TOKENS) * 100
}

/**
 * Compact percent-of-4M for estimate copy, shared by the upload
 * estimate, post-import status line and library shelf: below 0.1%
 * renders `<0.1%`, under 10% one decimal (`1.5%`, `9.96 → 10.0%`),
 * at/above 10% an integer (`65%`, `130%`).
 */
export function formatTokenPercent(bytes: number, otherBytes = 0): string {
  return formatTokensPercent(estimateTokens(bytes, otherBytes))
}

/** The same percent-of-4M copy, from a token estimate (e.g. the server's `estimated_tokens`). */
export function formatTokensPercent(tokens: number): string {
  const pct = (tokens / SAVANT_CONTEXT_TOKENS) * 100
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
/** One entry of a multi-match find result. */
export interface FindMatch {
  chapter: number
  title?: string
  snippet: string
  original: { Start: number; End: number }
}
export interface FindResult {
  /** A single match: open it exactly as before. */
  match?: Match
  /** Several matches, in book order and capped by the server. */
  matches: FindMatch[]
  /** Matches within the reading limit; can exceed matches.length at the cap. */
  total: number
  /** Matches after the reading limit. Counted only, never shown. */
  beyond: number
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
    if (picked.size > 50 * 1024 * 1024) throw new Error('Choose a file of 50 MB or less.')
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

export async function find(work: Work, quote: string, signal: AbortSignal): Promise<FindResult> {
  const result = await request<{
    status: string
    passage?: Segments & { chapter: number; original: Match['range'] }
    matches?: FindMatch[]
    total?: number
    beyond_count?: number
  }>(session(work) + '/find?revision=' + work.revision, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ quote }),
    signal,
  })
  const beyond = result.beyond_count ?? 0
  const p = result.passage
  if (p) {
    return {
      match: { index: p.chapter - 1, paragraph: p.before + p.highlight + p.after, range: p.original },
      matches: [],
      total: 1,
      beyond,
    }
  }
  const matches = result.matches ?? []
  // A list of one is still a single match: keep the direct jump.
  if (matches.length === 1) {
    const only = matches[0]
    return {
      match: { index: only.chapter - 1, paragraph: only.snippet, range: only.original },
      matches: [],
      total: result.total ?? 1,
      beyond,
    }
  }
  // Older servers answered an ambiguous phrase with no list at all.
  if (result.status === 'ambiguous' && matches.length === 0)
    throw new Error('More than one match. Try a longer phrase.')
  return { matches, total: result.total ?? matches.length, beyond }
}
