<script lang="ts">
  import { onDestroy, onMount, tick, untrack } from 'svelte'
  import { ShortcutDispatcher, ShortcutRegistry } from '@nrynss/chaaya/shortcuts'
  import { theme } from '@nrynss/chaaya/theme'
  import {
    ArrowUp,
    ArrowUpRight,
    BookOpen,
    ChevronLeft,
    ChevronRight,
    History,
    Keyboard,
    Library,
    List,
    Map,
    MessageCircle,
    Moon,
    Orbit,
    Sun,
    X,
  } from '@lucide/svelte'
  import Landing from './lib/landing/Landing.svelte'
  import Architecture from './lib/architecture/Architecture.svelte'
  import Savant from './lib/savant/Savant.svelte'
  import Future from './lib/future/Future.svelte'
  import Atlas from './lib/Atlas.svelte'
  import {
    AtlasApiError,
    createAtlasStorylineSource,
    provisionAnalysis,
    storylineMatchForTarget,
    type StorylineData,
  } from './lib/atlas/storyline/api'
  import { createExplorerStore, scopeKeyFor } from './lib/atlas/explorer/store.svelte'
  import {
    fetchDetailJob,
    fetchRelations,
    overviewCastCharacters,
    requestChapterDetail,
    resolveMentionsLocal,
    type RelationTransition,
  } from './lib/atlas/explorer/api'
  import {
    fixtureExplorerData,
    fixtureExplorerThreads,
    type ExplorerData,
  } from './lib/atlas/explorer/fixtures'
  import OpenBook from './lib/ingest/OpenBook.svelte'
  import PublishButton from './lib/ingest/PublishButton.svelte'
  import Questions from './lib/reader/Questions.svelte'
  import OpeningQuestion from './lib/reader/OpeningQuestion.svelte'
  import ReadingPane from './lib/reader/ReadingPane.svelte'
  import {
    limitLabel,
    openingChapter,
    readOpening,
    safeLimit,
    saveOpening,
    type OpeningAnswer,
  } from './lib/reader/opening'
  import { findQuoteRange, highlightRange, reflow } from './lib/reader/reflow'
  import {
    DEFAULT_SETTINGS,
    loadPlaces,
    loadSettings,
    placeKey,
    savePlaces,
    saveSettings,
    type ReadingSettings,
  } from './lib/reader/reading-settings'
  import RecapPanel from './lib/recap/Recap.svelte'
  import {
    fetchRecap,
    generateRecap,
    recapAnalysisIdFromSearch,
    recapMatchForStatement,
    type Recap,
    type RecapStatement,
  } from './lib/recap/api'
  import { fixtureRecap, fixtureRecapForThrough } from './lib/recap/fixtures'
  import ContinuityPanel from './lib/continuity/Continuity.svelte'
  import {
    continuityMatchForEvidence,
    fetchContinuity,
    type ContinuityEvidence,
    type ContinuityFinding,
  } from './lib/continuity/api'
  import { fixtureContinuityForThrough } from './lib/continuity/fixtures'
  import {
    fetchIllustrations,
    illustrationMatch,
    sceneForChapter,
    type AtlasIllustration,
    type IllustrationsData,
  } from './lib/atlas/illustrations/api'
  import {
    changeLimit,
    estimateTokens,
    TOO_LONG_MESSAGE,
    formatCount,
    formatTokensPercent,
    openWork,
    readChapter,
    type Match,
    type PublicWork,
    type Work,
    type Segments,
  } from './lib/ingest/client'
  import Account from './lib/auth/Account.svelte'
  import { fetchSession } from './lib/auth/api'
  import { identifyAccount, log, resetAccount, track } from './lib/posthog'
  import Ferry from './lib/Ferry.svelte'
  import {
    books,
    cast,
    examples,
    findPassage,
    fixtureState,
    states,
    summaries,
    threads,
  } from './lib/fixtures'

  const tabs = ['Read', 'Contents', 'Atlas', 'Ask']
  const media = window.matchMedia('(max-width: 900px)')
  let mobile = $state(media.matches)
  let tab = $state(0)
  // Centre column (T9.6): the book text is the main surface; the atlas
  // is one click away (desktop segmented Read/Atlas switch, phone tab).
  let centreView = $state<'read' | 'atlas'>('read')
  // Reading preferences (T9.10): one browser-wide set for every book,
  // restored before first render so the page opens at the saved size
  // and theme. With no saved preferences, follow the existing app
  // theme (chaaya) so a stored dark mode keeps working.
  const storedSettings = loadSettings()
  const paintedTheme = document.documentElement.dataset.theme
  let settings = $state<ReadingSettings>(
    storedSettings ?? {
      ...DEFAULT_SETTINGS,
      // Use the theme actually on the page: chaaya leaves the
      // attribute unset in system mode, where the stylesheet paints
      // light even when the OS prefers dark.
      theme:
        paintedTheme === 'dark' || paintedTheme === 'sepia' ? paintedTheme : 'light',
    },
  )
  let help: HTMLDialogElement
  let input = $state<HTMLInputElement>()
  let history = $state<HTMLDivElement>()
  let tablist = $state<HTMLDivElement>()
  let center: HTMLElement
  let readingEl = $state<HTMLElement>()
  // The quote a citation asked to land on (local books locate it by
  // text; remote books highlight via the server-returned segments).
  let paneQuote = $state('')
  // Reading place (scrollTop) remembered per work+chapter, persisted
  // in this browser so a reload returns to the last passage read.
  // Opening a verified quote centres its highlight but never writes
  // that scroll into the saved place (the programmatic-scroll guard
  // below keeps the reader's own spot intact).
  const readingPlaces: Record<string, number> = loadPlaces()
  let inProgrammaticScroll = 0
  let lastProgrammaticScroll: number | null = null
  const mode = fixtureState(new URLSearchParams(location.search).get('state'))
  let selection = $state({ work: 0, chapter: 0, character: -1, thread: -1 })
  // Landing vs reader (T9.4): a fresh visit starts on the landing
  // page with no work open. A host deep link (?state= / ?analysis_id=)
  // implies a work is already open and lands in the reader directly.
  const deepLink = new URLSearchParams(location.search)
  // /architecture is a page of its own. Both the embedded static handler and
  // the dev server answer that extensionless path with this shell, so a
  // direct visit lands here; it wins over a deep link, which means nothing
  // on that address.
  // /savant and /future are other such pages.
  const architectureRoute = /^\/architecture\/?$/.test(location.pathname)
  const savantRoute = /^\/savant\/?$/.test(location.pathname)
  const futureRoute = /^\/future\/?$/.test(location.pathname)
  let view = $state<'landing' | 'reader' | 'architecture' | 'savant' | 'future'>(
    architectureRoute
      ? 'architecture'
      : savantRoute
        ? 'savant'
        : futureRoute
          ? 'future'
          : deepLink.has('analysis_id') || deepLink.has('state')
            ? 'reader'
            : 'landing',
  )
  let imported = $state<Work>()
  // True when the currently imported work arrived as an EPUB upload
  // this session: its size_bytes are compressed archive bytes, so
  // the status line labels them instead of estimating tokens (T9.3 r2).
  let importedEpub = $state(false)
  // First-open choice (T9.7): the work id whose opening question is
  // waiting, and a gate that keeps every spoiler surface unmounted
  // until a choice — remembered or fresh — has set the limit.
  let openingFor = $state<string | null>(null)
  let openingApplying = $state(false)
  let openingBusy = $state(false)
  let openingError = $state('')
  let limitBusy = $state(false)
  let limitError = $state('')
  let limitOfferDismissed = $state(false)
  let openingCtl: AbortController | undefined
  // Landing open flows (T9.4): shelf editions go through the
  // existing Book-ID flow (openWork by id); the bundled demo opens
  // the local fixture book. Both flip to the reader and only then
  // switch works, so the reader DOM (chapter scroller) exists.
  // Opening a work unmounts the landing trigger, so focus would otherwise
  // land deep in the reader on the next Tab (2.4.3). Move it to the
  // chapter heading at the top of the reading pane instead. The heading
  // is focusable (tabindex=-1) and never announced while an opening gate
  // dialog owns focus.
  function focusReadingHeading() {
    void tick().then(() => {
      if (view !== 'reader' || openingFor || document.querySelector('dialog[open]')) return
      readingEl?.querySelector<HTMLElement>('.reading-head .label')?.focus()
    })
  }
  async function openShelfWork(work: PublicWork) {
    const opened = await openWork({ id: work.id }, 0, new AbortController().signal)
    imported = opened
    importedEpub = false
    view = 'reader'
    track('book_opened', { source: 'shelf', chapter_count: opened.chapters.length })
    await tick()
    switchWork(books.length)
    finishRemoteOpen(opened)
    focusReadingHeading()
  }
  async function openBundled() {
    view = 'reader'
    track('book_opened', { source: 'demo' })
    await tick()
    switchWork(0)
    focusReadingHeading()
  }
  async function handleOpenedWork(work: Work, format: 'epub' | 'text' | 'id') {
    imported = work
    importedEpub = format === 'epub'
    view = 'reader'
    track('book_opened', { source: format, chapter_count: work.chapters.length })
    log('info', 'book opened', { source: format, chapter_count: work.chapters.length })
    await tick()
    switchWork(books.length)
    finishRemoteOpen(work)
    focusReadingHeading()
  }
  // Every remote open — shelf, upload, paste or Book ID — lands here.
  // A remembered answer is applied at once (still behind the gate); a
  // first open asks before any atlas, recap, answer or source text is
  // allowed to render. Nothing defaults to the whole book silently.
  function finishRemoteOpen(work: Work) {
    openingCtl?.abort()
    openingCtl = undefined
    openingApplying = false
    openingBusy = false
    limitError = ''
    endPeek()
    const remembered = readOpening(work.id)
    if (remembered) void applyOpening(remembered, true)
    else {
      openingFor = work.id
      openingError = ''
    }
  }
  async function applyOpening(answer: OpeningAnswer, remembered: boolean) {
    const work = remote
    if (!work) return
    const through = safeLimit(answer.through, work.chapters)
    if (through !== answer.through) {
      // A previously certain chapter became uncertain (or storage was
      // tampered with). Re-ask instead of widening to the whole book.
      openingFor = work.id
      openingError = 'That chapter boundary is uncertain now. Choose a limit again.'
      return
    }
    const controller = new AbortController()
    openingCtl = controller
    openingApplying = true
    openingBusy = true
    openingError = ''
    try {
      let next = work
      if (through !== work.through) next = await changeLimit(work, through, controller.signal)
      if (controller.signal.aborted || remote?.id !== work.id || remote?.session !== work.session) return
      imported = next
      openingFor = null
      limitError = ''
      limitOfferDismissed = false
      // openingChapter is 1-based; selection is a 0-based index.
      selection.chapter = Math.min(
        openingChapter({ ...answer, through }, next.chapters.length) - 1,
        next.chapters.length - 1,
      )
      paneQuote = ''
      range = undefined
      parts = undefined
      sourceError = ''
      centreView = answer.choice === 'whole' ? 'atlas' : 'read'
      if (answer.choice === 'looking' || answer.choice === 'returning') {
        tab = 3
        void tick().then(() => {
          if (!controller.signal.aborted && answer.choice === 'looking') questions?.focus()
        })
      } else if (mobile) tab = answer.choice === 'whole' ? 2 : 0
      if (!remembered) {
        saveOpening(work.id, { choice: answer.choice, through })
        track('reading_limit_chosen', { choice: answer.choice, through })
      }
    } catch (error) {
      if (controller.signal.aborted) return
      openingError = error instanceof Error ? error.message : 'Could not set the reading limit.'
      // A refused limit must not leave a whole-book session in charge:
      // the reader gets the question again, with the failure shown.
      openingFor = work.id
    } finally {
      if (openingCtl === controller) {
        openingApplying = false
        openingBusy = false
        openingCtl = undefined
      }
    }
  }
  function chooseOpening(answer: OpeningAnswer) {
    if (remote) void applyOpening(answer, false)
  }
  // The single limit control: the Ask select and the past-limit offer
  // both come here. The keyed Ask panel remounts on the new revision,
  // aborting in-flight questions; no old answer can render.
  async function handleLimitChange(through: number) {
    const work = remote
    if (!work || work.through === through || limitBusy) return
    if (through > 0 && work.chapters[through - 1]?.uncertain) {
      limitError = 'That chapter has an uncertain boundary and cannot be a limit.'
      return
    }
    const controller = new AbortController()
    limitBusy = true
    limitError = ''
    try {
      const next = await changeLimit(work, through, controller.signal)
      if (remote?.id !== work.id || remote?.session !== work.session) return
      imported = next
      track('reading_limit_changed', { from_through: work.through, to_through: through })
      // A whole-book limit makes the separate peek unnecessary: the
      // reader's own atlas now shows the whole book. The limit itself
      // is the reader's explicit choice (never changed by a peek).
      if (through === 0) endPeek()
      const remembered = readOpening(next.id)
      if (remembered) saveOpening(next.id, { ...remembered, through })
      limitOfferDismissed = false
    } catch (error) {
      if (!controller.signal.aborted)
        limitError = error instanceof Error ? error.message : 'Could not change the reading limit.'
    } finally {
      limitBusy = false
    }
  }
  // Brand/Library return: back to the landing with no work open.
  // The reader unmounts (its effects abort via the remote-derived
  // guards); selection resets without touching reader DOM refs.
  function goLanding() {
    if (view === 'landing') return
    openingCtl?.abort()
    openingCtl = undefined
    endPeek()
    view = 'landing'
    parts = undefined
    range = undefined
    selection = { work: 0, chapter: 0, character: -1, thread: -1 }
    messages = []
    draft = ''
    centreView = 'read'
    tab = 0
    paneQuote = ''
    openingFor = null
    openingApplying = false
    openingBusy = false
    openingError = ''
    limitBusy = false
    limitError = ''
    limitOfferDismissed = false
  }
  let remote = $derived(selection.work === books.length ? imported : undefined)
  let spoilersGated = $derived(!!remote && (openingFor === remote.id || openingApplying))
  // Atlas peek (T9.8): a whole-book atlas read from a SEPARATE reading
  // session + analysis, created only after the reader confirms the
  // warning. This reader's session — and its one limit — is never
  // touched, so Ask, recap, continuity and source text keep their own
  // scope throughout. All peek state is local (no storage, no cookie),
  // so closing the atlas or reloading ends the peek. The throwaway
  // session's rows persist server-side but are inert.
  let peekConfirmOpen = $state(false)
  let peekDialog = $state<HTMLDialogElement>()
  let peeking = $state(false)
  let peekWork = $state<Work | null>(null)
  let peekAnalysisId = $state('')
  let peekData = $state<StorylineData | null>(null)
  let peekTransitions = $state<RelationTransition[] | null>(null)
  let peekBusy = $state(false)
  let peekError = $state('')
  let peekLimitOfferDismissed = $state(false)
  let peekCtl: AbortController | undefined
  let peekSeq = 0
  let peekActive = $derived(peeking && !!remote && remote.through > 0 && !spoilersGated)

  function endPeek() {
    peekSeq++
    peekCtl?.abort()
    peekCtl = undefined
    peeking = false
    peekConfirmOpen = false
    peekWork = null
    peekAnalysisId = ''
    peekData = null
    peekTransitions = null
    peekBusy = false
    peekError = ''
    peekLimitOfferDismissed = false
  }

  async function startPeek() {
    const work = remote
    if (!work || work.through === 0 || spoilersGated) return
    endPeek()
    const seq = ++peekSeq
    const controller = new AbortController()
    peekCtl = controller
    peeking = true
    peekBusy = true
    const current = () =>
      seq === peekSeq &&
      peeking &&
      remote?.id === work.id &&
      remote?.session === work.session &&
      remote?.through === work.through
    try {
      // A brand-new session at limit 0: the server binds the whole-book
      // atlas to THAT session, leaving the reader's limited session and
      // its analysis untouched. No whole-work request happens before
      // this point (the warning dialog only sets peekConfirmOpen).
      const whole = await openWork({ id: work.id }, 0, controller.signal)
      if (!current()) return
      peekWork = whole
      const receipt = await provisionAnalysis(whole, {
        start: true,
        passcode,
        signal: controller.signal,
      })
      if (!current()) return
      peekAnalysisId = receipt.analysis_id
      const [data, relations] = await Promise.all([
        createAtlasStorylineSource(whole, receipt.analysis_id).load(controller.signal),
        fetchRelations(whole, receipt.analysis_id, {}, controller.signal),
      ])
      if (!current()) return
      peekData = data
      peekTransitions = relations.transitions
    } catch (error) {
      if (controller.signal.aborted || !current()) return
      if (needsPasscode(error)) {
        needUnlock(() => void startPeek())
        peekError = 'The whole-book atlas needs sign-in or the unlock passcode. '
      } else {
        peekError = error instanceof Error ? error.message : 'The whole-book atlas is unavailable.'
      }
    } finally {
      if (peekCtl === controller) {
        peekBusy = false
        peekCtl = undefined
      }
    }
  }

  function confirmPeek() {
    peekConfirmOpen = false
    track('whole_book_atlas_peek_started', { reading_through: remote?.through })
    void startPeek()
  }

  // Native <dialog> needs showModal (jsdom tests patch it); keep its
  // open state tied to the local confirmation flag only.
  $effect(() => {
    const dialog = peekDialog
    if (!dialog) return
    if (peekConfirmOpen && !dialog.open) {
      try {
        dialog.showModal()
      } catch {
        dialog.setAttribute('open', '')
      }
    } else if (!peekConfirmOpen && dialog.open) {
      try {
        dialog.close()
      } catch {
        dialog.removeAttribute('open')
      }
    }
  })

  let book = $derived(remote ?? books[selection.work])
  let parts = $state<Segments>()
  let range = $state<Match['range']>()
  let sourceError = $state('')
  let questions = $state<Questions>()
  $effect(() => {
    const work = remote
    parts = undefined
    sourceError = ''
    if (!work || spoilersGated) return
    const controller = new AbortController()
    readChapter(work, selection.chapter, controller.signal, range)
      .then(async (data) => {
        if (controller.signal.aborted) return
        parts = data
        await tick()
        if (!controller.signal.aborted) scrollReadingHighlight()
      })
      .catch((e) => {
        if (!controller.signal.aborted) sourceError = e.message
      })
    return () => controller.abort()
  })
  // Real scoped atlas picture for a remote work (T8.2), loaded from
  // the provisioned analysis below. Null for fixture books and until
  // the stored-projection load for this scope lands.
  let storylineData = $state<StorylineData | null>(null)
  let storylineError = $state('')
  let provisionError = $state('')
  // The provision receipt's extraction state for the current remote
  // work (started/running/committed/disabled/...), driving storyline
  // polling below; '' until a provision answers.
  let provisionExtraction = $state('')
  // True once provisioning has been attempted for the currently open
  // remote work. While true (and no analysis id/cast is available),
  // fixture fallbacks must never substitute bell-book demo data for
  // the real book: recap/continuity stay empty and mentions resolve
  // against no cast.
  let remoteOpenAttempted = $state(false)
  let chapter = $derived(selection.chapter)
  let section = $derived(book.chapters[chapter])
  // Past the limit: offer to move it, never move it silently. An
  // uncertain boundary cannot become a limit, so that chapter gets the
  // note but no update button.
  let pastLimit = $derived(!!remote && remote.through > 0 && chapter + 1 > remote.through)
  let offerAllowed = $derived(pastLimit && !remote?.chapters[chapter]?.uncertain)
  // Reading pane text (T9.6): remote chapters arrive as before/
  // highlight/after segments of the stored bytes; local fixture
  // chapters carry their text directly. Reflow is display-only —
  // the original string here is never mutated or sent back.
  let paneOriginal = $derived.by((): string | undefined => {
    if (remote) return parts ? parts.before + parts.highlight + parts.after : undefined
    return 'text' in section ? section.text : undefined
  })
  let paneBlocks = $derived.by(() => {
    const original = paneOriginal
    if (original === undefined) return []
    let blocks = reflow(original, { title: section.title })
    // Highlight range in JS string indices of `original`: for remote
    // books the server segments give it exactly (their byte offsets
    // are not JS indices once non-ASCII text precedes the quote).
    let found: [number, number] | undefined
    if (remote && parts?.highlight)
      found = [parts.before.length, parts.before.length + parts.highlight.length]
    else if (paneQuote) found = findQuoteRange(original, paneQuote)
    if (found) blocks = highlightRange(blocks, found[0], found[1])
    return blocks
  })
  function readingPlaceKey() {
    return placeKey(remote?.id ?? 'work' + selection.work, selection.chapter)
  }
  /** Run a scroll we caused ourselves; its scroll event is not a reader move. */
  function programmaticScroll<T>(run: () => T): T {
    inProgrammaticScroll++
    try {
      return run()
    } finally {
      inProgrammaticScroll--
      lastProgrammaticScroll = readingEl?.scrollTop ?? null
    }
  }
  function saveReadingPlace(fromScroll = false) {
    if (!readingEl || inProgrammaticScroll > 0 || readingEl.hidden) return
    const scroll = readingEl.scrollTop
    // A scroll back to exactly where we last put the pane was not a
    // reader action — e.g. the scroll event from a citation centring
    // or a place restore. Never let it overwrite the saved place.
    const moved = lastProgrammaticScroll === null || scroll !== lastProgrammaticScroll
    lastProgrammaticScroll = null
    if (!moved) return
    const key = readingPlaceKey()
    // A hidden pane can report 0 after a display:none round-trip, so
    // navigation-time saves must not clear a known place with that.
    // A real scroll event to the top IS a place and is saved as 0.
    if (!fromScroll && scroll === 0 && key in readingPlaces) return
    if (readingPlaces[key] !== scroll) {
      readingPlaces[key] = scroll
      savePlaces(readingPlaces)
    }
  }
  function restoreReadingPlace() {
    if (!readingEl) return
    // An active citation is not a reason to skip place restoration:
    // read()/the remote fetch re-centre a NEW highlight explicitly,
    // but a later Ask↔Read flip must return to the reader's own
    // scroll position, not jump back to the highlight (T9.6 r2).
    const saved = readingPlaces[readingPlaceKey()]
    programmaticScroll(() => {
      if (saved !== undefined) readingEl!.scrollTop = saved
    })
  }
  function scrollReadingHighlight() {
    if (!readingEl) return
    programmaticScroll(() => {
      readingEl!.querySelector('mark.highlight')?.scrollIntoView?.({ block: 'center' })
    })
  }
  // Keep the same passage in view when a preference reflows the text:
  // anchor on the first visible block and its viewport offset, then
  // realign that block once the new typography has rendered.
  const placeAnchors = '.reading-text > p, .reading-text > h2, .reading-text > h3'
  type PlaceAnchor = { index: number; offset: number } | null
  function capturePlaceAnchor(): PlaceAnchor {
    if (!readingEl) return null
    const items = Array.from(readingEl.querySelectorAll<HTMLElement>(placeAnchors))
    const paneTop = readingEl.getBoundingClientRect().top
    for (let i = 0; i < items.length; i++) {
      const rect = items[i].getBoundingClientRect()
      if (rect.bottom > paneTop + 1) return { index: i, offset: rect.top - paneTop }
    }
    return null
  }
  function restorePlaceAnchor(anchor: PlaceAnchor) {
    // Always enter the suppression, even with no anchor/item: a reflow
    // can emit scroll events, and those are not a reader move.
    programmaticScroll(() => {
      if (!anchor || !readingEl) return
      const item = readingEl.querySelectorAll<HTMLElement>(placeAnchors)[anchor.index]
      if (!item) return
      const pane = readingEl
      pane.scrollTop +=
        item.getBoundingClientRect().top - pane.getBoundingClientRect().top - anchor.offset
    })
  }
  function applyPageTheme(value: ReadingSettings['theme']) {
    // Light/dark stay in chaaya's store (and its pre-paint storage);
    // sepia is a reading-page mode the store does not know, so it is
    // painted on the same :root[data-theme] attribute directly.
    if (value === 'sepia') document.documentElement.dataset.theme = 'sepia'
    else theme.set(value)
  }
  function updateSettings(patch: Partial<ReadingSettings>) {
    const anchor = capturePlaceAnchor()
    settings = { ...settings, ...patch }
    saveSettings(settings)
    if (patch.theme !== undefined) applyPageTheme(patch.theme)
    void tick().then(() => {
      // Realignment is our own scroll (same suppression as quote
      // centring). Never persist it: after a quote it would replace
      // the reader's saved place with the highlight's position.
      restorePlaceAnchor(anchor)
    })
  }
  // Another tab (or a host) changing chaaya's light/dark choice must
  // not leave the panel stale. Explicit light/dark wins; a 'system'
  // or junk value leaves a deliberately chosen sepia alone, and an
  // unchanged value is ignored so tabs cannot ping-pong storage events.
  const appThemeKey = 'chaaya-theme'
  function onAppThemeStorage(event: StorageEvent) {
    if (event.key !== appThemeKey) return
    const value = event.newValue
    if (value !== 'light' && value !== 'dark') return
    if (settings.theme === value) return
    updateSettings({ theme: value })
  }
  let analysis = $derived(selection.work === 0 ? mode : 'empty')
  let mapped = $derived(analysis === 'ready' || analysis === 'partial' || (remote && storylineData))
  let available = $derived(mapped && (analysis === 'ready' || chapter < 2))
  // One shared explorer selection above the mobile tabs (T5.2):
  // switching tabs must not lose it, switching scope must clear it.
  const explorer = createExplorerStore()
  let explorerScopeKey = $derived(
    remote
      ? scopeKeyFor(['remote', remote.id, remote.session, remote.revision, remote.through])
      : scopeKeyFor(['fixture', selection.work, analysis]),
  )
  // Answer mentions resolve against the cast visible at this scope:
  // the real provisioned cast for a remote work once loaded. A remote
  // work whose provisioning was attempted but has not (yet) yielded a
  // cast resolves against NO cast — fixture names must never leak
  // into a real book. Only demo books use the fixture cast.
  const fixtureCast = {
    whole: overviewCastCharacters(fixtureExplorerData('whole')),
    restricted: overviewCastCharacters(fixtureExplorerData('restricted')),
  }
  let mentionCast = $derived(
    remote && storylineData?.characters?.length
      ? overviewCastCharacters(storylineData)
      : remote && remoteOpenAttempted
        ? []
        : remote?.through
          ? fixtureCast.restricted
          : fixtureCast.whole,
  )
  // Persisted relationship transitions for the remote scope (T8.7
  // F2), fetched below from the relations endpoint once a cast
  // exists. Empty until that lands — and honestly empty when the
  // scenes stage has not run for this edition, never fixture data.
  let remoteTransitions = $state<RelationTransition[]>([])
  // True while the relations GET above is in flight for this scope,
  // so the explorer shows loading copy instead of hasn't-run (T9.3 r2).
  let relationsLoading = $state(false)
  let remoteExplorerData = $derived.by((): ExplorerData | undefined => {
    if (!remote || !storylineData) return undefined
    return { ...storylineData, threads: storylineData.threads ?? [], transitions: remoteTransitions }
  })
  // During a peek ONLY these atlas-surface values swap to the
  // throwaway whole-work scope. Everything else keeps reading the
  // limited `remote`/`remoteAnalysisId`. The distinct scope key also
  // makes the shared explorer clear its selection on entering and
  // leaving the peek, so a future character never survives back into
  // the limited view.
  let atlasData = $derived.by((): ExplorerData | undefined => {
    if (peekActive && peekData)
      return { ...peekData, threads: peekData.threads ?? [], transitions: peekTransitions ?? [] }
    return remoteExplorerData
  })
  let atlasScopeKey = $derived(
    peekActive && peekWork && remote
      ? scopeKeyFor(['peek', remote.id, peekWork.session, peekAnalysisId])
      : explorerScopeKey,
  )
  // Legacy focus paragraph thread derives from the explorer store
  // (sole truth): map store thread id → title → fixture thread entry.
  let explorerThreadEntry = $derived.by(() => {
    const title = fixtureExplorerThreads.find((t) => t.id === explorer.effectiveThreadId)?.title
    return title ? threads.find((r) => r.name === title) : undefined
  })
  function resolveAnswerMentions(text: string) {
    return resolveMentionsLocal(text, mentionCast)
  }
  // Demo wiring (fixture-scoped, same limitation as mentionCast
  // above): the recap shown is the deterministic fixture at this
  // scope — restricted sessions can never select entire-work. A host
  // with a real analysis_id uses fetchRecap/generateRecap from
  // lib/recap/api instead.
  function openRecapPassage(statement: RecapStatement) {
    const match = recapMatchForStatement(statement, book.chapters.length)
    if (match) void read(match.index, match)
  }
  // Analysis provisioning (T8.2): a host-supplied ?analysis_id=
  // (read once at startup) keeps precedence; otherwise opening a
  // remote work provisions (get-or-creates) the analysis bound to
  // its reading session over HTTP — server-side binding, so a reload
  // in the same session returns the same analysis with no client
  // storage. The provision call on open is start:false for a
  // PRIVATE work (T9.4): row-only, zero inference, never
  // unlock-gated, so the stored atlas renders immediately and
  // extraction starts only from the explicit Start atlas
  // extraction action (gated, below). For a PUBLIC work it is
  // start:true (T9.5): public extraction is ungated by rate limit
  // alone, a fresh per-analysis stage row has no committed stages
  // until extraction dispatches, and start:true is what replays
  // the shared public stage cache (Δ0 for precomputed editions)
  // or dispatches real library extraction that then polls to
  // committed below — with start:false those editions sat on
  // honest pending stages forever. `remoteAnalysisId` is reactive
  // state: recap/continuity/storyline effects below refetch with the
  // provisioned id as soon as it lands.
  const urlAnalysisId = recapAnalysisIdFromSearch(location.search)
  let remoteAnalysisId = $state(urlAnalysisId)
  // One analysis serves a reading session, but its stages belong to
  // the session's current limit. Each limit change is a new revision,
  // so it must provision again or a public atlas stays pending.
  let provisionedFor = ''
  const provisionKey = (work: Work) => [work.id, work.session, work.revision].join(':')
  // Reader passcode shared by every gate-protected POST (T8.7 F1):
  // provision, question creation, recap generation, detail
  // promotion. On a passcode-configured deployment the first
  // provision attempt answers 403 passcode_required; the status
  // area then shows the unlock prompt (same password field shape
  // as the question panel's) and Unlock retries provisioning with
  // the entered passcode instead of dead-ending on the generic
  // unavailable error. `provisionRetry` is the explicit retry
  // trigger so typing the passcode never spams attempts; the
  // passcode itself is read untracked for the same reason.
  let passcode = $state('')
  let passcodeNeeded = $state(false)
  let passcodeRejected = $state(false)
  let provisionRetry = $state(0)
  // Email account session (T9.1): loaded once on mount from
  // /auth/session (failure hides the sign-in UI gracefully, e.g. in
  // fixture mode). A signed-in account satisfies the paid-route
  // gate server-side in place of the passcode, so the passcode
  // prompt clears on sign-in and provisioning retries account-only;
  // the passcode state itself is untouched and the clients keep
  // sending X-Passcode only when it is set.
  let accountEmail = $state<string | null>(null)
  let emailEnabled = $state(false)
  // Operator allowlist flag (T9.2), server-computed in
  // /auth/session; only gates the header Publish button. Refreshed
  // after sign-in (the verify response carries no operator flag).
  let accountOperator = $state(false)
  function onAccountSignedIn(email: string) {
    accountEmail = email
    passcodeNeeded = false
    passcodeRejected = false
    provisionRetry++
    // A live action refused moments ago retries account-only now.
    const retry = unlockRetry
    unlockRetry = null
    retry?.()
    fetchSession()
      .then((session) => {
        accountOperator = session.operator
        accountEmail = session.account?.email ?? email
        identifyAccount(session.account ?? { email })
        track('account_signed_in', { operator: session.operator })
      })
      .catch(() => {
        accountOperator = false
        identifyAccount({ email })
        track('account_signed_in')
      })
  }
  function onAccountSignedOut() {
    accountEmail = null
    accountOperator = false
    track('account_signed_out')
    resetAccount()
  }
  function needsPasscode(error: unknown): boolean {
    return (
      error instanceof AtlasApiError &&
      error.status === 403 &&
      (error.code === 'passcode_required' || error.code === undefined)
    )
  }
  // The single unlock prompt (T9.4): shown only when a LIVE action
  // (question, recap generate, chapter detail, extraction start) was
  // refused for want of passcode/sign-in. Browsing and provisioning
  // (start:false, and the ungated public start:true) never trigger
  // it. `unlockRetry` replays the refused
  // action once with the entered passcode; questions retry from their
  // own Retry button against the same shared passcode state.
  let unlockRetry: (() => void) | null = null
  function needUnlock(retry?: () => void) {
    passcodeNeeded = true
    passcodeRejected = passcode !== ''
    unlockRetry = retry ?? null
  }
  function unlockAtlas() {
    passcodeNeeded = false
    passcodeRejected = false
    const retry = unlockRetry
    unlockRetry = null
    retry?.()
  }
  function dismissUnlock() {
    passcodeNeeded = false
    passcodeRejected = false
    unlockRetry = null
  }
  function focusHeaderSignIn() {
    document.querySelector<HTMLButtonElement>('#site-account .account-toggle')?.click()
  }
  // Explicit extraction start (the only provision path that can spend
  // inference): wired to the Explorer's Start atlas extraction button
  // for remote books. A passcode refusal surfaces the single unlock
  // prompt and retries account/passcode-only from there.
  async function startExtraction() {
    const work = remote
    if (!work) return
    try {
      const receipt = await provisionAnalysis(work, { start: true, passcode })
      provisionExtraction = receipt.extraction ?? ''
      provisionedFor = provisionKey(work)
      remoteAnalysisId = receipt.analysis_id
      passcodeNeeded = false
      passcodeRejected = false
      unlockRetry = null
      storylineReload++
      track('atlas_extraction_started', { is_public: work.public === true })
      log('info', 'atlas extraction started', { is_public: work.public === true })
    } catch (error) {
      log(needsPasscode(error) ? 'warn' : 'error', 'atlas extraction failed to start', {
        passcode_needed: needsPasscode(error),
        error_type: error instanceof Error ? error.name : 'unknown',
      })
      if (needsPasscode(error)) {
        needUnlock(() => {
          void startExtraction().catch(() => {})
        })
      }
      throw error
    }
  }
  // Chapter-detail promotion (T9.3): wired through Atlas → Explorer
  // "Request chapter detail" for remote books. Explicit user action
  // only, passcode-gated like provisioning/recap; a passcode refusal
  // surfaces the same unlock prompt instead of a dead end. On
  // acceptance the stored atlas is refetched (storylineReload).
  let storylineReload = $state(0)
  let detailSeq = 0
  // Hoisted detail-poll abort controller (T9.3 r3): unmount bumps
  // the sequence and aborts, so a poll in flight can never tick
  // into a later mount's fetch surface.
  const detailPollCtl = new AbortController()
  onDestroy(() => {
    detailSeq++
    detailPollCtl.abort()
  })
  async function handleRequestDetail(request: { chapter: number; scopeKey: string }) {
    const work = remote
    const analysisId = remoteAnalysisId
    if (!work || !analysisId) throw new Error('Open the book first.')
    const seq = ++detailSeq
    const scopeAtStart = explorerScopeKey
    const current = () =>
      seq === detailSeq &&
      scopeAtStart === explorerScopeKey &&
      remote?.id === work.id &&
      remote?.session === work.session
    let job
    try {
      job = await requestChapterDetail(
        work,
        analysisId,
        work.revision,
        { chapter: request.chapter },
        `detail-${work.session}-${work.revision}-${request.chapter}`,
        undefined,
        undefined,
        passcode,
      )
    } catch (error) {
      if (needsPasscode(error)) {
        needUnlock(() => {
          void handleRequestDetail(request).catch(() => {})
        })
      }
      throw error
    }
    passcodeNeeded = false
    passcodeRejected = false
    track('chapter_detail_requested', { chapter: request.chapter })
    if (!current()) return
    const terminalError = (status: string, failureCode?: string) =>
      status === 'uncertain'
        ? new Error('Detail outcome is uncertain. Reopen the chapter before retrying.')
        : failureCode === 'too_long'
          ? new Error(TOO_LONG_MESSAGE)
          : new Error(
            failureCode ? `Detail request failed (${failureCode}).` : 'Detail request failed.',
          )
    if (job.status === 'committed') {
      storylineReload++
      return
    }
    if (job.status === 'failed' || job.status === 'uncertain') {
      throw terminalError(job.status, job.failure_code)
    }
    if (!job.id) {
      // No job id to poll: one refetch is all we can do.
      storylineReload++
      return
    }
    // Poll the job snapshot (stored GET, no inference) with bounded
    // backoff until it terminates; the Explorer button stays busy
    // because this handler does not resolve until then. A scope or
    // work switch discards the poll via the seq+scope guard, and
    // unmount aborts it promptly via detailPollCtl.
    let delay = 1000
    let fetchErrors = 0
    for (;;) {
      const slept = await abortableSleep(delay, detailPollCtl.signal)
      if (!slept || !current()) return
      delay = delay >= 5000 ? 5000 : delay === 1000 ? 2000 : 5000
      let snapshot
      try {
        snapshot = await fetchDetailJob(work, job.id, detailPollCtl.signal)
        fetchErrors = 0
      } catch (error) {
        if (!current()) return
        if (error instanceof AtlasApiError && error.status === 404) return
        fetchErrors++
        if (fetchErrors >= 3) throw error
        continue
      }
      if (!current()) return
      if (snapshot.status === 'committed') {
        storylineReload++
        return
      }
      if (snapshot.status === 'failed' || snapshot.status === 'uncertain') {
        throw terminalError(snapshot.status, snapshot.failure_code)
      }
    }
  }
  $effect(() => {
    const work = remote
    void provisionRetry
    // No atlas preparation before the reader has chosen a limit: a
    // whole-book session must never compute a whole-book atlas behind
    // an unanswered opening question.
    if (!work || spoilersGated) {
      remoteOpenAttempted = false
      provisionExtraction = ''
      remoteAnalysisId = urlAnalysisId
      passcodeNeeded = false
      passcodeRejected = false
      return
    }
    const key = provisionKey(work)
    remoteOpenAttempted = true
    if (urlAnalysisId) {
      remoteAnalysisId = urlAnalysisId
      // Host-supplied analysis: provisioning never runs here, so an
      // Unlock click (provisionRetry) is the only prompt-clearing
      // signal available — a recap 403 will re-show it if the
      // entered passcode is still wrong.
      passcodeNeeded = false
      passcodeRejected = false
      return
    }
    if (provisionedFor !== key) {
      // New work, session or limit: clear the previous analysis id BEFORE any
      // refetch can fire, so no request for this work ever carries
      // another work's analysis_id, and nothing loads for a new limit
      // until its own receipt arrives.
      remoteAnalysisId = ''
      provisionExtraction = ''
      passcodeNeeded = false
      passcodeRejected = false
    }
    if (provisionedFor === key && remoteAnalysisId) {
      // Already provisioned (the passcode was accepted then): an
      // Unlock retry landing here must not leave a stale prompt.
      passcodeNeeded = false
      passcodeRejected = false
      return
    }
    const controller = new AbortController()
    provisionError = ''
    // Public works auto-start (T9.5, see the block above); private
    // works stay browsing-only until the explicit action.
    const autoStart = work.public === true
    provisionAnalysis(work, { start: autoStart, signal: controller.signal })
      .then((provisioned) => {
        if (controller.signal.aborted) return
        provisionExtraction = provisioned.extraction ?? ''
        provisionedFor = key
        remoteAnalysisId = provisioned.analysis_id
        passcodeNeeded = false
        passcodeRejected = false
      })
      .catch(() => {
        if (controller.signal.aborted) return
        // Browsing provision (start:false) and public auto-start
        // are never unlock-gated, so a refusal here is genuine
        // unavailability, never a prompt.
        provisionError = 'Atlas preparation unavailable.'
      })
    return () => controller.abort()
  })
  // Storyline load for the provisioned analysis: a stored-projection
  // GET through createAtlasStorylineSource (never a POST, never
  // inference). The sequence+scope guard discards a broader result
  // that resolves after the limit narrowed, mirroring the recap
  // refetch guard below. While extraction is in flight — the
  // provision receipt said started/running, or the loaded atlas is
  // partial with a non-terminal overview stage (pending/running/
  // validated) — the load polls with bounded backoff (1s, 2s, then a
  // 5s cap) for as long as the work remains open, under the same
  // guards, stopping only at a terminal stage
  // (committed/failed/uncertain), a disabled/uncertain receipt, a
  // load error, unmount, or a work/scope switch (all abort the
  // controller; there is no elapsed-time budget — a slow extraction
  // still lands the committed cast whenever it finishes). GETs are
  // stored-projection reads: polling them costs no inference.
  let storylineSeq = 0
  function abortableSleep(ms: number, signal: AbortSignal): Promise<boolean> {
    return new Promise((resolve) => {
      if (signal.aborted) return resolve(false)
      const timer = setTimeout(() => resolve(true), ms)
      signal.addEventListener(
        'abort',
        () => {
          clearTimeout(timer)
          resolve(false)
        },
        { once: true },
      )
    })
  }
  $effect(() => {
    void storylineReload
    const work = remote
    const analysisId = remoteAnalysisId
    const extraction = provisionExtraction
    storylineData = null
    storylineError = ''
    if (!work || !analysisId) return
    const controller = new AbortController()
    const seq = ++storylineSeq
    const scope = explorerScopeKey
    const current = () =>
      !controller.signal.aborted && seq === storylineSeq && scope === explorerScopeKey
    const source = createAtlasStorylineSource(work, analysisId)
    void (async () => {
      let delay = 1000
      let busyRetries = 0
      for (;;) {
        let loaded: StorylineData
        try {
          loaded = await source.load(controller.signal)
          busyRetries = 0
        } catch (error) {
          if (error instanceof AtlasApiError && error.status === 503 && busyRetries < 5) {
            busyRetries++
            const slept = await abortableSleep(Math.min(delay, 1000), controller.signal)
            if (!slept || !current()) return
            continue
          }
          if (current()) storylineError = 'Atlas unavailable for this book.'
          return
        }
        if (!current()) return
        storylineData = loaded
        const stageStatus = loaded.stages.find((s) => s.stage === 'overview')?.status ?? ''
        const extraRunning = loaded.stages.some(
          (s) =>
            (s.stage === 'illustrations' ||
              s.stage === 'scenes' ||
              s.stage === 'beats' ||
              s.stage === 'continuity') &&
            (s.status === 'running' || s.status === 'validated'),
        )
        const terminal =
          stageStatus === 'committed' || stageStatus === 'failed' || stageStatus === 'uncertain'
        const nonTerminal =
          stageStatus === 'pending' || stageStatus === 'running' || stageStatus === 'validated'
        const receiptRunning = extraction === 'started' || extraction === 'running'
        const poll =
          extraction !== 'disabled' &&
          extraction !== 'uncertain' &&
          ((!terminal && (receiptRunning || (loaded.partial && nonTerminal))) || extraRunning)
        if (!poll) return
        const slept = await abortableSleep(delay, controller.signal)
        if (!slept || !current()) return
        delay = delay >= 5000 ? 5000 : delay === 1000 ? 2000 : 5000
      }
    })()
    return () => controller.abort()
  })
  // Relationship transitions for the remote scope (T8.7 F2): one
  // stored GET of the current fold (never a POST, never inference)
  // once the overview cast exists; the Relationships slider scrubs
  // these transitions client-side. A 404 (no cast recorded yet) or
  // an empty fold (scenes stage not run for this edition) stays
  // honestly empty — the sequence+scope guard mirrors the
  // storyline load so a stale scope can never resurrect its edges.
  // Both inputs are derived values, so a poll that changes neither
  // leaves the drawn relationships alone; the scenes stage moving
  // (running -> committed) refetches them.
  let hasRemoteCast = $derived(!!storylineData?.characters?.length)
  let scenesStageStatus = $derived(
    remote && storylineData
      ? (storylineData.stages.find((s) => s.stage === 'scenes')?.status ?? '')
      : '',
  )
  let relationsSeq = 0
  $effect(() => {
    const work = remote
    const analysisId = remoteAnalysisId
    const hasCast = hasRemoteCast
    void scenesStageStatus
    remoteTransitions = []
    relationsLoading = false
    if (!work || !analysisId || !hasCast) return
    const controller = new AbortController()
    const seq = ++relationsSeq
    const scope = explorerScopeKey
    relationsLoading = true
    fetchRelations(work, analysisId, {}, controller.signal)
      .then((view) => {
        if (!controller.signal.aborted && seq === relationsSeq && scope === explorerScopeKey) {
          remoteTransitions = view.transitions
          relationsLoading = false
        }
      })
      .catch(() => {
        // No persisted relations at this limit yet: empty is honest.
        if (!controller.signal.aborted && seq === relationsSeq && scope === explorerScopeKey)
          relationsLoading = false
      })
    return () => controller.abort()
  })
  // Whole-book illustrations (T9.20): one stored GET at the current
  // scope, no inference. The peek's whole-book session is the only
  // scope that can return drawings; a limited session returns empties
  // from the server, so no client-side spoiler gate is needed here.
  // The stage status is tracked from the already-fetched atlas stages so
  // a fresh whole-book reader refetches when the chain commits the
  // drawings: the first GET runs while the stage is still running (empty),
  // and without this dependency the committed drawings never arrived
  // without a reload or scope change.
  let illustrationsStageStatus = $derived(
    remote && storylineData
      ? (storylineData.stages.find((s) => s.stage === 'illustrations')?.status ?? '')
      : '',
  )
  let illustrationsSeq = 0
  $effect(() => {
    const work = peekActive && peekWork ? peekWork : remote
    const analysisId = peekActive && peekWork ? peekAnalysisId : remoteAnalysisId
    const gated = spoilersGated
    const stageStatus = illustrationsStageStatus
    void stageStatus
    illustrationsData = null
    if (!work || !analysisId || gated) return
    const controller = new AbortController()
    const seq = ++illustrationsSeq
    const scope = explorerScopeKey
    fetchIllustrations(work, analysisId, controller.signal)
      .then((data) => {
        if (!controller.signal.aborted && seq === illustrationsSeq && scope === explorerScopeKey)
          illustrationsData = data
      })
      .catch(() => {
        if (!controller.signal.aborted && seq === illustrationsSeq && scope === explorerScopeKey)
          illustrationsData = null
      })
    return () => controller.abort()
  })
  let recapData = $state<Recap | null>(null)
  let recapBusy = $state(false)
  let recapError = $state('')
  // One recap block serves both the remote reader and the bundled demo:
  // its scope values come from here, so the markup never duplicates the
  // panel (T9.30).
  let recapLastSaved = $derived(
    remote ? remote.through || remote.chapters.length : book.chapters.length,
  )
  let recapTotal = $derived(
    remote ? (remote.through ? undefined : remote.chapters.length) : book.chapters.length,
  )
  let recapCanEntire = $derived(remote ? remote.through === 0 : true)
  let recapGenerateDisabled = $derived(remote ? !remoteAnalysisId : false)
  // Whole-book illustrations (T9.20): chapter scenes and character
  // portraits, read from the stored GET. Under any reading limit the
  // server returns empty lists by design, so this state is simply the
  // empty picture there; the peek's whole-book scope can show them.
  let illustrationsData = $state<IllustrationsData | null>(null)
  function openIllustration(il: AtlasIllustration) {
    const match = illustrationMatch(il, book.chapters.length)
    if (match) void read(match.index, match)
  }
  // Continuity findings (T7.1): read-only tentative cards at the
  // current scope. Demo mode derives the deterministic fixture at
  // the scope; a host with a real analysis_id reads the stored
  // findings (GET only, never a provider call). Scope changes
  // reset this alongside the recap below.
  let continuityFindings = $state<ContinuityFinding[] | null>(null)
  let continuityError = $state('')
  // Continuity stage status from the already-fetched atlas stages: the
  // stored findings are refetched when the stage moves (e.g. running →
  // committed). The column itself no longer renders this status (T9.30:
  // no continuity block when the check has not run).
  let continuityStageStatus = $derived.by(() =>
    remote && storylineData
      ? (storylineData.stages.find((s) => s.stage === 'continuity')?.status ?? '')
      : undefined,
  )
  // Right column context (T9.30): Ask owns the column; the recap is a
  // block for a reader who set a limit (they are coming back to the
  // book) and only a small action for a whole-book reading. It never
  // renders as an empty block on open.
  let recapOpen = $state(false)
  function openContinuityPassage(
    _finding: ContinuityFinding,
    _which: 'a' | 'b' | 'alternative',
    evidence: ContinuityEvidence,
  ) {
    const match = continuityMatchForEvidence(evidence, book.chapters.length)
    if (match) void read(match.index, match)
  }
  function loadContinuityDemo() {
    continuityError = ''
    if (remote && remoteOpenAttempted) {
      // Provisioning was attempted for this real book but yielded no
      // analysis yet: honest empty, never the bell-book fixture.
      continuityFindings = []
      return
    }
    continuityFindings = remote
      ? fixtureContinuityForThrough(remote.through).findings
      : fixtureContinuityForThrough(book.chapters.length).findings
  }
  let recapScopeSeen = ''
  // Revision guard for in-flight recap requests (selector refetch
  // and generate): capture the current scope key plus a monotonic
  // sequence before fetching, and assign only if both are still
  // current on resolve. A limit narrowing mid-flight (which resets
  // the panel via the scope effect below) therefore discards the
  // stale broader result instead of resurrecting it after the reset.
  let recapRequestSeq = 0
  function recapRequestToken() {
    return { seq: ++recapRequestSeq, scope: explorerScopeKey }
  }
  function recapRequestCurrent(token: { seq: number; scope: string }): boolean {
    return token.seq === recapRequestSeq && token.scope === explorerScopeKey
  }
  // A limited recap may need its own preparation. Say so plainly rather
  // than implying the whole-book fixture can stand in for it.
  function recapUnavailable(work: Work | undefined): string {
    return work && work.through > 0
      ? 'Recap through chapter ' +
          work.through +
          ' is not ready yet. Generate it when the atlas is ready.'
      : 'Recap unavailable.'
  }
  $effect(() => {
    if (explorerScopeKey !== recapScopeSeen) {
      recapScopeSeen = explorerScopeKey
      recapData = null
      recapBusy = false
      recapError = ''
      continuityFindings = null
      continuityError = ''
      // A limited reader is coming back to the book: open their recap.
      // Whole-book reading starts with just the small action.
      recapOpen = !!remote && remote.through > 0
      if (!spoilersGated && (!remote || !remoteAnalysisId)) loadContinuityDemo()
    }
  })
  async function generateRecapDemo() {
    if (recapBusy) return
    // Pre-provision gate (T9.3): remote generation stays off until
    // provisioning lands an analysis id (the panel button is also
    // disabled with the same label).
    if (remote && !remoteAnalysisId) return
    const token = recapRequestToken()
    recapBusy = true
    recapError = ''
    await tick()
    try {
      if (remote && remoteAnalysisId) {
        const work = remote
        const generated = await generateRecap(
          work,
          remoteAnalysisId,
          work.revision,
          'recap-' + work.session + '-' + work.revision,
          undefined,
          undefined,
          passcode,
        )
        if (recapRequestCurrent(token)) {
          recapData = generated
          track('recap_generated', { reading_through: work.through })
          // A gated POST just accepted the entered passcode, so
          // the unlock prompt has done its job. Clear it here
          // because the provision effect early-returns in
          // host-analysis / already-provisioned modes and would
          // otherwise never clear a recap-triggered prompt.
          passcodeNeeded = false
          passcodeRejected = false
        }
      } else if (recapRequestCurrent(token)) {
        if (remote && remoteOpenAttempted) {
          // No analysis for this real book: empty + error, never the
          // deterministic fixture recap.
          recapData = null
          recapError = recapUnavailable(remote)
        } else {
          recapData = remote ? fixtureRecapForThrough(remote.through) : fixtureRecap('entire_work')
        }
      }
    } catch (error) {
      if (recapRequestCurrent(token)) {
        recapData = null
        recapError = recapUnavailable(remote)
        // A passcode-less generate on a gated deployment must not
        // dead-end here: surface the single unlock prompt; after
        // unlocking, generation replays this identical idempotency
        // key with the passcode sent.
        if (needsPasscode(error)) {
          needUnlock(() => {
            void generateRecapDemo()
          })
        }
      }
    }
    if (recapRequestCurrent(token)) recapBusy = false
  }
  async function selectRecapThrough(through: number) {
    recapError = ''
    if (remote && remoteAnalysisId) {
      // Real-API mode: the selector never manufactures data locally
      // (scope is derived server-side from the session, so the
      // selected value cannot widen it). Refetch the stored recap
      // for the current scope; a 404 returns the panel to its empty
      // Generate state. Fixture data is never substituted here.
      const token = recapRequestToken()
      const work = remote
      recapBusy = true
      recapData = null
      try {
        const stored = await fetchRecap(work, remoteAnalysisId)
        if (recapRequestCurrent(token)) recapData = stored
      } catch {
        if (recapRequestCurrent(token)) recapData = null
      }
      if (recapRequestCurrent(token)) recapBusy = false
      return
    }
    if (remote && remoteOpenAttempted) {
      // Real book, no analysis: the selector manufactures nothing.
      recapData = null
      return
    }
    recapBusy = false
    recapData =
      through === 0
        ? fixtureRecap('entire_work')
        : fixtureRecapForThrough(remote?.through ?? book.chapters.length)
  }
  function onRecapSuggestion(text: string) {
    const mention = resolveMentionsLocal(text, mentionCast).find((m) => m.resolved && m.character_id)
    if (mention?.character_id) {
      explorer.selectCharacter(mention.character_id)
      return
    }
    const thread = fixtureExplorerThreads.find((t) => text.includes(t.title))
    if (thread) explorer.selectThread(thread.id, thread.title)
  }
  // Real-API branch: with a host analysis_id, a remote panel reads
  // the stored recap for the current scope on mount/scope change
  // (a 404 simply keeps the empty Generate state). Fixture/demo
  // mode (no analysis_id) never fetches.
  $effect(() => {
    if (spoilersGated || !remote || !remoteAnalysisId) return
    const work = remote
    // A stored read resolving after a limit change must not resurrect
    // the previous scope's recap (same guard as generate/selector).
    // untrack: the token bumps a counter; tracking that read inside an
    // effect would make the effect re-run on its own write forever.
    const token = untrack(() => recapRequestToken())
    const controller = new AbortController()
    fetchRecap(work, remoteAnalysisId, controller.signal)
      .then((stored) => {
        if (recapRequestCurrent(token)) recapData = stored
      })
      .catch(() => {
        // Not generated for this scope yet (or aborted by a scope
        // change): the empty Generate state remains.
      })
    return () => controller.abort()
  })
  // Continuity (real-API branch): with a host analysis_id, a remote
  // panel reads the stored tentative findings for the current
  // scope on mount/scope change (GET only). Errors surface in the
  // panel; an empty list is the honest "nothing supportable here".
  let continuityRequestSeq = 0
  async function loadContinuityRemote() {
    if (!remote || !remoteAnalysisId) {
      loadContinuityDemo()
      return
    }
    const work = remote
    const seq = ++continuityRequestSeq
    const scope = explorerScopeKey
    const current = () => seq === continuityRequestSeq && scope === explorerScopeKey
    continuityError = ''
    try {
      const stored = await fetchContinuity(work, remoteAnalysisId)
      if (current()) continuityFindings = stored.findings
    } catch (error) {
      if (current()) {
        continuityFindings = null
        // A 404 is "nothing recorded here" (no continuity row for this
        // edition yet), not a failure: the column stays quiet. Other
        // failures get the compact error line with Retry.
        continuityError =
          error instanceof AtlasApiError && error.status === 404
            ? ''
            : 'Continuity findings unavailable.'
      }
    }
  }
  $effect(() => {
    const cStatus = continuityStageStatus
    void cStatus
    if (spoilersGated || !remote || !remoteAnalysisId) return
    void loadContinuityRemote()
  })
  // Sidebar (legacy fixture cast) selection also drives the shared
  // explorer when the name resolves to a fixture cast id.
  function syncSidebarCharacter(name: string, selected: boolean) {
    const found = fixtureCast.whole.find(
      (c) => c.name === name || c.aliases?.some((a) => (typeof a === 'string' ? a : a.name) === name),
    )
    if (!selected) {
      explorer.selectCharacter(null)
      return
    }
    if (found) explorer.selectCharacter(found.id, found.name)
  }

  function activateTab(index: number) {
    saveReadingPlace()
    // Read means the atlas is closed; a peek never survives it. The
    // Ask tab (3) deliberately does NOT end a peek: a reader may want
    // to ask about something they just saw in the whole-book atlas.
    if (index === 0) endPeek()
    tab = index
    if (index === 0) centreView = 'read'
    if (index === 2) centreView = 'atlas'
    tablist?.querySelectorAll('button')[index]?.focus()
    if (index === 0) void tick().then(() => restoreReadingPlace())
  }
  function showAtlas() {
    saveReadingPlace()
    centreView = 'atlas'
    if (mobile && tab !== 2) {
      tab = 2
      tablist?.querySelectorAll('button')[2]?.focus()
    }
  }
  function showRead() {
    saveReadingPlace()
    endPeek()
    centreView = 'read'
    if (mobile) {
      tab = 0
      tablist?.querySelectorAll('button')[0]?.focus()
    }
    void tick().then(() => restoreReadingPlace())
  }
  function choose(index: number, view: 'read' | 'atlas' = 'read') {
    if (index < 0 || index >= book.chapters.length) return
    saveReadingPlace()
    // Opening a passage (chapter arrows, citations, contents) closes
    // the atlas and therefore ends any peek.
    if (view === 'read') endPeek()
    selection.chapter = index
    paneQuote = ''
    range = undefined
    centreView = view
    if (mobile) {
      tab = view === 'read' ? 0 : 2
      tablist?.querySelectorAll('button')[tab]?.focus()
    }
    // Returning to a chapter lands on the last passage read here too,
    // not just when flipping Read/Atlas — including after a reload
    // with a different text size (the place is persisted in pixels).
    programmaticScroll(() => {
      if (readingEl) readingEl.scrollTop = 0
      if (center) center.scrollTop = 0
    })
    void tick().then(() => restoreReadingPlace())
  }
  function switchWork(index: number) {
    parts = undefined
    selection = { work: index, chapter: 0, character: -1, thread: -1 }
    messages = []
    draft = ''
    choose(0)
  }
  function tabKey(event: KeyboardEvent) {
    const next = (
      { ArrowLeft: (tab + 3) % 4, ArrowRight: (tab + 1) % 4, Home: 0, End: 3 } as Record<
        string,
        number
      >
    )[event.key]
    if (next === undefined) return
    event.preventDefault()
    activateTab(next)
  }
  let messages = $state<{ question: string; match?: Match; error?: string }[]>([])
  let draft = $state('')
  let prompts = $derived(Object.keys(examples[book.id] ?? {}))
  async function ask(value: string) {
    const question = value.trim()
    if (!question || remote) return
    messages.push({ question, match: findPassage(books[selection.work], chapter, question) })
    draft = ''
    await tick()
    if (history) history.scrollTop = history.scrollHeight
    input?.focus()
  }
  async function read(index: number, match?: Match) {
    // Never open a different chapter than the one asked for. The
    // reading pane is the main surface now (no popup): switch the
    // centre to it, remember the quote to highlight after reflow,
    // and centre it once rendered. Remote chapters re-fetch with
    // the range and centre again when their segments land.
    if (index < 0 || index >= book.chapters.length) return
    choose(index, 'read')
    if (match) {
      paneQuote = match.paragraph ?? ''
      // Stored-byte range (remote fetch) — never used as a JS index.
      if (match.range) range = match.range
    }
    await tick()
    scrollReadingHighlight()
  }

  const shortcuts = new ShortcutRegistry()
  function bind(key: string, description: string, action: () => void) {
    shortcuts.register({
      key,
      id: key,
      description,
      handler: (event) => {
        if (view !== 'reader' || document.querySelector('dialog[open]')) return
        event.preventDefault()
        action()
      },
    })
  }
  bind('[', 'Previous chapter', () => choose(chapter - 1))
  bind(']', 'Next chapter', () => choose(chapter + 1))
  bind('r', 'Read chapter', () => read(chapter))
  bind('/', 'Ask a question', async () => {
    // Tabs are Read(0)/Contents(1)/Atlas(2)/Ask(3) on a phone.
    tab = 3
    await tick()
    if (remote) questions?.focus()
    else input?.focus()
  })
  onMount(() => {
    fetchSession()
      .then((session) => {
        emailEnabled = session.email_enabled
        accountEmail = session.account?.email ?? null
        accountOperator = session.operator
        if (accountEmail) {
          passcodeNeeded = false
          passcodeRejected = false
        }
        // Already signed in on page load: restore the identity.
        if (session.account) identifyAccount(session.account)
      })
      .catch(() => {
        emailEnabled = false
      })
    const resize = () => {
      mobile = media.matches
    }
    media.addEventListener('change', resize)
    window.addEventListener('storage', onAppThemeStorage)
    // A saved reading theme wins over the app theme on reload; with
    // no saved preference chaaya's paint above is left untouched.
    if (storedSettings) applyPageTheme(settings.theme)
    const dispatcher = new ShortcutDispatcher(shortcuts)
    dispatcher.start(window)
    return () => {
      dispatcher.stop()
      media.removeEventListener('change', resize)
      window.removeEventListener('storage', onAppThemeStorage)
    }
  })
