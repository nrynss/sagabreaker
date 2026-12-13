import type { Work } from '../../ingest/client'
import {
  AtlasApiError,
  apiErrorCode,
  atlasBase,
  type AtlasAlias,
  type FetchLike,
  type StorylineData,
} from '../storyline/api'
import {
  normalizeTransitions,
  sortedRelationScenes,
  type RelationEdge,
  type RelationTransition,
} from '../relationships/fold'

export type { RelationEdge, RelationTransition }
export { foldRelations, foldRelationsAsOfChapter, foldRelationsAsOfScene } from '../relationships/fold'

/**
 * Real-API client + local mention resolution for T5.2, mirroring
 * `docs/atlas-api.md`. Scope (`through`) is never sent: the server
 * derives it from the reading session. Relations reads are stored
 * GETs (no provider call); mention resolution is the pure
 * server-side POST, with a local mirror of the same contract for
 * fixture/offline use so ambiguous mentions stay inert.
 */

export interface ResolvedMention {
  text: string
  character_id?: string
  resolved: boolean
  ambiguous?: boolean
  candidates?: string[]
}

export interface RelationsView {
  through_chapter?: number
  as_of_scene_id?: string
  as_of_chapter?: number
  transitions: RelationTransition[]
  edges: RelationEdge[]
}

export interface MentionCastEntry {
  id: string
  name: string
  aliases?: (string | AtlasAlias)[]
  unresolved?: boolean
  /** Earliest telling chapter, preserved for constellation depth (T7.4). */
  first_chapter?: number
}

/**
 * Every overview character at the limit, in cast order — the cast
 * the server resolver consults (mention-only characters included).
 * Selecting such a character shows in the panel even though they
 * have no storyline lane.
 */
export function overviewCastCharacters(data: Pick<StorylineData, 'characters'>): MentionCastEntry[] {
  return (data.characters ?? [])
    .filter((c) => !!c && typeof c.id === 'string')
    .map((c) => ({
      id: c.id,
      name: c.name,
      aliases: c.aliases,
      unresolved: c.unresolved,
      first_chapter: c.first_chapter,
    }))
}

/** Visible cast: present in at least one scene (cast order), or the whole cast when no scenes exist yet. */
export function visibleCastCharacters(data: Pick<StorylineData, 'characters' | 'scenes'>): MentionCastEntry[] {
  const characters = (data.characters ?? []).filter((c) => !!c && typeof c.id === 'string')
  if (!data.scenes?.length)
    return characters.map((c) => ({
      id: c.id,
      name: c.name,
      aliases: c.aliases,
      first_chapter: c.first_chapter,
    }))
  const present = new Set<string>()
  for (const scene of data.scenes) {
    for (const p of scene.participants ?? []) {
      if (p && p.role === 'present' && p.character_id) present.add(p.character_id)
    }
  }
  const visible = characters.filter((c) => present.has(c.id))
  return (visible.length ? visible : []).map((c) => ({
    id: c.id,
    name: c.name,
    aliases: c.aliases,
    first_chapter: c.first_chapter,
  }))
}

async function getJson<T>(url: string, signal: AbortSignal | undefined, fetchFn: FetchLike | undefined): Promise<T> {
  const doFetch: FetchLike = fetchFn ?? ((input, init) => fetch(input, init))
  const response = await doFetch(url, { cache: 'no-store', signal, headers: { Accept: 'application/json' } })
  const data: unknown = await response.json().catch(() => null)
  if (!response.ok) {
    const message =
      data && typeof data === 'object' && 'error' in data
        ? ((data as { error?: { message?: string } }).error?.message ?? undefined)
        : undefined
    throw new AtlasApiError(message ?? 'Atlas unavailable.', response.status, apiErrorCode(data))
  }
  if (data === null || data === undefined) throw new AtlasApiError('Atlas unavailable.', response.status)
  return data as T
}

/** Current folded relations at the session limit (stored GET, never a POST). */
export function fetchRelations(
  work: Pick<Work, 'id' | 'session'>,
  analysisId: string,
  cutoff: { asOfScene?: string; asOfChapter?: number } = {},
  signal?: AbortSignal,
  fetchFn?: FetchLike,
): Promise<RelationsView> {
  let url = atlasBase(work) + '/relations?analysis_id=' + encodeURIComponent(analysisId)
  if (cutoff.asOfScene) url += '&as_of_scene=' + encodeURIComponent(cutoff.asOfScene)
  else if (cutoff.asOfChapter) url += '&as_of_chapter=' + encodeURIComponent(cutoff.asOfChapter)
  return getJson<RelationsView>(url, signal, fetchFn).then((view) => normalizeRelationsView(view))
}

