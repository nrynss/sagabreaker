import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { cleanup, fireEvent, render, screen, within } from '@testing-library/svelte'
import userEvent from '@testing-library/user-event'
import { tick } from 'svelte'
import App from './App.svelte'
import { books } from './lib/fixtures'
import {
  loadPlaces,
  loadSettings,
  PLACES_KEY,
  SETTINGS_KEY,
} from './lib/reader/reading-settings'

// Node 26 exposes a global `localStorage` getter that shadows jsdom's
// (and throws without --localstorage-file). Stub a browser-like store
// so reload is simulated by unmount/remount with the same storage.
let stored = new Map<string, string>()
const browserStorage = {
  getItem: (key: string) => stored.get(key) ?? null,
  setItem: (key: string, value: string) => void stored.set(key, String(value)),
  removeItem: (key: string) => void stored.delete(key),
  clear: () => stored.clear(),
  key: (index: number) => Array.from(stored.keys())[index] ?? null,
  get length() {
    return stored.size
  },
}

beforeEach(() => {
  stored = new Map()
  vi.stubGlobal('localStorage', browserStorage)
  // afterEach's unstubAllGlobals also removes the suite's matchMedia.
  vi.stubGlobal('matchMedia', (query: string) => ({
    matches: false,
    media: query,
    addEventListener: vi.fn(),
    removeEventListener: vi.fn(),
  }))
  // jsdom has no layout: centring a quote must not throw.
  Element.prototype.scrollIntoView = vi.fn()
})

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  delete document.documentElement.dataset.theme
  window.history.replaceState({}, '', '/')
  vi.restoreAllMocks()
})

async function openDemo(user = userEvent.setup()) {
  const bundled = screen.queryByRole('button', { name: /bundled demo/i })
  if (!bundled) return
  await user.click(bundled)
  expect(await screen.findByRole('heading', { name: books[0].chapters[0].title })).toBeTruthy()
}

const pane = () => screen.getByLabelText('Chapter text')

async function settingsPanel(user: ReturnType<typeof userEvent.setup>) {
  await user.click(screen.getByRole('button', { name: 'Reading settings' }))
  return screen.getByRole('dialog', { name: 'Reading settings' })
}

it('validates stored preferences and ignores malformed places', () => {
  localStorage.setItem(
    SETTINGS_KEY,
    JSON.stringify({ textSize: 'huge', lineSpacing: 'roomy', theme: 'sepia' }),
  )
  localStorage.setItem(PLACES_KEY, JSON.stringify({ 'work0:0': 120, 'work0:1': 'x' }))
  expect(loadSettings()).toEqual({
    textSize: 'medium',
    lineSpacing: 'roomy',
    margins: 'medium',
    theme: 'sepia',
  })
  expect(loadPlaces()).toEqual({ 'work0:0': 120 })
})

it('applies all four settings at once, persists them, and survives a reload', async () => {
  const user = userEvent.setup()
  const first = render(App)
  await openDemo(user)

  const panel = await settingsPanel(user)
  await user.click(within(panel).getByRole('button', { name: 'Large' }))
  await user.click(within(panel).getByRole('button', { name: 'Roomy' }))
  await user.click(within(panel).getByRole('button', { name: 'Wide' }))
  await user.click(within(panel).getByRole('button', { name: /Sepia/ }))

  expect(pane().getAttribute('data-text-size')).toBe('large')
  expect(pane().getAttribute('data-line-spacing')).toBe('roomy')
  expect(pane().getAttribute('data-margins')).toBe('wide')
  expect(document.documentElement.dataset.theme).toBe('sepia')
  expect(loadSettings()).toEqual({
    textSize: 'large',
    lineSpacing: 'roomy',
    margins: 'wide',
    theme: 'sepia',
  })

  first.unmount()
  render(App)
  // A saved theme paints on mount, before the reader is even opened.
  expect(document.documentElement.dataset.theme).toBe('sepia')
  await openDemo(user)
  expect(pane().getAttribute('data-text-size')).toBe('large')
  const reopened = await settingsPanel(user)
  for (const name of ['Large', 'Roomy', 'Wide']) {
    expect(within(reopened).getByRole('button', { name }).getAttribute('aria-pressed')).toBe('true')
  }
  expect(within(reopened).getByRole('button', { name: /Sepia/ }).getAttribute('aria-pressed')).toBe(
    'true',
  )
})

it('returns to the last passage after a reload, including after a text size change', async () => {
  const user = userEvent.setup()
  const first = render(App)
  await openDemo(user)
  const place = pane()
  place.scrollTop = 420
  fireEvent.scroll(place)
  expect(loadPlaces()['work0:0']).toBe(420)

  const panel = await settingsPanel(user)
  await user.click(within(panel).getByRole('button', { name: 'Large' }))
  await tick()
  // Reflowing the page keeps the place (and never saves 0 or the top).
  expect(pane().scrollTop).toBe(420)
  expect(loadPlaces()['work0:0']).toBe(420)

  first.unmount()
  render(App)
  await openDemo(user)
  await vi.waitFor(() => expect(pane().scrollTop).toBe(420))
})

