/**
 * Reader preferences and remembered place (T9.10).
 *
 * Both stores are per-browser: the settings apply to every book, the
 * place is keyed by work id + chapter. Storage is best effort — a
 * blocked or malformed store degrades to defaults, never an error in
 * the reading surface.
 */

export type TextSize = 'small' | 'medium' | 'large'
export type LineSpacing = 'compact' | 'cozy' | 'roomy'
export type Margins = 'narrow' | 'medium' | 'wide'
export type PageTheme = 'light' | 'sepia' | 'dark'

export interface ReadingSettings {
  textSize: TextSize
  lineSpacing: LineSpacing
  margins: Margins
  theme: PageTheme
}

export const TEXT_SIZES: readonly TextSize[] = ['small', 'medium', 'large']
export const LINE_SPACINGS: readonly LineSpacing[] = ['compact', 'cozy', 'roomy']
export const MARGINS: readonly Margins[] = ['narrow', 'medium', 'wide']
export const PAGE_THEMES: readonly PageTheme[] = ['light', 'sepia', 'dark']

export const SETTINGS_KEY = 'sagabreaker:reading-settings'
export const PLACES_KEY = 'sagabreaker:reading-places'

export const DEFAULT_SETTINGS: ReadingSettings = {
  textSize: 'medium',
  lineSpacing: 'cozy',
  margins: 'medium',
  theme: 'light',
}

function read(key: string): unknown {
  try {
    const raw = localStorage.getItem(key)
    return raw === null ? undefined : JSON.parse(raw)
  } catch {
    return undefined
  }
}

function write(key: string, value: unknown): void {
  try {
    localStorage.setItem(key, JSON.stringify(value))
  } catch {
    // Storage blocked/full: this session still works, the next visit
    // simply starts from defaults.
  }
}

function oneOf<T extends string>(value: unknown, allowed: readonly T[], fallback: T): T {
  return allowed.includes(value as T) ? (value as T) : fallback
}

/** Settings from storage, with each field validated independently. */
export function loadSettings(): ReadingSettings | undefined {
  const raw = read(SETTINGS_KEY)
  if (!raw || typeof raw !== 'object') return undefined
  const value = raw as Record<string, unknown>
  return {
    textSize: oneOf(value.textSize, TEXT_SIZES, DEFAULT_SETTINGS.textSize),
    lineSpacing: oneOf(value.lineSpacing, LINE_SPACINGS, DEFAULT_SETTINGS.lineSpacing),
    margins: oneOf(value.margins, MARGINS, DEFAULT_SETTINGS.margins),
    theme: oneOf(value.theme, PAGE_THEMES, DEFAULT_SETTINGS.theme),
  }
}

export function saveSettings(settings: ReadingSettings): void {
  write(SETTINGS_KEY, settings)
}

/** Scroll offsets by `workId:chapter`, from storage. */
export function loadPlaces(): Record<string, number> {
  const raw = read(PLACES_KEY)
  if (!raw || typeof raw !== 'object') return {}
  const out: Record<string, number> = {}
  for (const [key, value] of Object.entries(raw as Record<string, unknown>)) {
    if (typeof value === 'number' && Number.isFinite(value) && value >= 0) out[key] = value
  }
  return out
}

export function savePlaces(places: Record<string, number>): void {
  write(PLACES_KEY, places)
}

/** The place key is stable for a browser: one work, one chapter. */
export function placeKey(workId: string, chapter: number): string {
  return workId + ':' + chapter
}
