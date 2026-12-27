<script lang="ts">
  import { onDestroy, onMount, type Snippet } from 'svelte'
  import { BookOpen, Library, Play } from '@lucide/svelte'
  import Voices from '../voices/Voices.svelte'
  import { analyticsEnabled } from '../posthog'
  import {
    OVERSIZE_TOKEN_ESTIMATE,
    estimateTokens,
    fetchPublicWorks,
    formatCount,
    formatTokensPercent,
    type PublicWork,
  } from '../ingest/client'

  let {
    onOpenWork,
    onOpenBundled,
    bundledTitle,
    ownBook,
  }: {
    /** Opens a shelf edition by id (the App's Book-ID flow). Rejecting shows the error here. */
    onOpenWork: (work: PublicWork) => Promise<void> | void
    /** Opens the bundled hand-authored demo book in the reader. */
    onOpenBundled: () => void
    /** Bundled demo title shown on its card, or null when no bundled book ships. */
    bundledTitle: string | null
    /** The host's Open book dialog trigger (upload / paste / Book ID), rendered in "Your own books". */
    ownBook?: Snippet
  } = $props()

  type ShelfStatus = 'loading' | 'ready' | 'error'
  let status = $state<ShelfStatus>('loading')
  let works = $state<PublicWork[]>([])
  let shelfError = $state('')
  let busyId = $state('')
  let openError = $state('')
  let generation = 0
  let controller: AbortController | undefined

  async function load(signal: AbortSignal) {
    const gen = ++generation
    status = 'loading'
    shelfError = ''
    try {
      const loaded = await fetchPublicWorks(signal)
      if (gen !== generation || signal.aborted) return
      works = loaded
      status = 'ready'
    } catch {
      if (gen !== generation || signal.aborted) return
      works = []
      status = 'error'
      shelfError = 'The library shelf could not be loaded. Check your connection and try again.'
    }
  }
  onMount(() => {
    controller = new AbortController()
    void load(controller.signal)
    return () => controller?.abort()
  })
  onDestroy(() => controller?.abort())

  function retry() {
    controller?.abort()
    controller = new AbortController()
    void load(controller.signal)
  }

  async function open(work: PublicWork) {
    if (busyId) return
    busyId = work.id
    openError = ''
    try {
      await onOpenWork(work)
    } catch (error) {
      openError = error instanceof Error ? error.message : 'This edition could not be opened.'
    } finally {
      busyId = ''
    }
  }

  /** Savant's own count when there is one, else an estimate from the byte size. */
  const tokensOf = (w: PublicWork) => w.measured_tokens ?? estimateTokens(w.size_bytes)

  // Hero showcase: the largest edition whose estimated tokens still fit
  // one 4M call with headroom (at/below the oversize threshold). An
  // edition beyond it stays an honest shelf card rather than headlining
  // a figure over 100% of the 4M context. Unmeasured figures are estimates. The
  // shelf only knows byte sizes, so every figure here assumes Latin-script
  // text with no digit-heavy sections; it does not parse any book. The open
  // response carries the script-aware estimate once a book is opened.
  const showcase = $derived(
    works
      .filter((w) => tokensOf(w) <= OVERSIZE_TOKEN_ESTIMATE)
      .reduce<PublicWork | null>(
        (max, w) => (max === null || w.size_bytes > max.size_bytes ? w : max),
        null,
      ),
  )
  /** Compact estimated token count for the hero stat strip (~1.4M, ~58k, or the count). */
  function compactTokens(tokens: number): string {
    if (tokens >= 1_000_000) {
      const millions = tokens / 1_000_000
      return `${Number.isInteger(millions) ? millions.toFixed(0) : millions.toFixed(1)}M`
    }
    if (tokens >= 10_000) return `${Math.round(tokens / 1000)}k`
    return formatCount(tokens)
  }

  const features = [
    {
      title: 'Immediate questions',
      body: 'Ask against the whole permitted work straight away. Answers stream in, each citing the exact passage it rests on.',
    },
    {
      title: 'Limits you choose',
      body: 'Choose how far Savant reads and what the atlas and recap draw from. A limit bounds the text it is sent; the model may still know a famous book.',
    },
    {
      title: 'Storyline and story threads',
      body: 'Follow a character across the work. Being mentioned is not drawn as being there: lanes track presence in scenes.',
    },
    {
      title: 'Relationships over time',
      body: 'Scrub the slider and watch who connects to whom change as the story moves, where scene extraction has run.',
    },
    {
      title: 'Previously-on recap',
      body: 'A recap at your stopping point, with an evidence button on each statement that jumps to its passage.',
    },
    {
      title: 'Chronology, continuity, export — and drawn scenes',
      body: 'Compare the order things happened with the order they are told, check tentative continuity hypotheses, export the relationship graph, and see the scene Savant drew for each chapter beside portraits of the main characters.',
    },
  ]
