declare const __BOOKS__: { id: string; title: string; text: string }[]

export const books = __BOOKS__.map(({ id, title, text }) => ({
  id,
  title,
  chapters: text
    .split(/^(?:Chapter \d+\. |CHAPTER [IVX]+\.\n)/m)
    .slice(1)
    .map((section) => {
      const [heading, ...body] = section.trim().split(/\n{2,}/)
      return {
        title: heading.replace(/\.$/, ''),
        text: body.join('\n\n').replace(/\n+PART II\.[\s\S]*$/, ''),
      }
    }),
}))

export const states = {
  ready: '',
  partial: 'Analysis in progress. The first two chapters are mapped.',
  loading: 'Mapping the story…',
  empty: 'No atlas yet. Read a chapter or ask about the text.',
  failed: 'Analysis failed. The text and questions are still available.',
}

export type Analysis = keyof typeof states
export function fixtureState(value: string | null): Analysis {
  return value && Object.hasOwn(states, value) ? (value as Analysis) : 'ready'
}

export const cast = [
  {
    name: 'Mina',
    notes: [
      'Reopens the ferry office.',
      'Reads the final entry.',
      'Remembers being the seventh passenger.',
      'Adds her name in the margin.',
    ],
  },
  {
    name: 'Wren',
    notes: [
      'Arrives with a brass token.',
      'Studies the book and asks about Teo.',
      'The girl in the memory is unnamed.',
      'Gives her name as Lúcia Vale.',
    ],
  },
  {
    name: 'Teo',
    notes: [
      'Outside this scene.',
      'Mentioned only. He is away in Reykjavík.',
      'Outside this scene.',
      'Outside this scene.',
    ],
  },
]

export const threads = [
  {
    name: 'The ledger',
    color: 'var(--rust)',
    ranks: [0, 0, 2, 0],
    notes: [
      'The old record of crossings lies on the counter.',
      'The final entry records six passengers.',
      'Mina remembers seven passengers, including herself.',
      'Mina adds her name beside the six dots.',
    ],
  },
  {
    name: 'The brass token',
    color: 'var(--teal)',
    ranks: [1, 2, 0, 1],
    notes: [
      'The stranger sets a brass token down.',
      'The token drops out of view.',
      'A brass disc rings against the rail.',
      'The name on the rim matches a signature.',
    ],
  },
  {
    name: 'The crossing',
    color: 'var(--gold)',
    ranks: [2, 1, 1, 2],
    notes: [
      'The river rises across the road.',
      'The last journey of the Heron enters the conversation.',
      'A flashback returns to the ferry eleven years earlier.',
      'The two women recognise each other.',
    ],
  },
]

export const summaries = [
  'Mina returns to the ferry office after eleven years. A stranger in a green coat arrives with a brass token as the tide rises.',
  'A pressed fern marks the old ledger. Wren asks after Teo, and Mina reads the record of the Heron’s final crossing.',
  'Eleven years earlier, a girl with a brass disc helps Mina aboard. Mina’s memory of the passenger count differs from the ledger.',
  'A name on the token connects Wren to the girl on the ferry. Mina writes her own name beside the six dots.',
]

export const examples: Record<string, Record<string, string>> = {
  'the-bell-book': {
    'Who is Wren?': 'My name is Lúcia Vale',
    'What is in the bell book?': 'each crossing signed',
    'Where is Teo?': 'Teo is still in Reykjavík',
  },
  'a-study-in-scarlet': {
    'What is Holmes’s profession?': 'I’m a consulting detective',
    'Where do the two men live?': '221B, Baker Street, of which',
    'What did Watson study?': 'degree of Doctor of Medicine',
  },
}

// Fixture answers are literal excerpts. No generated claims or network requests.
export function findPassage(book: (typeof books)[number], chapter: number, question: string) {
  const anchor = Object.entries(examples[book.id]).find(
    ([prompt]) =>
      prompt.toLowerCase().replace(/\?$/, '') === question.trim().toLowerCase().replace(/\?$/, ''),
  )?.[1]
  const terms = new Set(
    question
      .toLowerCase()
      .match(/[\p{L}]{3,}/gu)
      ?.filter(
        (word) =>
          ![
            'what',
            'who',
            'where',
            'when',
            'why',
            'how',
            'did',
            'was',
            'the',
            'and',
            'does',
            'for',
            'are',
            'about',
            'from',
            'can',
            'you',
            'she',
            'with',
          ].includes(word),
      ),
  )
  const matches = book.chapters.flatMap(({ text }, index) =>
    text.split('\n\n').map((paragraph) => {
      const words = new Set(paragraph.toLowerCase().match(/[\p{L}]+/gu))
      const score = anchor
        ? Number(paragraph.includes(anchor))
        : [...terms].filter((term) => words.has(term)).length
      return { index, paragraph, score }
    }),
  )
  return matches
    .filter((m) => m.score)
    .sort((a, b) => b.score - a.score || Math.abs(a.index - chapter) - Math.abs(b.index - chapter))[0]
}
