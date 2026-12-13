import { afterEach, expect, it, vi } from 'vitest'
import {
  fetchRecap,
  generateRecap,
  lastSavedChapterFor,
  normalizeRecap,
  recapAnalysisIdFromSearch,
  recapMatchForStatement,
  recapModeLabel,
} from './api'
import { fixtureRecap, fixtureRecapForThrough } from './fixtures'
import type { FetchLike } from '../atlas/storyline/api'

const work = { id: 'work 1', session: 'sess/1' }

afterEach(() => vi.restoreAllMocks())

it('fetches the stored recap by encoded IDs only, with no through or name in the URL', async () => {
  const fetchFn = vi.fn(async () =>
    Response.json(fixtureRecap('restricted')),
  ) as unknown as FetchLike
  const recap = await fetchRecap(work, 'ana 1', undefined, fetchFn)
  expect(recap.mode).toBe('chapter')
  expect(recap.recent_events).toHaveLength(2)
  const [url, init] = (fetchFn as unknown as ReturnType<typeof vi.fn>).mock.calls[0]
  expect(url).toBe('/works/work%201/sessions/sess%2F1/recap?analysis_id=ana%201')
  expect(url).not.toContain('through')
  expect(url).not.toContain('Mina')
  expect(url).not.toContain('Lúcia')
  expect(init?.method).toBeUndefined()
  expect(init?.cache).toBe('no-store')
})

it('generates with analysis and scope revision only, under an idempotency key', async () => {
  const fetchFn = vi.fn(async () =>
    Response.json(fixtureRecap('entire_work'), { status: 200 }),
  ) as unknown as FetchLike
  const recap = await generateRecap(work, 'ana1', 3, 'key-1', undefined, fetchFn)
  expect(recap.mode).toBe('entire_work')
  const [url, init] = (fetchFn as unknown as ReturnType<typeof vi.fn>).mock.calls[0]
  expect(url).toBe('/works/work%201/sessions/sess%2F1/recap')
  expect(url).not.toContain('through')
  expect(init?.method).toBe('POST')
  expect(new Headers(init?.headers).get('Idempotency-Key')).toBe('key-1')
  expect(JSON.parse(init?.body as string)).toEqual({ analysis_id: 'ana1', scope_revision: 3 })
})

it('sends the reader passcode header on generate only when one is set', async () => {
  const withPass = vi.fn(async () =>
    Response.json(fixtureRecap('entire_work'), { status: 200 }),
  ) as unknown as FetchLike
  await generateRecap(work, 'ana1', 3, 'key-1', undefined, withPass, 's3cret')
  const withHeaders = new Headers(
    (withPass as unknown as ReturnType<typeof vi.fn>).mock.calls[0][1]?.headers,
  )
  expect(withHeaders.get('X-Passcode')).toBe('s3cret')
  expect(withHeaders.get('Idempotency-Key')).toBe('key-1')

  const withoutPass = vi.fn(async () =>
    Response.json(fixtureRecap('entire_work'), { status: 200 }),
  ) as unknown as FetchLike
  await generateRecap(work, 'ana1', 3, 'key-1', undefined, withoutPass)
  const withoutHeaders = new Headers(
    (withoutPass as unknown as ReturnType<typeof vi.fn>).mock.calls[0][1]?.headers,
  )
  expect(withoutHeaders.get('X-Passcode')).toBeNull()
})

it('generation validates key and scope revision before any fetch', async () => {
  const fetchFn = vi.fn(async () => Response.json({})) as unknown as FetchLike
  await expect(generateRecap(work, 'ana1', 1, '', undefined, fetchFn)).rejects.toMatchObject({
    status: 400,
  })
  await expect(generateRecap(work, 'ana1', 0, 'key-1', undefined, fetchFn)).rejects.toMatchObject({
    status: 400,
  })
  expect(fetchFn).not.toHaveBeenCalled()
})

