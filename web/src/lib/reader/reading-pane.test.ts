import { cleanup, render, screen } from '@testing-library/svelte'
import { afterEach, expect, it } from 'vitest'
import ReadingPane from './ReadingPane.svelte'
import { DEFAULT_SETTINGS } from './reading-settings'
import type { AtlasIllustration } from '../atlas/illustrations/api'

afterEach(cleanup)

const ILLUSTRATION: AtlasIllustration = {
  id: 'ill_1',
  ordinal: 0,
  kind: 'scene',
  chapter: 2,
  caption: 'Wren lifts the bell book to the light',
  svg: `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10"><rect width="10" height="10" fill="#eee"/></svg>`,
  quote: 'Wren lifted the book to the light.',
}

function props(overrides: Record<string, unknown> = {}) {
  return {
    title: 'The empty chair',
    chapterLabel: 'Chapter 02',
    blocks: [
      {
        kind: 'prose' as const,
        text: 'Wren lifted the book to the light.',
        segments: [{ text: 'Wren lifted the book to the light.', origStart: 0, origEnd: 32 }],
        origStart: 0,
        origEnd: 32,
      },
    ],
    settings: DEFAULT_SETTINGS,
    onSettingsChange: () => {},
    onPrev: () => {},
    onNext: () => {},
    ...overrides,
  }
}

it('places the chapter scene at the top of the chapter, before the text', () => {
  const view = render(ReadingPane, props({ illustration: ILLUSTRATION }))
  const section = view.container.querySelector('.reading-pane') as HTMLElement
  const figure = section.querySelector('figure.illustration')
  const text = section.querySelector('.reading-text')
  expect(figure).toBeTruthy()
  expect(text).toBeTruthy()
  // The figure precedes the reading text in document order.
  expect(figure!.compareDocumentPosition(text!) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  expect(screen.getByRole('img', { name: 'Wren lifts the bell book to the light' })).toBeTruthy()
  expect(screen.getByText('Drawn by Savant')).toBeTruthy()
})

it('renders no scene without an illustration or while the pane is hidden', () => {
  const first = render(ReadingPane, props())
  expect(screen.queryByRole('img')).toBeNull()
  first.unmount()

  render(ReadingPane, props({ illustration: ILLUSTRATION, hidden: true }))
  expect(screen.queryByRole('img')).toBeNull()
  expect(screen.queryByText('Drawn by Savant')).toBeNull()
})
