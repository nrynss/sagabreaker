import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { render, screen, cleanup } from '@testing-library/svelte'
import userEvent from '@testing-library/user-event'
import App from '../../App.svelte'
import {
  estimateTokens,
  LATIN_BYTES_PER_TOKEN,
  OTHER_BYTES_PER_TOKEN,
  scriptBytes,
  fetchPublicWorks,
  formatTokenPercent,
  changeLimit,
  openWork,
  tokenContextPercent,
} from './client'
import shared from '../../../../testdata/tokens/estimate_cases.json'

const originalGetItem = window.localStorage.getItem.bind(window.localStorage)
beforeEach(() => {
  // This suite opens a remote work to exercise source highlight; a
  // remembered whole-book choice keeps T9.7's gate out of the way.
  vi.spyOn(window.localStorage, 'getItem').mockImplementation((key: string) => {
    if (key.startsWith('sagabreaker:opening:'))
      return JSON.stringify({ choice: 'whole', through: 0 })
    return originalGetItem(key)
  })
})
afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
})

const work = {
  id: 'f'.repeat(32),
  session: 'e'.repeat(32),
  title: 'The tide',
  through: 0,
  revision: 1,
  ready: true,
  chapters: [{ ordinal: 1, title: 'Chapter 1', start: 0, end: 35, uncertain: false }],
}

it('loads public IDs and rejects unsupported or oversized files before sending', async () => {
  const spy = vi.spyOn(window, 'fetch').mockResolvedValue(Response.json(work))
  const signal = new AbortController().signal
  await openWork({ id: work.id }, 1, signal)
  expect(spy.mock.calls[0][0]).toBe('/works/' + work.id + '/open?through=1')
  expect(() => openWork({ file: new File(['pdf'], 'a.pdf') }, 0, signal)).toThrow(/txt/)
  expect(() =>
    openWork({ file: new File([new Uint8Array(50 * 1024 * 1024 + 1)], 'a.txt') }, 0, signal),
  ).toThrow(/50 MB/)
  expect(spy).toHaveBeenCalledTimes(1)
})

it('estimates tokens realistically with a margin against the 4M context', () => {
  // Latin text: 3 bytes per token, which is more cautious than the measured 3.66-4.14.
  expect(estimateTokens(58_400)).toBe(19_467)
  expect(tokenContextPercent(2_600_000)).toBeCloseTo(21.67, 1)
  expect(formatTokenPercent(58_400)).toBe('0.5%')
  expect(formatTokenPercent(2_600_000)).toBe('22%')
  expect(formatTokenPercent(1_000)).toBe('<0.1%')
  expect(formatTokenPercent(120_000)).toBe('1.0%')
  expect(formatTokenPercent(12_000_000)).toBe('100%')
  // Non-Latin bytes count one token each.
  expect(estimateTokens(300, 300)).toBe(300)
  expect(estimateTokens(300, 0)).toBe(100)
  // The King James Bible and Monte Cristo (about 2.7 MB of text).
  expect(estimateTokens(4_336_576)).toBe(1_445_526)
  expect(formatTokenPercent(4_336_576)).toBe('36%')
  expect(estimateTokens(2_700_000)).toBe(900_000)
})

it('matches the Go estimate on the shared cases', () => {
  expect(shared.latin_bytes_per_token).toBe(LATIN_BYTES_PER_TOKEN)
  expect(shared.other_bytes_per_token).toBe(OTHER_BYTES_PER_TOKEN)
  expect(shared.cases.length).toBeGreaterThan(5)
  for (const c of shared.cases) {
    const { latin, other } = scriptBytes(c.text)
    expect({ name: c.name, latin, other, tokens: estimateTokens(latin + other, other) }).toEqual({
      name: c.name,
      latin: c.latin_bytes,
      other: c.other_bytes,
      tokens: c.tokens,
    })
  }
})

it('POSTs the single reading limit and returns the new scope', async () => {
  const limited = { ...work, through: 2, revision: 2 }
  const spy = vi.spyOn(window, 'fetch').mockResolvedValue(Response.json(limited))
  const next = await changeLimit(work, 2)
  expect(spy.mock.calls[0][0]).toBe('/works/' + work.id + '/sessions/' + work.session + '/limit')
  const options = spy.mock.calls[0][1] as RequestInit
  expect(options.method).toBe('POST')
  expect(JSON.parse(String(options.body))).toEqual({ revision: work.revision, through: 2 })
  expect(next).toEqual(limited)
})