</script>

<main class="landing" aria-label="Sagabreaker">
  <a class="skip" href="#library">Skip to the library</a>
  <div class="landing-inner">
    <nav class="landing-nav" aria-label="Sections">
      <a href="#savant">Savant</a>
      <a href="#how-it-works">How it works</a>
      <a href="#library">Library</a>
      <a href="/architecture">Architecture</a>
      <a href="/savant">Savant in numbers</a>
      <a href="/future">What comes next</a>
    </nav>
    <section class="hero" aria-labelledby="landing-title">
      <div class="hero-copy">
        <p class="eyebrow">A reader&rsquo;s atlas for long stories</p>
        <h1 id="landing-title">Ask a whole novel anything.</h1>
        <p class="lede">
          Sagabreaker sends Savant the whole book you are allowed to read, up to four million
          tokens, with every question. Answers cite the exact verified passages
          behind them, and a through-your-chapter limit keeps anything you have not reached yet
          out of the answer.
        </p>
        <div class="hero-actions">
          <a class="cta primary" href="#library"><Library size={18} />Browse the library</a>
          <a class="cta secondary" href="#demo"><Play size={18} />Watch the 2-minute demo</a>
        </div>
        <ul class="stat-strip" aria-label="Sagabreaker in numbers">
          {#if status === 'ready'}
            <li>
              <strong>{works.length} {works.length === 1 ? 'public edition' : 'public editions'}</strong>
              <span>on the shelf</span>
            </li>
            {#if showcase}
              <li>
                <strong>{showcase.title} &asymp; {compactTokens(tokensOf(showcase))} tokens ({showcase.measured_tokens
                  ? 'measured'
                  : 'est.'})</strong>
                <span>{formatTokensPercent(tokensOf(showcase))} of the 4M context{showcase.measured_tokens
                  ? ''
                  : ' (estimate)'}</span>
              </li>
            {/if}
          {:else}
            <li><strong>Up to 4M tokens</strong><span>read on every call</span></li>
          {/if}
          <li><strong>Verified passages</strong><span>every answer cites its evidence</span></li>
          <li><strong>Stored atlases</strong><span>browse at zero inference</span></li>
        </ul>
      </div>
      <figure class="hero-figure">
        <img
          src="/posters/demo-mahabharata.png"
          alt="An answer about the Mahabharata, with its verified quote highlighted in chapter 100"
        />
        <figcaption>
          A question answered from the whole work, jumped to its verified passage: a still
          from the demo film below.
        </figcaption>
      </figure>
    </section>

    <Voices limit={3} more />

    <section class="savant" id="savant" aria-labelledby="savant-title">
      <div class="savant-panel">
        <div class="savant-copy">
          <h2 id="savant-title">Savant reads the whole permitted text, in one call</h2>
          <p class="section-lede">
            SubQ Savant (<code>subq-savant-1.4</code>) powers Ask through a stateless Responses
            API call: no conversation and no previous-response ID is sent. The 4M-token window
            includes output and reasoning, and Sagabreaker reserves space for both. It
            never clips the permitted text to make it fit. Questions about a longer text are
            answered from up to four parts, split at chapter breaks, and the answer says so.
          </p>
          {#if status === 'ready' && showcase}
            <p class="savant-proof">
              On the shelf now:
              <strong>{showcase.title} &asymp; {compactTokens(tokensOf(showcase))} tokens ({showcase.measured_tokens
                  ? 'measured'
                  : 'est.'})</strong>
              <span>{formatTokensPercent(tokensOf(showcase))} of the 4M context{showcase.measured_tokens
                  ? ''
                  : ' (estimate)'}</span>
              It is a whole book in a single call.
            </p>
          {/if}
        </div>
        <ul class="savant-points">
          <li>
            <h3>One call, whole prefix</h3>
            <p>
              Each question carries the entire permitted text, not fragments picked in advance.
              That is what the 4M context is for: a long novel can be sent whole, up to that
              window.
            </p>
          </li>
          <li>
            <h3>Checked quotes, or no link</h3>
            <p>
              Every quote Savant returns is matched exactly against the source inside your
              limit. Only an exact match becomes a clickable citation; a pending quote shows
              as checking, and ambiguous or rejected quotes stay labelled unverified.
            </p>
          </li>
          <li>
            <h3>Your limit is the boundary</h3>
            <p>
              For a question, only the permitted prefix is sent: through your chapter, or
              the whole book if you choose. Nothing beyond that boundary can be quoted into the
              answer.
            </p>
          </li>
        </ul>
      </div>
    </section>

    <section class="how" id="how-it-works" aria-labelledby="how-title">
      <h2 id="how-title">How it works</h2>
      <ol class="steps">
        <li>
          <h3><span class="step-number" aria-hidden="true">1</span>Pick a book</h3>
          <p>
            Choose from the public shelf, open the bundled demo, or upload a text or EPUB file. A
            token estimate shows the size against Savant&rsquo;s 4M context before anything is
            imported.
          </p>
        </li>
        <li>
          <h3><span class="step-number" aria-hidden="true">2</span>Ask immediately</h3>
          <p>
            There is no extraction wait before you can ask. Savant reads the permitted text
            on every call. Public books are free to read and ask, no sign-up needed; sign-in
            syncs your library across devices.
          </p>
        </li>
        <li>
          <h3><span class="step-number" aria-hidden="true">3</span>Follow the thread</h3>
          <p>
            Follow characters and story threads down to the exact passage. The Previously-on
            recap stops at your chapter. Savant may still know a famous book, so a limit is a
            boundary on what it reads, not a promise.
          </p>
        </li>
      </ol>
    </section>

    <section class="demo" id="demo" aria-labelledby="demo-title">
      <h2 id="demo-title">See it on the live site</h2>
      <p class="section-lede">
        The whole Mahabharata in one call: a question answered with checked quotes, and its story
        atlas. Then a murder mystery, with Savant stopped at chapter 3.
      </p>
      <figure class="film">
        <!-- The sound is a song, with no speech; the captions are part of the picture. -->
        <!-- svelte-ignore a11y_media_has_caption -->
        <video
          controls
          playsinline
          preload="metadata"
          poster="/posters/demo-mahabharata.png"
          src="/demo-mahabharata.mp4"
        >
          Your browser could not play the film. The poster frame above is from the same recorded
          take: a verified citation opened at its passage.
        </video>
        <figcaption>
          Recorded on the live site, two minutes, with music. Waits for Savant are cut, and the real
          time is shown.
        </figcaption>
      </figure>
    </section>

    <section class="library" id="library" aria-labelledby="library-title">
      <h2 id="library-title">The library shelf</h2>
      <p class="section-lede">
        Public editions anyone can open, read and ask, with no sign-up needed. Browsing a stored
        atlas costs no inference.
      </p>
      <div class="cards">
        {#if bundledTitle}
          <article class="card demo-card">
            <p class="card-label">Bundled demo, hand-authored atlas</p>
            <h3>{bundledTitle}</h3>
            <p class="card-meta">Opens instantly, no account needed. A hand-authored demo, not an extraction.</p>
            <button class="open-btn" onclick={onOpenBundled}>
              <BookOpen size={17} />Open the bundled demo
            </button>
          </article>
        {/if}
        {#if status === 'loading'}
          <p class="shelf-state" role="status">Loading the shelf&hellip;</p>
        {:else if status === 'error'}
          <div class="shelf-state">
            <p role="alert">{shelfError}</p>
            <button class="open-btn" onclick={retry}>Try again</button>
          </div>
        {:else if works.length === 0}
          <p class="shelf-state">
            No public editions on the shelf right now. The bundled demo above and your own books
            below are still open to you.
          </p>
        {:else}
          {#each works as work (work.id)}
            <article class="card">
              <h3>{work.title}</h3>
              <p class="card-meta">
                {work.chapter_count}
                {work.chapter_count === 1 ? 'chapter' : 'chapters'} &middot; {formatCount(
                  work.size_bytes,
                )} bytes &middot; {work.measured_tokens ? '' : 'est. ~'}{formatCount(
                  tokensOf(work),
                )} tokens ({formatTokensPercent(tokensOf(work))} of 4M{work.measured_tokens
                  ? ', measured'
                  : ', estimate'}){#if tokensOf(work) > OVERSIZE_TOKEN_ESTIMATE}
                  &middot; larger than a single 4M call, so it is read in parts{/if}
              </p>
              <button
                class="open-btn"
                disabled={busyId !== ''}
                aria-label={`Open ${work.title}`}
                onclick={() => void open(work)}
              >
                <BookOpen size={17} />{busyId === work.id ? 'Opening…' : 'Open'}
              </button>
            </article>
          {/each}
        {/if}
      </div>
      {#if openError}<p class="open-error" role="alert">{openError}</p>{/if}
    </section>

    <section class="own" aria-labelledby="own-title">
      <h2 id="own-title">Your own books</h2>
      <p class="section-lede">
        Upload a UTF-8 text or EPUB file up to 50&nbsp;MB, paste the text, or reopen a book by its
        ID. You&rsquo;ll see the token estimate, the size against Savant&rsquo;s 4M context,
        before anything is imported.
      </p>
      {#if ownBook}{@render ownBook()}{/if}
    </section>

    <section class="features" aria-labelledby="features-title">
      <h2 id="features-title">What you can do once a book is open</h2>
      <p class="section-lede">
        A few views grow out of the stored atlas as extraction runs. Where a stage hasn&rsquo;t run
        for an edition yet, the reader says so instead of inventing detail. Continuity
        findings are hypotheses to check, not verdicts.
      </p>
      <ul class="feature-grid">
        {#each features as feature}
          <li>
            <h3>{feature.title}</h3>
            <p>{feature.body}</p>
          </li>
        {/each}
      </ul>
    </section>

    <footer class="landing-footer">
      <p>
        Built with SubQ Savant (<code>subq-savant-1.4</code>), on Keel for caching and Chaaya for
        the interface. <a href="https://github.com/nrynss/sagabreaker">Source on GitHub</a> &middot;
        <a href="/architecture">Architecture</a> &middot;
        <a href="/savant">Savant in numbers</a> &middot;
        <a href="/future">What comes next</a>
      </p>
      <p>
        Stored atlases browse free, and public books are free to ask. Sign-in syncs your library
        across devices; a passcode unlock may still appear for private books you don&rsquo;t own.
      </p>
      {#if analyticsEnabled}
        <p>
          We use PostHog to count visits, which features are used and errors. It keeps a random id
          in your browser. It is not sent your email address, or the text of your books, questions
          or answers. To opt out, turn on Global Privacy Control or Do Not Track in your browser.
        </p>
      {/if}
    </footer>
  </div>
</main>

<style>
  .landing {
    flex: 1;
    min-height: 0;
    overflow-y: auto;
    background: var(--ground);
    color: var(--text);
  }
  .landing-inner {
    display: flex;
    flex-direction: column;
    max-width: 1120px;
    margin: 0 auto;
    padding: clamp(20px, 4vw, 56px) clamp(16px, 4vw, 48px) 40px;
  }
  .skip {
    position: absolute;
    left: -9999px;
    top: 8px;
    z-index: 5;
    background: var(--accent);
    color: var(--ground);
    padding: 10px 14px;
    border-radius: 8px;
    font-weight: 600;
  }
  .skip:focus-visible {
    left: 12px;
  }
  section {
    scroll-margin-top: 76px;
    padding: clamp(28px, 4vw, 52px) 0;
  }
  .landing-nav {
    display: flex;
    flex-wrap: wrap;
    gap: 4px 22px;
    font-size: 14px;
  }
  .landing-nav a {
    color: var(--accent);
    font-weight: 600;
    text-decoration: none;
    padding: 8px 0;
  }
  .landing-nav a:hover {
    text-decoration: underline;
  }
  section + section {
    border-top: 1px solid var(--line);
  }
  .savant {
    border-top: 1px solid var(--line);
  }
  .hero {
    display: grid;
    grid-template-columns: minmax(0, 1.12fr) minmax(0, 0.88fr);
    gap: clamp(24px, 4vw, 56px);
    align-items: center;
    padding-top: clamp(8px, 2vw, 24px);
  }
  .eyebrow {
    font:
      650 12px/1.5 'DM Sans Variable',
      sans-serif;
    letter-spacing: 0.14em;
    text-transform: uppercase;
    color: var(--accent);
    margin: 0 0 14px;
  }
  .hero h1 {
    font:
      550 clamp(40px, 6vw, 72px) / 1.04 var(--serif);
    letter-spacing: -0.035em;
    text-wrap: balance;
  }
  .lede {
    font-size: clamp(16px, 1.6vw, 19px);
    line-height: 1.65;
    color: var(--dim);
    max-width: 58ch;
    margin: 18px 0 26px;
  }
  .hero-actions {
    display: flex;
    flex-wrap: wrap;
    gap: 12px;
  }
  .cta {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    gap: 8px;
    min-height: 48px;
    padding: 12px 20px;
    border-radius: 9px;
    font-weight: 600;
    font-size: 15px;
    text-decoration: none;
  }
  .cta.primary {
    background: var(--accent);
    color: var(--ground);
  }
  .cta.primary:hover {
    filter: brightness(1.1);
  }
  .cta.secondary {
    border: 1px solid var(--line);
    color: var(--text);
    background: var(--surface);
  }
  .cta.secondary:hover {
    background: var(--sunken);
  }
  .stat-strip {
    list-style: none;
    display: flex;
    flex-wrap: wrap;
    gap: 10px 28px;
    margin: 30px 0 0;
    padding: 18px 0 0;
    border-top: 1px solid var(--line);
  }
  .stat-strip li {
    display: flex;
    flex-direction: column;
    gap: 1px;
    min-width: 0;
  }
  .stat-strip strong {
    font:
      600 15px/1.35 var(--serif);
    letter-spacing: -0.01em;
  }
  .stat-strip span {
    font-size: 13px;
    color: var(--dim);
  }
  .hero-figure {
    margin: 0;
  }
  .hero-figure img,
  .film video {
    display: block;
    width: 100%;
    border: 1px solid var(--line);
    border-radius: 12px;
    background: var(--sunken);
  }
  .hero-figure img {
    aspect-ratio: 16 / 9;
    object-fit: cover;
  }
  .hero-figure figcaption,
  .film figcaption {
    font-size: 13px;
    line-height: 1.55;
    color: var(--dim);
    margin-top: 10px;
  }
  h2 {
    font:
      550 clamp(26px, 3vw, 36px) / 1.2 var(--serif);
    letter-spacing: -0.03em;
    margin-bottom: 10px;
  }
  .section-lede {
    font-size: 16px;
    line-height: 1.65;
    color: var(--dim);
    max-width: 68ch;
    margin: 0 0 24px;
  }
  .savant-panel {
    background: var(--accent-soft);
    border: 1px solid var(--line);
    border-radius: 16px;
    padding: clamp(22px, 3.5vw, 40px);
    display: grid;
    grid-template-columns: minmax(0, 0.9fr) minmax(0, 1.1fr);
    gap: clamp(20px, 3vw, 44px);
  }
  .savant-copy .section-lede {
    color: var(--text);
    margin-bottom: 0;
  }
  .savant-proof {
    font-size: 15px;
    line-height: 1.6;
    margin: 20px 0 0;
    padding-top: 16px;
    border-top: 1px solid var(--line);
  }
  .savant-proof strong {
    font-family: var(--serif);
  }
  .savant-proof span {
    color: var(--text);
  }
  .savant-points {
    list-style: none;
    margin: 0;
    padding: 0;
    display: flex;
    flex-direction: column;
    gap: 18px;
  }
  .savant-points li + li {
    border-top: 1px solid var(--line);
    padding-top: 16px;
  }
  .savant-points h3 {
    font:
      550 20px/1.3 var(--serif);
    letter-spacing: -0.015em;
    margin-bottom: 6px;
  }
  .savant-points p {
    font-size: 15px;
    line-height: 1.65;
    margin: 0;
  }
  .steps {
    list-style: none;
    display: grid;
    grid-template-columns: repeat(3, minmax(0, 1fr));
    gap: clamp(18px, 3vw, 36px);
    margin: 8px 0 0;
    padding: 0;
  }
  .steps h3 {
    display: flex;
    align-items: baseline;
    gap: 10px;
    font-size: 20px;
    margin-bottom: 8px;
  }
  .step-number {
    font:
      600 26px/1 var(--serif);
    color: var(--accent);
  }
  .steps p,
  .feature-grid p {
    font-size: 15px;
    line-height: 1.65;
    color: var(--dim);
    margin: 0;
  }
  .film {
    margin: 0;
    max-width: 880px;
  }
  .cards {
    display: grid;
    /* At 200% zoom a phone is ~195 CSS px: a fixed 250px track would
       clip the cards sideways (1.4.10). */
    grid-template-columns: repeat(auto-fill, minmax(min(250px, 100%), 1fr));
    gap: 16px;
  }
  .card {
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: 8px;
    border: 1px solid var(--line);
    border-radius: 12px;
    background: var(--surface);
    padding: 18px;
    min-width: 0;
  }
  .card:hover {
    background: var(--sunken);
  }
  .card h3 {
    font-size: 19px;
    overflow-wrap: anywhere;
  }
  .card-label {
    font:
      650 11px/1.5 'DM Sans Variable',
      sans-serif;
    letter-spacing: 0.12em;
    text-transform: uppercase;
    color: var(--accent);
    margin: 0;
  }
  .demo-card {
    border-color: var(--accent);
  }
  .card-meta {
    font-size: 14px;
    line-height: 1.55;
    color: var(--dim);
    margin: 0;
    overflow-wrap: anywhere;
  }
  .open-btn {
    margin-top: auto;
    min-height: 44px;
    background: var(--accent);
    color: var(--ground);
    font-weight: 600;
    font-size: 14px;
    padding: 10px 16px;
    border-radius: 8px;
  }
  .open-btn:hover:enabled {
    filter: brightness(1.1);
  }
  .open-btn:disabled {
    opacity: 0.4;
  }
  .shelf-state {
    grid-column: 1 / -1;
    font-size: 15px;
    line-height: 1.6;
    color: var(--dim);
    border: 1px solid var(--line);
    border-radius: 12px;
    background: var(--surface);
    padding: 18px;
    margin: 0;
  }
  .shelf-state p {
    margin: 0 0 12px;
  }
  .open-error {
    color: var(--accent);
    font-size: 14px;
    margin: 14px 0 0;
  }
  .own :global(.open) {
    border: 1px solid var(--line);
    border-radius: 9px;
    background: var(--surface);
    padding: 12px 18px;
    min-height: 48px;
  }
  .own :global(.open:hover) {
    background: var(--sunken);
  }
  .feature-grid {
    list-style: none;
    display: grid;
    grid-template-columns: repeat(2, minmax(0, 1fr));
    gap: 26px clamp(20px, 4vw, 48px);
    margin: 0;
    padding: 0;
  }
  .feature-grid h3 {
    font-size: 18px;
    margin-bottom: 6px;
  }
  .landing-footer {
    border-top: 1px solid var(--line);
    padding-top: 24px;
    display: flex;
    flex-direction: column;
    gap: 8px;
  }
  .landing-footer p {
    font-size: 14px;
    line-height: 1.65;
    color: var(--dim);
    margin: 0;
    max-width: 72ch;
  }
  .landing-footer a {
    color: var(--accent);
    font-weight: 600;
  }
  @media (prefers-reduced-motion: no-preference) {
    .landing {
      scroll-behavior: smooth;
    }
  }
  @media (max-width: 860px) {
    .hero {
      grid-template-columns: 1fr;
    }
    .steps {
      grid-template-columns: 1fr;
    }
    .feature-grid {
      grid-template-columns: 1fr;
    }
    .savant-panel {
      grid-template-columns: 1fr;
    }
    /* Mobile reading order: hero, then Savant, then the shelf people came for, then how, then the film. */
    .hero {
      order: 1;
    }
    .savant {
      order: 2;
    }
    .library {
      order: 3;
    }
    .how {
      order: 4;
    }
    .demo {
      order: 5;
    }
    .own {
      order: 6;
    }
    .features {
      order: 7;
    }
    .landing-footer {
      order: 8;
    }
  }
  /* 200% zoom on a phone (≤240 CSS px): long words and CTA labels must
     wrap instead of forcing the landing scroll container sideways. */
  @media (max-width: 240px) {
    .landing-inner {
      padding-inline: 12px;
    }
    .hero h1,
    h2,
    .section-lede,
    .steps h3,
    .savant-points h3,
    .savant-points p,
    .card h3,
    .card-meta {
      overflow-wrap: anywhere;
    }
    .cta {
      padding-inline: 12px;
    }
  }
</style>
