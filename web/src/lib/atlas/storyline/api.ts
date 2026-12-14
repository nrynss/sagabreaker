import type { Match, Work } from '../../ingest/client'

/**
 * Typed client for the T4.5 atlas reads the storyline consumes
 * (`docs/atlas-api.md`). Every read is a stored-projection GET: no
 * provider call, no POST, and `through` is never sent — scope comes
 * from the session server-side. The overview response already
 * carries scenes, overview beats and detail beats for one
 * generation, so one GET loads the whole storyline.
 *
 * Expansion is deliberately not a network operation here: the
 * detail beats needed to expand a beat were already fetched with
 * the overview, and expanding them is pure local state (see
 * `expansion.ts`). `expandBeat` is exposed for completeness and
 * future use; the storyline component never calls it.
 */

export interface AtlasPassage {
  id?: string
  chapter: number
  original: NonNullable<Match['range']>
  normalized: NonNullable<Match['range']>
  before: string
  highlight: string
  after: string
}

export interface AtlasAlias {
  name: string
  context?: string
  chapter?: number
  quote?: string
  evidence_id?: string
  passage?: AtlasPassage
}

export interface AtlasCharacter {
  id: string
  local_key?: string
  name: string
  unresolved?: boolean
  aliases?: AtlasAlias[]
  first_chapter?: number
  first_quote?: string
  first_evidence_id?: string
  first_passage?: AtlasPassage
}

export type SceneRole = 'present' | 'mention' | 'recollection' | (string & {})

export interface SceneParticipant {
  character_id: string
  character_name?: string
  role: SceneRole
}

export interface AtlasScene {
  id: string
  local_key?: string
  ordinal: number
  location: string
  chapter: number
  start_chapter: number
  end_chapter: number
  start_quote?: string
  start_evidence_id?: string
  start_passage?: AtlasPassage
  end_quote?: string
  end_evidence_id?: string
  end_passage?: AtlasPassage
  participants: SceneParticipant[]
}

export interface AtlasBeat {
  id: string
  // Overview beats omit `source` on the wire (Go `Beat`); detail
  // beats carry it (`StoryBeat`). Normalisation fills a default.
  source?: string
  local_key?: string
  title: string
  kind?: string
  importance?: string
  chapter: number
  reveal_chapter?: number
  chronology_chapter?: number
  parent_id?: string
  parent_source?: string
  character_ids: string[]
  thread_ids?: string[]
  quote?: string
  evidence_id?: string
  passage?: AtlasPassage
}

export interface AtlasStageStatus {
  stage: string
  status: string
  job_id?: string
  revision?: number
  range_lo?: number
  range_hi?: number
  through_chapter?: number
  keel_job_id?: string
  /** Set on an overview read in several calls, in book order. */
  parts?: { range_lo: number; range_hi: number; status: string }[]
}

export interface AtlasOverviewResponse {
  work_id: string
  analysis_id: string
  session_id: string
  scope_revision: number
  through_chapter: number
  through_resolved_chapter: number
  revision: number
  partial: boolean
  overview: {
    through_chapter: number
    characters: AtlasCharacter[]
    beats: AtlasBeat[]
    threads: unknown[]
  } | null
  detail_beats: AtlasBeat[]
  scenes: AtlasScene[]
  stages: AtlasStageStatus[]
}

export interface AtlasExpansion {
  parent: AtlasBeat
  children: AtlasBeat[]
}

/** One overview thread as carried on the wire (id/title/chapter). */
export interface AtlasThreadRef {
  id: string
  title: string
  chapter?: number
}

/** The normalised picture the storyline layout and view consume. */
export interface StorylineData {
  characters: AtlasCharacter[]
  scenes: AtlasScene[]
  beats: AtlasBeat[]
  detailBeats: AtlasBeat[]
  stages: AtlasStageStatus[]
  partial: boolean
  /** Overview threads (optional: fixture sources may omit them). */
  threads?: AtlasThreadRef[]
}

export interface StorylineSource {
  load: (signal: AbortSignal) => Promise<StorylineData>
  expandBeat?: (beatId: string, signal: AbortSignal) => Promise<AtlasExpansion>
}

/** Where an opened beat points the host app (its passage drawer). */
export interface StorylineSourceTarget {
  chapter: number
  beatId?: string
  quote?: string
  passage?: AtlasPassage
}

export type FetchLike = (input: string, init?: RequestInit) => Promise<Response>

export class AtlasApiError extends Error {
  constructor(
    message: string,
    readonly status: number,
    /** Server error code (`error.code`), e.g. `passcode_required`. */
    readonly code?: string,
  ) {
    super(message)
  }
}

export function apiErrorCode(data: unknown): string | undefined {
  if (data && typeof data === 'object' && 'error' in data) {
    const err = (data as { error?: { code?: unknown } }).error
    if (err && typeof err.code === 'string') return err.code
  }
  return undefined
}

export function atlasBase(work: Pick<Work, 'id' | 'session'>): string {
  return '/works/' + encodeURIComponent(work.id) + '/sessions/' + encodeURIComponent(work.session) + '/atlas'
}

