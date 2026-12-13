import { cleanup, render, screen } from '@testing-library/svelte'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'
import Continuity from './Continuity.svelte'
import { fixtureContinuity, fixtureContinuityForThrough } from './fixtures'
import type { ContinuityFinding } from './api'

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
})

it('renders the planted pair as a tentative card with both evidence buttons', async () => {
  const user = userEvent.setup()
  const onOpenPassage = vi.fn()
  const view = render(Continuity, {
    findings: fixtureContinuityForThrough(3).findings,
    onOpenPassage,
  })
  expect(screen.getByText('Possible continuity issues')).toBeTruthy()
  expect(screen.getByText('Hypotheses to check — not verdicts')).toBeTruthy()
  expect(screen.getAllByText('Tentative')).toHaveLength(1)
  expect(screen.getByText('Object')).toBeTruthy()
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
})

it('restricted fixture is empty and leaks no future anchor', () => {
  const view = render(Continuity, {
    findings: fixtureContinuity('restricted').findings,
    stageStatus: 'committed',
  })
  expect(screen.getByText('No tentative continuity findings at this stopping point.')).toBeTruthy()
  expect(view.container.textContent).not.toContain('seven')
  expect(view.container.textContent).not.toContain('Tentative')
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
  expect(screen.getByText('Possible explanation')).toBeTruthy()
  expect(screen.getByText('Recollection scene')).toBeTruthy()
  await user.click(screen.getByRole('button', { name: /Open passage alternative in chapter 3/ }))
  expect(onOpenPassage).toHaveBeenCalledWith(
    expect.objectContaining({ id: finding.id }),
    'alternative',
    expect.objectContaining({ chapter: 3 }),
  )
})

it('shows loading, empty and error states with a keyboard-operable retry', async () => {
  const user = userEvent.setup()
  const onRetry = vi.fn()
  const loading = render(Continuity, { findings: null, loading: true })
  expect(screen.getByRole('status').textContent).toContain('Checking passages')
  loading.unmount()

  const empty = render(Continuity, { findings: null, stageStatus: 'committed' })
  expect(screen.getByText('No tentative continuity findings at this stopping point.')).toBeTruthy()
  empty.unmount()

  // No stage reported (pre-provision host): hasn't-run copy, not
  // the ran-empty copy (T9.3 round 2).
  const notRun = render(Continuity, { findings: null })
  expect(screen.getByText("Continuity check hasn't run for this edition.")).toBeTruthy()
  notRun.unmount()

  render(Continuity, { findings: null, error: 'Continuity findings unavailable.', onRetry })
  expect(screen.getByRole('alert').textContent).toContain('Continuity findings unavailable.')
  const retry = screen.getByRole('button', { name: 'Retry' })
  retry.focus()
  await user.keyboard('{Enter}')
  expect(onRetry).toHaveBeenCalledTimes(1)
})
