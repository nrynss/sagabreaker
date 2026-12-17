import { estimateTokens, formatCount, type Work } from '../ingest/client'

/**
 * Waiting-state helpers for long Savant questions (issue #145).
 *
 * Every number here is an estimate, never a promise: the only measured
 * latencies are single live runs, and the spread at one size is wide.
 */

/**
 * Tokens in the submitted scope: the whole book, or chapters 1..through.
 *
 * The server's `estimated_tokens` covers the whole book, and the scope is a
 * prefix of the book text, so it is scaled by the chapter byte offsets.
 * Without it (an older server), the bytes through the limit are estimated
 * with the same script-aware ratio the reader uses elsewhere. Undefined when
 * the work carries no size at all.
 */
export function scopeTokens(work: Work): number | undefined {
  // `chapters` lists the whole document; the limit's chapter end is looked
  // up by ordinal. `size_bytes` and `estimated_tokens` describe the whole
  // book.
  const scopeEnd =
    work.through > 0
      ? work.chapters.find((chapter) => chapter.ordinal === work.through)?.end
      : work.chapters.at(-1)?.end
  if (!scopeEnd || scopeEnd <= 0) return undefined
  if (work.estimated_tokens && work.estimated_tokens > 0) {
    if (work.through === 0) return work.estimated_tokens
    // Scale only when the scope end lies inside the stored size. For an
    // EPUB, size_bytes is the compressed archive while chapter offsets are
    // extracted bytes, so the chapter end can exceed it; the fraction would
    // clamp to 1 and hand a limited scope the whole-book estimate. Estimate
    // from the scope's own bytes instead.
    if (work.size_bytes && work.size_bytes > 0 && scopeEnd <= work.size_bytes) {
      const fraction = scopeEnd / work.size_bytes
      return Math.max(1, Math.round(work.estimated_tokens * fraction))
    }
  }
  return estimateTokens(scopeEnd)
}

/**
 * Seconds a whole-book question usually takes, interpolated between the
 * measured live runs (docs/evaluation.md):
 *
 * | Book              | Input tokens | Time    |
 * |-------------------|--------------|---------|
 * | The Bell Book     | ~8k          | 18 s    |
 * | Sherlock Holmes   | 222k         | 27–95 s |
 * | King James Bible  | 1.2M         | 31–51 s |
 * | Mahabharata       | 3.6M         | 142 s   |
 *
 * Prefill dominates, so time grows roughly with the prefix, but not
 * smoothly: repeats at one size differ with question shape, reading in parts
 * and provider load (Sherlock's 95 s is above the Bible's 51 s on a sixth of
 * the tokens). The anchors therefore round each book's measured range
 * outward where a single sample gives only a floor, so the line errs slow
 * rather than fast. This is an honest ballpark, not a confidence interval.
 */
const latencyAnchors: readonly (readonly [tokens: number, low: number, high: number])[] = [
  [0, 8, 20],
  [8_000, 15, 30],
  [222_000, 25, 95],
  [1_200_000, 30, 55],
  [3_600_000, 130, 160],
  [4_000_000, 140, 180],
]

export function estimateLatency(tokens: number): { low: number; high: number } {
  const n = Math.max(0, tokens)
  const first = latencyAnchors[0]
  if (n <= first[0]) return { low: first[1], high: first[2] }
  for (let i = 1; i < latencyAnchors.length; i++) {
    const [t1, low1, high1] = latencyAnchors[i - 1]
    const [t2, low2, high2] = latencyAnchors[i]
    if (n <= t2) {
      const f = (n - t1) / (t2 - t1)
      return {
        low: Math.round(low1 + f * (low2 - low1)),
        high: Math.round(high1 + f * (high2 - high1)),
      }
    }
  }
  const last = latencyAnchors.at(-1)!
  return { low: last[1], high: last[2] }
}

/** `3.6M`, `222k`, `8k`, `700`: short token counts for a one-line estimate. */
export function compactTokens(tokens: number): string {
  // One decimal at most, and the threshold is the rounding boundary: a count
  // that would print as "1000k" prints as "1M" instead.
  if (tokens >= 999_500) return `${(tokens / 1_000_000).toFixed(1).replace(/\.0$/, '')}M`
  if (tokens >= 1_000) return `${Math.round(tokens / 1_000)}k`
  return formatCount(tokens)
}

function duration(low: number, high: number): string {
  if (high < 60) return 'under a minute'
  const lo = Math.max(1, Math.round(low / 60))
  const hi = Math.max(lo, Math.ceil(high / 60))
  if (lo === hi) return `about ${hi} minute${hi === 1 ? '' : 's'}`
  return `${lo}–${hi} minutes`
}

/** The one-line estimate shown while a question waits on Savant. */
export function estimateLine(tokens: number): string {
  const { low, high } = estimateLatency(tokens)
  return `Savant is reading ~${compactTokens(tokens)} tokens. This usually takes ${duration(low, high)}.`
}

/** mm:ss for the ticking wait clock (kept out of the live region). */
export function formatElapsed(seconds: number): string {
  const whole = Math.max(0, Math.floor(seconds))
  return `${Math.floor(whole / 60)}:${String(whole % 60).padStart(2, '0')}`
}
