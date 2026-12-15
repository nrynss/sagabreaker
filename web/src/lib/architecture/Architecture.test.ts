import { afterEach, expect, it, vi } from 'vitest'
import { cleanup, render, screen, within } from '@testing-library/svelte'
import Architecture from './Architecture.svelte'
import App from '../../App.svelte'
import Landing from '../landing/Landing.svelte'

afterEach(() => {
  cleanup()
  window.history.replaceState({}, '', '/')
  vi.restoreAllMocks()
})

// One figure per drawing on the page, in reading order.
const figures = [
  { title: 'The whole system', described: /browser.*Go service.*Savant.*SQLite/s },
  { title: 'One call against fragments', described: /four-million-token window.*Mahabharata, 3\.63 million tokens.*1,209,002 tokens/s },
  { title: 'A question, from asking to a verified quote', described: /limit is applied first/i },
  { title: 'Building the atlas', described: /overview stage.*checked.*saved/s },
  { title: 'A work too long for one call', described: /cut at volume or chapter breaks/i },
  { title: 'What is never sent, and what a call costs', described: /never sent.*before a call goes out/s },
]

it('draws six figures, each with a title and a text description', () => {
  render(Architecture)
  const drawn = Array.from(document.querySelectorAll('figure.diagram'))
  expect(drawn).toHaveLength(figures.length)

  drawn.forEach((figure, index) => {
    const { title, described } = figures[index]
    const svg = figure.querySelector('svg')
    expect(svg, `${title}: no drawing`).toBeTruthy()

    // role=img plus a name and a description, both of which must exist.
    expect(svg!.getAttribute('role')).toBe('img')
    const ids = (svg!.getAttribute('aria-labelledby') ?? '').split(/\s+/).filter(Boolean)
    expect(ids, `${title}: aria-labelledby`).toHaveLength(2)
    const named = figure.querySelector(`[id="${ids[0]}"]`)
    const describedBy = figure.querySelector(`[id="${ids[1]}"]`)
    expect(named?.textContent?.trim(), `${title}: no accessible name`).toBe(title)
    expect(describedBy?.textContent ?? '', `${title}: no text description`).toMatch(described)

    // The same title is visible under the drawing.
    expect(within(figure as HTMLElement).getByText(title)).toBeTruthy()

    // Hand-written and self-contained: nothing that could make a request.
    expect(svg!.querySelector('image, use, foreignObject'), `${title}: external reference`).toBeNull()
  })
})

it('states the claim, the action and the two roles above the drawings', () => {
  render(Architecture)
  expect(
    screen.getByRole('heading', {
      name: 'The whole book goes to Savant. Every quote comes back checked.',
    }),
  ).toBeTruthy()
  expect(screen.getByRole('link', { name: /Browse the library/ }).getAttribute('href')).toBe('/')
  expect(screen.getByRole('link', { name: /Skip to the diagrams/ }).getAttribute('href')).toBe(
    '#system-title',
  )
  expect(screen.getByText(/is the model\. It reads the text you allowed/)).toBeTruthy()
  expect(screen.getByText(/is our code\. It applies your limit/)).toBeTruthy()
})

it('keeps the page free of repository paths and issue references', () => {
  render(Architecture)
  const text = document.body.textContent ?? ''
  expect(text).toContain('Scenes, beats and continuity follow')
  expect(text).not.toMatch(/\bT\d+\.\d+\b/)
  expect(text).not.toMatch(/#\d+/)
  expect(text).not.toMatch(/docs\//)
  expect(text).not.toMatch(/codex\//)
})

it('serves the architecture page at its own address, and the landing at the root', async () => {
  const fetchMock = vi.fn(async () => Response.json({ works: [] }))
  vi.stubGlobal('fetch', fetchMock)

  window.history.replaceState({}, '', '/architecture')
  render(App)
  expect(
    screen.getByRole('heading', {
      name: 'The whole book goes to Savant. Every quote comes back checked.',
    }),
  ).toBeTruthy()
  expect(document.querySelectorAll('figure.diagram')).toHaveLength(6)
  expect(screen.queryByRole('heading', { name: 'Ask a whole novel anything.' })).toBeNull()
  // No work is open here, so none of the reader surfaces may mount.
  expect(screen.queryByLabelText('Chapter text')).toBeNull()
  cleanup()

  window.history.replaceState({}, '', '/')
  render(App)
  expect(await screen.findByRole('heading', { name: 'Ask a whole novel anything.' })).toBeTruthy()
  expect(document.querySelectorAll('figure.diagram')).toHaveLength(0)
})

it('links the architecture page from the landing nav and footer', () => {
  vi.stubGlobal(
    'fetch',
    vi.fn(async () => Response.json({ works: [] })),
  )
  render(Landing, {
    props: { onOpenWork: vi.fn(), onOpenBundled: vi.fn(), bundledTitle: 'The Bell Book' },
  })
  const nav = screen.getByRole('navigation', { name: 'Sections' })
  expect(within(nav).getByRole('link', { name: 'Architecture' }).getAttribute('href')).toBe(
    '/architecture',
  )
  const footer = document.querySelector('footer.landing-footer') as HTMLElement
  expect(within(footer).getByRole('link', { name: 'Architecture' }).getAttribute('href')).toBe(
    '/architecture',
  )
})
