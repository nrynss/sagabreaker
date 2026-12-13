import { cleanup, render, screen } from '@testing-library/svelte'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'
import PublishButton from './PublishButton.svelte'
import { publishWork } from './client'

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

it('renders nothing for non-operators', () => {
  const publishFn = vi.fn(async () => ({ public: true, already: false, work_id: 'w1' }))
  render(PublishButton, { workId: 'w1', operator: false, publishFn })
  expect(screen.queryByRole('button', { name: 'Publish' })).toBeNull()
  expect(screen.queryByText(/Published/)).toBeNull()
  expect(publishFn).not.toHaveBeenCalled()
})

it('renders nothing without an open work even for operators', () => {
  render(PublishButton, { workId: null, operator: true })
  expect(screen.queryByRole('button', { name: 'Publish' })).toBeNull()
})

it('publishes via the injected call and shows the published state', async () => {
  const user = userEvent.setup()
  const publishFn = vi.fn(async (workId: string) => ({
    public: true,
    already: false,
    work_id: workId,
  }))
  render(PublishButton, { workId: 'w1', operator: true, publishFn })
  await user.click(screen.getByRole('button', { name: 'Publish' }))
  expect(publishFn).toHaveBeenCalledWith('w1')
  expect(await screen.findByText('Published — visible to everyone')).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Publish' })).toBeNull()
})

it('shows the generic refusal message on failure', async () => {
  const user = userEvent.setup()
  const publishFn = vi.fn(async () => {
    throw new Error('Book or session unavailable.')
  })
  render(PublishButton, { workId: 'w1', operator: true, publishFn })
  await user.click(screen.getByRole('button', { name: 'Publish' }))
  expect(await screen.findByRole('alert')).toBeTruthy()
  expect(screen.getByRole('alert').textContent).toContain('Book or session unavailable.')
  // The button stays so the operator can retry after fixing state.
  expect(screen.getByRole('button', { name: 'Publish' })).toBeTruthy()
})

it('publishWork posts to the publish endpoint and validates the receipt', async () => {
  const calls: { url: string; init?: RequestInit }[] = []
  const fetchFn = vi.fn(async (url: string, init?: RequestInit) => {
    calls.push({ url, init })
    return Response.json({ public: true, already: true, work_id: 'w1' })
  })
  await expect(publishWork('w1', fetchFn)).resolves.toEqual({
    public: true,
    already: true,
    work_id: 'w1',
  })
  expect(calls).toHaveLength(1)
  expect(calls[0]?.url).toBe('/works/w1/publish')
  expect(calls[0]?.init?.method).toBe('POST')

  const badFetch = vi.fn(async () => Response.json({ public: false, already: false }))
  await expect(publishWork('w1', badFetch)).rejects.toThrow('Publish unavailable.')
})
