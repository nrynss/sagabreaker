import { afterEach, expect, it, vi } from 'vitest'
import {
  AtlasApiError,
  createAtlasStorylineSource,
  fetchAtlasOverview,
  fetchBeatExpansion,
  normalizeOverview,
  presentParticipants,
  provisionAnalysis,
  sliceStorylineData,
  storylineMatchForTarget,
  type AtlasOverviewResponse,
  type FetchLike,
} from './api'
import { createFixtureStorylineSource, denseStorylineData, fixtureStorylineData } from './fixtures'
import { visibleBeats } from './expansion'

const work = { id: 'work 1', session: 'sess/1' }

const overview: AtlasOverviewResponse = {
  work_id: 'work 1',
  analysis_id: 'ana1',
  session_id: 'sess/1',
  scope_revision: 2,
  through_chapter: 2,
  through_resolved_chapter: 2,
  revision: 4,
  partial: true,
  overview: {
    through_chapter: 2,
    characters: [{ id: 'mina', name: 'Mina', aliases: [] }],
    beats: [
      {
        id: 'beat-1',
        title: 'Opening',
        chapter: 1,
        character_ids: ['mina'],
        thread_ids: [],
      },
    ],
    threads: [],
  },
  detail_beats: [
    {
      id: 'beat-1-child',
      source: 'detail',
      parent_id: 'beat-1',
      title: 'Opening detail',
      chapter: 1,
      character_ids: ['mina'],
      thread_ids: [],
    },
  ],
  scenes: [
    {
      id: 'scene-1',
      ordinal: 0,
      location: 'Office',
      chapter: 1,
      start_chapter: 1,
      end_chapter: 1,
      participants: [
        { character_id: 'mina', role: 'present' },
        { character_id: 'teo', role: 'mention' },
        { character_id: 'sana', role: 'recollection' },
      ],
    },
  ],
  stages: [{ stage: 'scenes', status: 'committed', through_chapter: 2 }],
}

afterEach(() => vi.restoreAllMocks())

it('requests the scoped overview once, with no through parameter', async () => {
  const fetchFn = vi.fn(async () => Response.json(overview)) as unknown as FetchLike
  const ov = await fetchAtlasOverview(work, 'ana 1', new AbortController().signal, fetchFn)
  expect(ov.analysis_id).toBe('ana1')
  const [url, init] = (fetchFn as unknown as ReturnType<typeof vi.fn>).mock.calls[0]
  expect(url).toBe('/works/work%201/sessions/sess%2F1/atlas?analysis_id=ana%201')
  expect(url).not.toContain('through')
  expect(init?.cache).toBe('no-store')
})

it('maps API errors to AtlasApiError with the server message', async () => {
  const fetchFn = vi.fn(async () =>
    Response.json({ error: { message: 'Not here.' } }, { status: 404 }),
  ) as unknown as FetchLike
  await expect(fetchAtlasOverview(work, 'ana1', undefined, fetchFn)).rejects.toMatchObject({
    name: 'Error',
    message: 'Not here.',
    status: 404,
  })
  await expect(fetchAtlasOverview(work, 'ana1', undefined, fetchFn)).rejects.toBeInstanceOf(AtlasApiError)
})

it('normalises an overview into storyline data', () => {
  const data = normalizeOverview(overview)
  expect(data.characters.map((c) => c.id)).toEqual(['mina'])
  expect(data.beats[0]).toMatchObject({ id: 'beat-1', source: 'overview' })
  expect(data.detailBeats[0]).toMatchObject({ id: 'beat-1-child', parent_id: 'beat-1' })
  expect(data.scenes).toHaveLength(1)
  expect(data.stages[0].status).toBe('committed')
  expect(data.partial).toBe(true)
})

it('defensively keeps only present participants', () => {
  expect(presentParticipants(overview.scenes[0]).map((p) => p.character_id)).toEqual(['mina'])
})

it('loads a full storyline from the single overview request', async () => {
  const fetchFn = vi.fn(async () => Response.json(overview)) as unknown as FetchLike
  const source = createAtlasStorylineSource(work, 'ana1', fetchFn)
  const data = await source.load(new AbortController().signal)
  expect(data.scenes[0].id).toBe('scene-1')
  expect(fetchFn).toHaveBeenCalledTimes(1)
})

it('builds the stored expansion URL without any POST', async () => {
  const fetchFn = vi.fn(async () =>
    Response.json({ parent: overview.overview?.beats[0], children: overview.detail_beats }),
  ) as unknown as FetchLike
  const expansion = await fetchBeatExpansion(work, 'ana1', 'beat 1', undefined, fetchFn)
  expect(expansion.children.map((b) => b.id)).toEqual(['beat-1-child'])
  const [url, init] = (fetchFn as unknown as ReturnType<typeof vi.fn>).mock.calls[0]
  expect(url).toBe('/works/work%201/sessions/sess%2F1/atlas/beats/beat%201/expand?analysis_id=ana1')
  expect(init?.method).toBeUndefined()
})

