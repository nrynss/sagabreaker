import type { Match, Work } from '../../ingest/client'
import { AtlasApiError, atlasBase, type AtlasPassage, type FetchLike } from '../storyline/api'

/**
 * Typed client for the T9.20 illustrations route
 * (`GET /works/{work}/sessions/{session}/atlas/illustrations`).
 *
 * The layer is whole-book only: under any reading limit the server
 * returns empty lists, because a drawing made from the whole book may
 * show what the reader has not reached. This client never decides that
 * itself — it renders exactly what the scope's server returned.
 *
 * Each drawing is cleaned SVG rendered through `<img src="data:…">`,
 * never innerHTML: an img SVG document cannot run scripts. The caption
 * is the alt text, and the quote is always shown as text, so nothing
 * depends on the picture alone.
 */

export interface AtlasIllustration {
  id: string
  local_key?: string
  ordinal: number
  kind: 'scene' | 'portrait' | (string & {})
  chapter: number
  caption: string
  svg: string
  quote: string
  evidence_id?: string
  passage?: AtlasPassage
  character_id?: string
  character_name?: string
}

export interface IllustrationsData {
  through_chapter: number
  /**
   * Chapters deliberately left undrawn (too short to draw, or still missing
   * after their one retry). The other scenes are still shown; this list is
   * only for an honest note, never per-chapter clutter.
   */
  skipped_chapters: number[]
  scenes: AtlasIllustration[]
  portraits: AtlasIllustration[]
}

export const EMPTY_ILLUSTRATIONS: IllustrationsData = {
  through_chapter: 0,
  skipped_chapters: [],
  scenes: [],
  portraits: [],
}

function usable(raw: unknown): raw is Partial<AtlasIllustration> {
  if (!raw || typeof raw !== 'object') return false
  const il = raw as Partial<AtlasIllustration>
  return (
    typeof il.id === 'string' &&
    il.id !== '' &&
    typeof il.svg === 'string' &&
    il.svg.trim().startsWith('<svg') &&
    typeof il.caption === 'string' &&
    il.caption.trim() !== ''
  )
}

function normalizeOne(raw: Partial<AtlasIllustration>, kind: 'scene' | 'portrait'): AtlasIllustration {
  return {
    id: raw.id as string,
    local_key: raw.local_key,
    ordinal: typeof raw.ordinal === 'number' ? raw.ordinal : 0,
    kind: typeof raw.kind === 'string' && raw.kind ? raw.kind : kind,
    chapter: typeof raw.chapter === 'number' && raw.chapter > 0 ? raw.chapter : 1,
    caption: (raw.caption as string).trim(),
    svg: raw.svg as string,
    quote: typeof raw.quote === 'string' ? raw.quote : '',
    evidence_id: raw.evidence_id,
    passage: raw.passage,
    character_id: raw.character_id,
    character_name: raw.character_name,
  }
}

/** Drop malformed entries; empty is the honest picture for a hidden layer. */
export function normalizeIllustrations(
  raw:
    | { through_chapter?: unknown; skipped_chapters?: unknown; scenes?: unknown; portraits?: unknown }
    | null
    | undefined,
): IllustrationsData {
  const list = (items: unknown, kind: 'scene' | 'portrait'): AtlasIllustration[] =>
    (Array.isArray(items) ? items : []).filter(usable).map((item) => normalizeOne(item, kind))
  const skipped = (Array.isArray(raw?.skipped_chapters) ? raw.skipped_chapters : [])
    .filter((n): n is number => typeof n === 'number' && Number.isInteger(n) && n > 0)
    .sort((a, b) => a - b)
  return {
    through_chapter: typeof raw?.through_chapter === 'number' ? raw.through_chapter : 0,
    skipped_chapters: [...new Set(skipped)],
    scenes: list(raw?.scenes, 'scene'),
    portraits: list(raw?.portraits, 'portrait'),
  }
}

/** The stored whole-book drawings at the session's current limit (GET only). */
export async function fetchIllustrations(
  work: Pick<Work, 'id' | 'session'>,
  analysisId: string,
  signal?: AbortSignal,
  fetchFn?: FetchLike,
): Promise<IllustrationsData> {
  const doFetch: FetchLike = fetchFn ?? ((input, init) => fetch(input, init))
  const response = await doFetch(atlasBase(work) + '/illustrations?analysis_id=' + encodeURIComponent(analysisId), {
    cache: 'no-store',
    signal,
    headers: { Accept: 'application/json' },
  })
  const data: unknown = await response.json().catch(() => null)
  if (!response.ok) {
    const message =
      data && typeof data === 'object' && 'error' in data
        ? ((data as { error?: { message?: string } }).error?.message ?? undefined)
        : undefined
    throw new AtlasApiError(message ?? 'Illustrations unavailable.', response.status)
  }
  return normalizeIllustrations(
    data as { scenes?: unknown; portraits?: unknown; through_chapter?: unknown; skipped_chapters?: unknown },
  )
}

/** UTF-8-safe base64 data URL. The SVG is rendered by <img>, never injected. */
export function svgDataUrl(svg: string): string {
  const bytes = new TextEncoder().encode(svg)
  let binary = ''
  // Chunk so String.fromCharCode never sees an argument list that is
  // too long for a large (up to 64 KB) drawing.
  for (let i = 0; i < bytes.length; i += 0x8000) {
    binary += String.fromCharCode(...bytes.subarray(i, i + 0x8000))
  }
  return 'data:image/svg+xml;base64,' + btoa(binary)
}

/** The scene told in one 1-based chapter, if any. */
export function sceneForChapter(data: IllustrationsData | null | undefined, chapter: number): AtlasIllustration | null {
  if (!data || !Number.isInteger(chapter)) return null
  return data.scenes.find((scene) => scene.chapter === chapter) ?? null
}

/** The portrait of one cast character, if any. */
export function portraitForCharacter(
  data: IllustrationsData | null | undefined,
  characterId: string | null | undefined,
): AtlasIllustration | null {
  if (!data || !characterId) return null
  return data.portraits.find((portrait) => portrait.character_id === characterId) ?? null
}

/**
 * Map an illustration to the host app's passage match, or `undefined`
 * when its chapter is outside the work. The server quote is verified
 * exact, so this only ever opens the passage it names.
 */
export function illustrationMatch(
  illustration: AtlasIllustration,
  chapterCount: number,
): Match | undefined {
  if (
    !Number.isInteger(illustration.chapter) ||
    illustration.chapter < 1 ||
    !Number.isFinite(chapterCount) ||
    illustration.chapter > chapterCount
  ) {
    return undefined
  }
  const range = illustration.passage?.original
  return {
    index: illustration.chapter - 1,
    paragraph: illustration.passage?.highlight ?? illustration.quote,
    // Presence, not truthiness: a verified passage at the very start
    // of the book legitimately has Start 0 and must still open by range.
    range: range && range.Start >= 0 && range.End >= range.Start ? range : undefined,
  }
}