export function normalizeRelationsView(raw: Partial<RelationsView> | null | undefined): RelationsView {
  return {
    through_chapter: raw?.through_chapter,
    as_of_scene_id: raw?.as_of_scene_id,
    as_of_chapter: raw?.as_of_chapter,
    transitions: normalizeTransitions(raw?.transitions ?? []),
    edges: Array.isArray(raw?.edges) ? (raw.edges as RelationEdge[]) : [],
  }
}

export interface DetailJobSnapshot {
  id: string
  analysis_id?: string
  work_id?: string
  session_id?: string
  scope_revision?: number
  through_chapter?: number
  chapter?: number
  range_lo?: number
  range_hi?: number
  status?: string
  failure_code?: string
  revision?: number
  [key: string]: unknown
}

/**
 * POST atlas/detail — the ONLY paid promotion in this client, and
 * callers must invoke it from an explicit user action (the
 * explorer's "Request chapter detail" button), never on mount,
 * scroll or slider movement. `through` is never sent; scope comes
 * from the session and `scopeRevision` must match it server-side.
 */
export async function requestChapterDetail(
  work: Pick<Work, 'id' | 'session'>,
  analysisId: string,
  scopeRevision: number,
  selection: { chapter: number } | { parentBeatId: string } | { rangeLo: number; rangeHi: number },
  idempotencyKey: string,
  signal?: AbortSignal,
  fetchFn?: FetchLike,
  passcode = '',
): Promise<DetailJobSnapshot> {
  const key = typeof idempotencyKey === 'string' ? idempotencyKey.trim() : ''
  if (!key || key.length > 256)
    throw new AtlasApiError('Invalid idempotency key.', 400)
  if (!Number.isSafeInteger(scopeRevision) || scopeRevision < 1)
    throw new AtlasApiError('Invalid scope revision.', 400)
  const doFetch: FetchLike = fetchFn ?? ((input, init) => fetch(input, init))
  const body: Record<string, unknown> = { analysis_id: analysisId, scope_revision: scopeRevision }
  if ('chapter' in selection) body.chapter = selection.chapter
  else if ('parentBeatId' in selection) body.parent_beat_id = selection.parentBeatId
  else {
    body.range_lo = selection.rangeLo
    body.range_hi = selection.rangeHi
  }
  const response = await doFetch(atlasBase(work) + '/detail', {
    method: 'POST',
    cache: 'no-store',
    signal,
    headers: {
      Accept: 'application/json',
      'Content-Type': 'application/json',
      'Idempotency-Key': key,
      // Gate-protected POST (see provisionAnalysis): send the reader
      // passcode when the app has one, or the server answers 403.
      ...(passcode ? { 'X-Passcode': passcode } : {}),
    },
    body: JSON.stringify(body),
  })
  const data: unknown = await response.json().catch(() => null)
  if (!response.ok) {
    const message =
      data && typeof data === 'object' && 'error' in data
        ? ((data as { error?: { message?: string } }).error?.message ?? undefined)
        : undefined
    throw new AtlasApiError(message ?? 'Detail request unavailable.', response.status, apiErrorCode(data))
  }
  return (data ?? {}) as DetailJobSnapshot
}

/**
 * GET one detail job snapshot (T9.3 round 2): a stored read of the
 * promotion job's status (`queued|running|committed|failed|uncertain`),
 * used to poll a POSTed detail request to completion. Never a POST,
 * never inference.
 */
export function fetchDetailJob(
  work: Pick<Work, 'id' | 'session'>,
  jobId: string,
  signal?: AbortSignal,
  fetchFn?: FetchLike,
): Promise<DetailJobSnapshot> {
  return getJson<DetailJobSnapshot>(
    atlasBase(work) + '/detail/' + encodeURIComponent(jobId),
    signal,
    fetchFn,
  )
}

/** POST resolve-mentions: unambiguous visible-cast matches only (server contract). */
export async function resolveMentions(
  work: Pick<Work, 'id' | 'session'>,
  analysisId: string,
  text: string,
  signal?: AbortSignal,
  fetchFn?: FetchLike,
): Promise<ResolvedMention[]> {
  const doFetch: FetchLike = fetchFn ?? ((input, init) => fetch(input, init))
  const response = await doFetch(atlasBase(work) + '/resolve-mentions', {
    method: 'POST',
    cache: 'no-store',
    signal,
    headers: { Accept: 'application/json', 'Content-Type': 'application/json' },
    body: JSON.stringify({ analysis_id: analysisId, text }),
  })
  const data: unknown = await response.json().catch(() => null)
  if (!response.ok) {
    const message =
      data && typeof data === 'object' && 'error' in data
        ? ((data as { error?: { message?: string } }).error?.message ?? undefined)
        : undefined
    throw new AtlasApiError(message ?? 'Mention resolution unavailable.', response.status)
  }
  const mentions = (data as { mentions?: unknown })?.mentions
  return Array.isArray(mentions) ? (mentions as ResolvedMention[]) : []
}

