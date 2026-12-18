// A snapshot of what SubQ Savant did on sagabreaker.nryn.dev, read from
// the production database on 18 December 2026 at 16:11 UTC. It is
// written down here, not fetched, so the page costs nothing to open and
// says exactly what was true when it was taken. docs/report.md has the
// same numbers with more detail.

export const takenAt = '18 December 2026, 16:11 UTC'

export const totals = {
  calls: 417,
  inputTokens: 151_379_442,
  cachedTokens: 30_180_992,
  outputTokens: 6_844_400,
  reasoningTokens: 5_105_652,
  largestCall: 3_630_042,
  windowTokens: 4_000_000,
  callsOver3M: 19,
  passagesQuoted: 4_212,
  quoteLinks: 34_870,
  sceneDrawings: 386,
  portraitDrawings: 200,
  stageResults: 1_375,
  stageResultsCalled: 274,
  readings: 406,
  readers: 308,
}

export const byDay = [
  { day: '13 Dec', calls: 57, inputTokens: 1_271_544 },
  { day: '14 Dec', calls: 98, inputTokens: 35_693_509 },
  { day: '15 Dec', calls: 43, inputTokens: 8_850_299 },
  { day: '17 Dec', calls: 81, inputTokens: 65_260_842 },
  { day: '18 Dec', calls: 138, inputTokens: 40_303_248 },
]

// Runs of a stage that called Savant, by how they ended. "Refused" means
// our checks rejected the answer; "unknown" means the stream ended before
// an answer arrived, including runs cut off by our own restarts. Runs of
// one part of a long book are counted with their stage.
export const stages = [
  { stage: 'Overview', what: 'cast, beats and threads', runs: 92, committed: 58, refused: 12, unknown: 22 },
  { stage: 'Drawings', what: 'a scene per chapter, and portraits', runs: 150, committed: 127, refused: 21, unknown: 2 },
  { stage: 'Scenes', what: 'who was there, and relationships', runs: 44, committed: 28, refused: 13, unknown: 3 },
  { stage: 'Beats', what: 'what changed, in detail', runs: 49, committed: 28, refused: 19, unknown: 2 },
  { stage: 'Continuity', what: 'hypotheses to check', runs: 28, committed: 28, refused: 0, unknown: 0 },
  { stage: 'Recap', what: 'previously on', runs: 7, committed: 5, refused: 2, unknown: 0 },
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
  sceneDrawings: number
  portraits: number
}

export const books: BookRow[] = [
  { title: 'A Christmas Carol', chapters: 5, characters: 19, beats: 34, detailBeats: 15, scenes: 23, relations: 5, findings: 4, sceneDrawings: 5, portraits: 10 },
  { title: 'A Study in Scarlet', chapters: 14, characters: 17, beats: 30, detailBeats: 20, scenes: 17, relations: 3, findings: 5, sceneDrawings: 14, portraits: 10 },
  { title: 'Adventures of Huckleberry Finn', chapters: 43, characters: 18, beats: 42, detailBeats: 28, scenes: 42, relations: 7, findings: 7, sceneDrawings: 43, portraits: 10 },
  { title: "Alice's Adventures in Wonderland", chapters: 12, characters: 20, beats: 30, detailBeats: 15, scenes: 33, relations: 4, findings: 4, sceneDrawings: 12, portraits: 10 },
  { title: 'Dracula', chapters: 27, characters: 13, beats: 25, detailBeats: 14, scenes: 27, relations: 1, findings: 4, sceneDrawings: 27, portraits: 10 },
  { title: 'Faraday as a Discoverer', chapters: 16, characters: 20, beats: 48, detailBeats: 32, scenes: 21, relations: 0, findings: 8, sceneDrawings: 16, portraits: 10 },
  { title: 'Frankenstein', chapters: 24, characters: 18, beats: 44, detailBeats: 14, scenes: 22, relations: 6, findings: 1, sceneDrawings: 24, portraits: 10 },
  { title: 'Hamlet', chapters: 20, characters: 20, beats: 40, detailBeats: 12, scenes: 20, relations: 8, findings: 2, sceneDrawings: 20, portraits: 10 },
  { title: 'Meditations', chapters: 12, characters: 20, beats: 28, detailBeats: 15, scenes: 6, relations: 0, findings: 3, sceneDrawings: 12, portraits: 10 },
  { title: 'Pride and Prejudice', chapters: 61, characters: 12, beats: 26, detailBeats: 5, scenes: 34, relations: 1, findings: 4, sceneDrawings: 61, portraits: 10 },
  { title: 'The Adventures of Sherlock Holmes', chapters: 12, characters: 18, beats: 49, detailBeats: 17, scenes: 38, relations: 1, findings: 4, sceneDrawings: 12, portraits: 10 },
  { title: 'The Bell Book', chapters: 4, characters: 3, beats: 16, detailBeats: 7, scenes: 4, relations: 1, findings: 1, sceneDrawings: 4, portraits: 3 },
  { title: 'The Count of Monte Cristo', chapters: 117, characters: 16, beats: 49, detailBeats: 15, scenes: 29, relations: 0, findings: 7, sceneDrawings: 54, portraits: 10 },
  { title: 'The Great Gatsby', chapters: 9, characters: 19, beats: 35, detailBeats: 23, scenes: 48, relations: 6, findings: 8, sceneDrawings: 9, portraits: 10 },
  { title: 'The King James Bible', chapters: 66, characters: 18, beats: 50, detailBeats: 12, scenes: 36, relations: 4, findings: 0, sceneDrawings: 1, portraits: 10 },
  { title: 'The Mahabharata', chapters: 2108, characters: 20, beats: 29, detailBeats: 21, scenes: 52, relations: 2, findings: 10, sceneDrawings: 18, portraits: 9 },
  { title: 'The Song Celestial (Bhagavad Gita)', chapters: 18, characters: 20, beats: 36, detailBeats: 13, scenes: 16, relations: 2, findings: 6, sceneDrawings: 4, portraits: 10 },
  { title: 'The Time Machine', chapters: 16, characters: 8, beats: 29, detailBeats: 22, scenes: 12, relations: 1, findings: 6, sceneDrawings: 16, portraits: 8 },
  { title: 'Treasure Island', chapters: 34, characters: 18, beats: 32, detailBeats: 0, scenes: 34, relations: 5, findings: 2, sceneDrawings: 34, portraits: 10 },
]