async function getJson<T>(
  url: string,
  signal: AbortSignal | undefined,
  fetchFn: FetchLike | undefined,
): Promise<T> {
  const doFetch: FetchLike = fetchFn ?? ((input, init) => fetch(input, init))
  const response = await doFetch(url, {
    cache: 'no-store',
    signal,
    headers: { Accept: 'application/json' },
  })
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

/** One generation-consistent overview: cast, beats, detail beats, scenes, stages. */
export function fetchAtlasOverview(
  work: Pick<Work, 'id' | 'session'>,
  analysisId: string,
  signal?: AbortSignal,
  fetchFn?: FetchLike,
): Promise<AtlasOverviewResponse> {
  return getJson(
    atlasBase(work) + '?analysis_id=' + encodeURIComponent(analysisId),
    signal,
    fetchFn,
  )
}

export async function fetchAtlasScenes(
  work: Pick<Work, 'id' | 'session'>,
  analysisId: string,
  signal?: AbortSignal,
  fetchFn?: FetchLike,
): Promise<AtlasScene[]> {
  const data = await getJson<{ scenes?: AtlasScene[] }>(
    atlasBase(work) + '/scenes?analysis_id=' + encodeURIComponent(analysisId),
    signal,
    fetchFn,
  )
  return Array.isArray(data.scenes) ? data.scenes : []
}

/** Direct detail children of one beat (stored read; the storyline expands locally instead). */
export async function fetchBeatExpansion(
  work: Pick<Work, 'id' | 'session'>,
  analysisId: string,
  beatId: string,
  signal?: AbortSignal,
  fetchFn?: FetchLike,
): Promise<AtlasExpansion> {
  const data = await getJson<AtlasExpansion>(
    atlasBase(work) +
      '/beats/' +
      encodeURIComponent(beatId) +
      '/expand?analysis_id=' +
      encodeURIComponent(analysisId),
    signal,
    fetchFn,
  )
  return { parent: data.parent, children: Array.isArray(data.children) ? data.children : [] }
}

function asBeat(raw: Partial<AtlasBeat>, source: string): AtlasBeat {
  return {
    ...raw,
    id: raw.id ?? '',
    source: raw.source ?? source,
    title: raw.title ?? '',
    chapter: raw.chapter ?? 0,
    character_ids: Array.isArray(raw.character_ids) ? raw.character_ids : [],
    thread_ids: Array.isArray(raw.thread_ids) ? raw.thread_ids : [],
  }
}

function sanitizeParticipants(raw: unknown): SceneParticipant[] {
  if (!Array.isArray(raw)) return []
  return raw.filter(
    (p): p is SceneParticipant =>
      !!p &&
      typeof p === 'object' &&
      typeof (p as SceneParticipant).character_id === 'string' &&
      typeof (p as SceneParticipant).role === 'string',
  )
}

/** Normalise one overview response, tolerating absent stages as empty lists. */
export function normalizeOverview(raw: AtlasOverviewResponse): StorylineData {
  const characters = Array.isArray(raw.overview?.characters) ? raw.overview.characters : []
  const beats = (Array.isArray(raw.overview?.beats) ? raw.overview.beats : [])
    .filter((beat) => !!beat && typeof beat === 'object')
    .map((beat) => asBeat(beat, 'overview'))
  const detailBeats = (Array.isArray(raw.detail_beats) ? raw.detail_beats : [])
    .filter((beat) => !!beat && typeof beat === 'object')
    .map((beat) => asBeat(beat, 'detail'))
  const scenes = (Array.isArray(raw.scenes) ? raw.scenes : [])
    .filter((scene) => !!scene && typeof scene === 'object')
    .map((scene) => ({ ...scene, participants: sanitizeParticipants(scene.participants) }))
  const threads: AtlasThreadRef[] = []
  if (Array.isArray(raw.overview?.threads)) {
    for (const rawThread of raw.overview.threads) {
      if (!rawThread || typeof rawThread !== 'object') continue
      const t = rawThread as Partial<AtlasThreadRef>
      if (typeof t.id === 'string' && t.id && typeof t.title === 'string' && t.title) {
        threads.push({ id: t.id, title: t.title, chapter: t.chapter })
      }
    }
  }
  return {
    characters,
    scenes,
    beats,
    detailBeats,
    stages: Array.isArray(raw.stages) ? raw.stages : [],
    partial: raw.partial ?? false,
    threads,
  }
}

/**
 * Restrict a picture to a chapter limit (the partial demo slice the
 * old Atlas chart applied to its first two chapters). Scenes and
 * beats beyond the limit drop out; the cast stays for ranking.
 */
export function sliceStorylineData(data: StorylineData, throughChapter: number): StorylineData {
  const through = Number.isFinite(throughChapter) && throughChapter > 0 ? throughChapter : 2
  const sceneChapter = (s: AtlasScene) => s.chapter ?? s.start_chapter
  return {
    ...data,
    scenes: data.scenes.filter((s) => {
      const chapter = sceneChapter(s)
      return chapter === undefined || chapter <= through
    }),
    beats: data.beats.filter((b) => !b.chapter || b.chapter <= through),
    detailBeats: data.detailBeats.filter((b) => !b.chapter || b.chapter <= through),
  }
}

/**
 * Map an opened beat to the host app's passage match, or `undefined`
 * when its chapter is outside the work — the caller must not open a
 * different chapter by mistake. `range` carries the passage's
 * original byte range (the remote highlight path); `paragraph`
 * carries the quote/highlight for local-book highlighting.
 */
export function storylineMatchForTarget(
  target: StorylineSourceTarget,
  chapterCount: number,
): Match | undefined {
  if (
    !Number.isInteger(target.chapter) ||
    target.chapter < 1 ||
    !Number.isFinite(chapterCount) ||
    target.chapter > chapterCount
  )
    return undefined
  return {
    index: target.chapter - 1,
    paragraph: target.passage?.highlight ?? target.quote ?? '',
    range: target.passage?.original,
  }
}

/**
 * The server receipt for a provisioned analysis (T8.2). `extraction`
 * is one of `not_requested | started | running | committed |
 * disabled`: only `started` dispatched new background work, and
 * `disabled` (no admission configured) still carries the bound
 * analysis_id so reads can proceed partial.
 */
export interface ProvisionedAnalysis {
  analysis_id: string
  work_id?: string
  session_id?: string
  created?: boolean
  extraction?: string
}

/**
 * Get-or-create the analysis bound to this reading session:
 * POST /works/{work}/sessions/{session}/analyses. Repeating the call
 * for the same session returns the same analysis (created=false);
 * the response is the only source of an analysis_id for a fresh
 * browser — no client storage is involved. `start` defaults to false
 * so merely opening a book never spends inference; with `start:true`
 * the server dispatches the overview stage at background priority
 * (or reports committed/running/disabled). A 503 disabled-start
 * still returns the receipt, so it is resolved, not thrown; every
 * other failure throws AtlasApiError. No `through` is ever sent.
 */
export async function provisionAnalysis(
  work: Pick<Work, 'id' | 'session'>,
  options: { start?: boolean; signal?: AbortSignal; fetchFn?: FetchLike; passcode?: string } = {},
): Promise<ProvisionedAnalysis> {
  const doFetch: FetchLike = options.fetchFn ?? ((input, init) => fetch(input, init))
  const url =
    '/works/' +
    encodeURIComponent(work.id) +
    '/sessions/' +
    encodeURIComponent(work.session) +
    '/analyses'
  const response = await doFetch(url, {
    method: 'POST',
    cache: 'no-store',
    signal: options.signal,
    headers: {
      Accept: 'application/json',
      'Content-Type': 'application/json',
      // The provision route is gate-protected like question creation:
      // on a passcode-configured deployment an empty passcode answers
      // 403 passcode_required and the caller prompts + retries.
      ...(options.passcode ? { 'X-Passcode': options.passcode } : {}),
    },
    body: JSON.stringify({ start: options.start ?? false }),
  })
  const data: unknown = await response.json().catch(() => null)
  const analysisId =
    data && typeof data === 'object' && 'analysis_id' in data
      ? (data as { analysis_id?: unknown }).analysis_id
      : undefined
  if (typeof analysisId === 'string' && analysisId) {
    // Includes the 503 disabled-start receipt: the analysis exists
    // and is usable for reads even though extraction did not start.
    return data as ProvisionedAnalysis
  }
  const message =
    data && typeof data === 'object' && 'error' in data
      ? ((data as { error?: { message?: string } }).error?.message ?? undefined)
      : undefined
  throw new AtlasApiError(
    message ?? 'Analysis provisioning unavailable.',
    response.status,
    apiErrorCode(data),
  )
}

/** A source backed by the real atlas API, for a scoped analysis. */
export function createAtlasStorylineSource(
  work: Pick<Work, 'id' | 'session'>,
  analysisId: string,
  fetchFn?: FetchLike,
): StorylineSource {
  return {
    load: async (signal) => normalizeOverview(await fetchAtlasOverview(work, analysisId, signal, fetchFn)),
    expandBeat: (beatId, signal) => fetchBeatExpansion(work, analysisId, beatId, signal, fetchFn),
  }
}

/**
 * Defensive presence filter: only `present` participants ever join
 * a scene. Mention and recollection roles are dropped here as well
 * as in layout, so a server regression cannot draw a meeting.
 */
export function presentParticipants(scene: AtlasScene): SceneParticipant[] {
  const seen = new Set<string>()
  const present: SceneParticipant[] = []
  for (const participant of scene?.participants ?? []) {
    if (!participant || typeof participant !== 'object') continue
    if (participant.role !== 'present' || !participant.character_id) continue
    if (seen.has(participant.character_id)) continue
    seen.add(participant.character_id)
    present.push(participant)
  }
  return present
}