it('expands stored beat levels locally with no fetcher call', async () => {
  const data = await createFixtureStorylineSource().load(new AbortController().signal)
  const collapsed = visibleBeats(data.beats, data.detailBeats, [])
  expect(collapsed.map((vb) => vb.beat.id)).toEqual(['beat-token', 'beat-ledger-opens', 'beat-river-turns'])
  const expanded = visibleBeats(data.beats, data.detailBeats, ['beat-token'])
  expect(expanded.map((vb) => vb.beat.id)).toEqual([
    'beat-token',
    'beat-token-arrives',
    'beat-token-named',
    'beat-ledger-opens',
    'beat-river-turns',
  ])
  const nested = visibleBeats(data.beats, data.detailBeats, ['beat-token', 'beat-token-named'])
  expect(nested.map((vb) => [vb.beat.id, vb.depth])).toContainEqual(['beat-token-rim', 2])
})

it('tolerates malformed participant entries in normalizeOverview', () => {
  const malformed = {
    ...overview,
    scenes: [
      {
        ...overview.scenes[0],
        participants: [null, 42, {}, { character_id: 'x' }, { character_id: 'mina', role: 'present' }, { character_id: 'teo', role: 'mention' }],
      },
    ],
  } as unknown as AtlasOverviewResponse
  expect(() => normalizeOverview(malformed)).not.toThrow()
  const data = normalizeOverview(malformed)
  expect(data.scenes[0].participants).toEqual([
    { character_id: 'mina', role: 'present' },
    { character_id: 'teo', role: 'mention' },
  ])
  expect(presentParticipants(data.scenes[0]).map((p) => p.character_id)).toEqual(['mina'])
})

it('surfaces orphan detail beats as roots instead of dropping them', async () => {
  const data = await createFixtureStorylineSource().load(new AbortController().signal)
  data.detailBeats.push({
    id: 'beat-orphan',
    source: 'detail',
    parent_id: 'beat-missing',
    title: 'Orphan detail',
    chapter: 2,
    character_ids: ['mina'],
    thread_ids: [],
  })
  data.detailBeats.push({
    id: 'beat-orphan-child',
    source: 'detail',
    parent_id: 'beat-orphan',
    title: 'Orphan child',
    chapter: 2,
    character_ids: ['mina'],
    thread_ids: [],
  })
  const collapsed = visibleBeats(data.beats, data.detailBeats, [])
  expect(collapsed.map((vb) => vb.beat.id)).toContain('beat-orphan')
  expect(collapsed.map((vb) => vb.beat.id)).not.toContain('beat-orphan-child')
  const expanded = visibleBeats(data.beats, data.detailBeats, ['beat-orphan'])
  expect(expanded.map((vb) => vb.beat.id)).toContain('beat-orphan-child')
})

it('surfaces cycle members and self-parents as roots, each exactly once', async () => {
  const data = await createFixtureStorylineSource().load(new AbortController().signal)
  const cycleBeat = (id: string, title: string, parent_id: string) => ({
    id,
    source: 'detail',
    parent_id,
    title,
    chapter: 2,
    character_ids: ['mina'],
    thread_ids: [],
  })
  data.detailBeats.push(
    cycleBeat('cycle-a', 'Cycle A', 'cycle-b'),
    cycleBeat('cycle-b', 'Cycle B', 'cycle-a'),
    cycleBeat('self-parent', 'Self Parent', 'self-parent'),
  )
  const collapsed = visibleBeats(data.beats, data.detailBeats, [])
  const ids = collapsed.map((vb) => vb.beat.id)
  expect(ids).toContain('cycle-a')
  expect(ids).toContain('cycle-b')
  expect(ids).toContain('self-parent')
  for (const id of ['cycle-a', 'cycle-b', 'self-parent'])
    expect(ids.filter((seen) => seen === id)).toHaveLength(1)
  expect(collapsed.filter((vb) => vb.beat.id.startsWith('cycle-')).every((vb) => vb.depth === 0)).toBe(true)
  // Expanding a cycle member still emits each member once.
  const expanded = visibleBeats(data.beats, data.detailBeats, ['cycle-a', 'self-parent'])
  const expandedIds = expanded.map((vb) => vb.beat.id)
  for (const id of ['cycle-a', 'cycle-b', 'self-parent'])
    expect(expandedIds.filter((seen) => seen === id)).toHaveLength(1)
})

it('slices scenes and beats to a partial chapter limit', async () => {
  const data = await createFixtureStorylineSource().load(new AbortController().signal)
  const sliced = sliceStorylineData(data, 2)
  expect(sliced.scenes.map((s) => s.chapter)).toEqual([1, 1, 2, 2])
  expect(sliced.beats.map((b) => b.id)).toEqual(['beat-token', 'beat-ledger-opens'])
  expect(sliced.detailBeats.every((b) => b.chapter <= 2)).toBe(true)
  expect(sliced.characters).toHaveLength(data.characters.length)
})

