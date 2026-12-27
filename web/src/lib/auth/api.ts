import { apiErrorCode, type FetchLike } from '../atlas/storyline/api'

export type { FetchLike }

/**
 * Email sign-in client (T9.1). The server owns every secret and every
 * decision: starting a sign-in always answers the same generic
 * `{ ok: true }` (a suppressed send stores an unmatchable code), and
 * a wrong code always answers the same generic 401 — this client
 * therefore never branches on why a code failed. Session state comes
 * from `GET /auth/session` on load; when email is disabled there
 * (`email_enabled: false`) the caller hides the sign-in UI entirely.
 */

export interface AccountSession {
  email_enabled: boolean
  /**
   * Whether the signed-in account's email is on the server-side
   * operator allowlist (T9.2). Computed server-side on every
   * session read; false when signed out or absent from the
   * response. Only gates the Publish affordance — the publish
   * endpoint re-checks server-side.
   */
  operator: boolean
  account: { id?: string; email: string; operator: boolean } | null
}

export class AuthApiError extends Error {
  constructor(
    message: string,
    readonly status: number,
    /** Server error code (`error.code`), e.g. `invalid_code`. */
    readonly code?: string,
  ) {
    super(message)
  }
}

async function postJson<T>(
  url: string,
  body: unknown,
  fetchFn: FetchLike | undefined,
): Promise<T> {
  const doFetch: FetchLike = fetchFn ?? ((input, init) => fetch(input, init))
  const response = await doFetch(url, {
    method: 'POST',
    cache: 'no-store',
    headers: { Accept: 'application/json', 'Content-Type': 'application/json' },
    body: JSON.stringify(body),
  })
  const data: unknown = await response.json().catch(() => null)
  if (!response.ok) {
    const message =
      data && typeof data === 'object' && 'error' in data
        ? ((data as { error?: { message?: string } }).error?.message ?? undefined)
        : undefined
    throw new AuthApiError(message ?? 'Sign-in unavailable.', response.status, apiErrorCode(data))
  }
  return data as T
}

/** Current sign-in state; throws when the endpoint is unreachable. */
export async function fetchSession(fetchFn?: FetchLike): Promise<AccountSession> {
  const doFetch: FetchLike = fetchFn ?? ((input, init) => fetch(input, init))
  const response = await doFetch('/auth/session', {
    cache: 'no-store',
    headers: { Accept: 'application/json' },
  })
  const data: unknown = await response.json().catch(() => null)
  if (!response.ok || !data || typeof data !== 'object') {
    throw new AuthApiError('Sign-in unavailable.', response.status, apiErrorCode(data))
  }
  const session = data as Partial<AccountSession>
  const account =
    session.account && typeof session.account.email === 'string'
      ? {
          // Stable account id when the server exposes one; the session
          // payload currently carries only the email.
          ...(typeof session.account.id === 'string' && session.account.id
            ? { id: session.account.id }
            : {}),
          email: session.account.email,
          operator: session.account.operator === true || session.operator === true,
        }
      : null
  return {
    email_enabled: session.email_enabled === true,
    operator: account?.operator ?? false,
    account,
  }
}

/** Ask for a one-time code. Always resolves generically server-side. */
export async function startEmailSignIn(
  email: string,
  fetchFn?: FetchLike,
): Promise<{ ok: boolean }> {
  return postJson('/auth/email/start', { email }, fetchFn)
}

/** Verify a code; on success the server sets the account cookie. */
export async function verifyEmailSignIn(
  email: string,
  code: string,
  fetchFn?: FetchLike,
): Promise<{ email: string }> {
  return postJson('/auth/email/verify', { email, code }, fetchFn)
}

/** Revoke the current account session (anonymous cookie untouched). */
export async function signOut(fetchFn?: FetchLike): Promise<{ ok: boolean }> {
  return postJson('/auth/logout', {}, fetchFn)
}
