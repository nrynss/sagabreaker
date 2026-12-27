import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

const sdk = vi.hoisted(() => ({
  __loaded: false,
  init: vi.fn(),
  capture: vi.fn(),
  register: vi.fn(),
  identify: vi.fn(),
  reset: vi.fn(),
}))
vi.mock('posthog-js', () => ({ default: sdk }))

async function load(token: string) {
  vi.resetModules()
  vi.stubEnv('VITE_PUBLIC_POSTHOG_PROJECT_TOKEN', token)
  return import('./posthog')
}

describe('usage events', () => {
  beforeEach(() => {
    sdk.__loaded = false
    sdk.init.mockImplementation(() => {
      sdk.__loaded = true
    })
  })
  afterEach(() => {
    vi.unstubAllEnvs()
    vi.clearAllMocks()
  })

  it('does nothing without a token', async () => {
    const events = await load('')
    events.track('book_opened')
    events.markOperator(true)
    events.forgetVisitor()
    expect(events.analyticsEnabled).toBe(false)
    expect(sdk.init).not.toHaveBeenCalled()
    expect(sdk.capture).not.toHaveBeenCalled()
  })

  it('keeps everything that reads the page off, whatever the project says', async () => {
    const events = await load('phc_test')
    expect(events.analyticsEnabled).toBe(true)
    expect(sdk.init).toHaveBeenCalledWith(
      'phc_test',
      expect.objectContaining({
        autocapture: false,
        rageclick: false,
        capture_dead_clicks: false,
        capture_heatmaps: false,
        disable_session_recording: true,
        disable_surveys: true,
        advanced_disable_flags: true,
        disable_external_dependency_loading: true,
        respect_dnt: true,
        opt_out_persistence_by_default: true,
      }),
    )
  })

  it('never identifies a reader', async () => {
    const events = await load('phc_test')
    events.markOperator(false)
    events.track('account_signed_in')
    expect(sdk.register).toHaveBeenCalledWith({ operator: false })
    expect(sdk.identify).not.toHaveBeenCalled()
  })

  it('starts new ids on sign-out, the device one included', async () => {
    const events = await load('phc_test')
    events.forgetVisitor()
    expect(sdk.reset).toHaveBeenCalledWith(true)
  })

  it('sends errors without their message or the page query', async () => {
    const { scrub } = await load('phc_test')
    const sent = scrub({
      uuid: 'u',
      event: '$exception',
      properties: {
        $exception_steps: ['secret'],
        $exception_list: [
          {
            type: 'SyntaxError',
            value: 'Unexpected token, "Alice went" is not valid JSON',
            stacktrace: {
              type: 'raw',
              frames: [
                { filename: 'noo" is not valid JSON' },
                { filename: 'https://x.dev/?work=secret', lineno: 3 },
              ],
            },
          },
          { type: 'Error', value: 'secret' },
        ],
      },
    } as never)
    expect(sent?.properties).toEqual({
      $exception_list: [
        {
          type: 'SyntaxError',
          value: '',
          stacktrace: { type: 'raw', frames: [{ filename: 'https://x.dev/', lineno: 3 }] },
        },
        { type: 'Error', value: '' },
      ],
    })
  })

  it('cuts the query and hash from every address', async () => {
    const { scrub } = await load('phc_test')
    const event = {
      uuid: 'u',
      event: '$pageview',
      properties: {
        $current_url: 'https://x.dev/?work=secret#p2',
        $session_entry_url: 'https://x.dev/?work=secret',
        $referrer: 'https://x.dev/future?a=1',
        source: 'shelf?',
      },
      $set_once: { $initial_current_url: 'https://x.dev/?work=secret' },
    }
    const sent = scrub(event as never)
    expect(sent?.properties).toEqual({
      $current_url: 'https://x.dev/',
      $session_entry_url: 'https://x.dev/',
      $referrer: 'https://x.dev/future',
      source: 'shelf?',
    })
    expect(sent?.$set_once).toEqual({ $initial_current_url: 'https://x.dev/' })
  })
})
