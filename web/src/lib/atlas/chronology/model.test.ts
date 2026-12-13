import { expect, it } from 'vitest'
import {
  chronologyGroups,
  chronologyLabel,
  compareChronology,
  movementLabel,
  visibleBeatsForChronology,
} from './chronology'
import { fixtureChronologyBeats } from './fixtures'
import type { AtlasBeat } from '../storyline/api'

const ids = (entries: readonly { beat: AtlasBeat }[]) => entries.map((e) => e.beat.id)

it('flashback fixture: told in ch3, happens ch1, moves earlier in chronology lane', () => {
  const result = compareChronology(fixtureChronologyBeats())

  // Telling order: the flashback sits with the other chapter-3 beats.
  expect(ids(result.telling)).toEqual([
    'beat-token',
    'beat-ledger-opens',
    'detail-ledger-entry',
    'beat-crossing-turns',
    'detail-flashback',
    'detail-helping-hand',
    'beat-name-margin',
    'detail-name-reveal',
  ])

  // Chronology lane (asserted only): flashback (ch1 story time)
  // comes before the ledger entry it precedes in story time... its
  // telling rank among asserted beats is 1, chronology rank 0.
  expect(ids(result.chronological)).toEqual([
    'detail-flashback',
    'detail-name-reveal',
    'detail-ledger-entry',
  ])
  const flashback = result.chronological[0]
  expect(flashback.beat.id).toBe('detail-flashback')
  expect(flashback.beat.chapter).toBe(3)
  expect(flashback.beat.reveal_chapter).toBe(3)
  expect(flashback.chronologyChapter).toBe(1)
  expect(flashback.moved).toBe('earlier')
  expect(flashback.delta).toBe(-1)
  expect(chronologyLabel(flashback)).toBe('Happens in chapter 1 · Told in chapter 3')
  expect(movementLabel(flashback)).toBe('happens in an earlier chapter than told')

  // Groups: ch1 same-chapter group in telling order, then ch2.
  const groups = chronologyGroups(result.chronological)
  expect(groups.map((g) => g.chapter)).toEqual([1, 2])
  expect(groups[0].entries.map((e) => e.beat.id)).toEqual([
    'detail-flashback',
    'detail-name-reveal',
  ])
})

it('unknown-order beats are an explicit separate group, never interpolated', () => {
  const result = compareChronology(fixtureChronologyBeats())
  expect(ids(result.unknown)).toEqual([
    'beat-token',
    'beat-ledger-opens',
    'beat-crossing-turns',
    'detail-helping-hand',
    'beat-name-margin',
  ])
  for (const entry of result.unknown) {
    expect(entry.known).toBe(false)
    expect(entry.chronologyIndex).toBeNull()
    expect(chronologyLabel(entry)).toContain("when it happens in the story isn't stated")
  }
  // No unknown beat appears in the chronology lane at all.
  expect(ids(result.chronological)).not.toContain('beat-token')
})

it('restricted view: chronology never pulls a post-limit beat earlier into view', () => {
  const beats = fixtureChronologyBeats()

  // Through ch2: flashback (told/revealed ch3, happens ch1) and the
  // name reveal (told ch4, happens ch1) are both unseen.
  const through2 = compareChronology(beats, 2)
  expect(ids(through2.telling)).toEqual([
    'beat-token',
    'beat-ledger-opens',
    'detail-ledger-entry',
  ])
  expect(ids(through2.chronological)).toEqual(['detail-ledger-entry'])
  expect(ids(through2.unknown)).toEqual(['beat-token', 'beat-ledger-opens'])

  // Through ch3: the flashback is told, so it appears and moves
  // earlier; the ch4 beat (story time ch1) is still hidden.
  const through3 = compareChronology(beats, 3)
  expect(ids(through3.telling)).toContain('detail-flashback')
  expect(ids(through3.chronological)).toEqual(['detail-flashback', 'detail-ledger-entry'])
  expect(ids(through3.telling)).not.toContain('detail-name-reveal')
  expect(ids(through3.chronological)).not.toContain('detail-name-reveal')
  // Revelation scope unchanged: the flashback still reveals at ch3.
  const flashback = through3.chronological.find((e) => e.beat.id === 'detail-flashback')
  expect(flashback?.beat.reveal_chapter).toBe(3)
})

