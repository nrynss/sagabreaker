import { cleanup, render, screen, waitFor } from '@testing-library/svelte'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'
import Chronology from './Chronology.svelte'
import Explorer from '../explorer/Explorer.svelte'
import { createExplorerStore } from '../explorer/store.svelte'
import { fixtureExplorerData } from '../explorer/fixtures'
import { fixtureChronologyBeats } from './fixtures'

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
})

function beatButtons(container: HTMLElement): HTMLButtonElement[] {
  return [...container.querySelectorAll<HTMLButtonElement>('button.beat')]
}

function beatOrder(container: HTMLElement): string[] {
  return beatButtons(container).map((el) => el.dataset.beatId ?? '')
}

it('shows telling order by default with told/happens labels and movement', async () => {
  const view = render(Chronology, { beats: fixtureChronologyBeats() })
  await screen.findByRole('button', { name: /tool chest/ })
  expect(beatOrder(view.container)).toEqual([
    'beat-token',
    'beat-ledger-opens',
    'detail-ledger-entry',
    'beat-crossing-turns',
    'detail-flashback',
    'detail-helping-hand',
    'beat-name-margin',
    'detail-name-reveal',
  ])
  const flashback = screen.getByRole('button', { name: /tool chest/ })
  // Plain happens/told stated once; no second movement pill repeats it.
  expect(flashback.textContent).toContain('Happens in chapter 1 · Told in chapter 3')
  expect(flashback.textContent).not.toContain('happens in an earlier chapter than told')
  // The ledger entry happens and is told in ch2, stated once.
  const ledgerEntry = beatButtons(view.container).find(
    (el) => el.dataset.beatId === 'detail-ledger-entry',
  )
  expect(ledgerEntry?.textContent).toContain('Happens and is told in chapter 2')
  const token = beatButtons(view.container)[0]
  expect(token.textContent).toContain("when it happens in the story isn't stated")
  expect(token.querySelector('.tag')).toBeNull()
})

it('story chronology mode moves the flashback earlier and groups unknown beats separately', async () => {
  const user = userEvent.setup()
  const view = render(Chronology, { beats: fixtureChronologyBeats() })
  await screen.findByRole('button', { name: /tool chest/ })
  await user.click(screen.getByRole('button', { name: 'Story chronology' }))
  expect(screen.getByRole('button', { name: 'Story chronology' }).getAttribute('aria-pressed')).toBe('true')

  // Asserted lane first (flashback now leads), then the unknown group.
  expect(beatOrder(view.container)).toEqual([
    'detail-flashback',
    'detail-name-reveal',
    'detail-ledger-entry',
    'beat-token',
    'beat-ledger-opens',
    'beat-crossing-turns',
    'detail-helping-hand',
    'beat-name-margin',
  ])
  expect(screen.getByText('Happens in chapter 1')).toBeTruthy()
  expect(screen.getByText(/no finer story-time order is claimed/)).toBeTruthy()
  expect(screen.getByText('Order unknown')).toBeTruthy()
  expect(screen.getByText(/placed in the chronology/)).toBeTruthy()
  // No duplicate per-row "order unknown" pill inside the unknown
  // group (the group heading already says it).
  const unknownRow = beatButtons(view.container).find((el) => el.dataset.beatId === 'beat-token')
  expect(unknownRow?.querySelector('.tag')).toBeNull()
})

it('disables the story-mode toggle with a reason when nothing is asserted', async () => {
  const unknownOnly = fixtureChronologyBeats().filter((b) => !b.chronology_chapter)
  render(Chronology, { beats: unknownOnly })
  await screen.findByRole('button', { name: /tool chest|token changes/ })
  const toggle = screen.getByRole('button', { name: 'Story chronology' }) as HTMLButtonElement
  expect(toggle.disabled).toBe(true)
  expect(screen.getByText(/Story chronology isn’t available here yet/)).toBeTruthy()
})

