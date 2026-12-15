// A snapshot of what SubQ Savant did on sagabreaker.nryn.dev, read from
// the production database on 15 December 2026 at 05:40 UTC. It is
// written down here, not fetched, so the page costs nothing to open and
// says exactly what was true when it was taken.

export const takenAt = '15 December 2026, 05:40 UTC'

export const totals = {
  calls: 193,
  inputTokens: 41_850_579,
  cachedTokens: 2_042_880,
  outputTokens: 2_304_209,
  reasoningTokens: 1_842_351,
  largestCall: 3_628_465,
  windowTokens: 4_000_000,
  quotesSaved: 18_354,
  stageResults: 526,
  stageResultsCalled: 93,
  readings: 275,
  readers: 198,
}

export const byDay = [
  { day: '13 Dec', calls: 57, inputTokens: 1_271_544 },
  { day: '14 Dec', calls: 98, inputTokens: 35_693_509 },
  { day: '15 Dec', calls: 38, inputTokens: 4_885_526 },
]

// Runs of a stage that called Savant, by how they ended. "Refused" means
// our checks rejected the answer; "unknown" means the stream ended before
// an answer arrived, including runs cut off by our own restarts.
export const stages = [
  { stage: 'Overview', what: 'cast, beats and threads', runs: 56, committed: 34, refused: 5, unknown: 17 },
  { stage: 'Scenes', what: 'who was there, and relationships', runs: 34, committed: 18, refused: 13, unknown: 3 },
  { stage: 'Beats', what: 'what changed, in detail', runs: 35, committed: 19, refused: 14, unknown: 2 },
  { stage: 'Continuity', what: 'hypotheses to check', runs: 18, committed: 18, refused: 0, unknown: 0 },
  { stage: 'Recap', what: 'previously on', runs: 6, committed: 4, refused: 2, unknown: 0 },
]

export type BookRow = {
  title: string
  chapters: number
  characters: number
  beats: number
  detailBeats: number
  scenes: number
  relations: number
  findings: number
  allStages: boolean
}

export const books: BookRow[] = [
  { title: 'A Christmas Carol', chapters: 1, characters: 12, beats: 34, detailBeats: 13, scenes: 10, relations: 1, findings: 4, allStages: true },
  { title: 'A Study in Scarlet', chapters: 14, characters: 17, beats: 30, detailBeats: 20, scenes: 17, relations: 3, findings: 5, allStages: true },
  { title: 'Adventures of Huckleberry Finn', chapters: 84, characters: 18, beats: 38, detailBeats: 13, scenes: 45, relations: 1, findings: 3, allStages: true },
  { title: "Alice's Adventures in Wonderland", chapters: 12, characters: 20, beats: 30, detailBeats: 15, scenes: 33, relations: 4, findings: 4, allStages: true },
  { title: 'Dracula', chapters: 27, characters: 13, beats: 25, detailBeats: 14, scenes: 27, relations: 1, findings: 4, allStages: true },
  { title: 'Faraday as a Discoverer', chapters: 32, characters: 20, beats: 33, detailBeats: 13, scenes: 41, relations: 5, findings: 3, allStages: true },
  { title: 'Frankenstein', chapters: 24, characters: 18, beats: 44, detailBeats: 14, scenes: 22, relations: 6, findings: 1, allStages: true },
  { title: 'Hamlet', chapters: 1, characters: 18, beats: 39, detailBeats: 14, scenes: 5, relations: 3, findings: 4, allStages: true },
  { title: 'Meditations', chapters: 1, characters: 20, beats: 28, detailBeats: 8, scenes: 7, relations: 0, findings: 5, allStages: true },
  { title: 'Pride and Prejudice', chapters: 61, characters: 12, beats: 26, detailBeats: 5, scenes: 34, relations: 1, findings: 4, allStages: true },
  { title: 'The Adventures of Sherlock Holmes', chapters: 12, characters: 18, beats: 49, detailBeats: 17, scenes: 38, relations: 1, findings: 4, allStages: true },
  { title: 'The Bell Book', chapters: 4, characters: 3, beats: 16, detailBeats: 7, scenes: 4, relations: 1, findings: 1, allStages: true },
  { title: 'The Count of Monte Cristo', chapters: 117, characters: 16, beats: 49, detailBeats: 15, scenes: 29, relations: 0, findings: 7, allStages: true },
  { title: 'The Great Gatsby', chapters: 1, characters: 14, beats: 32, detailBeats: 10, scenes: 8, relations: 0, findings: 1, allStages: true },
  { title: 'The King James Bible', chapters: 66, characters: 18, beats: 50, detailBeats: 12, scenes: 36, relations: 4, findings: 0, allStages: true },
  { title: 'The Mahabharata', chapters: 2108, characters: 10, beats: 28, detailBeats: 0, scenes: 0, relations: 0, findings: 0, allStages: false },
  { title: 'The Song Celestial (Bhagavad Gita)', chapters: 18, characters: 20, beats: 36, detailBeats: 13, scenes: 16, relations: 2, findings: 6, allStages: true },
  { title: 'The Time Machine', chapters: 1, characters: 11, beats: 23, detailBeats: 11, scenes: 1, relations: 0, findings: 0, allStages: true },
  { title: 'Treasure Island', chapters: 12, characters: 12, beats: 28, detailBeats: 17, scenes: 24, relations: 4, findings: 5, allStages: true },
]