it.each([
  [400, { error: { message: 'Check the request and chapter limit.' } }, /chapter limit/],
  [409, {}, /changed elsewhere/],
] as const)('surfaces a refused limit (%i)', async (status, body, message) => {
  vi.spyOn(window, 'fetch').mockResolvedValue(Response.json(body, { status }))
  await expect(changeLimit(work, 3)).rejects.toThrow(message)
})

it('fetches the public library shelf', async () => {
  const shelf = [
    { id: 'a'.repeat(32), title: 'Shelf Tale', size_bytes: 58400, chapter_count: 2 },
  ]
  const spy = vi.spyOn(window, 'fetch').mockResolvedValue(Response.json({ works: shelf }))
  await expect(fetchPublicWorks()).resolves.toEqual(shelf)
  expect(spy.mock.calls[0][0]).toBe('/works/public')
})

it('sends .epub uploads as application/epub+zip multipart parts', async () => {
  const spy = vi.spyOn(window, 'fetch').mockResolvedValue(Response.json(work))
  const signal = new AbortController().signal
  await openWork({ file: new File(['PK\x03\x04fake'], 'bell.epub') }, 0, signal)
  expect(spy).toHaveBeenCalledTimes(1)
  const options = spy.mock.calls[0][1] as RequestInit
  const body = options.body as FormData
  const part = body.get('file') as File
  expect(part.name).toBe('bell.epub')
  expect(part.type).toBe('application/epub+zip')
})

it.each([false, true])('highlights original UTF-8 text, preamble = %s', async (preamble) => {
  const user = userEvent.setup()
  const before = (preamble ? 'Prologue' : 'Chapter 1') + '\n\nCafé 🌊 greeted '
  const highlight = 'Lúcia'
  const after = preamble ? '.\nChapter 1\nBody.' : '.'
  const start = new TextEncoder().encode(before).length
  const end = start + new TextEncoder().encode(highlight).length
  const requests: string[] = []
  vi.spyOn(window, 'fetch').mockImplementation(async (url) => {
    requests.push(String(url))
    if (String(url).startsWith('/works?')) {
      const chapter = {
        ...work.chapters[0],
        start: preamble ? end + 2 : 0,
        end: end + new TextEncoder().encode(after).length,
      }
      return Response.json({ ...work, chapters: [chapter] })
    }
    if (String(url).includes('/find?'))
      return Response.json({
        status: 'exact',
        passage: { chapter: 1, before, highlight, after, original: { Start: start, End: end } },
      })
    return Response.json(
      String(url).includes('&start=')
        ? { before, highlight, after }
        : { before: before + highlight + after, highlight: '', after: '' },
    )
  })
  render(App)
  const dialogs = document.querySelectorAll('dialog')
  for (const dialog of dialogs) {
    dialog.showModal = () => {
      dialog.open = true
    }
    dialog.close = () => {
      dialog.open = false
    }
  }
  const original = HTMLElement.prototype.scrollIntoView
  HTMLElement.prototype.scrollIntoView = vi.fn()
  try {
    await user.click(screen.getByRole('button', { name: 'Open book' }))
    await user.type(screen.getByLabelText('Book text'), 'Café greeted Lúcia.')
    await user.click(screen.getByRole('button', { name: 'Start reading' }))
    await screen.findByText(preamble ? /Prologue/ : /Café 🌊 greeted/, { selector: '.description p' })
    await user.click(screen.getByRole('button', { name: 'Find phrase' }))
    await user.type(screen.getByRole('textbox', { name: 'Ask a question' }), 'Lúcia{Enter}')
    await user.click(await screen.findByRole('button', { name: 'Chapter 1' }))
    expect((await screen.findByText(highlight, { selector: 'mark' })).textContent).toBe(highlight)
    expect(requests.at(-1)).toContain('revision=1&chapter=1&start=' + start + '&end=' + end)
  } finally {
    HTMLElement.prototype.scrollIntoView = original
  }
})
