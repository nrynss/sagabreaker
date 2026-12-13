import type { Match, Work } from '../ingest/client'
import { AtlasApiError, apiErrorCode, type FetchLike } from '../atlas/storyline/api'

/**
 * Typed client for the T5.3 recap routes
 * (`GET|POST /works/{work}/sessions/{session}/recap`). Scope is
 * never sent: the server derives the limit from the reading session
 * and rejects any `through` field, so a restricted client can only
 * ever receive the restricted recap — URLs carry encoded IDs only
 * (work, session, analysis), never names or chapter limits.
 *
 * GET serves the stored recap at the current session limit (404 =
 * none generated for this scope yet, an empty state, not a failure).
 * POST is the only paid call and must be invoked from an explicit
 * user action (the panel's Generate button); its replay is served
 * from the durable stage row with no provider call.
 */

export interface RecapPassage {
  id?: string
  chapter: number
  original: NonNullable<Match['range']>
  normalized: NonNullable<Match['range']>
  before: string
  highlight: string
  after: string
}

export interface RecapStatement {
  text: string
  chapter: number
  quote: string
  character_ids: string[]
  thread_ids: string[]
  beat_ids: string[]
  evidence_id?: string
  passage?: RecapPassage
}

export type RecapMode = 'chapter' | 'entire_work'

export interface Recap {
  mode: RecapMode
  through_chapter: number
  through_resolved_chapter: number
  last_saved_chapter: number
  work_id?: string
  analysis_id?: string
  session_id?: string
  scope_revision?: number
  recent_events: RecapStatement[]
  last_appearances: RecapStatement[]
  open_threads: RecapStatement[]
  suggestions: string[]
  provenance: Record<string, string>
}

/**
 * Read a host-supplied `analysis_id` from a URL search string, read
 * once at app startup. Empty when the host supplied none — panels
 * then use fixture/demo data instead of the real recap API.
 */
export function recapAnalysisIdFromSearch(search: string): string {
  try {
    return new URLSearchParams(search).get('analysis_id') ?? ''
  } catch {
    return ''
  }
}

export function recapBase(work: Pick<Work, 'id' | 'session'>): string {
  return (
    '/works/' + encodeURIComponent(work.id) + '/sessions/' + encodeURIComponent(work.session) + '/recap'
  )
}

async function getJson<T>(
  url: string,
  signal: AbortSignal | undefined,
  fetchFn: FetchLike | undefined,
): Promise<T> {
  const doFetch: FetchLike = fetchFn ?? ((input, init) => fetch(input, init))
  const response = await doFetch(url, { cache: 'no-store', signal, headers: { Accept: 'application/json' } })
  const data: unknown = await response.json().catch(() => null)
  if (!response.ok) {
    const message =
      data && typeof data === 'object' && 'error' in data
        ? (((data as { error?: { message?: string } }).error?.message) ?? undefined)
        : undefined
    throw new AtlasApiError(message ?? 'Recap unavailable.', response.status, apiErrorCode(data))
  }
  if (data === null || data === undefined) throw new AtlasApiError('Recap unavailable.', response.status)
  return data as T
}

/** The stored recap at the session's current limit (never POSTs, never pays). */
export function fetchRecap(
  work: Pick<Work, 'id' | 'session'>,
  analysisId: string,
  signal?: AbortSignal,
  fetchFn?: FetchLike,
): Promise<Recap> {
  return getJson<Recap>(
    recapBase(work) + '?analysis_id=' + encodeURIComponent(analysisId),
    signal,
    fetchFn,
  ).then((raw) => normalizeRecap(raw))
}

/**
 * Generate (or replay) the recap at the session's current limit.
 * Explicit user action only — never on mount. `scopeRevision` must
 * match the session server-side; a limit change in between answers
 * stale-scope instead of a broader recap.
 */
export async function generateRecap(
  work: Pick<Work, 'id' | 'session'>,
  analysisId: string,
  scopeRevision: number,
  idempotencyKey: string,
  signal?: AbortSignal,
  fetchFn?: FetchLike,
  passcode = '',
): Promise<Recap> {
  const key = typeof idempotencyKey === 'string' ? idempotencyKey.trim() : ''
  if (!key || key.length > 256) throw new AtlasApiError('Invalid idempotency key.', 400)
  if (!Number.isSafeInteger(scopeRevision) || scopeRevision < 1)
    throw new AtlasApiError('Invalid scope revision.', 400)
  const doFetch: FetchLike = fetchFn ?? ((input, init) => fetch(input, init))
  const response = await doFetch(recapBase(work), {
    method: 'POST',
    cache: 'no-store',
    signal,
    headers: {
      Accept: 'application/json',
      'Content-Type': 'application/json',
      'Idempotency-Key': key,
      // Gate-protected POST (see provisionAnalysis): send the reader
      // passcode when the app has one, or the server answers 403
      // passcode_required before any provider call is made.
      ...(passcode ? { 'X-Passcode': passcode } : {}),
    },
    body: JSON.stringify({ analysis_id: analysisId, scope_revision: scopeRevision }),
  })
  const data: unknown = await response.json().catch(() => null)
  if (!response.ok) {
    const message =
      data && typeof data === 'object' && 'error' in data
        ? (((data as { error?: { message?: string } }).error?.message) ?? undefined)
        : undefined
    throw new AtlasApiError(message ?? 'Recap unavailable.', response.status, apiErrorCode(data))
  }
  return normalizeRecap(data as Recap)
}

