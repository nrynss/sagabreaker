import type { Match, Work } from '../ingest/client'
import { AtlasApiError, type FetchLike } from '../atlas/storyline/api'
import type { RecapPassage } from '../recap/api'

/**
 * Typed client for the T7.1 continuity route
 * (`GET /works/{work}/sessions/{session}/atlas/continuity`).
 * Scope is never sent: the server derives the limit from the
 * reading session, so a restricted client can only ever receive
 * findings whose two anchors (and any alternative anchor) lie
 * inside its own limit. Suppressed candidates leave no trace in
 * the response — no card and no count — so this client never
 * renders a "suppressed" state; an empty list is the only picture
 * for "nothing supportable here yet".
 *
 * Every finding is a hypothesis: `status` is always "tentative"
 * server-side, and this client treats any other value as absent
 * data rather than a verdict.
 */

export type ContinuityKind = 'timeline' | 'knowledge' | 'object' | 'identity'

export interface ContinuityPassage extends RecapPassage {}

export interface ContinuityEvidence {
  evidence_id?: string
  quote: string
  chapter: number
  passage?: ContinuityPassage
}

export interface ContinuityAlternative {
  text: string
  evidence_id?: string
  chapter?: number
  quote?: string
  passage?: ContinuityPassage
  /** The alternative anchor lies in a recollection (flashback) scene. */
  recollection?: boolean
}

export interface ContinuityFinding {
  id: string
  local_key?: string
  ordinal: number
  kind: ContinuityKind
  status: 'tentative'
  claim: string
  character_ids: string[]
  character_names: string[]
  evidence_a: ContinuityEvidence
  evidence_b: ContinuityEvidence
  alternative?: ContinuityAlternative
}

export interface Continuity {
  findings: ContinuityFinding[]
}

const KINDS: ContinuityKind[] = ['timeline', 'knowledge', 'object', 'identity']

export function continuityBase(work: Pick<Work, 'id' | 'session'>): string {
  return (
    '/works/' +
    encodeURIComponent(work.id) +
    '/sessions/' +
    encodeURIComponent(work.session) +
    '/atlas/continuity'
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
    throw new AtlasApiError(message ?? 'Continuity findings unavailable.', response.status)
  }
  if (data === null || data === undefined) throw new AtlasApiError('Continuity findings unavailable.', response.status)
  return data as T
}

/** The stored tentative findings at the session's current limit (never POSTs, never pays). */
export function fetchContinuity(
  work: Pick<Work, 'id' | 'session'>,
  analysisId: string,
  signal?: AbortSignal,
  fetchFn?: FetchLike,
): Promise<Continuity> {
  return getJson<Continuity>(
    continuityBase(work) + '?analysis_id=' + encodeURIComponent(analysisId),
    signal,
    fetchFn,
  ).then((raw) => normalizeContinuity(raw))
}

function stringList(raw: unknown): string[] {
  return Array.isArray(raw) ? raw.filter((v): v is string => typeof v === 'string') : []
}

function normalizeEvidence(raw: Partial<ContinuityEvidence> | null | undefined): ContinuityEvidence {
  return {
    evidence_id: raw?.evidence_id,
    quote: typeof raw?.quote === 'string' ? raw.quote : '',
    chapter: typeof raw?.chapter === 'number' ? raw.chapter : 0,
    passage: raw?.passage,
  }
}

function normalizeFinding(raw: Partial<ContinuityFinding> | null | undefined): ContinuityFinding | undefined {
  if (!raw || typeof raw !== 'object') return undefined
  // Only tentative hypotheses are renderable; anything else (a
  // missing or foreign status) is dropped, never shown as fact.
  if (raw.status !== 'tentative') return undefined
  const kind = (KINDS as string[]).includes(raw.kind ?? '') ? (raw.kind as ContinuityKind) : 'object'
  let alternative: ContinuityAlternative | undefined
  if (raw.alternative && typeof raw.alternative === 'object' && typeof raw.alternative.text === 'string' && raw.alternative.text.trim() !== '') {
    alternative = {
      text: raw.alternative.text,
      evidence_id: raw.alternative.evidence_id,
      chapter: typeof raw.alternative.chapter === 'number' ? raw.alternative.chapter : undefined,
      quote: typeof raw.alternative.quote === 'string' ? raw.alternative.quote : undefined,
      passage: raw.alternative.passage,
      recollection: raw.alternative.recollection === true,
    }
  }
  return {
    id: typeof raw.id === 'string' ? raw.id : '',
    local_key: raw.local_key,
    ordinal: typeof raw.ordinal === 'number' ? raw.ordinal : 0,
    kind,
    status: 'tentative',
    claim: typeof raw.claim === 'string' ? raw.claim : '',
    character_ids: stringList(raw.character_ids),
    character_names: stringList(raw.character_names),
    evidence_a: normalizeEvidence(raw.evidence_a),
    evidence_b: normalizeEvidence(raw.evidence_b),
    alternative,
  }
}

/** Normalise one continuity payload, dropping non-tentative or malformed findings. */
export function normalizeContinuity(raw: Partial<Continuity> | null | undefined): Continuity {
  const list = Array.isArray(raw?.findings) ? raw.findings : []
  const findings = list
    .map((f) => normalizeFinding(f as Partial<ContinuityFinding>))
    .filter((f): f is ContinuityFinding => f !== undefined)
  findings.sort((a, b) => a.ordinal - b.ordinal || a.id.localeCompare(b.id))
  return { findings }
}

/** The human label for a finding kind chip. */
export function continuityKindLabel(kind: ContinuityKind): string {
  switch (kind) {
    case 'timeline':
      return 'Timeline'
    case 'knowledge':
      return 'Knowledge'
    case 'identity':
      return 'Identity'
    default:
      return 'Object'
  }
}

/**
 * Map one evidence anchor to the host app's passage match, or
 * `undefined` when its chapter is outside the work — the caller
 * must not open a different chapter by mistake. Mirrors the recap
 * mapping: `range` carries the passage's original byte range (the
 * remote highlight path); `paragraph` carries the quote/highlight
 * for local-book highlighting.
 */
export function continuityMatchForEvidence(
  evidence: ContinuityEvidence,
  chapterCount: number,
): Match | undefined {
  if (
    !Number.isInteger(evidence.chapter) ||
    evidence.chapter < 1 ||
    !Number.isFinite(chapterCount) ||
    evidence.chapter > chapterCount
  )
    return undefined
  // Fixture passages carry a fabricated range anchored at byte 0
  // (Start === 0); sending it to the remote source endpoint would
  // slice the wrong bytes. Server passages start inside their
  // chapter — their ranges pass through.
  const range = evidence.passage?.original
  return {
    index: evidence.chapter - 1,
    paragraph: evidence.passage?.highlight ?? evidence.quote ?? '',
    range: range && range.Start !== 0 ? range : undefined,
  }
}

/** Map a finding's alternative anchor the same way, when it has one. */
export function continuityMatchForAlternative(
  alternative: ContinuityAlternative | undefined,
  chapterCount: number,
): Match | undefined {
  if (!alternative || alternative.chapter === undefined) return undefined
  return continuityMatchForEvidence(
    { quote: alternative.quote ?? '', chapter: alternative.chapter, passage: alternative.passage },
    chapterCount,
  )
}