// --- Local mirror of the resolve-mentions contract -----------------

interface TokenSpan {
  token: string
  start: number
  end: number
}

const TOKEN = /[\p{L}\p{N}\p{M}]+/gu

function tokenize(text: string): TokenSpan[] {
  const out: TokenSpan[] = []
  for (const match of text.matchAll(TOKEN)) {
    // NFC-compose each token (matching Go ingest.Normalize) while
    // keeping offsets into the original text, so NFD input such as
    // "Lu\u0301cia" resolves against the NFC cast name "Lúcia".
    out.push({
      token: match[0].normalize('NFC').toLowerCase(),
      start: match.index,
      end: match.index + match[0].length,
    })
  }
  return out
}

const MAX_MENTION_TOKENS = 8

interface Phrase {
  tokens: string[]
  display: string
  characterIndex: number
}

/**
 * Pure local resolver with the server rules: word-boundary token
 * sequences, longest phrase first, a match resolves only when
 * exactly one visible character matches at that length; phrases
 * over 8 tokens never resolve. Only the supplied (visible) cast
 * participates, so a restricted cast cannot resolve hidden names.
 */
export function resolveMentionsLocal(text: string, cast: readonly MentionCastEntry[]): ResolvedMention[] {
  const out: ResolvedMention[] = []
  if (!text) return out
  const chars: string[] = []
  const seen = new Set<string>()
  const phrases: Phrase[] = []
  for (const entry of cast) {
    const id = entry?.id?.trim()
    if (!id || seen.has(id)) continue
    seen.add(id)
    const charIndex = chars.length
    chars.push(id)
    const seenPhrase = new Set<string>()
    const names = [entry.name, ...(entry.aliases ?? []).map((a) => (typeof a === 'string' ? a : a.name))]
    for (const name of names) {
      const display = typeof name === 'string' ? name.trim() : ''
      if (!display) continue
      const tokens = tokenize(display).map((t) => t.token)
      if (!tokens.length || tokens.length > MAX_MENTION_TOKENS) continue
      const key = tokens.join('\u0000')
      if (seenPhrase.has(key)) continue
      seenPhrase.add(key)
      phrases.push({ tokens, display, characterIndex: charIndex })
    }
  }
  const textTokens = tokenize(text)
  if (!textTokens.length || !phrases.length) return out
  const matchesAt = (at: number, tokens: string[]) =>
    at + tokens.length <= textTokens.length && tokens.every((t, j) => textTokens[at + j].token === t)
  for (let i = 0; i < textTokens.length; ) {
    let best = 0
    for (const p of phrases) if (p.tokens.length > best && matchesAt(i, p.tokens)) best = p.tokens.length
    if (best === 0) {
      i += 1
      continue
    }
    const atBest = phrases.filter((p) => p.tokens.length === best && matchesAt(i, p.tokens))
    const distinct = [...new Set(atBest.map((p) => chars[p.characterIndex]))].sort()
    if (distinct.length === 1) {
      out.push({ text: atBest[0].display, resolved: true, character_id: distinct[0] })
    } else {
      out.push({ text: atBest[0].display, resolved: false, ambiguous: true, candidates: distinct })
    }
    i += best
  }
  return out
}

// --- Answer segmentation ------------------------------------------

export interface AnswerSegment {
  text: string
  mention?: ResolvedMention
}

/**
 * Split answer text around mention occurrences (in order). The
 * server/local resolver reports mentions without offsets, so
 * occurrences are located sequentially by token sequence — repeated
 * names segment in order, and text with no listed mention (hidden
 * or unknown names) stays plain inert text.
 */
export function segmentAnswerByMentions(text: string, mentions: readonly ResolvedMention[]): AnswerSegment[] {
  if (!text) return []
  const tokens = tokenize(text)
  const segments: AnswerSegment[] = []
  let cursorToken = 0
  let cursorChar = 0
  const pushPlain = (endChar: number) => {
    if (endChar > cursorChar) segments.push({ text: text.slice(cursorChar, endChar) })
  }
  for (const mention of mentions) {
    const wanted = tokenize(mention.text).map((t) => t.token)
    if (!wanted.length) continue
    let found = -1
    for (let i = cursorToken; i + wanted.length <= tokens.length; i++) {
      if (wanted.every((t, j) => tokens[i + j].token === t)) {
        found = i
        break
      }
    }
    if (found < 0) continue
    const start = tokens[found].start
    const end = tokens[found + wanted.length - 1].end
    pushPlain(start)
    segments.push({ text: text.slice(start, end), mention })
    cursorToken = found + wanted.length
    cursorChar = end
  }
  pushPlain(text.length)
  return segments.filter((s) => s.text.length > 0)
}

export { sortedRelationScenes }