function stringList(raw: unknown): string[] {
  return Array.isArray(raw) ? raw.filter((v): v is string => typeof v === 'string') : []
}

function normalizeStatement(raw: Partial<RecapStatement> | null | undefined): RecapStatement {
  return {
    text: typeof raw?.text === 'string' ? raw.text : '',
    chapter: typeof raw?.chapter === 'number' ? raw.chapter : 0,
    quote: typeof raw?.quote === 'string' ? raw.quote : '',
    character_ids: stringList(raw?.character_ids),
    thread_ids: stringList(raw?.thread_ids),
    beat_ids: stringList(raw?.beat_ids),
    evidence_id: raw?.evidence_id,
    passage: raw?.passage,
  }
}

/** Normalise one recap payload, tolerating absent sections as empty lists. */
export function normalizeRecap(raw: Partial<Recap> | null | undefined): Recap {
  const through = typeof raw?.through_chapter === 'number' ? raw.through_chapter : 0
  const resolved =
    typeof raw?.through_resolved_chapter === 'number' ? raw.through_resolved_chapter : through
  const provenance: Record<string, string> = {}
  if (raw?.provenance && typeof raw.provenance === 'object') {
    for (const [k, v] of Object.entries(raw.provenance)) {
      if (typeof v === 'string') provenance[k] = v
    }
  }
  const statements = (list: unknown): RecapStatement[] =>
    Array.isArray(list) ? list.map((s) => normalizeStatement(s as Partial<RecapStatement>)) : []
  return {
    mode: raw?.mode === 'entire_work' ? 'entire_work' : 'chapter',
    through_chapter: through,
    through_resolved_chapter: resolved,
    last_saved_chapter:
      typeof raw?.last_saved_chapter === 'number' ? raw.last_saved_chapter : resolved,
    work_id: raw?.work_id,
    analysis_id: raw?.analysis_id,
    session_id: raw?.session_id,
    scope_revision: raw?.scope_revision,
    recent_events: statements(raw?.recent_events),
    last_appearances: statements(raw?.last_appearances),
    open_threads: statements(raw?.open_threads),
    suggestions: stringList(raw?.suggestions),
    provenance,
  }
}

/**
 * The last saved chapter for a session: sessions record no separate
 * reading position, so it is the session's restricted limit when set,
 * else the final chapter of the work.
 */
export function lastSavedChapterFor(work: Pick<Work, 'through' | 'chapters'>): number {
  if (work.through > 0) return work.through
  return work.chapters.length
}

/** The clearly-distinguished mode label shown beside every recap. */
export function recapModeLabel(recap: Pick<Recap, 'mode' | 'through_chapter' | 'through_resolved_chapter'>): string {
  if (recap.mode === 'entire_work') return 'Entire work'
  const through =
    recap.through_resolved_chapter > 0 ? recap.through_resolved_chapter : recap.through_chapter
  return through > 0 ? 'Through chapter ' + through : 'Entire work'
}

/**
 * Map one statement to the host app's passage match, or `undefined`
 * when its chapter is outside the work — the caller must not open a
 * different chapter by mistake. `range` carries the passage's
 * original byte range (the remote highlight path); `paragraph`
 * carries the quote/highlight for local-book highlighting.
 */
export function recapMatchForStatement(statement: RecapStatement, chapterCount: number): Match | undefined {
  if (
    !Number.isInteger(statement.chapter) ||
    statement.chapter < 1 ||
    !Number.isFinite(chapterCount) ||
    statement.chapter > chapterCount
  )
    return undefined
  // Fixture passages carry a fabricated range anchored at byte 0
  // (Start === 0); sending it to the remote source endpoint would
  // slice the wrong bytes (400 for the real chapter). Server
  // passages start inside their chapter — their ranges pass through.
  const range = statement.passage?.original
  return {
    index: statement.chapter - 1,
    paragraph: statement.passage?.highlight ?? statement.quote ?? '',
    range: range && range.Start !== 0 ? range : undefined,
  }
}
