import { cleanup, render, screen } from '@testing-library/svelte'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'
import Illustration from './Illustration.svelte'
import Portraits from './Portraits.svelte'
import {
  illustrationMatch,
  normalizeIllustrations,
  portraitForCharacter,
  sceneForChapter,
  svgDataUrl,
  type AtlasIllustration,
  type IllustrationsData,
} from './api'

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
})

const SVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 10 10"><circle cx="5" cy="5" r="4" fill="#b5651d"/><text x="0" y="9">Lúcia</text></svg>`

function scene(overrides: Partial<AtlasIllustration> = {}): AtlasIllustration {
  return {
    id: 'ill_1',
    ordinal: 0,
    kind: 'scene',
    chapter: 2,
    caption: 'Mina reads the bell book',
    svg: SVG,
    quote: 'On the final crossing of the Heron, exactly six passengers came home.',
    ...overrides,
  }
}

function portrait(overrides: Partial<AtlasIllustration> = {}): AtlasIllustration {
  return {
    id: 'por_1',
    ordinal: 0,
    kind: 'portrait',
    chapter: 2,
    caption: 'Mina, drawn from her first description',
    svg: SVG,
    quote: 'Mina opened the ferry office for the first time in eleven years.',
    character_id: 'char_mina',
    character_name: 'Mina',
    ...overrides,
  }
}

function data(overrides: Partial<IllustrationsData> = {}): IllustrationsData {
  return {
    through_chapter: 0,
    skipped_chapters: [],
    scenes: [scene()],
    portraits: [portrait()],
    ...overrides,
  }
}

function decodeDataUrl(url: string): string {
  const prefix = 'data:image/svg+xml;base64,'
  expect(url.startsWith(prefix)).toBe(true)
  const binary = atob(url.slice(prefix.length))
  const bytes = Uint8Array.from(binary, (c) => c.charCodeAt(0))
  return new TextDecoder().decode(bytes)
}

it('renders a scene through an <img> data URL with the caption as alt text, never innerHTML', async () => {
  const user = userEvent.setup()
  const onOpen = vi.fn()
  const view = render(Illustration, { illustration: scene(), onOpen })

  const img = screen.getByRole('img', { name: 'Mina reads the bell book' }) as HTMLImageElement
  expect(img.tagName).toBe('IMG')
  expect(decodeDataUrl(img.src)).toBe(SVG)
  expect(view.container.querySelector('svg')).toBeNull()
  expect(screen.getByText('Drawn by Savant')).toBeTruthy()
  expect(screen.getByText('Mina reads the bell book')).toBeTruthy()
  // The quote is text too, so the drawing is never the only carrier.
  expect(view.container.textContent).toContain('exactly six passengers')

  await user.click(screen.getByRole('button', { name: /Open passage in chapter 2/ }))
  expect(onOpen).toHaveBeenCalledWith(expect.objectContaining({ id: 'ill_1' }))
})

it('renders the quote as plain text when opening is not wired', () => {
  const view = render(Illustration, { illustration: scene() })
  expect(screen.queryByRole('button')).toBeNull()
  expect(view.container.querySelector('q')?.textContent).toContain('exactly six passengers')
})

it('renders portraits beside names with the selected one marked', () => {
  const view = render(Portraits, {
    portraits: [portrait(), portrait({ id: 'por_2', character_id: 'char_wren', character_name: 'Wren' })],
    selectedCharacterId: 'char_wren',
  })
  expect(screen.getByText('Characters, drawn')).toBeTruthy()
  expect(screen.getAllByText('Drawn by Savant')).toHaveLength(2)
  const selected = view.container.querySelectorAll('li.selected')
  expect(selected).toHaveLength(1)
  expect(selected[0].textContent).toContain('Wren')
})

it('normalises the wire payload and drops malformed entries', () => {
  const out = normalizeIllustrations({
    through_chapter: 0,
    skipped_chapters: [5, 2, 2, -1, 0, 1.5, '3'],
    scenes: [
      scene(),
      { id: 'bad', svg: '<svg/>', caption: '' },
      { id: '', svg: SVG, caption: 'no id' },
    ],
    portraits: [portrait()],
  })
  expect(out.scenes).toHaveLength(1)
  expect(out.portraits).toHaveLength(1)
  expect(out.portraits[0].character_name).toBe('Mina')
  // Sorted, deduplicated, positive integers only.
  expect(out.skipped_chapters).toEqual([2, 5])
})

it('defaults the skipped list when the server omits it', () => {
  expect(normalizeIllustrations({ scenes: [], portraits: [] }).skipped_chapters).toEqual([])
  expect(normalizeIllustrations(null).skipped_chapters).toEqual([])
})

it('selects a scene by chapter and a portrait by character, and never maps outside the work', () => {
  const d = data()
  expect(sceneForChapter(d, 2)?.id).toBe('ill_1')
  expect(sceneForChapter(d, 3)).toBeNull()
  expect(sceneForChapter(null, 2)).toBeNull()
  expect(portraitForCharacter(d, 'char_mina')?.id).toBe('por_1')
  expect(portraitForCharacter(d, 'char_wren')).toBeNull()

  const match = illustrationMatch(scene({ chapter: 2 }), 4)
  expect(match?.index).toBe(1)
  expect(match?.paragraph).toContain('exactly six passengers')
  expect(illustrationMatch(scene({ chapter: 9 }), 4)).toBeUndefined()
  // A verified passage at the very start of the book keeps its range:
  // Start 0 is a real offset, not "no range".
  const atStart = illustrationMatch(
    scene({
      chapter: 1,
      passage: {
        chapter: 1,
        original: { Start: 0, End: 12 },
        normalized: { Start: 0, End: 12 },
        before: '',
        highlight: 'At low tide,',
        after: ' Mina opened',
      },
    }),
    4,
  )
  expect(atStart?.range).toEqual({ Start: 0, End: 12 })
  expect(atStart?.index).toBe(0)
})
