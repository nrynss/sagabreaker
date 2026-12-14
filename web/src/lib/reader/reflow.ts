/**
 * Display-only reflow for hard-wrapped book text (T9.6).
 *
 * Stored source bytes never change: every display segment carries the
 * original-string offsets it came from (`origStart`/`origEnd`, in JS
 * string indices of the text handed in here), so a verified quote's
 * original range maps onto the reflowed text exactly — including when
 * the quote crosses a removed hard line break.
 *
 * Conservative rules (documented so a wrong call is visible, never silent):
 * - Blank lines separate paragraphs. Nothing crosses a blank line.
 * - Prose: consecutive lines that look hard-wrapped (filled to a
 *   roughly constant width, typically >= ~55ch, or a first line that
 *   long) are joined with a single space. A trailing hyphen joins
 *   with no space (the hyphen is kept; we never guess at dehyphenation).
 * - Verse: short-line stanzas (most lines <= 44ch) keep their breaks,
 *   as do long-line stanzas up to 64ch whose lines stay within their
 *   own measure and carry line punctuation/rhythm (e.g. the Gita
 *   dedication). Prose wrapped at >= 70ch never qualifies. Verse is
 *   checked before the letter heuristic; letter furniture (a short
 *   salutation before long prose, a short sign-off) is excluded.
 * - Headings: a line that is all-caps, a chapter/part heading,
 *   a capitalised unquoted short line ending in ':', equals the
 *   caller's chapter title, or is title-shaped (every word
 *   capitalised, <= 4 words, no punctuation — "The Ferry"). A
 *   heading followed by prose with no blank line is split off and
 *   the rest reflows, but indented/verse blocks are classified
 *   FIRST and never lose their first line to a heading split.
 *   Ordinary prose ("The bell rang twice") and quoted dialogue
 *   ("Mind the step.") stay prose.
 * - Letters: a SHORT salutation (< 30ch) followed by long prose
 *   lines (>= 55ch), and sign-off lines (short closing line plus a
 *   short name-like last line, or a 'Yours …' line) at the end of a
 *   prose block, are split out and keep their breaks (kind 'letter').
 * - findQuoteRange's flexible fallback stays inside one paragraph
 *   and refuses ambiguous (multiple) matches; exact matches keep
 *   their original behaviour.
 * - Indented lines (2+ leading spaces) inside a block keep their
 *   breaks: lists, verse indentation and letter bodies are intentional.
 * - Symbol rules (***, ---, …) render centred, breaks kept.
 */

export type BlockKind = 'prose' | 'verse' | 'heading' | 'letter' | 'rule'

export interface DisplaySegment {
  text: string
  /** Inclusive start in the original string. */
  origStart: number
  /** Exclusive end in the original string. */
  origEnd: number
  highlighted?: boolean
}

export interface DisplayBlock {
  kind: BlockKind
  /** Display text: prose joined with spaces, verse/letter with '\n'. */
  text: string
  segments: DisplaySegment[]
  origStart: number
  origEnd: number
}

interface Line {
  /** Line content without its terminator. */
  text: string
  start: number
  /** Index just past the content (start of terminator). */
  contentEnd: number
  /** Index just past the terminator (start of next line). */
  end: number
}

function splitLines(original: string): Line[] {
  const lines: Line[] = []
  let i = 0
  while (i <= original.length) {
    const start = i
    let j = i
    while (j < original.length && original[j] !== '\n' && original[j] !== '\r') j++
    let end = j
    if (original[j] === '\r' && original[j + 1] === '\n') end = j + 2
    else if (original[j] === '\n' || original[j] === '\r') end = j + 1
    lines.push({ text: original.slice(start, j), start, contentEnd: j, end })
    if (j >= original.length) break
    i = end
  }
  return lines
}

const trimStartOf = (s: string) => s.length - s.trimStart().length
const trimEndAt = (s: string) => s.trimEnd().length

/** A trimmed line segment: original slice from first to last non-space. */
function trimmedSegment(line: Line): DisplaySegment {
  const lead = trimStartOf(line.text)
  const end = trimEndAt(line.text)
  return {
    text: line.text.slice(lead, end),
    origStart: line.start + lead,
    origEnd: line.start + end,
  }
}

/** The break between two lines as one display character (' ' or '\n'). */
function joinSegment(prev: Line, next: Line, ch: string): DisplaySegment {
  return { text: ch, origStart: prev.contentEnd, origEnd: next.start }
}