it('normalises absent payloads to empty chapter-mode recaps', () => {
  const recap = normalizeRecap(null)
  expect(recap.mode).toBe('chapter')
  expect(recap.recent_events).toEqual([])
  expect(recap.suggestions).toEqual([])
  expect(recapModeLabel(recap)).toBe('Entire work')
  expect(recapModeLabel(fixtureRecap('restricted'))).toBe('Through chapter 2')
  expect(recapModeLabel(fixtureRecap('entire_work'))).toBe('Entire work')
})

it('reads the host analysis_id from the URL search string once', () => {
  expect(recapAnalysisIdFromSearch('?analysis_id=ana%201&state=ready')).toBe('ana 1')
  expect(recapAnalysisIdFromSearch('?state=ready')).toBe('')
  expect(recapAnalysisIdFromSearch('')).toBe('')
})

it('derives the last saved chapter from the session scope', () => {
  const chapters = [{}, {}, {}, {}] as never[]
  expect(lastSavedChapterFor({ through: 2, chapters })).toBe(2)
  expect(lastSavedChapterFor({ through: 0, chapters })).toBe(4)
})

it('maps statements to passage matches inside the work only', () => {
  const [statement] = fixtureRecap('restricted').recent_events
  // Fixture ranges are fabricated (Start 0 sentinel): no range is sent.
  expect(recapMatchForStatement(statement, 4)).toEqual({
    index: 0,
    paragraph: statement.passage?.highlight,
    range: undefined,
  })
  // A server passage range (Start inside the chapter) passes through.
  const serverStatement = {
    ...statement,
    passage: {
      ...statement.passage!,
      original: { Start: 120, End: 160 },
    },
  }
  expect(recapMatchForStatement(serverStatement, 4)?.range).toEqual({ Start: 120, End: 160 })
  expect(recapMatchForStatement({ ...statement, chapter: 5 }, 4)).toBeUndefined()
  expect(recapMatchForStatement({ ...statement, passage: undefined }, 4)?.paragraph).toBe(statement.quote)
})

it('filters fixtures honestly by through: 1 holds no later content, 4 is entire-work', () => {
  const through1 = fixtureRecapForThrough(1)
  expect(through1.mode).toBe('chapter')
  expect(through1.through_chapter).toBe(1)
  expect(through1.last_saved_chapter).toBe(1)
  expect([...through1.recent_events, ...through1.last_appearances, ...through1.open_threads].every(
    (s) => s.chapter <= 1,
  )).toBe(true)
  // Chapter-1 last appearances exist (Mina opens the office, Wren sets
  // down the token); the open thread only appears from chapter 2.
  expect(through1.last_appearances.map((s) => s.chapter)).toEqual([1, 1])
  expect(through1.last_appearances[0].text).toContain('Mina opened the ferry office')
  expect(through1.open_threads).toEqual([])
  expect(through1.suggestions).toContain('Ask about Mina')
  const raw1 = JSON.stringify(through1)
  expect(raw1).not.toContain('six passengers')
  expect(raw1).not.toContain('Mina read')
  expect(raw1).not.toContain('Lúcia')
  expect(raw1).not.toContain('seven')

  const through3 = fixtureRecapForThrough(3)
  expect(through3.mode).toBe('chapter')
  expect(JSON.stringify(through3)).toContain('seven passengers')
  expect(JSON.stringify(through3)).not.toContain('Lúcia')

  expect(fixtureRecapForThrough(4).mode).toBe('entire_work')
  expect(fixtureRecapForThrough(99).mode).toBe('entire_work')
  expect(fixtureRecapForThrough(0).mode).toBe('entire_work')
})

it('restricted fixture never names the future identity; entire-work may', () => {
  const restricted = fixtureRecap('restricted')
  expect(JSON.stringify(restricted)).not.toContain('Lúcia')
  expect(JSON.stringify(restricted)).not.toContain('seven')
  expect(restricted.last_appearances.map((s) => s.text)).toContain('Wren lifted the book to the light.')
  expect(restricted.open_threads).toHaveLength(1)
  expect(fixtureRecapForThrough(2).mode).toBe('chapter')
  expect(fixtureRecapForThrough(0).mode).toBe('entire_work')
  expect(JSON.stringify(fixtureRecap('entire_work'))).toContain('Lúcia Vale')
})
