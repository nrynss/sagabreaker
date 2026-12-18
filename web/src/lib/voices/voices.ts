// Famous lines from books on the shelf, retold as a caveman by SubQ
// Savant on 18 December 2026 (response resp_01a289faf9b67781b9862e69c16f2a82;
// docs/report.md). Each original is copied from our edition of the book.
// The caveman lines are Savant's, unedited; we chose one of the three
// versions it gave for each.

export type Voice = { book: string; where: string; original: string; caveman: string }

export const voices: Voice[] = [
  {
    book: 'Pride and Prejudice',
    where: 'Chapter 1',
    original:
      'It is a truth universally acknowledged, that a single man in possession of a good fortune, must be in want of a wife.',
    caveman: 'All tribe know true thing: man alone with pile shiny stones want mate.',
  },
  {
    book: 'Hamlet',
    where: 'Act III, Scene 1',
    original: 'To be, or not to be, that is the question:',
    caveman: 'Live, or no live? That question.',
  },
  {
    book: 'The Song Celestial (Bhagavad Gita)',
    where: 'Chapter 11',
    original:
      'Thou seest Me as Time who kills,\nTime who brings all to doom,\nThe Slayer Time, Ancient of Days, come hither to consume;',
    caveman: 'You see me: Big Killer. Me kill all, bring dark end. Me old as rocks. Me come eat.',
  },
  {
    book: 'The King James Bible',
    where: 'Genesis 1:1',
    original: 'In the beginning God created the heaven and the earth.',
    caveman: 'First, big chief in sky make sky and ground.',
  },
  {
    book: 'The Adventures of Sherlock Holmes',
    where: 'A Scandal in Bohemia',
    original: 'It is a capital mistake to theorise before one has data.',
    caveman: 'Big mistake: make story before see tracks.',
  },
  {
    book: 'The Song Celestial (Bhagavad Gita)',
    where: 'Chapter 2',
    original: 'Let right deeds be\nThy motive, not the fruit which comes from them.',
    caveman: 'Do right thing. No chase berries.',
  },
  {
    book: 'The King James Bible',
    where: 'Song of Solomon 7:11–12',
    original:
      'Come, my beloved, let us go forth into the field; let us lodge in the villages. Let us get up early to the vineyards; let us see if the vine flourish, whether the tender grape appear, and the pomegranates bud forth: there will I give thee my loves.',
    caveman: 'Come, dear one. Us go field, sleep camp. Wake early, look vine, grape, red fruit. There me give love.',
  },
  {
    book: 'The Great Gatsby',
    where: 'The last line',
    original: 'So we beat on, boats against the current, borne back ceaselessly into the past.',
    caveman:
      'Us push on, paddle hard, never stop. River push back. Something carry us, always, back to old days, back to old cave we no can leave.',
  },
]
