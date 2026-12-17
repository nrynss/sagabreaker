import { describe, expect, it } from 'vitest'
import type { Work } from '../ingest/client'
import { compactTokens, estimateLatency, estimateLine, formatElapsed, scopeTokens } from './progress'

const chapters = [1, 2, 3, 4].map((ordinal) => ({
  title: 'Chapter ' + ordinal,
  ordinal,
  start: (ordinal - 1) * 100,
  end: ordinal * 100,
  uncertain: false,
}))
const work: Work = {
  id: 'w',
  title: 'Book',
  session: 's',
  revision: 1,
  through: 0,
  ready: true,
  size_bytes: 400,
  estimated_tokens: 4_000_000,
  chapters,
}

describe('scopeTokens', () => {
  it('uses the whole-book estimate at the whole-book limit', () => {
    expect(scopeTokens(work)).toBe(4_000_000)
  })

  it('scales the estimate by the bytes through the limit', () => {
    expect(scopeTokens({ ...work, through: 1 })).toBe(1_000_000)
    expect(scopeTokens({ ...work, through: 3 })).toBe(3_000_000)
  })

  it('falls back to the byte estimate on an older server', () => {
    const { estimated_tokens: _, ...legacy } = work
    expect(scopeTokens({ ...legacy, through: 1 })).toBe(Math.ceil(100 / 3))
  })

  it('does not attribute the whole-book estimate to a partial scope it cannot place', () => {
    const { size_bytes: _, ...noSize } = work
    expect(scopeTokens({ ...noSize, through: 1 })).toBe(Math.ceil(100 / 3))
  })

  it('estimates from bytes when an EPUB chapter end is past the archive size', () => {
    // size_bytes is the compressed EPUB archive, while chapter offsets are
    // extracted text bytes: the scope end can be larger than the whole
    // "size". Scaling then would clamp to 1 and show the whole-book figure
    // for a one-chapter limit, so the scope's own bytes are estimated.
    const epub: Work = { ...work, size_bytes: 50, estimated_tokens: 4_000_000 }
    expect(scopeTokens({ ...epub, through: 1 })).toBe(Math.ceil(100 / 3))
    expect(scopeTokens({ ...epub, through: 1 })).not.toBe(4_000_000)
  })

  it('has no estimate without any size', () => {
    const { estimated_tokens: _, size_bytes: __, ...sizeless } = work
    expect(scopeTokens({ ...sizeless, chapters: [] })).toBeUndefined()
  })
})

describe('the waiting estimate', () => {
  it('keeps each measured book inside its displayed range', () => {
    // Bell 18 s, Sherlock 27–95 s, Bible 31–51 s, Mahabharata 142 s
    // (docs/evaluation.md), with the recorded token sizes.
    const bell = estimateLine(8_000)
    expect(bell).toContain('~8k tokens')
    expect(bell).toContain('under a minute')

    const sherlock = estimateLine(222_000)
    expect(sherlock).toContain('~222k tokens')
    expect(sherlock).toContain('1–2 minutes')

    expect(estimateLine(1_200_000)).toContain('under a minute')

    const mahabharata = estimateLine(3_600_000)
    expect(mahabharata).toContain('~3.6M tokens')
    expect(mahabharata).toContain('2–3 minutes')
  })

  it('grows with the book and stays ordered at the ends', () => {
    const small = estimateLatency(10_000)
    const large = estimateLatency(3_000_000)
    expect(large.low).toBeGreaterThan(small.low)
    expect(large.high).toBeGreaterThan(small.high)
    expect(estimateLatency(0).low).toBeLessThanOrEqual(estimateLatency(0).high)
    expect(estimateLatency(99_000_000).high).toBe(estimateLatency(4_000_000).high)
  })

  it('formats token counts compactly', () => {
    expect(compactTokens(700)).toBe('700')
    expect(compactTokens(8_000)).toBe('8k')
    expect(compactTokens(222_000)).toBe('222k')
    expect(compactTokens(3_600_000)).toBe('3.6M')
  })

  it('rounds the k/M boundary to M instead of printing 1000k', () => {
    expect(compactTokens(999_499)).toBe('999k')
    expect(compactTokens(999_999)).toBe('1M')
    expect(compactTokens(1_000_000)).toBe('1M')
  })
})

describe('formatElapsed', () => {
  it('renders mm:ss', () => {
    expect(formatElapsed(0)).toBe('0:00')
    expect(formatElapsed(9)).toBe('0:09')
    expect(formatElapsed(65)).toBe('1:05')
    expect(formatElapsed(3_600)).toBe('60:00')
  })
})
