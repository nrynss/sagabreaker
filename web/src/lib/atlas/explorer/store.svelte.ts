import { untrack } from 'svelte'
import type { AtlasPassage } from '../storyline/api'

/**
 * The one shared explorer selection (T5.2). A single instance lives
 * above the tab panels (App owns it) and is passed to Storyline,
 * the relationships view, answer mentions and the source drawer
 * wiring, so remounting any tab content with the same store keeps
 * the selection — there is no second source of truth.
 *
 * `scopeKey` identifies the reader scope (work + session + scope
 * revision + through chapter, see `scopeKeyFor`). Calling
 * `setScope` with a different key clears *everything* derived from
 * the old scope — character/beat/thread selection, chapter,
 * relationship slider, highlighted passage, suggestions and thread
 * labels — and bumps `scopeGeneration` so async work started under
 * the old scope can tell it is stale.
 */

export interface HighlightedPassage {
  /** 1-based chapter, matching the atlas passage shape. */
  chapter: number
  beatId?: string
  characterId?: string
  characterLabel?: string
  quote?: string
  /** Local-book paragraph text when no byte range exists. */
  paragraph?: string
  passage?: AtlasPassage
}

/** Beat facts the store needs for beat↔character reconciliation (registered by Explorer from scoped data). */
export interface BeatRegistryEntry {
  id: string
  character_ids: readonly string[]
  threadId?: string | null
  threadTitle?: string | null
}

/** Relationship slider position: a scene cutoff, a chapter cutoff, or a point index. */
export interface SliderPosition {
  sceneId?: string | null
  chapter?: number | null
  index?: number | null
}

export function scopeKeyFor(parts: readonly (string | number | null | undefined)[]): string {
  return parts.map((part) => (part === null || part === undefined ? '' : String(part))).join(':')
}

/**
 * The work identity a scope key belongs to, for announcement
 * purposes (T9.5): `remote:<id>:…` → `remote:<id>`,
 * `fixture:<work>:…` → `fixture:<work>`. Bare keys (the
 * `whole`/`restricted` test scopes) carry no work segment and
 * all share the empty identity, i.e. one implicit work.
 */
export function scopeWorkKey(scopeKey: string): string {
  const parts = scopeKey.split(':')
  if (parts[0] === 'remote' || parts[0] === 'fixture') return parts[0] + ':' + (parts[1] ?? '')
  return ''
}

export class ExplorerStore {
  scopeKey = $state<string>('')
  scopeGeneration = $state(0)
  selectedCharacterId = $state<string | null>(null)
  selectedBeatId = $state<string | null>(null)
  selectedThreadId = $state<string | null>(null)
  /** 1-based selected chapter, or null. */
  chapter = $state<number | null>(null)
  slider = $state<SliderPosition | null>(null)
  highlightedPassage = $state<HighlightedPassage | null>(null)
  /** Answer suggestions/labels synced in under the current scope only. */
  suggestions = $state<string[]>([])
  /** Thread title label under the current scope only. */
  threadTitle = $state<string | null>(null)
  /** Character label under the current scope only. */
  selectionLabel = $state<string | null>(null)
  announcement = $state('')

  #openSource: ((target: HighlightedPassage) => void) | null = null
  #beatInfo = new Map<string, BeatRegistryEntry>()
  // Reactive registry version: derived thread getters read it so a
  // registerBeats remap updates them immediately, while imperative
  // reconciliation reads the map directly.
  #registryVersion = $state(0)

  /** Thread of the currently selected beat per the registry, if any. */
  readonly beatThreadId = $derived.by(() => {
    void this.#registryVersion
    return this.selectedBeatId ? (this.#beatInfo.get(this.selectedBeatId)?.threadId ?? null) : null
  })
  /** Thread the legend/panel should show: the beat's thread, else the explicitly selected thread. */
  readonly effectiveThreadId = $derived.by(() => {
    void this.#registryVersion
    return this.beatThreadId ?? this.selectedThreadId
  })

  /** Replace the beat registry (Explorer calls this whenever scoped beats change). */
  registerBeats(beats: readonly BeatRegistryEntry[]): void {
    const next = new Map(beats.filter((b) => b?.id).map((b) => [b.id, b] as const))
    const same =
      next.size === this.#beatInfo.size &&
      [...next].every(([id, entry]) => {
        const prev = this.#beatInfo.get(id)
        return (
          !!prev &&
          prev.threadId === entry.threadId &&
          prev.threadTitle === entry.threadTitle &&
          prev.character_ids.join('\u0000') === entry.character_ids.join('\u0000')
        )
      })
    if (same) return
    this.#beatInfo = next
    // untracked read: registerBeats is called from effects, and a
    // tracked read+write of the version would self-trigger them.
    this.#registryVersion = untrack(() => this.#registryVersion) + 1
  }

  #clearBeatAndThread(): void {
    this.selectedBeatId = null
    this.selectedThreadId = null
    this.threadTitle = null
  }

  constructor(scopeKey = '') {
    this.scopeKey = scopeKey
  }

