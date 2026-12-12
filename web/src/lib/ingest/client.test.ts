import { afterEach, expect, it, vi } from 'vitest'
import { render, screen, cleanup } from '@testing-library/svelte'
import userEvent from '@testing-library/user-event'
import App from '../../App.svelte'
import { openWork } from './client'

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
})

const work = {
  id: 'f'.repeat(32),
  session: 'e'.repeat(32),
  title: 'The tide',
  through: 0,
  revision: 1,
  ready: true,
  chapters: [{ ordinal: 1, title: 'Chapter 1', start: 0, end: 35, uncertain: false }],
}

it('loads public IDs and rejects unsupported or oversized files before sending', async () => {
  const spy = vi.spyOn(window, 'fetch').mockResolvedValue(Response.json(work))
  const signal = new AbortController().signal
  await openWork({ id: work.id }, 1, signal)
  expect(spy.mock.calls[0][0]).toBe('/works/' + work.id + '/open?through=1')
  expect(() => openWork({ file: new File(['pdf'], 'a.pdf') }, 0, signal)).toThrow(/txt/)
  expect(() =>
    openWork({ file: new File([new Uint8Array(5 * 1024 * 1024 + 1)], 'a.txt') }, 0, signal),
  ).toThrow(/5 MiB/)
  expect(spy).toHaveBeenCalledTimes(1)
})

it('renders source segments without using UTF-8 offsets as JavaScript indices', async () => {
  const user = userEvent.setup()
  const before = 'Chapter 1\n\nCafé 🌊 greeted '
  const highlight = 'Lúcia'
  const after = '.'
  const requests: string[] = []
  vi.spyOn(window, 'fetch').mockImplementation(async (url) => {
    requests.push(String(url))
    if (String(url).startsWith('/works?')) return Response.json(work)
    if (String(url).includes('/find?'))
      return Response.json({
        status: 'exact',
        passage: { chapter: 1, before, highlight, after, original: { Start: 30, End: 37 } },
      })
    return Response.json(
      String(url).includes('&start=')
        ? { before, highlight, after }
        : { before: before + highlight + after, highlight: '', after: '' },
    )
  })
  render(App)
  const dialogs = document.querySelectorAll('dialog')
  for (const dialog of dialogs) {
    dialog.showModal = () => {
      dialog.open = true
    }
    dialog.close = () => {
      dialog.open = false
    }
  }
  const original = HTMLElement.prototype.scrollIntoView
  HTMLElement.prototype.scrollIntoView = vi.fn()
  try {
    await user.click(screen.getByRole('button', { name: 'Open book' }))
    await user.type(screen.getByLabelText('Book text'), 'Café greeted Lúcia.')
    await user.click(screen.getByRole('button', { name: 'Start reading' }))
    await screen.findByText(/Café 🌊 greeted/, { selector: '.description p' })
    await user.type(screen.getByRole('textbox', { name: 'Ask a question' }), 'Lúcia{Enter}')
    await user.click(await screen.findByRole('button', { name: 'Chapter 1' }))
    expect((await screen.findByText(highlight, { selector: 'mark' })).textContent).toBe(highlight)
    expect(requests.at(-1)).toContain('revision=1&chapter=1&start=30&end=37')
  } finally {
    HTMLElement.prototype.scrollIntoView = original
  }
})
