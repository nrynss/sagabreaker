/**
 * The first-open choice, remembered per book in this browser. The key is
 * only the work id: it is the same for an anonymous reader and a signed-in
 * account, and Library, upload and Book ID opens all read it.
 *
 * A limit bounds what Savant is sent and what the atlas/recap draw from.
 * It is not a promise about what a model may already know about a famous
 * book, so no copy here calls it "spoiler-free" or "spoiler-safe".
 */

export type OpeningChoice = 'starting' | 'returning' | 'whole' | 'looking'

export interface OpeningAnswer {
  choice: OpeningChoice
  /** Inclusive chapter ordinal for the limit; 0 = whole book. */
  through: number
}

const prefix = 'sagabreaker:opening:'
const choices: readonly OpeningChoice[] = ['starting', 'returning', 'whole', 'looking']

function store(): Storage | undefined {
  try {
    return window.localStorage
  } catch {
    return undefined
  }
}

export function openingKey(workId: string): string {
  return prefix + workId
}

export function readOpening(workId: string): OpeningAnswer | null {
  try {
    const raw = store()?.getItem(openingKey(workId))
    if (!raw) return null
    const value: unknown = JSON.parse(raw)
    if (!value || typeof value !== 'object') return null
    const { choice, through } = value as Partial<OpeningAnswer>
    if (!choice || !choices.includes(choice)) return null
    if (!Number.isSafeInteger(through) || (through as number) < 0) return null
    return { choice, through: through as number }
  } catch {
    return null
  }
}

export function saveOpening(workId: string, answer: OpeningAnswer): void {
  try {
    store()?.setItem(openingKey(workId), JSON.stringify(answer))
  } catch {
    // Private browsing or full storage: the choice still applies this
    // session; only recall on a later visit is lost. Never block reading.
  }
}

/** Chapter ordinals that the server accepts as a limit (uncertain ones cannot be chosen). */
export function selectableLimits(
  chapters: readonly { ordinal: number; uncertain: boolean }[],
): number[] {
  return chapters.filter((chapter) => !chapter.uncertain).map((chapter) => chapter.ordinal)
}

/**
 * Clamp a remembered limit to a chapter with a certain boundary. Never
 * widen past what was asked for: fall back to the last certain chapter at
 * or before it. A caller re-asks when the clamp changes the answer, so a
 * whole-book limit can never appear silently.
 */
export function safeLimit(
  through: number,
  chapters: readonly { ordinal: number; uncertain: boolean }[],
): number {
  if (!Number.isSafeInteger(through) || through < 0) return 0
  if (through === 0) return 0
  const match = chapters.find((chapter) => chapter.ordinal === through)
  if (match && !match.uncertain) return through
  const lower = chapters
    .filter((chapter) => chapter.ordinal < through && !chapter.uncertain)
    .map((chapter) => chapter.ordinal)
  return lower.length ? Math.max(...lower) : 0
}

/** Where the reader lands for a choice: reached chapter on a return, otherwise chapter 1. */
export function openingChapter(answer: OpeningAnswer, chapterCount: number): number {
  const wanted =
    answer.choice === 'returning' && answer.through > 0 ? answer.through : 1
  return Math.min(Math.max(wanted, 1), Math.max(chapterCount, 1))
}

export function limitLabel(through: number): string {
  if (!Number.isSafeInteger(through) || through <= 0) return 'Whole book'
  return through === 1 ? 'Chapter 1' : 'Chapters 1–' + through
}