it('visibility gate is telling/reveal based even when chronology is early', () => {
  const beats: AtlasBeat[] = [
    {
      id: 'late-reveal',
      title: 'Revealed late, happens early',
      chapter: 2,
      reveal_chapter: 4,
      chronology_chapter: 1,
      character_ids: ['mina'],
      quote: 'q',
    },
    {
      id: 'plain',
      title: 'Plain beat',
      chapter: 2,
      reveal_chapter: 2,
      chronology_chapter: 2,
      character_ids: ['mina'],
      quote: 'q',
    },
  ]
  expect(visibleBeatsForChronology(beats, 3).map((b) => b.id)).toEqual(['plain'])
  expect(visibleBeatsForChronology(beats, 4).map((b) => b.id)).toEqual(['late-reveal', 'plain'])
  expect(visibleBeatsForChronology(beats).map((b) => b.id)).toEqual(['late-reveal', 'plain'])
})

it('unasserted chronology variants all land in the unknown group', () => {
  const mk = (id: string, chronology_chapter: unknown): AtlasBeat =>
    ({
      id,
      title: id,
      chapter: 1,
      reveal_chapter: 1,
      chronology_chapter,
      character_ids: [],
      quote: id,
    }) as AtlasBeat
  const variants: [string, unknown][] = [
    ['absent', undefined],
    ['zero', 0],
    ['negative', -2],
    ['fractional', 1.5],
    ['stringy', '1'],
  ]
  const beats = variants.map(([id, value]) => mk(id, value))
  beats.push(mk('asserted', 1))
  const result = compareChronology(beats)
  expect(ids(result.chronological)).toEqual(['asserted'])
  expect(new Set(ids(result.unknown))).toEqual(new Set(variants.map(([id]) => id)))
  expect(result.unknown).toHaveLength(variants.length)
})

it('a story-time chapter beyond the limit degrades to unknown, never displayed', () => {
  const beats: AtlasBeat[] = [
    {
      id: 'future-story',
      title: 'Told early, happens after the limit',
      chapter: 2,
      reveal_chapter: 2,
      chronology_chapter: 4,
      character_ids: ['mina'],
      quote: 'q',
    },
  ]
  const restricted = compareChronology(beats, 3)
  expect(ids(restricted.chronological)).toEqual([])
  expect(ids(restricted.unknown)).toEqual(['future-story'])
  expect(chronologyLabel(restricted.unknown[0])).not.toContain('ch4')
  // Whole-work the stored assertion stands.
  const whole = compareChronology(beats)
  expect(ids(whole.chronological)).toEqual(['future-story'])
  expect(chronologyLabel(whole.chronological[0])).toBe('Happens in chapter 4 · Told in chapter 2')
})

it('telling order breaks chapter ties by passage position, chronology groups same-chapter beats', () => {
  const beats = fixtureChronologyBeats()
  const visible = visibleBeatsForChronology(beats)
  // Chapter-3 telling order follows passage starts: crossing(0),
  // flashback(100), helping-hand(200).
  expect(visible.filter((b) => b.chapter === 3).map((b) => b.id)).toEqual([
    'beat-crossing-turns',
    'detail-flashback',
    'detail-helping-hand',
  ])
  const result = compareChronology(beats)
  const groups = chronologyGroups(result.chronological)
  const ch1 = groups.find((g) => g.chapter === 1)!
  expect(ch1.entries).toHaveLength(2)
  // Same-chapter telling tiebreak: told ch3 before told ch4.
  expect(ch1.entries.map((e) => e.beat.chapter)).toEqual([3, 4])
})

it('movement is chapter-based: same-chapter beats get no label despite rank shifts', () => {
  const result = compareChronology(fixtureChronologyBeats())
  const ledger = result.chronological.find((e) => e.beat.id === 'detail-ledger-entry')
  expect(ledger).toBeTruthy()
  // told ch2 · happens ch2 — chapter comparison says "same"…
  expect(ledger!.beat.chapter).toBe(2)
  expect(ledger!.chronologyChapter).toBe(2)
  expect(ledger!.moved).toBe('same')
  expect(movementLabel(ledger!)).toBeNull()
  expect(chronologyLabel(ledger!)).toBe('Happens and is told in chapter 2')
  // …while the internal rank diagnostic still records the peer
  // reorder (asserted telling rank 0 → chronology rank 2). It must
  // not be labelled to readers.
  expect(ledger!.delta).toBe(2)
})

