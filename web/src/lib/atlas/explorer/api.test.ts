import { afterEach, expect, it, vi } from 'vitest'
import {
  fetchRelations,
  overviewCastCharacters,
  requestChapterDetail,
  resolveMentions,
  resolveMentionsLocal,
  segmentAnswerByMentions,
  visibleCastCharacters,
} from './api'
import type { FetchLike } from '../storyline/api'
import { fixtureExplorerData, fixtureAnswerText } from './fixtures'
import { fixtureStorylineData } from '../storyline/fixtures'

const work = { id: 'work 1', session: 'sess/1' }

afterEach(() => vi.restoreAllMocks())

it('requests relations as a stored GET with as_of params and never a through value', async () => {
  const fetchFn = vi.fn(async () =>
    Response.json({
      through_chapter: 4,
      as_of_scene_id: 'scene 1',
      transitions: [
        { id: 'r1', from_character_id: 'mina', to_character_id: 'wren', kind: 'ally', direction: 'mutual', chapter: 1 },
      ],
      edges: [],
    }),
  ) as unknown as FetchLike
  const view = await fetchRelations(work, 'ana 1', { asOfScene: 'scene 1' }, undefined, fetchFn)
  expect(view.transitions).toHaveLength(1)
  const [url, init] = (fetchFn as unknown as ReturnType<typeof vi.fn>).mock.calls[0]
  expect(url).toBe('/works/work%201/sessions/sess%2F1/atlas/relations?analysis_id=ana%201&as_of_scene=scene%201')
  expect(url).not.toContain('through')
  expect(init?.method).toBeUndefined()
  expect(init?.cache).toBe('no-store')
})

it('posts resolve-mentions with the analysis id and text only', async () => {
  const fetchFn = vi.fn(async () =>
    Response.json({ mentions: [{ text: 'Mina', resolved: true, character_id: 'mina' }] }),
  ) as unknown as FetchLike
  const mentions = await resolveMentions(work, 'ana1', 'Mina smiled.', undefined, fetchFn)
  expect(mentions).toEqual([{ text: 'Mina', resolved: true, character_id: 'mina' }])
  const [url, init] = (fetchFn as unknown as ReturnType<typeof vi.fn>).mock.calls[0]
  expect(url).toBe('/works/work%201/sessions/sess%2F1/atlas/resolve-mentions')
  expect(init?.method).toBe('POST')
  expect(JSON.parse(init?.body as string)).toEqual({ analysis_id: 'ana1', text: 'Mina smiled.' })
})

it('detail promotion posts chapter selection with idempotency key and no through', async () => {
  const fetchFn = vi.fn(async () => Response.json({ id: 'job1', status: 'queued' }, { status: 202 })) as unknown as FetchLike
  const job = await requestChapterDetail(work, 'ana1', 2, { chapter: 2 }, 'key-1', undefined, fetchFn)
  expect(job).toMatchObject({ id: 'job1', status: 'queued' })
  const [url, init] = (fetchFn as unknown as ReturnType<typeof vi.fn>).mock.calls[0]
  expect(url).toBe('/works/work%201/sessions/sess%2F1/atlas/detail')
  expect(init?.method).toBe('POST')
  expect(new Headers(init?.headers).get('Idempotency-Key')).toBe('key-1')
  expect(JSON.parse(init?.body as string)).toEqual({ analysis_id: 'ana1', scope_revision: 2, chapter: 2 })
})

it('sends the reader passcode header on detail promotion only when one is set', async () => {
  const withPass = vi.fn(async () => Response.json({ id: 'job1', status: 'queued' }, { status: 202 })) as unknown as FetchLike
  await requestChapterDetail(work, 'ana1', 2, { chapter: 2 }, 'key-1', undefined, withPass, 's3cret')
  expect(
    new Headers((withPass as unknown as ReturnType<typeof vi.fn>).mock.calls[0][1]?.headers).get(
      'X-Passcode',
    ),
  ).toBe('s3cret')

  const withoutPass = vi.fn(async () => Response.json({ id: 'job1', status: 'queued' }, { status: 202 })) as unknown as FetchLike
  await requestChapterDetail(work, 'ana1', 2, { chapter: 2 }, 'key-1', undefined, withoutPass)
  expect(
    new Headers((withoutPass as unknown as ReturnType<typeof vi.fn>).mock.calls[0][1]?.headers).get(
      'X-Passcode',
    ),
  ).toBeNull()
})

