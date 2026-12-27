import posthog from 'posthog-js'

const token = import.meta.env.VITE_PUBLIC_POSTHOG_PROJECT_TOKEN
const host = import.meta.env.VITE_PUBLIC_POSTHOG_HOST

// A missing token must never break a build or production boot: production
// stays a no-op, development fails loudly.
if (token) {
  posthog.init(token, {
    api_host: host || undefined,
    defaults: '2026-08-30',
    // Hooks window.onerror and window.onunhandledrejection so uncaught
    // errors are sent as $exception events.
    capture_exceptions: true,
    // Structured log export. Only lines sent through `log()` below reach
    // PostHog; console capture is deliberately left off.
    logs: {
      serviceName: 'sagabreaker-web',
      environment: import.meta.env.MODE,
    },
  })
} else if (import.meta.env.DEV && !import.meta.env.VITEST) {
  throw new Error(
    'VITE_PUBLIC_POSTHOG_PROJECT_TOKEN variable required by PostHog is missing or un-configured, this causes events to be silently missed. This error stops appearing once VITE_PUBLIC_POSTHOG_PROJECT_TOKEN is configured',
  )
}

/**
 * Tie the current browser to a signed-in account. The distinct id is the
 * account's stable id when the session exposes one; the session payload
 * currently carries only the email, so that is the fallback. Email and
 * operator flag go on the person, never on events. Safe to call again for
 * the same account (a page reload): it is skipped once already identified.
 */
export function identifyAccount(account: { id?: string; email: string; operator?: boolean }): void {
  if (!token || !posthog.__loaded) return
  const distinctId = account.id || account.email
  if (!distinctId || posthog.get_distinct_id() === distinctId) return
  posthog.identify(distinctId, { email: account.email, operator: account.operator === true })
}

/**
 * Capture a custom event. A no-op until PostHog is initialised (no token, or
 * tests), so call sites never need their own guard. Never pass PII in props.
 */
export function track(event: string, properties?: Record<string, unknown>): void {
  if (!token || !posthog.__loaded) return
  posthog.capture(event, properties)
}

/**
 * Send a purpose-written structured log line to PostHog Logs. A no-op until
 * PostHog is initialised. Never pass secrets, request bodies, book or question
 * text, or user data in attributes.
 */
export function log(
  level: 'info' | 'warn' | 'error',
  message: string,
  attributes?: Record<string, string | number | boolean>,
): void {
  if (!token || !posthog.__loaded) return
  try {
    posthog.logger[level](message, attributes)
  } catch {
    // Logging must never disturb the app.
  }
}

/** Forget the identified account on sign-out so the next visitor starts clean. */
export function resetAccount(): void {
  if (!token || !posthog.__loaded) return
  posthog.reset()
}

export default posthog