it('a sole flashback is labelled earlier even though its rank delta is zero', () => {
  const beats: AtlasBeat[] = [
    {
      id: 'only-flashback',
      title: 'Only a flashback',
      chapter: 3,
      reveal_chapter: 3,
      chronology_chapter: 1,
      character_ids: ['mina'],
      quote: 'Eleven years earlier, Mina had been small enough to sit on the ferryman’s tool chest.',
    },
  ]
  const result = compareChronology(beats)
  expect(result.chronological).toHaveLength(1)
  const entry = result.chronological[0]
  expect(entry.delta).toBe(0)
  expect(entry.moved).toBe('earlier')
  expect(movementLabel(entry)).toBe('happens in an earlier chapter than told')
})

it('a foretold beat (happens later than told) is labelled later regardless of peers', () => {
  const foretold: AtlasBeat = {
    id: 'foretold',
    title: 'Told in the prologue, happens in ch3',
    chapter: 1,
    reveal_chapter: 1,
    chronology_chapter: 3,
    character_ids: ['mina'],
    quote: 'q',
  }
  const peer: AtlasBeat = {
    id: 'peer',
    title: 'Happens as told in ch2',
    chapter: 2,
    reveal_chapter: 2,
    chronology_chapter: 2,
    character_ids: ['mina'],
    quote: 'q',
  }
  // Sole beat: rank delta is necessarily 0, chapter says later.
  const sole = compareChronology([foretold])
  expect(sole.chronological[0].delta).toBe(0)
  expect(sole.chronological[0].moved).toBe('later')
  expect(movementLabel(sole.chronological[0])).toBe('happens in a later chapter than told')
  // With a peer whose rank it crosses, the label is unchanged.
  const paired = compareChronology([foretold, peer])
  const entry = paired.chronological.find((e) => e.beat.id === 'foretold')!
  expect(entry.moved).toBe('later')
  expect(movementLabel(entry)).toBe('happens in a later chapter than told')
  expect(chronologyLabel(entry)).toBe('Happens in chapter 3 · Told in chapter 1')
})

it('malformed limits fail closed: only undefined/0 mean whole work', () => {
  const beats = fixtureChronologyBeats()
  for (const bad of [Number.NaN, -1, Number.POSITIVE_INFINITY, Number.NEGATIVE_INFINITY, 2.5]) {
    expect(visibleBeatsForChronology(beats, bad), String(bad)).toEqual([])
    const result = compareChronology(beats, bad)
    expect(result.telling).toEqual([])
    expect(result.chronological).toEqual([])
    expect(result.unknown).toEqual([])
    expect(result.throughChapter).toBe(-1)
  }
  // Explicit whole-work spellings still work.
  expect(visibleBeatsForChronology(beats, 0).length).toBe(beats.length)
  expect(visibleBeatsForChronology(beats, undefined).length).toBe(beats.length)
  expect(compareChronology(beats, 0).throughChapter).toBe(0)
})

it('malformed reveal chapters hide the beat at a finite limit; reveal 0 keeps telling semantics', () => {
  const mk = (id: string, reveal_chapter: number, chapter = 2): AtlasBeat => ({
    id,
    title: id,
    chapter,
    reveal_chapter,
    chronology_chapter: 2,
    character_ids: ['mina'],
    quote: 'q',
  })
  const beats = [
    mk('fractional-reveal', 9.5),
    mk('nan-reveal', Number.NaN),
    mk('negative-reveal', -1),
    mk('zero-reveal', 0),
    mk('absent-reveal', undefined as unknown as number),
    mk('good-reveal', 2),
  ]
  // At through=3 the fractional/NaN/negative reveals are malformed
  // and hidden; 0/absent resolve to the telling chapter (2 ≤ 3).
  // (Same chapter and passage position, so ID order decides.)
  expect(visibleBeatsForChronology(beats, 3).map((b) => b.id)).toEqual([
    'absent-reveal',
    'good-reveal',
    'zero-reveal',
  ])
  // Whole work applies no reveal gate.
  expect(visibleBeatsForChronology(beats).map((b) => b.id)).toEqual([
    'absent-reveal',
    'fractional-reveal',
    'good-reveal',
    'nan-reveal',
    'negative-reveal',
    'zero-reveal',
  ])
})

it('duplicate IDs and chapterless beats cannot enter either lane', () => {
  const base = fixtureChronologyBeats()[0]
  const beats: AtlasBeat[] = [
    base,
    { ...base, title: 'Duplicate token beat' },
    { ...base, id: 'chapterless', chapter: 0 },
    { ...base, id: '' },
  ]
  const result = compareChronology(beats)
  expect(ids(result.telling)).toEqual(['beat-token'])
})