it('maps a storyline target to a passage match, refusing out-of-range chapters', () => {
  expect(storylineMatchForTarget({ chapter: 99, beatId: 'x' }, 4)).toBeUndefined()
  expect(storylineMatchForTarget({ chapter: 0 }, 4)).toBeUndefined()
  expect(storylineMatchForTarget({ chapter: 2, quote: 'q' }, 4)).toEqual({
    index: 1,
    paragraph: 'q',
    range: undefined,
  })
  const withPassage = {
    chapter: 1,
    passage: {
      chapter: 1,
      original: { Start: 3, End: 9 },
      normalized: { Start: 0, End: 6 },
      before: '',
      highlight: 'exact words',
      after: '',
    },
  }
  expect(storylineMatchForTarget(withPassage, 4)).toEqual({
    index: 0,
    paragraph: 'exact words',
    range: { Start: 3, End: 9 },
  })
})

it('provisions a session-bound analysis by POST with no through parameter', async () => {
  const fetchFn = vi.fn(async () =>
    Response.json({ analysis_id: 'ana-prov', created: true, extraction: 'started' }),
  ) as unknown as FetchLike
  const out = await provisionAnalysis(work, { start: true, fetchFn })
  expect(out).toMatchObject({ analysis_id: 'ana-prov', created: true, extraction: 'started' })
  const [url, init] = (fetchFn as unknown as ReturnType<typeof vi.fn>).mock.calls[0]
  expect(url).toBe('/works/work%201/sessions/sess%2F1/analyses')
  expect(url).not.toContain('through')
  expect(init?.method).toBe('POST')
  expect(JSON.parse(String(init?.body))).toEqual({ start: true })
})

it('resolves the 503 disabled-start receipt instead of losing the analysis', async () => {
  const fetchFn = vi.fn(async () =>
    Response.json(
      {
        analysis_id: 'ana-prov',
        created: false,
        extraction: 'disabled',
        error: { code: 'disabled', message: 'Extraction is disabled.' },
      },
      { status: 503 },
    ),
  ) as unknown as FetchLike
  const out = await provisionAnalysis(work, { start: true, fetchFn })
  expect(out.analysis_id).toBe('ana-prov')
  expect(out.extraction).toBe('disabled')
})

it('maps provisioning failures without an analysis_id to AtlasApiError', async () => {
  const fetchFn = vi.fn(async () =>
    Response.json({ error: { message: 'Book or session unavailable.' } }, { status: 404 }),
  ) as unknown as FetchLike
  await expect(provisionAnalysis(work, { fetchFn })).rejects.toMatchObject({
    message: 'Book or session unavailable.',
    status: 404,
  })
  await expect(provisionAnalysis(work, { fetchFn })).rejects.toBeInstanceOf(AtlasApiError)
})

it('sends the reader passcode header on provision only when one is set', async () => {
  const withPass = vi.fn(async () =>
    Response.json({ analysis_id: 'ana-prov', created: true, extraction: 'committed' }),
  ) as unknown as FetchLike
  await provisionAnalysis(work, { start: true, fetchFn: withPass, passcode: 's3cret' })
  const withHeaders = new Headers(
    (withPass as unknown as ReturnType<typeof vi.fn>).mock.calls[0][1]?.headers,
  )
  expect(withHeaders.get('X-Passcode')).toBe('s3cret')

  const withoutPass = vi.fn(async () =>
    Response.json({ analysis_id: 'ana-prov', created: true, extraction: 'committed' }),
  ) as unknown as FetchLike
  await provisionAnalysis(work, { start: true, fetchFn: withoutPass })
  const withoutHeaders = new Headers(
    (withoutPass as unknown as ReturnType<typeof vi.fn>).mock.calls[0][1]?.headers,
  )
  expect(withoutHeaders.get('X-Passcode')).toBeNull()
})

it('carries the passcode_required code on a gated provision refusal', async () => {
  const fetchFn = vi.fn(async () =>
    Response.json(
      { error: { code: 'passcode_required', message: 'a shared passcode is required' } },
      { status: 403 },
    ),
  ) as unknown as FetchLike
  await expect(provisionAnalysis(work, { fetchFn })).rejects.toMatchObject({
    status: 403,
    code: 'passcode_required',
  })
})

it('carries overview threads into normalised storyline data', () => {
  const data = normalizeOverview({
    ...overview,
    overview: {
      through_chapter: 2,
      characters: overview.overview!.characters,
      beats: overview.overview!.beats,
      threads: [
        { id: 'thread-1', title: 'The crossing', chapter: 2 },
        { id: '', title: 'Dropped' },
        null,
      ],
    },
  } as unknown as AtlasOverviewResponse)
  expect(data.threads).toEqual([{ id: 'thread-1', title: 'The crossing', chapter: 2 }])
})

it('serves deterministic, isolated fixture copies offline', async () => {
  const source = createFixtureStorylineSource()
  const first = await source.load(new AbortController().signal)
  const second = await source.load(new AbortController().signal)
  expect(second).toEqual(first)
  first.scenes.pop()
  expect((await source.load(new AbortController().signal)).scenes).toHaveLength(6)
  expect(denseStorylineData(30, 6).characters).toHaveLength(30)
})
