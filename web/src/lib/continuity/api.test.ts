import { describe, expect, it, vi } from 'vitest'
import {
  continuityBase,
  continuityMatchForAlternative,
  continuityMatchForEvidence,
  fetchContinuity,
  normalizeContinuity,
} from './api'
import { fixtureContinuity, fixtureContinuityForThrough } from './fixtures'

function jsonResponse(status: number, body: unknown): Response {
  return {
    ok: status >= 200 && status < 300,
    status,
    json: async () => body,
  } as Response
}

const work = { id: 'w 1', session: 's/1' }

describe('continuity client', () => {
  it('builds the scoped atlas URL without sending a limit', () => {
    expect(continuityBase(work)).toBe('/works/w%201/sessions/s%2F1/atlas/continuity')
  })

  it('fetches and normalises tentative findings only', async () => {
    const fetchFn = vi.fn(async () =>
      jsonResponse(200, {
        findings: [
          ...(fixtureContinuity('entire_work').findings as unknown[]),
          { id: 'verdict', status: 'proven', kind: 'object', claim: 'must be dropped' },
          { id: 'bad-kind', status: 'tentative', kind: 'vibes', claim: 'kept as object' },
        ],
      }),
    )
    const out = await fetchContinuity(work, 'a1', undefined, fetchFn as never)
    expect(fetchFn).toHaveBeenCalledWith(
      '/works/w%201/sessions/s%2F1/atlas/continuity?analysis_id=a1',
      expect.objectContaining({ cache: 'no-store' }),
    )
    expect(out.findings).toHaveLength(2)
    const bell = out.findings.find((f) => f.id.startsWith('cont_'))
    expect(bell?.status).toBe('tentative')
    expect(bell?.evidence_a.chapter).toBe(2)
    expect(bell?.evidence_b.chapter).toBe(3)
    expect(out.findings.find((f) => f.id === 'bad-kind')?.kind).toBe('object')
  })

  it('maps evidence to host matches and refuses out-of-work chapters', () => {
    const finding = fixtureContinuity('entire_work').findings[0]
    expect(continuityMatchForEvidence(finding.evidence_a, 4)).toEqual(
      expect.objectContaining({ index: 1, paragraph: expect.stringContaining('exactly six') }),
    )
    expect(continuityMatchForEvidence({ ...finding.evidence_b, chapter: 9 }, 4)).toBeUndefined()
    expect(continuityMatchForAlternative(undefined, 4)).toBeUndefined()
  })

  it('fixture suppression: restricted scope is empty and leaks nothing', () => {
    expect(fixtureContinuityForThrough(2).findings).toEqual([])
    expect(fixtureContinuityForThrough(3).findings).toHaveLength(1)
    expect(JSON.stringify(fixtureContinuity('restricted'))).not.toContain('seven')
    expect(normalizeContinuity(null).findings).toEqual([])
  })
})
