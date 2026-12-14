import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { describe, expect, it } from 'vitest'
import { findQuoteRange, highlightRange, reflow } from './reflow'

const wrapped =
  'At low tide, Mina opened the ferry office for the first\n' +
  'time in eleven years. She shook a nest of receipts out\n' +
  'of the till. On the counter lay the old bell book.\n\n' +
  'A woman in a green coat set down a brass token.\n'

const verse =
  'The river rises slowly,\n' +
  'the ferry bell is still;\n' +
  'we count the crossings\n' +
  'by the light upon the hill.\n'

describe('reflow prose', () => {
  it('joins hard-wrapped prose lines with single spaces', () => {
    const blocks = reflow(wrapped)
    expect(blocks.map((b) => b.kind)).toEqual(['prose', 'prose'])
    expect(blocks[0].text).toBe(
      'At low tide, Mina opened the ferry office for the first time in eleven years. She shook a nest of receipts out of the till. On the counter lay the old bell book.',
    )
    expect(blocks[0].text).not.toContain('\n')
  })

  it('keeps a hyphenated wrap joined without a space', () => {
    const text =
      'She carried the well-\n' +
      'known ledger across the wet stone floor of the ferry office\n' +
      'before the bell rang for the evening crossing home.\n'
    const [block] = reflow(text)
    expect(block.text).toContain('well-known')
    expect(block.text).not.toContain('well- known')
  })

  it('keeps single-line paragraphs as prose paragraphs', () => {
    const blocks = reflow('“Mind the step.”\n\nShe laughed.\n')
    expect(blocks.map((b) => b.kind)).toEqual(['prose', 'prose'])
    expect(blocks[0].text).toBe('“Mind the step.”')
  })

  it('segments map back to original offsets', () => {
    const [block] = reflow(wrapped)
    for (const seg of block.segments) {
      if (seg.text === ' ') continue
      expect(wrapped.slice(seg.origStart, seg.origEnd)).toBe(seg.text)
    }
  })
})

describe('reflow verse, headings, letters', () => {
  it('keeps the real Gita dedication stanza whole (long-line verse)', () => {
    const source = readFileSync(
      resolve(process.cwd(), '../testdata/stories/bhagavad-gita.txt'),
      'utf8',
    )
    const stanza = source
      .slice(source.indexOf('TO INDIA'), source.indexOf('EDWIN ARNOLD'))
      .split('\n')
      .map((line) => line.trim())
      .filter((line) => line.startsWith('So have I') || line.startsWith('By Krishna') || line.startsWith('For England'))
      .join('\n')
    const lines = stanza.split('\n')
    expect(lines).toHaveLength(4)
    expect(Math.max(...lines.map((l) => l.length))).toBeGreaterThan(58)
    const blocks = reflow(stanza)
    expect(blocks).toHaveLength(1)
    expect(blocks[0].kind).toBe('verse')
    expect(blocks[0].text).toBe(stanza)
    expect(blocks[0].text.split('\n')).toEqual(lines)
  })

  it('keeps synthetic 64-character verse lines broken', () => {
    const lines = [
      'When the last pale light has faded from the western hillsides,',
      'and the river carries every lantern past the quiet shoreline,',
      'we shall hear the ferry calling through the midnight mist again,',
      'the old bell answering softly from the other side.',
    ]
    expect(Math.max(...lines.map((l) => l.length))).toBe(64)
    const blocks = reflow(lines.join('\n'))
    expect(blocks).toHaveLength(1)
    expect(blocks[0].kind).toBe('verse')
    expect(blocks[0].text).toBe(lines.join('\n'))
  })

  it('still joins 70-character wrapped prose', () => {
    const prose =
      'At low tide, Mina opened the ferry office for the first time in eleven\n' +
      'years and found the old ledger lying on the counter still wet with ink.\n'
    expect(prose.split('\n')[0].length).toBeGreaterThanOrEqual(70)
    const blocks = reflow(prose)
    expect(blocks).toHaveLength(1)
    expect(blocks[0].kind).toBe('prose')
    expect(blocks[0].text).not.toContain('\n')
  })

  it('keeps short-line verse breaks', () => {
    const blocks = reflow(verse)
    expect(blocks).toHaveLength(1)
    expect(blocks[0].kind).toBe('verse')
    expect(blocks[0].text).toBe(verse.trimEnd())
  })

  it('keeps indented lines broken even in a long block', () => {
    const text =
      'She read the list within the ledger aloud for them:\n' +
      '  six passengers came home;\n' +
      '  seven she counted twice.\n'
    const [block] = reflow(text)
    expect(block.kind).toBe('verse')
    expect(block.text).toContain('\n  six passengers')
  })

  it('does not promote ordinary short unpunctuated prose to a heading', () => {
    for (const text of ['The bell rang twice', 'Wren nodded and left', 'No answer came']) {
      const blocks = reflow(text + '\n')
      expect(blocks).toHaveLength(1)
      expect(blocks[0].kind).toBe('prose')
      expect(blocks[0].text).toBe(text)
    }
  })

  it('keeps an indented Gita stanza whole, speaker line included', () => {
    const source = readFileSync(
      resolve(process.cwd(), '../testdata/stories/bhagavad-gita.txt'),
      'utf8',
    )
    const start = source.indexOf('  Dhritirashtra:')
    const stanza = source.slice(start, source.indexOf('\n\n', start))
    expect(stanza.split('\n')).toHaveLength(4)
    const blocks = reflow(stanza)
    expect(blocks).toHaveLength(1)
    expect(blocks[0].kind).toBe('verse')
    expect(blocks[0].text.split('\n')).toEqual(stanza.split('\n'))
  })

  it('splits a heading from prose when there is no blank line', () => {
    const text =
      'The Ferry\n' +
      'At low tide, Mina opened the ferry office for the first\n' +
      'time in eleven years and found the ledger on the counter.\n'
    const blocks = reflow(text)
    expect(blocks.map((b) => b.kind)).toEqual(['heading', 'prose'])
    expect(blocks[0].text).toBe('The Ferry')
    expect(blocks[1].text).toContain('for the first time in eleven years')
    expect(blocks[1].text).not.toContain('\n')
  })

  it('renders chapter/all-caps lines as headings, not dialogue', () => {
    const blocks = reflow('CHAPTER IV.\n\nBody text follows here now.\n')
    expect(blocks[0].kind).toBe('heading')
    expect(blocks[1].kind).toBe('prose')
    const titled = reflow('The empty chair\n\nBody text follows here now.\n', {
      title: 'The empty chair',
    })
    expect(titled[0].kind).toBe('heading')
  })

  it('preserves a letter sign-off at the end of wrapped prose', () => {
    const text =
      'Dear Mina, I write from the far bank where the ferry\n' +
      'stopped running at first light and the road went under\n' +
      'the brown water before the bell could ring twice.\n' +
      'Yours faithfully,\n' +
      'Wren\n'
    const blocks = reflow(text)
    const kinds = blocks.map((b) => b.kind)
    expect(kinds).toContain('letter')
    const letter = blocks.find((b) => b.kind === 'letter')!
    expect(letter.text).toContain('Yours faithfully,')
    expect(letter.text).toContain('\nWren')
    const prose = blocks.find((b) => b.kind === 'prose')!
    expect(prose.text).not.toContain('Yours')
  })

  it('preserves a pure salutation line before wrapped prose', () => {
    const text =
      'Dear Mina,\n' +
      'I write from the far bank where the ferry stopped running\n' +
      'at first light and the road went under the brown water.\n' +
      'Yours faithfully,\n' +
      'Wren\n'
    const blocks = reflow(text)
    expect(blocks[0].kind).toBe('letter')
    expect(blocks[0].text).toBe('Dear Mina,')
    expect(blocks.at(-1)?.kind).toBe('letter')
  })
})