it('is keyboard operable: arrows move selection, Enter opens source, Esc clears', async () => {
  const user = userEvent.setup()
  const onOpenSource = vi.fn()
  const view = render(Chronology, { beats: fixtureChronologyBeats(), onOpenSource })
  const flashback = await screen.findByRole('button', { name: /tool chest/ })
  flashback.focus()
  await user.keyboard('{ArrowDown}')
  const helping = screen.getByRole('button', { name: /reaches back/ })
  expect(document.activeElement).toBe(helping)
  expect(helping.getAttribute('aria-pressed')).toBe('true')

  await user.keyboard('{Enter}')
  expect(onOpenSource).toHaveBeenCalledWith(
    expect.objectContaining({ chapter: 3, beatId: 'detail-helping-hand' }),
  )

  await user.keyboard('{Escape}')
  expect(helping.getAttribute('aria-pressed')).toBe('false')
  expect(beatOrder(view.container)).toContain('detail-helping-hand')
})

it('restricted through hides the early-story-time ch4 beat despite chronology mode', async () => {
  const user = userEvent.setup()
  const view = render(Chronology, { beats: fixtureChronologyBeats(), throughChapter: 3 })
  await screen.findByRole('button', { name: /tool chest/ })
  await user.click(screen.getByRole('button', { name: 'Story chronology' }))
  expect(beatOrder(view.container)).toEqual([
    'detail-flashback',
    'detail-ledger-entry',
    'beat-token',
    'beat-ledger-opens',
    'beat-crossing-turns',
    'detail-helping-hand',
  ])
  expect(view.container.querySelector('[data-beat-id="detail-name-reveal"]')).toBeNull()
})

it('scope switch clears selection and returns to telling order', async () => {
  const user = userEvent.setup()
  const view = render(Chronology, { beats: fixtureChronologyBeats(), scopeKey: 'whole' })
  await screen.findByRole('button', { name: /tool chest/ })
  await user.click(screen.getByRole('button', { name: 'Story chronology' }))
  await user.click(screen.getByRole('button', { name: /tool chest/ }))
  expect(screen.getByRole('button', { name: /tool chest/ }).getAttribute('aria-pressed')).toBe('true')

  await view.rerender({
    beats: fixtureChronologyBeats(),
    scopeKey: 'restricted',
    throughChapter: 2,
  })
  await waitFor(() =>
    expect(screen.getByRole('button', { name: 'Telling order' }).getAttribute('aria-pressed')).toBe('true'),
  )
  expect(screen.getByRole('button', { name: 'Story chronology' }).getAttribute('aria-pressed')).toBe('false')
  expect(screen.queryByRole('button', { name: /tool chest/ })).toBeNull()
  for (const button of beatButtons(view.container)) {
    expect(button.getAttribute('aria-pressed')).toBe('false')
  }
})

it('controlled selectedBeatId from the host is reflected', async () => {
  render(Chronology, {
    beats: fixtureChronologyBeats(),
    selectedBeatId: 'detail-flashback',
  })
  const flashback = await screen.findByRole('button', { name: /tool chest/ })
  expect(flashback.getAttribute('aria-pressed')).toBe('true')
})

it('mounts inside Explorer with the export preview, without disturbing storyline options', async () => {
  const user = userEvent.setup()
  const store = createExplorerStore('whole')
  render(Explorer, {
    explorer: store,
    data: fixtureExplorerData('whole'),
    scopeKey: 'whole',
    chapter: 0,
  })
  expect(await screen.findByRole('heading', { name: 'Story chronology' })).toBeTruthy()
  expect(screen.getByRole('heading', { name: 'Export relationships' })).toBeTruthy()
  const preview = screen.getByLabelText('Mermaid graph text')
  expect(preview.textContent).toContain('graph TD')
  expect(preview.textContent).toContain('Lúcia Vale')

  await user.click(screen.getByRole('button', { name: 'Story chronology' }))
  expect(screen.getByText('Happens in chapter 1')).toBeTruthy()
  // Storyline's option list remains the only listbox options.
  expect(screen.getByRole('option', { name: /A token changes hands/ })).toBeTruthy()
})
