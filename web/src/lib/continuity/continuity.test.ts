import { cleanup, render, screen } from '@testing-library/svelte'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'
import Continuity from './Continuity.svelte'
import { fixtureContinuityForThrough } from './fixtures'
import type { ContinuityFinding } from './api'

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
})

it('stays entirely hidden when there are no findings or the check has not run', () => {
  const empty = render(Continuity, { findings: [] })
  expect(empty.container.textContent?.trim()).toBe('')
  empty.unmount()

  // Not run yet (no stage reported, or a pending stage): the column
  // carries no empty continuity heading at all (T9.30).
  const notRun = render(Continuity, { findings: null })
  expect(notRun.container.textContent?.trim()).toBe('')
  notRun.unmount()

  const noStage = render(Continuity, { findings: null, error: '' })
  expect(noStage.container.textContent?.trim()).toBe('')
  expect(screen.queryByText(/continuity/i)).toBeNull()
})

it('shows one compact line for findings, opens the list, and keeps passage buttons working', async () => {
  const user = userEvent.setup()
  const onOpenPassage = vi.fn()
  const view = render(Continuity, {
    findings: fixtureContinuityForThrough(3).findings,
    onOpenPassage,
  })
  const line = screen.getByRole('button', { name: '1 possible continuity issue' })
  expect(line.getAttribute('aria-expanded')).toBe('false')
  // The compact line is the block's only heading-level label: no h3
  // duplicates it.
  expect(view.container.querySelector('h1, h2, h3, h4')).toBeNull()

  await user.click(line)
  expect(line.getAttribute('aria-expanded')).toBe('true')
  expect(screen.getByText('Hypotheses to check, not verdicts')).toBeTruthy()
  expect(screen.getAllByText('Tentative')).toHaveLength(1)
  expect(view.container.textContent).toContain('exactly six passengers')
  expect(view.container.textContent).toContain('exactly seven passengers')

  await user.click(screen.getByRole('button', { name: /Open passage A in chapter 2/ }))
  expect(onOpenPassage).toHaveBeenCalledWith(
    expect.objectContaining({ id: expect.stringContaining('cont_') }),
    'a',
    expect.objectContaining({ chapter: 2 }),
  )
  await user.click(screen.getByRole('button', { name: /Open passage B in chapter 3/ }))
  expect(onOpenPassage).toHaveBeenCalledWith(
    expect.anything(),
    'b',
    expect.objectContaining({ chapter: 3 }),
  )

  await user.click(line)
  expect(line.getAttribute('aria-expanded')).toBe('false')
  expect(screen.queryByText('Hypotheses to check, not verdicts')).toBeNull()
})

it('pluralises the compact line', () => {
  const finding = fixtureContinuityForThrough(3).findings[0]
  render(Continuity, { findings: [finding, { ...finding, id: 'cont_second' }] })
  expect(screen.getByRole('button', { name: '2 possible continuity issues' })).toBeTruthy()
})

it('shows a verified alternative with its recollection flag and evidence button', async () => {
  const user = userEvent.setup()
  const onOpenPassage = vi.fn()
  const finding: ContinuityFinding = {
    ...fixtureContinuityForThrough(3).findings[0],
    kind: 'timeline',
    alternative: {
      text: 'Tomas remembered the harbour office on Friday',
      chapter: 3,
      quote: 'Tomas remembered the harbour office on Friday.',
      passage: fixtureContinuityForThrough(3).findings[0].evidence_b.passage,
      recollection: true,
    },
  }
  render(Continuity, { findings: [finding], onOpenPassage })
  await user.click(screen.getByRole('button', { name: '1 possible continuity issue' }))
  expect(screen.getByText('Possible explanation')).toBeTruthy()
  expect(screen.getByText('Recollection scene')).toBeTruthy()
  await user.click(screen.getByRole('button', { name: /Open passage alternative in chapter 3/ }))
  expect(onOpenPassage).toHaveBeenCalledWith(
    expect.objectContaining({ id: finding.id }),
    'alternative',
    expect.objectContaining({ chapter: 3 }),
  )
})

it('surfaces a load error with a keyboard-operable retry', async () => {
  const user = userEvent.setup()
  const onRetry = vi.fn()
  render(Continuity, { findings: null, error: 'Continuity findings unavailable.', onRetry })
  expect(screen.getByRole('alert').textContent).toContain('Continuity findings unavailable.')
  const retry = screen.getByRole('button', { name: 'Retry' })
  retry.focus()
  await user.keyboard('{Enter}')
  expect(onRetry).toHaveBeenCalledTimes(1)
})