it('detail promotion validates key and scope revision before any fetch', async () => {
  const fetchFn = vi.fn(async () => Response.json({ id: 'job1' })) as unknown as FetchLike
  await expect(requestChapterDetail(work, 'ana1', 2, { chapter: 2 }, '', undefined, fetchFn)).rejects.toMatchObject({
    status: 400,
  })
  await expect(
    requestChapterDetail(work, 'ana1', 2, { chapter: 2 }, 'x'.repeat(300), undefined, fetchFn),
  ).rejects.toMatchObject({ status: 400 })
  await expect(requestChapterDetail(work, 'ana1', 0, { chapter: 2 }, 'key-1', undefined, fetchFn)).rejects.toMatchObject({
    status: 400,
  })
  await expect(
    requestChapterDetail(work, 'ana1', 2, { chapter: 2 }, 'k'.repeat(257), undefined, fetchFn),
  ).rejects.toMatchObject({ status: 400 })
  expect(fetchFn).not.toHaveBeenCalled()

  // The server cap is 256 chars: a 200-char key passes validation.
  const okFetch = vi.fn(async () => Response.json({ id: 'job-ok', status: 'queued' }, { status: 202 })) as unknown as FetchLike
  const job = await requestChapterDetail(work, 'ana1', 2, { chapter: 2 }, 'k'.repeat(200), undefined, okFetch)
  expect(job).toMatchObject({ id: 'job-ok' })
  expect(okFetch).toHaveBeenCalledTimes(1)
})

it('local resolver NFC-composes tokens so NFD names resolve', () => {
  const cast = [{ id: 'lucia', name: 'Lúcia Vale' }]
  const nfdText = 'Lu' + String.fromCharCode(0x301) + 'cia Vale smiled at Mina.'
  expect(resolveMentionsLocal(nfdText, cast)).toEqual([
    { text: 'Lúcia Vale', resolved: true, character_id: 'lucia' },
  ])
})

it('overview cast resolves mention-only characters like Teo', () => {
  const cast = overviewCastCharacters(fixtureExplorerData('whole'))
  expect(cast.map((c) => c.id)).toContain('teo')
  expect(resolveMentionsLocal('Teo is still in Reykjavík, Mina said.', cast)).toEqual([
    { text: 'Teo', resolved: true, character_id: 'teo' },
    { text: 'Mina', resolved: true, character_id: 'mina' },
  ])
})

it('local resolver: longest phrase wins, shared alias stays ambiguous', () => {
  const cast = [
    { id: 'ana', name: 'Ana Ruiz', aliases: ['Captain'] },
    { id: 'bea', name: 'Ana' },
    { id: 'tomas', name: 'Tomas Vale', aliases: ['Captain'] },
    { id: 'mina', name: 'Mina' },
  ]
  const mentions = resolveMentionsLocal('Ana Ruiz smiled. Ana left. Captain Mina waved at Admina.', cast)
  expect(mentions).toEqual([
    { text: 'Ana Ruiz', resolved: true, character_id: 'ana' },
    { text: 'Ana', resolved: true, character_id: 'bea' },
    { text: 'Captain', resolved: false, ambiguous: true, candidates: ['ana', 'tomas'] },
    { text: 'Mina', resolved: true, character_id: 'mina' },
  ])
})

it('local resolver never resolves names outside the visible cast', () => {
  const restricted = visibleCastCharacters(fixtureExplorerData('restricted'))
  // "Lúcia Vale" reveals only in chapter 4: under restriction the
  // resolver's cast simply does not contain her.
  expect(resolveMentionsLocal('Lúcia Vale smiled at Wren.', restricted)).toEqual([
    { text: 'Wren', resolved: true, character_id: 'wren' },
  ])
  const whole = visibleCastCharacters(fixtureExplorerData('whole'))
  expect(resolveMentionsLocal(fixtureAnswerText, whole)).toEqual([
    { text: 'Mina', resolved: true, character_id: 'mina' },
    { text: 'Captain', resolved: false, ambiguous: true, candidates: ['ana', 'tomas'] },
    { text: 'Wren', resolved: true, character_id: 'wren' },
  ])
})

it('segments repeated mentions in order and leaves unlisted names plain', () => {
  const segments = segmentAnswerByMentions('Mina waved, then Mina smiled at Teo.', [
    { text: 'Mina', resolved: true, character_id: 'mina' },
    { text: 'Mina', resolved: true, character_id: 'mina' },
  ])
  expect(segments.map((s) => s.text).join('')).toBe('Mina waved, then Mina smiled at Teo.')
  expect(segments.filter((s) => s.mention?.resolved)).toHaveLength(2)
  expect(segments.some((s) => s.text.includes('Teo') && !s.mention)).toBe(true)
})

it('visible cast excludes mention-only characters but falls back to cast without scenes', () => {
  const visible = visibleCastCharacters(fixtureStorylineData()).map((c) => c.id)
  expect(visible).not.toContain('teo')
  expect(visible).toContain('mina')
  const noScenes = fixtureStorylineData()
  noScenes.scenes = []
  expect(visibleCastCharacters(noScenes).map((c) => c.id)).toContain('teo')
})