</script>

<header>
  <button
    class="brand"
    aria-label="Sagabreaker home"
    title="Sagabreaker home"
    onclick={() => (view === 'architecture' || view === 'savant' || view === 'future' ? location.assign('/') : goLanding())}
  >
    <svg width="31" height="32" viewBox="0 0 32 32" fill="none" aria-hidden="true">
      <path d="M2 6q8 0 12 5v17Q8 24 2 24Zm28 0q-8 0-12 5v17q6-4 12-4Z" fill="currentColor" />
      <path
        d="M16 1v7M10 2l2 4m10-4-2 4M5 12l6 3m-6 2 6 3m16-8-6 3m6 2-6 3"
        stroke="var(--ground)"
        stroke-width="1.4"
      />
      <path d="M16 1v6M10 2l2 4m10-4-2 4" stroke="currentColor" stroke-width="1.8" />
    </svg>
    <span>Sagabreaker</span>
  </button>
  {#if view === 'reader'}
    <span class="work" title={book.title}>
      <BookOpen size={17} />
      <span class="work-title">{book.title}</span>
    </span>
  {/if}
  <div class="tools">
    {#if view === 'reader'}
      <!-- The word is hidden at <=720px, so the name must live on the button (4.1.2). -->
      <button class="library-link" aria-label="Library" onclick={goLanding}>
        <Library size={17} /><span>Library</span>
      </button>
    {/if}
    <span id="site-account">
      <Account {emailEnabled} {accountEmail} onSignedIn={onAccountSignedIn} onSignedOut={onAccountSignedOut} />
    </span>
    {#key remote?.id ?? ''}
      <PublishButton workId={remote?.id ?? null} operator={accountOperator} />
    {/key}
    {#if view === 'reader'}
      <OpenBook onopen={handleOpenedWork} />
    {/if}
    <button
      class="icon shortcuts"
      aria-label="Keyboard shortcuts"
      title="Keyboard shortcuts"
      onclick={() => help.showModal()}
    >
      <Keyboard size={20} />
    </button>
    <button
      class="icon"
      aria-label={settings.theme === 'dark' ? 'Switch to light theme' : 'Switch to dark theme'}
      title={settings.theme === 'dark' ? 'Switch to light theme' : 'Switch to dark theme'}
      onclick={() => updateSettings({ theme: settings.theme === 'dark' ? 'light' : 'dark' })}
    >
      {#if settings.theme === 'dark'}<Sun size={19} />{:else}<Moon size={18} />{/if}
    </button>
  </div>
</header>
{#if mobile && view === 'reader'}
  <div
    bind:this={tablist}
    role="tablist"
    aria-label="Reader"
    class="tabs"
    class:recessed={tab === 0}
  >
    {#each tabs as name, i}
      <button
        id={'tab' + i}
        role="tab"
        aria-selected={tab === i}
        aria-controls={'panel' + i}
        tabindex={tab === i ? 0 : -1}
        onclick={() => activateTab(i)}
        onkeydown={tabKey}
      >
        {#if i === 0}<BookOpen size={16} />{:else if i === 1}<List size={17} />{:else if i === 2}<Map
            size={16}
          />{:else}<MessageCircle size={16} />{/if}
        {name}
      </button>
    {/each}
  </div>
{/if}
{#snippet arrows(mode: 'read' | 'atlas' = 'read')}
  <div class="arrows">
    <button
      class="icon"
      aria-label="Previous chapter"
      disabled={chapter === 0}
      onclick={() => choose(chapter - 1, mode)}
    >
      <ChevronLeft size={17} />
    </button>
    <button
      class="icon"
      aria-label="Next chapter"
      disabled={chapter === book.chapters.length - 1}
      onclick={() => choose(chapter + 1, mode)}
    >
      <ChevronRight size={17} />
    </button>
  </div>
{/snippet}
{#snippet recapBlock()}
  <RecapPanel
    recap={recapData}
    loading={recapBusy}
    error={recapError}
    lastSavedChapter={recapLastSaved}
    totalChapters={recapTotal}
    canEntireWork={recapCanEntire}
    generateDisabled={recapGenerateDisabled}
    onGenerate={generateRecapDemo}
    onSelectThrough={selectRecapThrough}
    onSuggestion={onRecapSuggestion}
    onOpenPassage={openRecapPassage}
  />
{/snippet}
{#if view === 'reader'}
<div class="layout">
  <div
    id="panel1"
    role={mobile ? 'tabpanel' : 'navigation'}
    aria-label="Contents"
    hidden={mobile && tab !== 1}
    class="sidebar"
  >
    <h2 class="label">Chapters</h2>
    {#each book.chapters as item, i}
      {#if remote && remote.through > 0 && i === remote.through}
        <p class="past-limit">Past your limit. Savant has not read these for you.</p>
      {/if}
      <button
        class="item"
        aria-current={chapter === i ? 'step' : undefined}
        onclick={() => choose(i)}
      >
        <span>{String(i + 1).padStart(2, '0')}</span>{item.title}
      </button>
    {/each}
    {#if mapped && !remote}
      <h2 class="label">Characters</h2>
      {#each cast as person, i}
        <button
          class="item person"
          aria-pressed={selection.character === i}
          onclick={() => {
            const next = selection.character === i ? -1 : i
            selection.character = next
            syncSidebarCharacter(person.name, next >= 0)
            showAtlas()
          }}
        >
          <b>{person.name[0]}</b>{person.name}
        </button>
      {/each}
    {/if}
  </div>
  <div class="centre" hidden={mobile && tab !== 0 && tab !== 2}>
    {#if !mobile}
      <div class="centre-switch" role="group" aria-label="Centre panel">
        <button aria-pressed={centreView === 'read'} onclick={showRead}>
          <BookOpen size={15} />Read
        </button>
        <button aria-pressed={centreView === 'atlas'} onclick={showAtlas}>
          <Map size={15} />Atlas
        </button>
      </div>
    {/if}
    {#if pastLimit && !spoilersGated && remote}
      <div class="limit-offer" role="status">
        <p>
          You're on chapter {chapter + 1}, past the chapter {remote.through} limit. Ask, the atlas
          and the recap still stop at chapter {remote.through}. Nothing moved on its own.
        </p>
        {#if !limitOfferDismissed}
          {#if offerAllowed}
            <button disabled={limitBusy} onclick={() => void handleLimitChange(chapter + 1)}>
              {limitBusy ? 'Updating…' : 'Read through chapter ' + (chapter + 1)}
            </button>
          {/if}
          <button
            class="quiet"
            onclick={() => {
              limitOfferDismissed = true
            }}>Keep chapter {remote.through}</button
          >
        {/if}
      </div>
    {/if}
    <ReadingPane
      bind:scrollElement={readingEl}
      id="panel0"
      tabPanel={mobile}
      title={section.title}
      showTitle={!remote || remote.chapters[chapter].uncertain}
      chapterLabel={'Chapter ' + String(chapter + 1).padStart(2, '0')}
      blocks={spoilersGated ? [] : paneBlocks}
      loading={spoilersGated || (!!remote && !parts)}
      error={remote ? sourceError : ''}
      hidden={mobile ? tab !== 0 : centreView !== 'read'}
      prevDisabled={chapter === 0}
      nextDisabled={chapter === book.chapters.length - 1}
      onPrev={() => choose(chapter - 1, 'read')}
      onNext={() => choose(chapter + 1, 'read')}
      onScroll={() => saveReadingPlace(true)}
      {settings}
      onSettingsChange={updateSettings}
      illustration={illustrationsData ? sceneForChapter(illustrationsData, chapter + 1) : null}
      onOpenIllustration={openIllustration}
    />
    <main
      bind:this={center}
      id="panel2"
      role={mobile ? 'tabpanel' : undefined}
      aria-label="Atlas"
      hidden={mobile ? tab !== 2 : centreView !== 'atlas'}
    >
    <div class="spread">
      <div class="row">
        <h1>Story atlas</h1>
        <span class="count">{book.chapters.length} chapters</span>
      </div>
      {#if remote && peekActive}
        <div class="peek-banner" role="status">
          <span class="peek-mark"><Orbit size={15} /> Showing the whole book</span>
          <span>
            {#if peekBusy}
              Preparing the whole-book atlas…
            {:else if peekError}
              {peekError}
            {:else}
              Ask and the recap still stop at chapter {remote.through}.
            {/if}
          </span>
          <button onclick={() => { endPeek(); showRead() }}>Back to chapter {remote.through}</button>
        </div>
      {:else if remote && remote.through > 0 && !spoilersGated}
        <div class="peek-invite">
          <span>Viewing through chapter {remote.through}.</span>
          <button onclick={() => (peekConfirmOpen = true)}>Show everything</button>
        </div>
      {/if}
      {#if remote}
        <p class="status" role="status">
          {peekActive
            ? 'Whole book (peek)'
            : remote.through
              ? 'Reading through chapter ' + remote.through
              : 'Whole book'} · {remote.chapters.some(
            (ch) => ch.uncertain,
          )
            ? 'Uncertain chapter boundaries. Unnumbered sections are shown in full.'
            : 'Ready to read'}
          <br />Book ID <code>{remote.id}</code>{#if remote.size_bytes}{#if importedEpub}
              · {formatCount(remote.size_bytes)} bytes (archive bytes){:else} · {formatCount(
                remote.size_bytes,
              )} bytes ≈ {formatCount(
                remote.estimated_tokens ?? estimateTokens(remote.size_bytes),
              )} tokens, estimated ({formatTokensPercent(
                remote.estimated_tokens ?? estimateTokens(remote.size_bytes),
              )} of 4M){/if}{/if}
          {#if provisionError}<br /><span role="alert">{provisionError}</span>{/if}
          {#if storylineError}<br /><span role="alert">{storylineError}</span>{/if}
          {#if remote.through > 0 && !storylineData && !storylineError && !spoilersGated}
            <br /><span role="status"
              >The atlas through chapter {remote.through} isn't ready yet. The book text and Ask
              still work.</span
            >
          {/if}
        </p>
        {#if passcodeNeeded}
          <form
            class="unlock"
            onsubmit={(event) => {
              event.preventDefault()
              unlockAtlas()
            }}
          >
            <p>
              Live questions on private books need the owner session, sign-in, or the operator
              passcode. Enter the unlock passcode, or sign in with email.
            </p>
            <label>
              Unlock passcode
              <input
                type="password"
                aria-label="Unlock passcode"
                autocomplete="off"
                bind:value={passcode}
              />
            </label>
            <button type="submit">Unlock</button>
            {#if emailEnabled}<button type="button" class="signin-shortcut" onclick={focusHeaderSignIn}
                >Sign in with email</button
              >{/if}
            <button
              type="button"
              class="icon"
              aria-label="Dismiss unlock prompt"
              onclick={dismissUnlock}
            >
              <X size={16} />
            </button>
            {#if passcodeRejected}<span role="alert">Passcode not accepted. Try again.</span>{/if}
          </form>
        {/if}
      {:else if states[analysis]}<p class="status" role="status">{states[analysis]}</p>{/if}
      {#if mapped && !spoilersGated}
        <Atlas
          {chapter}
          {explorer}
          data={atlasData}
          scopeKey={atlasScopeKey}
          partial={remote ? false : analysis === 'partial'}
          select={(index) => choose(index, 'atlas')}
          onRequestDetail={remote ? handleRequestDetail : undefined}
          onStartExtraction={remote ? startExtraction : undefined}
          relationsLoading={peekActive ? peekBusy : relationsLoading}
          illustrations={illustrationsData ?? undefined}
          openSource={(target) => {
            const match = storylineMatchForTarget(target, book.chapters.length)
            if (match) void read(match.index, match)
          }}
        />
      {/if}
      <article>
        <div class="row">
          <span class="label">
            Chapter {String(chapter + 1).padStart(2, '0')}
          </span>{@render arrows('atlas')}
        </div>
        <div class="page">
          <div class="description">
            <h2>{section.title}</h2>
            {#if remote}
              {#if sourceError}<p role="alert">{sourceError}</p>
              {:else if parts}
                {@const preview =
                  (parts.before + parts.highlight + parts.after)
                    .trim()
                    .split(/\n\s*\n/)
                    .find((p) => p !== section.title) ?? parts.before}
                <p>{preview.slice(0, 250)}{preview.length > 250 ? '…' : ''}</p>
              {:else}<p role="status">Opening chapter…</p>{/if}
            {:else if 'text' in section}
              <p>
                {available
                  ? summaries[chapter]
                  : section.text.split('\n\n')[0].slice(0, 250) +
                    (section.text.split('\n\n')[0].length > 250 ? '…' : '')}
              </p>
            {/if}
            <button class="read" onclick={() => read(chapter)}>
              <BookOpen size={16} />Read chapter
            </button>
          </div>
          {#if selection.work === 0}<div class="art"><Ferry /></div>{/if}
        </div>
        {#if available}
          {#each [cast[selection.character], explorerThreadEntry] as focus}
            {#if focus}
              <p class="focus">
                <strong>{focus.name}</strong>
                {focus.notes[chapter]}
                <button
                  aria-label={'Clear ' + focus.name}
                  onclick={() => {
                    if ('color' in focus) explorer.selectThread(null)
                    else {
                      selection.character = -1
                      explorer.selectCharacter(null)
                    }
                  }}
                >
                  <X size={15} />
                </button>
              </p>
            {/if}
          {/each}
        {/if}
      </article>
    </div>
    </main>
  </div>
  <div
    id="panel3"
    role={mobile ? 'tabpanel' : 'complementary'}
    aria-label="Ask"
    hidden={mobile && tab !== 3}
    class="qa"
  >
    <h2><MessageCircle size={20} />Ask the book</h2>
    {#if remote && spoilersGated}
      <p class="status" role="status">Choose how much of this book to reveal to begin.</p>
    {:else if remote}
      {#if peekActive}
        <div class="ask-peek-note" role="status">
          <p>
            Ask still reads through chapter {remote.through}. It won't tell you about what you saw
            in the whole-book atlas. Change the limit if you want answers about it. Nothing changes
            on its own.
          </p>
          {#if !peekLimitOfferDismissed}
            <button disabled={limitBusy} onclick={() => void handleLimitChange(0)}>
              {limitBusy ? 'Updating…' : 'Let Savant read the whole book'}
            </button>
            <button
              class="quiet"
              onclick={() => {
                peekLimitOfferDismissed = true
              }}>Keep chapter {remote.through}</button
            >
          {/if}
        </div>
      {/if}
      <!-- Context is secondary to Ask (T9.30): the recap is a block only
           for a limited reader (or on request) and continuity appears only
           with findings. Ask keeps the column's height. -->
      {#key remote.session + ':' + remote.revision}
        <div class="ask-body">
          <Questions
            bind:this={questions}
            bind:passcode
            work={remote}
            askDisabled={!remoteAnalysisId}
            onPasscodeRequired={() => needUnlock()}
            onLimitChange={handleLimitChange}
            {limitBusy}
            {limitError}
            {chapter}
            {read}
            {explorer}
            resolveMentions={resolveAnswerMentions}
          />
        </div>
        <div class="context">
          <button
            class="context-action"
            aria-expanded={recapOpen}
            onclick={() => (recapOpen = !recapOpen)}
          >
            <History size={15} />
            {recapOpen ? 'Hide previously on' : 'Previously on…'}
          </button>
          {#if recapOpen}
            {@render recapBlock()}
          {/if}
          <ContinuityPanel
            findings={continuityFindings}
            error={continuityError}
            onRetry={loadContinuityRemote}
            onOpenPassage={openContinuityPassage}
          />
        </div>
      {/key}
    {:else}
      <div class="ask-body">
        <div class="history" bind:this={history} aria-live="polite">
          {#if messages.length === 0}
            <div class="welcome">
              <Orbit size={35} strokeWidth={1.35} />
              <h3>Explore the story</h3>
              <p>Find a passage about a character, place or moment in the book.</p>
              {#each prompts as prompt}
                <button class="prompt" onclick={() => ask(prompt)}>
                  {prompt}<ArrowUpRight size={16} />
                </button>
              {/each}
            </div>
          {/if}
          {#each messages as message}
            <p class="question">{message.question}</p>
            {#if message.match}
              {@const match = message.match}
              <blockquote>{match.paragraph}</blockquote>
              <button class="cite" onclick={() => read(match.index, match)}>
                Chapter {match.index + 1}<ArrowUpRight size={15} />
              </button>
            {:else}
              <p>
                {message.error ?? 'No matching passage found. Try a name or phrase from the text.'}
              </p>
            {/if}
          {/each}
        </div>
        <form
          onsubmit={(e) => {
            e.preventDefault()
            ask(draft)
          }}
        >
          <input
            aria-label="Ask a question"
            placeholder="Ask a question…"
            bind:this={input}
            bind:value={draft}
          />
          <button aria-label="Send question" disabled={!draft.trim()}>
            <ArrowUp size={19} />
          </button>
        </form>
        <small>Whole book · Offline passage search</small>
        {#if selection.work === 0}
          <div class="context">
            <button
              class="context-action"
              aria-expanded={recapOpen}
              onclick={() => (recapOpen = !recapOpen)}
            >
              <History size={15} />
              {recapOpen ? 'Hide previously on' : 'Previously on…'}
            </button>
            {#if recapOpen}
              {@render recapBlock()}
            {/if}
            <ContinuityPanel
              findings={continuityFindings}
              error={continuityError}
              onRetry={loadContinuityRemote}
              onOpenPassage={openContinuityPassage}
            />
          </div>
        {/if}
      </div>
    {/if}
  </div>
</div>
{:else if view === 'architecture'}
  <Architecture />
{:else if view === 'savant'}
  <Savant />
{:else if view === 'future'}
  <Future />
{:else}
  <Landing
    bundledTitle={books[0]?.title ?? null}
    onOpenWork={openShelfWork}
    onOpenBundled={() => void openBundled()}
  >
    {#snippet ownBook()}
      <OpenBook label="Open your own book" onopen={handleOpenedWork} />
    {/snippet}
  </Landing>
{/if}
<dialog bind:this={help} aria-label="Keyboard shortcuts">
  <div class="row">
    <h2>Keyboard shortcuts</h2>
    <button class="icon" aria-label="Close shortcuts" onclick={() => help.close()}><X /></button>
  </div>
  {#each shortcuts.list() as shortcut}<p class="row">
      {shortcut.description}<kbd>{shortcut.key}</kbd>
    </p>{/each}
</dialog>
{#if remote && openingFor === remote.id}
  <OpeningQuestion
    title={remote.title}
    chapters={remote.chapters}
    busy={openingBusy}
    error={openingError}
    onchoose={chooseOpening}
  />
{/if}
{#if remote && peekConfirmOpen && remote.through > 0 && !spoilersGated}
  <dialog
    class="peek-warning"
    aria-label="Show the whole-book atlas"
    bind:this={peekDialog}
    onclose={() => (peekConfirmOpen = false)}
  >
    <div class="row">
      <h2>Show the whole-book atlas?</h2>
      <button
        class="icon"
        aria-label="Dismiss warning"
        onclick={() => (peekConfirmOpen = false)}
      ><X size={18} /></button>
    </div>
    <p>You're reading through chapter {remote.through}. The full atlas covers the whole book and gives away the ending.</p>
    <p class="muted">
      Only the atlas will change. Ask and the recap still stop at chapter {remote.through} until you change the limit yourself.
    </p>
    <div class="actions">
      <button
        class="quiet"
        onclick={() => (peekConfirmOpen = false)}>Keep to chapter {remote.through}</button
      >
      <button class="confirm" onclick={confirmPeek}>Show everything</button>
    </div>
  </dialog>
{/if}
