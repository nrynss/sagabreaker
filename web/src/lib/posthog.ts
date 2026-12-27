import posthog from 'posthog-js'
import type { CaptureResult } from 'posthog-js'

const token = import.meta.env.VITE_PUBLIC_POSTHOG_PROJECT_TOKEN
const host = import.meta.env.VITE_PUBLIC_POSTHOG_HOST

/** Whether this build sends usage events. The page says so when it does. */
export const analyticsEnabled = Boolean(token)

/** Addresses can hold a book or analysis id (`?work=…`): keep only the path. */
function withoutQuery(properties: Record<string, unknown> | undefined): void {
  if (!properties) return
  for (const [key, value] of Object.entries(properties)) {
    if (/(url|referrer)$/.test(key) && typeof value === 'string')
      properties[key] = value.replace(/[?#].*$/, '')
  }
}

export function scrub(event: CaptureResult | null): CaptureResult | null {
  if (!event) return event
  withoutQuery(event.properties)
  withoutQuery(event.$set)
  withoutQuery(event.$set_once)
  return event
}

// Readers open private books here, and erasing a book must erase every copy
// (docs/privacy-erase.md). So nothing that reads the page itself may be on:
// only the named events, page views and uncaught errors are sent. The PostHog
// project could switch some of these on from its own settings, so the page does
// not fetch those settings (`advanced_disable_flags`).
if (token) {
  posthog.init(token, {
    api_host: host || undefined,
    defaults: '2026-08-30',
    autocapture: false,
    rageclick: false,
    capture_dead_clicks: false,
    capture_heatmaps: false,
    disable_session_recording: true,
    disable_surveys: true,
    advanced_disable_flags: true,
    respect_dnt: true,
    before_send: scrub,
    capture_exceptions: true,
  })
} else if (import.meta.env.DEV && !import.meta.env.VITEST) {
  console.warn('Usage events are off: VITE_PUBLIC_POSTHOG_PROJECT_TOKEN is not set.')
}

/**
 * Mark this browser's events as the operator's own, so they can be filtered
 * out. Readers are never identified: PostHog knows a browser only by the
 * random id it makes itself. Do not send the email address or the account id,
 * which is a hash of the address.
 */
export function markOperator(operator: boolean): void {
  if (!token || !posthog.__loaded) return
  posthog.register({ operator })
}

/**
 * Capture a custom event. A no-op until PostHog is initialised (no token, or
 * tests), so call sites never need their own guard. Never pass an email
 * address, or book, question or answer text.
 */
export function track(event: string, properties?: Record<string, unknown>): void {
  if (!token || !posthog.__loaded) return
  posthog.capture(event, properties)
}

/** Start a new random id on sign-out, so the next visitor starts clean. */
export function forgetVisitor(): void {
  if (!token || !posthog.__loaded) return
  posthog.reset()
}
