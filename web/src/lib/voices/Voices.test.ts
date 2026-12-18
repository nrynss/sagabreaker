import { afterEach, expect, it } from 'vitest'
import { cleanup, render, screen, within } from '@testing-library/svelte'
import Voices from './Voices.svelte'
import { voices } from './voices'

afterEach(cleanup)

it('shows every original with its caveman line', () => {
  render(Voices)
  expect(screen.getByRole('heading', { name: 'Me read whole book. Me tell you.' })).toBeTruthy()
  const cards = screen.getAllByRole('listitem')
  expect(cards).toHaveLength(8)
  for (const [i, v] of voices.entries()) {
    expect(cards[i].querySelector('blockquote')?.textContent).toContain(v.book)
    expect(within(cards[i]).getByText(v.caveman)).toBeTruthy()
  }
  expect(screen.queryByRole('link')).toBeNull()
})

it('shows a few with a link to the rest', () => {
  render(Voices, { props: { limit: 3, more: true } })
  expect(screen.getAllByRole('listitem')).toHaveLength(3)
  expect(screen.getByRole('link', { name: 'All 8 lines, caveman style' }).getAttribute('href')).toBe('/future#voices')
})