describe('highlight mapping after reflow', () => {
  it('highlights a quote crossing a removed line break exactly', () => {
    const blocks = reflow(wrapped)
    const quote = 'for the first time in eleven years'
    const range = findQuoteRange(wrapped, quote)
    expect(range).toBeDefined()
    const marked = highlightRange(blocks, range![0], range![1])
    const highlighted = marked
      .flatMap((b) => b.segments)
      .filter((s) => s.highlighted)
      .map((s) => s.text)
      .join('')
    expect(highlighted).toBe(quote)
    // The reflowed display text is the joined line, and the source
    // bytes are untouched.
    expect(marked[0].text).toContain('for the first time in eleven years')
  })

  it('highlights by original range across the joined space', () => {
    const blocks = reflow(wrapped)
    const start = wrapped.indexOf('first\ntime')
    const end = start + 'first\ntime in eleven'.length
    const marked = highlightRange(blocks, start, end)
    const highlighted = marked[0].segments
      .filter((s) => s.highlighted)
      .map((s) => s.text)
      .join('')
    // The removed break displays as one space and is highlighted.
    expect(highlighted).toBe('first time in eleven')
  })

  it('finds a quote recorded with the break already joined', () => {
    const range = findQuoteRange(wrapped, 'office for the first time in eleven years. She shook')
    expect(range).toBeDefined()
    expect(wrapped.slice(range![0], range![1])).toBe(
      'office for the first\ntime in eleven years. She shook',
    )
  })

  it('refuses an ambiguous flexible match within one paragraph', () => {
    const original = 'alpha beta\ngamma. alpha beta gamma.'
    // Exact path is unchanged when the quote is literally present.
    expect(findQuoteRange(original, 'beta\ngamma')).toEqual([6, 16])
    // Flexible (joined-whitespace variant): two candidates in the same
    // paragraph → no highlight rather than a wrong one.
    expect(findQuoteRange(original, 'alpha beta  gamma')).toBeUndefined()
  })

  it('refuses a flexible quote spanning a blank line', () => {
    const original = 'First line here.\n\nSecond line there.'
    expect(findQuoteRange(original, 'First line here. Second line there.')).toBeUndefined()
  })

  it('does not highlight on an empty range', () => {
    const blocks = reflow(wrapped)
    expect(highlightRange(blocks, 10, 10)).toBe(blocks)
  })
})