  /** Switch scope. Returns true when the scope actually changed (and stale state was cleared). */
  setScope(scopeKey: string): boolean {
    if (scopeKey === this.scopeKey) return false
    // The announcement is honest only for a genuine mid-session
    // change (T9.5): something was actually selected before the
    // change AND the work stays the same (a through/revision
    // change within one book). First priming from the empty
    // initial scope (T9.3), an open-time switch with nothing
    // selected (landing→open mounts a transient fixture scope
    // before the remote work lands; demo→remote likewise), and
    // any switch to a different work all clear silently — there
    // is no stale selection of this book for the reader to lose.
    const priming = this.scopeKey === ''
    const hadSelection =
      this.selectedCharacterId !== null ||
      this.selectedBeatId !== null ||
      this.selectedThreadId !== null ||
      this.highlightedPassage !== null ||
      this.selectionLabel !== null ||
      this.threadTitle !== null
    const sameWork = scopeWorkKey(this.scopeKey) === scopeWorkKey(scopeKey)
    const announce = !priming && hadSelection && sameWork
    this.scopeKey = scopeKey
    this.scopeGeneration += 1
    this.selectedCharacterId = null
    this.selectedBeatId = null
    this.selectedThreadId = null
    this.chapter = null
    this.slider = null
    this.highlightedPassage = null
    this.suggestions = []
    this.threadTitle = null
    this.selectionLabel = null
    // The beat registry is scope-bound too: an old-scope beatId must
    // never be accepted by highlightPassage after a scope switch.
    this.#beatInfo = new Map()
    this.#registryVersion = untrack(() => this.#registryVersion) + 1
    this.announcement = announce ? 'Scope changed. Selection cleared.' : ''
    return true
  }

  clearSelection(announcement = 'Selection cleared.'): void {
    this.selectedCharacterId = null
    this.selectedBeatId = null
    this.selectedThreadId = null
    this.slider = null
    this.highlightedPassage = null
    this.suggestions = []
    this.threadTitle = null
    this.selectionLabel = null
    this.announcement = announcement
  }

  /**
   * The single character-selection reconciliation point, used by
   * storylines, nodes, mentions, citations and suggestion clicks:
   * a selected beat that does not involve the new character (or is
   * unknown to the registry) is cleared together with its thread.
   */
  selectCharacter(id: string | null, label?: string): void {
    this.selectedCharacterId = id
    this.selectionLabel = id ? (label ?? id) : null
    if (this.selectedBeatId) {
      const beat = this.#beatInfo.get(this.selectedBeatId)
      if (!id || !beat || !beat.character_ids.includes(id)) this.#clearBeatAndThread()
    }
    this.announcement = id ? `${label ?? id} selected` : 'Selection cleared.'
  }

  selectBeat(id: string | null, options: { threadId?: string | null; threadTitle?: string | null; label?: string } = {}): void {
    this.selectedBeatId = id
    if (options.threadId !== undefined) this.selectedThreadId = options.threadId
    if (options.threadTitle !== undefined) this.threadTitle = options.threadTitle
    this.announcement = id ? `${options.label ?? id} selected` : this.announcement
  }

  /**
   * Explicit thread selection wins over the current beat: the beat
   * is preserved only when its (registry) thread is this thread,
   * otherwise it is cleared so the panel consistently shows the
   * explicitly selected thread. Clearing the thread (null) also
   * clears the beat; the character selection is untouched.
   */
  selectThread(id: string | null, title?: string | null): void {
    if (!id) {
      // Toggle-off clears the beat too (consistent with the
      // "Selection cleared." announcement); character stays.
      this.selectedBeatId = null
    } else if (this.selectedBeatId) {
      const beat = this.#beatInfo.get(this.selectedBeatId)
      if (!beat || beat.threadId !== id) this.selectedBeatId = null
    }
    this.selectedThreadId = id
    this.threadTitle = id ? (title ?? null) : null
    this.announcement = id ? `${title ?? id} selected` : 'Selection cleared.'
  }

  setChapter(chapter: number | null): void {
    if (this.chapter === chapter) return
    this.chapter = chapter
  }

  setSlider(slider: SliderPosition | null): void {
    this.slider = slider ? { ...slider } : null
  }

  setSuggestions(suggestions: readonly string[]): void {
    this.suggestions = [...suggestions]
  }

  setThreadTitle(title: string | null): void {
    this.threadTitle = title
  }

  /**
   * Record the passage the source drawer should land on. Beat and
   * thread always *replace* from the target: set only when the
   * target's beat is in the current-scope registry (thread from
   * the registry entry), or cleared when the target carries no
   * (known) beat — a stale beat/thread can never survive a new
   * highlighted passage. A character on the target goes through
   * `selectCharacter` reconciliation first, then the target beat
   * is applied (and itself reconciled against that character).
   */
  highlightPassage(target: HighlightedPassage): void {
    this.highlightedPassage = { ...target }
    this.chapter = target.chapter
    if (target.characterId) {
      this.selectCharacter(target.characterId, target.characterLabel)
    }
    if (target.beatId) {
      // Only a beat in the current-scope registry may be applied;
      // an unknown/stale beatId clears beat/thread instead of
      // being accepted (e.g. an old-scope id after a scope switch,
      // before Explorer re-registers the new scope's beats).
      const info = this.#beatInfo.get(target.beatId)
      const involvesCharacter =
        info && (!target.characterId || info.character_ids.includes(target.characterId))
      if (info && involvesCharacter) {
        this.selectedBeatId = target.beatId
        this.selectedThreadId = info.threadId ?? null
        this.threadTitle = info.threadTitle ?? null
      } else {
        this.#clearBeatAndThread()
      }
    } else {
      this.#clearBeatAndThread()
    }
  }

  bindOpenSource(handler: ((target: HighlightedPassage) => void) | null): void {
    this.#openSource = handler
  }

  /** Highlight a passage and hand it to the bound source drawer, if any. */
  openPassage(target: HighlightedPassage): void {
    this.highlightPassage(target)
    this.#openSource?.(target)
  }
}

export function createExplorerStore(scopeKey = ''): ExplorerStore {
  return new ExplorerStore(scopeKey)
}