function isHeadingLine(text: string, title?: string): boolean {
  const t = text.trim()
  if (!t || t.length > 90) return false
  const plain = t.replace(/[”"')\]]+$/, '')
  if (title && plain.replace(/\.$/, '') === title.trim().replace(/\.$/, '')) return true
  if (/^(chapter|part|book|prologue|epilogue|appendix)\b/i.test(plain)) return true
  const letters = plain.replace(/[^A-Za-zÀ-ÿ]/g, '')
  if (letters.length >= 3 && letters === letters.toUpperCase() && /[A-Za-zÀ-ÿ]/.test(plain))
    return true
  const tokens = plain.split(/\s+/).filter(Boolean)
  // A speaker/title line ending in ':' is a heading only when it is
  // capitalised and unquoted; a long lead-in sentence ending in ':'
  // is prose, not a heading.
  if (
    plain.length <= 60 &&
    plain.endsWith(':') &&
    tokens.length <= 5 &&
    /^\p{Lu}/u.test(plain) &&
    !/^["'“‘]/.test(plain) &&
    !/[.!?]/.test(plain.slice(0, -1))
  )
    return true
  // Short *title-shaped* line ("The Ferry") above prose: every word
  // capitalised, no terminal punctuation. Ordinary unpunctuated prose
  // ("The bell rang twice", "No answer came") stays prose.
  if (
    plain.length <= 40 &&
    tokens.length <= 4 &&
    /^\p{Lu}/u.test(plain) &&
    !/^["'“‘]/.test(plain) &&
    !/[.!?,;\-—–:]$/.test(plain) &&
    tokens.every((word) => /^\p{Lu}/u.test(word))
  )
    return true
  return false
}

function isRuleLine(text: string): boolean {
  const t = text.trim()
  return t.length >= 3 && t.length <= 12 && /^[*\u2022\u00b7~\-_=]+$/.test(t.replace(/ /g, ''))
}

function indented(line: Line): boolean {
  return /^ {2,}|\t/.test(line.text)
}

/** Hard-wrapped prose shape: filled lines of a fairly constant width. */
function looksWrappedProse(lines: Line[]): boolean {
  const lens = lines.map((l) => l.text.trim().length)
  const filled = lens.slice(0, -1)
  if (filled.length === 0) return lens[0] >= 55
  // At least one non-final line filled to wrap width, and most filled.
  const atWidth = filled.filter((n) => n >= 55).length
  return atWidth >= Math.ceil(filled.length / 2) && Math.max(...filled) >= 58
}

/** Letter furniture can look like short verse; leave it to splitLetter. */
function looksLetterFurniture(lines: Line[]): boolean {
  const first = lines[0].text.trim()
  if (
    first.length < 30 &&
    first.endsWith(',') &&
    !/[.!?]$/.test(first) &&
    lines[1].text.trim().length >= 55
  )
    return true
  const last = lines[lines.length - 1].text.trim()
  const prev = lines[lines.length - 2]?.text.trim() ?? ''
  if (
    last.length < 30 &&
    !/[.!?]$/.test(last) &&
    (prev.endsWith(',') || /^(yours|regards|sincerely|faithfully|cheers|love)\b/i.test(prev))
  )
    return true
  return false
}

function looksVerse(lines: Line[]): boolean {
  if (lines.length < 2) return false
  if (looksLetterFurniture(lines)) return false
  const lens = lines.map((l) => l.text.trim().length)
  const max = Math.max(...lens)
  if (lens.every((n) => n === 0)) return false
  // Classic short-line stanza: most lines well under 45ch.
  const short = lens.filter((n) => n <= 44).length
  if (short >= Math.ceil(lines.length / 2)) return true
  // Long-line verse (e.g. the Gita dedication, lines up to ~64ch):
  // 3+ lines that stay within a verse-sized measure relative to their
  // own max, and carry the punctuation/rhythm of authored lines rather
  // than a uniform 70ch prose wrap. Prose wraps at >=70ch and so
  // never reaches this branch. Verse is checked before the letter
  // heuristic, so a comma-ending verse line is never a salutation.
  if (lines.length < 3 || max > 64) return false
  const sorted = [...lens].sort((a, b) => a - b)
  const median = sorted[Math.floor(sorted.length / 2)]
  const withinOwnMeasure = lens.every((n) => n <= Math.max(64, median * 1.5))
  if (!withinOwnMeasure) return false
  const varied = Math.min(...lens) <= max * 0.85 || Math.min(...lens) <= median - 7
  const shaped =
    lines.filter((l) => /[,;:!?\u2014\u2013]$/.test(l.text.trim())).length >=
    Math.max(2, Math.ceil(lines.length / 2))
  return varied && shaped
}

function proseBlock(lines: Line[]): DisplayBlock {
  const segments: DisplaySegment[] = []
  lines.forEach((line, i) => {
    if (i > 0) {
      const prev = lines[i - 1].text.trimEnd()
      // Hyphenated wrap: keep the hyphen, add no space.
      segments.push(joinSegment(lines[i - 1], line, prev.endsWith('-') ? '' : ' '))
    }
    segments.push(trimmedSegment(line))
  })
  return block('prose', segments, lines)
}

function keptBlock(lines: Line[], kind: BlockKind): DisplayBlock {
  const segments: DisplaySegment[] = []
  lines.forEach((line, i) => {
    if (i > 0) segments.push(joinSegment(lines[i - 1], line, '\n'))
    // Verse/letter/rule lines keep leading indentation, drop trailing.
    const end = trimEndAt(line.text)
    segments.push({ text: line.text.slice(0, end), origStart: line.start, origEnd: line.start + end })
  })
  return block(kind, segments, lines)
}

function block(kind: BlockKind, segments: DisplaySegment[], lines: Line[]): DisplayBlock {
  const kept = segments.filter((s) => s.text !== '' || s.origEnd > s.origStart)
  return {
    kind,
    text: kept.map((s) => s.text).join(''),
    segments: kept,
    origStart: lines[0].start,
    origEnd: lines[lines.length - 1].contentEnd,
  }
}

/**
 * Split letter furniture (salutation / sign-off) out of a prose block.
 * Returns 1-3 blocks; untouched prose returns itself.
 */
function splitLetter(lines: Line[]): DisplayBlock[] {
  if (lines.length < 3) return [proseBlock(lines)]
  const out: DisplayBlock[] = []
  let rest = lines
  const first = lines[0].text.trim()
  if (
    // A salutation is a SHORT line ("Dear Mina,"). A ~55-64ch line
    // ending in a comma is ordinary long-line verse, not a letter
    // salutation (Gita dedication, T9.6 r2).
    first.length < 30 &&
    first.endsWith(',') &&
    !/[.!?]$/.test(first) &&
    lines[1].text.trim().length >= 55
  ) {
    out.push(keptBlock([lines[0]], 'letter'))
    rest = lines.slice(1)
  }
  // Sign-off: trailing short lines after wrapped prose. One closing
  // line ("Yours faithfully,") plus an optional short name line.
  // The prose before it must contain a filled wrap line, so ordinary
  // short closing paragraphs of verse are never claimed here.
  let signoff: Line[] = []
  const tail = rest.slice()
  const isNameLine = (t: string) =>
    t.length <= 40 && t.split(/\s+/).filter(Boolean).length <= 4 && !/[.!?]$/.test(t)
  const hasWrappedLine = (ls: Line[]) => ls.some((l) => l.text.trim().length >= 48)
  if (tail.length >= 3) {
    const last = tail[tail.length - 1].text.trim()
    const prev = tail[tail.length - 2].text.trim()
    const prosePart = tail.slice(0, -2)
    if (
      prosePart.length >= 1 &&
      hasWrappedLine(prosePart) &&
      prev.length <= 48 &&
      prev.split(/\s+/).filter(Boolean).length <= 5 &&
      (prev.endsWith(',') || /^(yours|regards|sincerely|faithfully|cheers|love)\b/i.test(prev)) &&
      isNameLine(last)
    ) {
      signoff = tail.slice(-2)
      rest = tail.slice(0, -2)
    } else if (
      tail.slice(0, -1).length >= 1 &&
      hasWrappedLine(tail.slice(0, -1)) &&
      last.length <= 48 &&
      last.split(/\s+/).filter(Boolean).length <= 5 &&
      (/^(yours|regards|sincerely|faithfully|cheers|love)\b/i.test(last) ||
        (last.endsWith(',') && looksWrappedProse(tail.slice(0, -1))))
    ) {
      signoff = tail.slice(-1)
      rest = tail.slice(0, -1)
    }
  }
  out.push(...(rest.length ? [proseBlock(rest)] : []))
  if (signoff.length) out.push(keptBlock(signoff, 'letter'))
  return out
}

export interface ReflowOptions {
  /** Chapter title: a line equal to it renders as a heading. */
  title?: string
}

/** Reflow one chapter's original text into display blocks. */
export function reflow(original: string, options: ReflowOptions = {}): DisplayBlock[] {
  const lines = splitLines(original)
  const blocks: DisplayBlock[] = []
  let para: Line[] = []
  const emit = (trimmed: Line[]) => {
    if (!trimmed.length) return
    // Indented stanzas (Gita's "Dhritirashtra:" / "Sanjaya:" blocks)
    // are verse wholesale: never split a speaker line off as a
    // heading. Verse/indent classification precedes heading-split.
    if (trimmed.some(indented) && !looksWrappedProse(trimmed)) {
      blocks.push(keptBlock(trimmed, 'verse'))
      return
    }
    // A heading with prose immediately below it (no blank line) is
    // still two blocks: emit the heading line, then reflow the rest.
    if (trimmed.length > 1 && isHeadingLine(trimmed[0].text, options.title)) {
      blocks.push(keptBlock([trimmed[0]], 'heading'))
      emit(trimmed.slice(1))
      return
    }
    if (trimmed.length === 1 && isRuleLine(trimmed[0].text)) blocks.push(keptBlock(trimmed, 'rule'))
    else if (trimmed.length === 1 && isHeadingLine(trimmed[0].text, options.title))
      blocks.push(keptBlock(trimmed, 'heading'))
    else if (looksVerse(trimmed)) blocks.push(keptBlock(trimmed, 'verse'))
    else blocks.push(...splitLetter(trimmed))
  }
  const flush = () => {
    if (!para.length) return
    const trimmed = para.filter((l) => l.text.trim() !== '')
    para = []
    emit(trimmed)
  }
  for (const line of lines) {
    if (line.text.trim() === '') flush()
    else para.push(line)
  }
  flush()
  return blocks
}

/**
 * Flag the segments of `blocks` overlapped by original range
 * [start, end). Segments are split at the range edges so the
 * highlighted display text is exactly the quote (a quote crossing a
 * removed hard break highlights the joined space between its parts).
 * Input blocks are not mutated.
 */
export function highlightRange(
  blocks: DisplayBlock[],
  start: number,
  end: number,
): DisplayBlock[] {
  if (end <= start) return blocks
  return blocks.map((b) => {
    // No overlap (a block ending exactly at `start` shares no
    // characters with the range).
    if (b.origEnd <= start || b.origStart >= end) return b
    const segments: DisplaySegment[] = []
    for (const seg of b.segments) {
      if (seg.origEnd <= start || seg.origStart >= end) {
        segments.push(seg)
        continue
      }
      // Overlap. Plain segments are verbatim original slices, so
      // display offsets track original offsets 1:1. Joined segments
      // (one display char over the break) highlight whole.
      if (seg.text.length === seg.origEnd - seg.origStart) {
        const lo = Math.max(seg.origStart, start)
        const hi = Math.min(seg.origEnd, end)
        if (lo > seg.origStart)
          segments.push({ ...seg, text: seg.text.slice(0, lo - seg.origStart), origEnd: lo })
        if (hi > lo)
          segments.push({
            text: seg.text.slice(lo - seg.origStart, hi - seg.origStart),
            origStart: lo,
            origEnd: hi,
            highlighted: true,
          })
        if (hi < seg.origEnd)
          segments.push({
            ...seg,
            text: seg.text.slice(hi - seg.origStart),
            origStart: hi,
            highlighted: undefined,
          })
      } else if (seg.text === ' ' || seg.text === '\n') {
        segments.push({ ...seg, highlighted: true })
      } else {
        segments.push({ ...seg, highlighted: true })
      }
    }
    return { ...b, segments }
  })
}

/**
 * Locate a verified quote in the original text. Exact match first;
 * then a whitespace-flexible match (a hard line break may stand for
 * one space in the quote, and vice versa) so quotes that cross a
 * removed break still land. The flexible pass is confined to ONE
 * original paragraph and is ambiguous when it matches more than
 * once: no wrong highlight is better than a mis-targeted one.
 * Returns original-string [start, end) or undefined.
 */
function flexibleMatchesIn(text: string, quote: string): [number, number][] {
  // Collapse whitespace runs to one space, remembering the original
  // index of each kept character (so ranges still index source bytes).
  let norm = ''
  const map: number[] = []
  for (let i = 0; i < text.length; ) {
    if (/\s/.test(text[i])) {
      if (norm && i + 1 < text.length && !/\s/.test(text[i + 1])) {
        norm += ' '
        map.push(i)
      }
      while (i < text.length && /\s/.test(text[i])) i++
    } else {
      norm += text[i]
      map.push(i)
      i++
    }
  }
  const needle = quote.trim().replace(/\s+/g, ' ')
  if (!needle) return []
  const out: [number, number][] = []
  for (let at = norm.indexOf(needle); at >= 0; at = norm.indexOf(needle, at + 1)) {
    out.push([map[at], map[at + needle.length - 1] + 1])
  }
  return out
}

export function findQuoteRange(original: string, quote: string): [number, number] | undefined {
  const q = quote.trim()
  if (!q) return undefined
  const exact = original.indexOf(q)
  if (exact >= 0) return [exact, exact + q.length]
  // Paragraph boundaries are absolute: a flexible match may cross a
  // hard line break inside a paragraph, never a blank line.
  const candidates: [number, number][] = []
  const boundary = /\n\s*\n/g
  let from = 0
  let m: RegExpExecArray | null
  while ((m = boundary.exec(original))) {
    candidates.push(...flexibleMatchesIn(original.slice(from, m.index), q))
    from = m.index + m[0].length
  }
  candidates.push(...flexibleMatchesIn(original.slice(from), q))
  return candidates.length === 1 ? candidates[0] : undefined
}
