import { describe, expect, it, vi } from 'vitest'
import {
  AuthApiError,
  fetchSession,
  signOut,
  startEmailSignIn,
  verifyEmailSignIn,
  type FetchLike,
} from './api'

function recorder(handler: (url: string, init?: RequestInit) => Response): {
  fetchFn: FetchLike
  calls: { url: string; init?: RequestInit }[]
} {
  const calls: { url: string; init?: RequestInit }[] = []
  const fetchFn: FetchLike = vi.fn(async (input, init) => {
    calls.push({ url: input, init })
    return handler(input, init)
  })
  return { fetchFn, calls }
}

describe('auth api client', () => {
  it('parses the session endpoint (enabled, disabled, signed out)', async () => {
    const enabled = recorder(() =>
      Response.json({ email_enabled: true, account: { email: 'a@x.dev' } }),
    )
    await expect(fetchSession(enabled.fetchFn)).resolves.toEqual({
      email_enabled: true,
      operator: false,
      account: { email: 'a@x.dev', operator: false },
    })
    expect(enabled.calls[0]?.url).toBe('/auth/session')

    const disabled = recorder(() => Response.json({ email_enabled: false, account: null }))
    await expect(fetchSession(disabled.fetchFn)).resolves.toEqual({
      email_enabled: false,
      operator: false,
      account: null,
    })

    const signedOut = recorder(() => Response.json({ email_enabled: true, account: null }))
    await expect(fetchSession(signedOut.fetchFn)).resolves.toEqual({
      email_enabled: true,
      operator: false,
      account: null,
    })

    // Operator flag (T9.2): either the account-level or the
    // top-level field marks the session as an operator.
    const operator = recorder(() =>
      Response.json({
        email_enabled: true,
        operator: true,
        account: { email: 'op@x.dev', operator: true },
      }),
    )
    await expect(fetchSession(operator.fetchFn)).resolves.toEqual({
      email_enabled: true,
      operator: true,
      account: { email: 'op@x.dev', operator: true },
    })
    const operatorTopOnly = recorder(() =>
      Response.json({ email_enabled: true, operator: true, account: { email: 'op@x.dev' } }),
    )
    await expect(fetchSession(operatorTopOnly.fetchFn)).resolves.toEqual({
      email_enabled: true,
      operator: true,
      account: { email: 'op@x.dev', operator: true },
    })
  })

  it('posts start, verify and logout with JSON bodies', async () => {
    const { fetchFn, calls } = recorder((url) =>
      url.includes('verify')
        ? Response.json({ email: 'a@x.dev' })
        : Response.json({ ok: true }),
    )
    await expect(startEmailSignIn('a@x.dev', fetchFn)).resolves.toEqual({ ok: true })
    await expect(verifyEmailSignIn('a@x.dev', '123456', fetchFn)).resolves.toEqual({
      email: 'a@x.dev',
    })
    await expect(signOut(fetchFn)).resolves.toEqual({ ok: true })
    expect(calls.map((c) => c.url)).toEqual([
      '/auth/email/start',
      '/auth/email/verify',
      '/auth/logout',
    ])
    expect(JSON.parse(String(calls[0]?.init?.body))).toEqual({ email: 'a@x.dev' })
    expect(JSON.parse(String(calls[1]?.init?.body))).toEqual({ email: 'a@x.dev', code: '123456' })
    expect(calls.every((c) => c.init?.method === 'POST')).toBe(true)
  })

  it('surfaces the generic refusal code and status', async () => {
    const { fetchFn } = recorder(() =>
      Response.json(
        { error: { code: 'invalid_code', message: 'That code is not right…' } },
        { status: 401 },
      ),
    )
    const err = await verifyEmailSignIn('a@x.dev', '000000', fetchFn).catch((e: unknown) => e)
    expect(err).toBeInstanceOf(AuthApiError)
    expect((err as AuthApiError).status).toBe(401)
    expect((err as AuthApiError).code).toBe('invalid_code')
  })
})
