import { afterEach, expect, it, vi } from 'vitest'
import { cleanup, render, screen } from '@testing-library/svelte'
import userEvent from '@testing-library/user-event'
import OpeningQuestion from './OpeningQuestion.svelte'
import {
  limitLabel,
  openingChapter,
  readOpening,
  safeLimit,
  saveOpening,
  selectableLimits,
} from './opening'

const chapters = [
  { ordinal: 1, title: 'Chapter 1', uncertain: false },
  { ordinal: 2, title: 'Chapter 2', uncertain: false },
  { ordinal: 3, title: 'Interlude', uncertain: true },
  { ordinal: 4, title: 'Chapter 4', uncertain: false },
]

afterEach(() => {
  cleanup()
  localStorage.clear()
  vi.restoreAllMocks()
})

it('remembers one answer per work id, agnostic of account', () => {
  expect(readOpening('a'.repeat(32))).toBeNull()
  saveOpening('a'.repeat(32), { choice: 'returning', through: 2 })
  saveOpening('b'.repeat(32), { choice: 'whole', through: 0 })
  expect(readOpening('a'.repeat(32))).toEqual({ choice: 'returning', through: 2 })
  expect(readOpening('b'.repeat(32))).toEqual({ choice: 'whole', through: 0 })
  // Corrupt or unknown records never silently become a whole-book answer.
  localStorage.setItem('sagabreaker:opening:broken', '{nope')
  expect(readOpening('broken')).toBeNull()
  localStorage.setItem(
    'sagabreaker:opening:bad',
    JSON.stringify({ choice: 'mystery', through: 1 }),
  )
  expect(readOpening('bad')).toBeNull()
})

it('refuses uncertain chapters as limits and clamps stale remembered ones', () => {
  expect(selectableLimits(chapters)).toEqual([1, 2, 4])
  expect(safeLimit(2, chapters)).toBe(2)
  expect(safeLimit(3, chapters)).toBe(2) // never widen past the request
  expect(safeLimit(0, chapters)).toBe(0)
  expect(safeLimit(9, chapters)).toBe(4)
  expect(openingChapter({ choice: 'returning', through: 2 }, 4)).toBe(2)
  expect(openingChapter({ choice: 'whole', through: 0 }, 4)).toBe(1)
  expect(limitLabel(0)).toBe('Whole book')
  expect(limitLabel(1)).toBe('Chapter 1')
  expect(limitLabel(3)).toBe('Chapters 1–3')
})

it('asks the four questions and offers only certain chapters on a return', async () => {
  const user = userEvent.setup()
  const onchoose = vi.fn()
  render(OpeningQuestion, { title: 'The Bell Book', chapters, onchoose })
  expect(screen.getByRole('heading', { name: 'What brings you to this book?' })).toBeTruthy()
  // Honest copy: no spoiler-free promise.
  expect(document.body.textContent).toContain('may already know a famous book')

  await user.click(screen.getByRole('button', { name: /Coming back to it/ }))
  expect(screen.getByRole('heading', { name: 'Where did you stop?' })).toBeTruthy()
  const uncertain = screen.getByRole('button', { name: /Interlude/ })
  expect((uncertain as HTMLButtonElement).disabled).toBe(true)
  await user.click(screen.getByRole('button', { name: /Chapter 2/ }))
  await user.click(screen.getByRole('button', { name: /Recap from chapter 2/ }))
  expect(onchoose).toHaveBeenCalledWith({ choice: 'returning', through: 2 })
})

it.each([
  [/Starting it/, { choice: 'starting', through: 1 }],
  [/Read it, or don't mind spoilers/, { choice: 'whole', through: 0 }],
  [/Just looking around/, { choice: 'looking', through: 1 }],
] as const)('emits the mapped answer for %s', async (name, expected) => {
  const user = userEvent.setup()
  const onchoose = vi.fn()
  const view = render(OpeningQuestion, { title: 'Tale', chapters, onchoose })
  await user.click(screen.getByRole('button', { name }))
  expect(onchoose).toHaveBeenCalledWith(expected)
  view.unmount()
})
