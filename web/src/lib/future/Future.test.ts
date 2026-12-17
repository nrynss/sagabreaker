import { afterEach, expect, it, vi } from 'vitest'
import { cleanup, render, screen } from '@testing-library/svelte'
import Future from './Future.svelte'
import App from '../../App.svelte'
import Landing from '../landing/Landing.svelte'

afterEach(() => {
  cleanup()
  window.history.replaceState({}, '', '/')
  vi.restoreAllMocks()
})

it('lists each gap with what happens today and what comes next', () => {
  render(Future)
  expect(screen.getByRole('heading', { name: 'What Sagabreaker does not do yet' })).toBeTruthy()
  const items = document.querySelectorAll('.items li')
  expect(items.length).toBe(8)
  for (const item of items) {
    expect(item.querySelector('h3')?.textContent?.trim()).toBeTruthy()
    expect(item.textContent).toContain('Today')
    expect(item.textContent).toContain('Next')
  }
  expect(screen.getByRole('heading', { name: 'Say where the chapters are' })).toBeTruthy()
  expect(screen.getByRole('heading', { name: 'Illustrations that keep to a spoiler limit' })).toBeTruthy()
  expect(screen.queryByRole('heading', { name: /constellation/i })).toBeNull()
})

it('keeps internal notes off the public page', () => {
  render(Future)
  const text = document.body.textContent ?? ''
  expect(text).not.toMatch(/CodeRabbit|raw_replies|request ID|#\d+|docs\//)
})

it('serves the page at /future and links it from the landing page', () => {
  vi.stubGlobal('fetch', vi.fn(async () => Response.json({ works: [] })))
  window.history.replaceState({}, '', '/future')
  render(App)
  expect(screen.getByRole('heading', { name: 'What Sagabreaker does not do yet' })).toBeTruthy()
  expect(screen.queryByRole('heading', { name: 'Ask a whole novel anything.' })).toBeNull()
  cleanup()

  render(Landing, { props: { bundledTitle: null, onOpenWork: () => {}, onOpenBundled: () => {} } })
  const links = screen.getAllByRole('link', { name: 'What comes next' })
  expect(links.length).toBe(2)
  for (const link of links) expect(link.getAttribute('href')).toBe('/future')
})