it('does not overwrite the saved place when a verified quote opens', async () => {
  const user = userEvent.setup()
  render(App)
  await openDemo(user)
  const place = pane()
  place.scrollTop = 360
  fireEvent.scroll(place)
  expect(loadPlaces()['work0:0']).toBe(360)

  // A verified answer lands in this same chapter and centres its
  // highlight — that scroll must not become the remembered place.
  await user.click(screen.getByRole('button', { name: 'What is in the bell book?' }))
  await user.click(screen.getByRole('button', { name: /^Chapter 1$/ }))
  expect(pane().querySelector('mark.highlight')?.textContent).toContain('each crossing signed')
  expect(loadPlaces()['work0:0']).toBe(360)

  // Flipping chapters away and back still lands on the reader's spot.
  await user.click(within(pane()).getByRole('button', { name: 'Next chapter' }))
  await user.click(within(pane()).getByRole('button', { name: 'Previous chapter' }))
  await vi.waitFor(() => expect(pane().scrollTop).toBe(360))
  expect(loadPlaces()['work0:0']).toBe(360)
})

it('does not let a settings change after a quote save the highlight as the place', async () => {
  const user = userEvent.setup()
  // Simulate a real browser: centring the quote moves the pane to 91,
  // while the reader's own remembered place stays at 300.
  Element.prototype.scrollIntoView = vi.fn(function (this: Element) {
    const scroller = this.closest('.reading-pane')
    if (scroller) scroller.scrollTop = 91
  })
  render(App)
  await openDemo(user)
  const place = pane()
  place.scrollTop = 300
  fireEvent.scroll(place)
  expect(loadPlaces()['work0:0']).toBe(300)

  await user.click(screen.getByRole('button', { name: 'What is in the bell book?' }))
  await user.click(screen.getByRole('button', { name: /^Chapter 1$/ }))
  expect(pane().scrollTop).toBe(91)
  expect(loadPlaces()['work0:0']).toBe(300)

  const panel = await settingsPanel(user)
  await user.click(within(panel).getByRole('button', { name: 'Large' }))
  await tick()
  expect(pane().getAttribute('data-text-size')).toBe('large')
  expect(pane().querySelector('mark.highlight')).toBeTruthy()
  // The quote's highlight position must never become the saved place,
  // whether the change came from the panel or the header theme toggle.
  expect(loadPlaces()['work0:0']).toBe(300)

  await user.click(screen.getByRole('button', { name: 'Switch to dark theme' }))
  await tick()
  expect(loadPlaces()['work0:0']).toBe(300)
})

it('persists a genuine scroll back to the top and reopens there', async () => {
  const user = userEvent.setup()
  const first = render(App)
  await openDemo(user)
  const place = pane()
  place.scrollTop = 300
  fireEvent.scroll(place)
  expect(loadPlaces()['work0:0']).toBe(300)
  place.scrollTop = 0
  fireEvent.scroll(place)
  expect(loadPlaces()['work0:0']).toBe(0)

  first.unmount()
  render(App)
  await openDemo(user)
  await vi.waitFor(() => expect(pane().scrollTop).toBe(0))
})

it('follows an external light/dark theme change without going stale', async () => {
  const user = userEvent.setup()
  render(App)
  await openDemo(user)
  const panel = await settingsPanel(user)
  await user.click(within(panel).getByRole('button', { name: /Sepia/ }))
  expect(document.documentElement.dataset.theme).toBe('sepia')
  await user.click(within(panel).getByRole('button', { name: 'Close reading settings' }))

  // A non-external value must not undo a deliberate sepia choice.
  window.dispatchEvent(new StorageEvent('storage', { key: 'chaaya-theme', newValue: 'system' }))
  await tick()
  expect(document.documentElement.dataset.theme).toBe('sepia')

  window.dispatchEvent(new StorageEvent('storage', { key: 'chaaya-theme', newValue: 'dark' }))
  await tick()
  expect(document.documentElement.dataset.theme).toBe('dark')
  expect(loadSettings()?.theme).toBe('dark')
  const reopened = await settingsPanel(user)
  expect(within(reopened).getByRole('button', { name: 'Dark' }).getAttribute('aria-pressed')).toBe(
    'true',
  )
})

it('keeps keyboard focus inside the popover and returns it on Escape', async () => {
  const user = userEvent.setup()
  render(App)
  await openDemo(user)
  const trigger = screen.getByRole('button', { name: 'Reading settings' })
  trigger.focus()
  await user.keyboard('{Enter}')
  await tick()
  const dialog = screen.getByRole('dialog', { name: 'Reading settings' })
  expect(dialog.getAttribute('aria-modal')).toBe('false')
  expect(dialog.contains(document.activeElement)).toBe(true)

  const controls = within(dialog).getAllByRole('button')
  fireEvent.keyDown(controls[controls.length - 1], { key: 'Tab' })
  expect(document.activeElement).toBe(controls[0])
  fireEvent.keyDown(controls[0], { key: 'Tab', shiftKey: true })
  expect(document.activeElement).toBe(controls[controls.length - 1])

  await user.keyboard('{Escape}')
  expect(screen.queryByRole('dialog', { name: 'Reading settings' })).toBeNull()
  expect(document.activeElement).toBe(trigger)
})

it('keeps a place saved in one chapter when a quote opens another', async () => {
  const user = userEvent.setup()
  render(App)
  await openDemo(user)
  const place = pane()
  place.scrollTop = 275
  fireEvent.scroll(place)

  await user.click(screen.getByRole('button', { name: 'Where is Teo?' }))
  await user.click(screen.getByRole('button', { name: /^Chapter 2$/ }))
  expect(pane().querySelector('mark.highlight')?.textContent).toContain('Reykjavík')
  expect(loadPlaces()).toEqual({ 'work0:0': 275 })

  await user.click(within(pane()).getByRole('button', { name: 'Previous chapter' }))
  await vi.waitFor(() => expect(pane().scrollTop).toBe(275))
})
