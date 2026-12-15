<script lang="ts">
  import { onMount } from 'svelte'
  import { Library } from '@lucide/svelte'
  import SystemDiagram from './SystemDiagram.svelte'
  import WindowDiagram from './WindowDiagram.svelte'
  import QuestionDiagram from './QuestionDiagram.svelte'
  import AtlasDiagram from './AtlasDiagram.svelte'
  import PartsDiagram from './PartsDiagram.svelte'
  import SafetyDiagram from './SafetyDiagram.svelte'

  // The page is a public address of its own, so the tab says where it is.
  onMount(() => {
    const previous = document.title
    document.title = 'Sagabreaker · Architecture'
    return () => {
      document.title = previous
    }
  })

  const sections = [
    { id: 'system', title: 'The whole system' },
    { id: 'window', title: 'One call, not fragments' },
    { id: 'question', title: 'A verified quote' },
    { id: 'atlas', title: 'Building the atlas' },
    { id: 'parts', title: 'Works beyond one call' },
    { id: 'safety', title: 'Spoilers and cost' },
  ]
</script>

<!--
  THESIS: Savant reads the whole permitted book in one call and our code
  checks every word it returns; the page proves that with six drawings
  instead of adjectives, and refuses the "how it works" card grid.
  OWN-WORLD: the incumbent reader's world — warm paper ground, rust accent
  for Savant, DM Sans labels over Source Serif headings, thin rules, no
  new chrome; a double-ruled accent block means the model, a plain block
  means our code.
  STORY: a visitor sees one book going out whole, then follows a question,
  the atlas, a long work and the money to the checked quote at the end;
  they leave knowing what Savant does and what we do.
  FIRST VIEWPORT: the claim as the headline, one paragraph, one action to
  the library, and the two-key legend that teaches the drawings.
  FORM: one claim per section, prose beside a phone-width drawing.
  FINISH: unreviewed and undocumented is unfinished; this build ends with
  the finish review, the verdict, and DESIGN.md.
-->

<main class="architecture" aria-label="How Sagabreaker is built">
  <a class="skip" href="#system-title">Skip to the diagrams</a>
  <div class="inner">
    <!-- A div, not a header: the app chrome's global `header` rule would
         lay this out as a 72px flex row. -->
    <div class="head">
      <h1>The whole book goes to Savant. Every quote comes back checked.</h1>
      <p class="lede">
        Sagabreaker is a reader with an atlas beside it. It sends SubQ Savant the entire text you
        are allowed to read, up to four million tokens, in a single call, then matches
        every quote Savant returns against the book before that quote can link to a passage. For a
        book too long for one call, questions are answered in parts, each checked the same way. Six drawings
        show how it is built.
      </p>
      <div class="actions">
        <a class="cta primary" href="/"><Library size={18} />Browse the library</a>
        <a class="cta secondary" href="#system-title">Read the drawings</a>
      </div>
      <div class="legend">
        <p class="key">
          <svg width="28" height="20" viewBox="0 0 28 20" aria-hidden="true">
            <rect
              x="1"
              y="1"
              width="26"
              height="18"
              rx="4"
              style="fill: var(--accent-soft); stroke: var(--accent); stroke-width: 2"
            />
            <rect
              x="5"
              y="5"
              width="18"
              height="10"
              rx="2"
              style="fill: none; stroke: var(--accent); stroke-width: 1"
            />
          </svg>
          <span>
            <strong>SubQ Savant</strong> is the model. It reads the text you allowed and writes
            the answer, the overview or the combination of parts.
          </span>
        </p>
        <p class="key">
          <svg width="28" height="20" viewBox="0 0 28 20" aria-hidden="true">
            <rect
              x="1"
              y="1"
              width="26"
              height="18"
              rx="4"
              style="fill: var(--surface); stroke: var(--line)"
            />
          </svg>
          <span>
            <strong>Sagabreaker</strong> is our code. It applies your limit, checks every quote
            against the book, stores the results and reserves the cost.
          </span>
        </p>
      </div>
      <nav class="toc" aria-label="Diagrams">
        {#each sections as section}
          <a href={`#${section.id}`}>{section.title}</a>
        {/each}
      </nav>
    </div>

    <section id="system" aria-labelledby="system-title">
      <div class="prose">
        <h2 id="system-title">One service, one model, one database</h2>
        <p>
          A single Go binary serves the reader in your browser and the API behind it. It keeps
          works, chapters, the atlas, quotes and charges in SQLite, keeps the original text you
          opened in private storage, and calls Savant over SubQ&rsquo;s Responses API. Nothing else
          sits in the path.
        </p>
      </div>
      <SystemDiagram />
    </section>

    <section id="window" aria-labelledby="window-title">
      <div class="prose">
        <h2 id="window-title">A whole book in one call, not fragments</h2>
        <p>
          The usual way is to cut a book into chunks and retrieve a few before the model sees
          anything. Sagabreaker sends the permitted text whole. The Mahabharata, all 2,108 chapters of
          it, goes out as about 3.63 million tokens, 91% of Savant&rsquo;s window. Asked on the live
          site how Bhishma won the choice of his own death and when he died, Savant answered in 126
          seconds with exact quotes from chapters 100, 1,019 and 1,476. The King James Bible takes
          30% of the window and was answered in 31 seconds. The window also has to hold the answer and
          Savant&rsquo;s reasoning, so the app reserves room for both and never clips the book to
          make it fit.
        </p>
      </div>
      <WindowDiagram />
    </section>

    <section id="question" aria-labelledby="question-title">
      <div class="prose">
        <h2 id="question-title">From a question to a verified quote</h2>
        <p>
          Your limit is applied before anything is sent, so the text Savant reads is exactly the
          text you allowed. One call goes out with that text and your question. Every quote in the
          reply is then matched against the book inside your limit: only an exact match becomes a
          link, and even the short answer has to be found inside the passage it cites. If the text
          cannot support an answer, the reader says so.
        </p>
      </div>
      <QuestionDiagram />
    </section>

    <section id="atlas" aria-labelledby="atlas-title">
      <div class="prose">
        <h2 id="atlas-title">The atlas fills in behind you</h2>
        <p>
          You never wait for the atlas before you can ask. Extraction runs as a background job:
          Savant returns the cast, beats and threads of the permitted text, our code checks every
          quote in them, and only then is anything saved. Scenes, beats and continuity follow as
          later stages, and each one reports whether it has run. Reading a saved atlas calls nobody.
        </p>
        <p>
          A book as long as the Mahabharata gets a shorter request. Savant lists its people and
          events, and our code finds the first sentence that names each person. Savant returned 10
          characters, 32 events and 9 threads; the 10 characters, 28 events and 8 threads that
          passed our checks were kept. That atlas was built once, and every reader who opens the
          whole book shares it.
        </p>
      </div>
      <AtlasDiagram />
    </section>

    <section id="parts" aria-labelledby="parts-title">
      <div class="prose">
        <h2 id="parts-title">When a book is too long for one call</h2>
        <p>
          When a text does not fit one call, a question is asked of two to four parts, cut at
          volume or chapter breaks. Each part is read in its own call, and its quotes are checked against that part
          alone. The cost of every part and of the last call is reserved before the first goes out.
          One last call then works on the checked results, never on the book, and our
          code applies its choices, so every quote in the answer is one already checked. Finished
          parts are kept, so a retry re-reads only what failed. A book this long gets no atlas yet. The
          Mahabharata does not need this: it still fits in one call.
        </p>
      </div>
      <PartsDiagram />
    </section>

    <section id="safety" aria-labelledby="safety-title">
      <div class="prose">
        <h2 id="safety-title">What is never sent, and what a call costs</h2>
        <p>
          Savant is only ever sent the book text inside the scope you chose, and every call is
          stateless: there is no conversation to continue and nothing from a wider scope. Before a
          call goes out its cost is reserved at an upper bound; afterwards it is settled from what
          Savant actually used. What SubQ keeps afterwards is governed by its own data-retention
          policy.
        </p>
        <p>
          Our Savant account takes five million input tokens at a time, so two calls the size of the
          Mahabharata cannot run together. The second waits for the first, and atlas building gives
          way to a reader&rsquo;s question.
        </p>
      </div>
      <SafetyDiagram />
    </section>

    <footer class="foot">
      <p>
        <a href="/">Back to the library</a> &middot; Built with SubQ Savant, on Keel and Chaaya.
        <a href="https://github.com/nrynss/sagabreaker">Source on GitHub</a>
      </p>
    </footer>
  </div>
</main>

<style>
  .architecture {
    flex: 1;
    min-height: 0;
    overflow-y: auto;
    background: var(--ground);
    color: var(--text);
  }
  .inner {
    display: flex;
    flex-direction: column;
    max-width: 1080px;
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
  .head {
    padding: clamp(8px, 2vw, 24px) 0 clamp(24px, 3vw, 40px);
  }
  h1 {
    font:
      550 clamp(36px, 5.4vw, 64px) / 1.06 var(--serif);
    letter-spacing: -0.035em;
    text-wrap: balance;
    max-width: 18ch;
  }
  .lede {
    font-size: clamp(16px, 1.6vw, 19px);
    line-height: 1.65;
    color: var(--dim);
    max-width: 62ch;
    margin: 18px 0 26px;
  }
  .actions {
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
  .legend {
    display: grid;
    grid-template-columns: repeat(2, minmax(0, 1fr));
    gap: 14px clamp(20px, 4vw, 48px);
    margin: 30px 0 0;
    padding: 18px 0 0;
    border-top: 1px solid var(--line);
  }
  .key {
    display: flex;
    align-items: flex-start;
    gap: 12px;
    margin: 0;
    font-size: 14px;
    line-height: 1.6;
    color: var(--dim);
  }
  .key svg {
    flex: none;
    margin-top: 2px;
  }
  .key strong {
    color: var(--text);
    font-family: var(--serif);
    font-weight: 600;
  }
  .toc {
    display: flex;
    flex-wrap: wrap;
    gap: 8px 20px;
    margin-top: 22px;
    font-size: 14px;
  }
  .toc a {
    color: var(--accent);
    font-weight: 600;
    text-decoration: none;
    padding: 6px 0;
  }
  .toc a:hover {
    text-decoration: underline;
  }
  section {
    scroll-margin-top: 76px;
    padding: clamp(28px, 4vw, 52px) 0;
    border-top: 1px solid var(--line);
    display: grid;
    grid-template-columns: minmax(0, 0.82fr) minmax(0, 1.18fr);
    gap: clamp(20px, 3vw, 48px);
    align-items: start;
  }
  h2 {
    font:
      550 clamp(26px, 3vw, 36px) / 1.2 var(--serif);
    letter-spacing: -0.03em;
    margin-bottom: 12px;
    text-wrap: balance;
  }
  .prose p {
    font-size: 16px;
    line-height: 1.65;
    color: var(--dim);
    max-width: 60ch;
    margin: 0;
  }
  .prose p + p {
    margin-top: 14px;
  }
  .foot {
    border-top: 1px solid var(--line);
    padding-top: 24px;
  }
  .foot p {
    font-size: 14px;
    line-height: 1.65;
    color: var(--dim);
    margin: 0;
    max-width: 72ch;
  }
  .foot a {
    color: var(--accent);
    font-weight: 600;
  }
  @media (prefers-reduced-motion: no-preference) {
    .architecture {
      scroll-behavior: smooth;
    }
  }
  @media (max-width: 900px) {
    section {
      grid-template-columns: 1fr;
    }
    .legend {
      grid-template-columns: 1fr;
    }
  }
  @media (max-width: 240px) {
    .inner {
      padding-inline: 12px;
    }
    h1,
    h2,
    .lede,
    .prose p,
    .key {
      overflow-wrap: anywhere;
    }
    .cta {
      padding-inline: 12px;
    }
  }

  /* The drawings. Their inner styles live here because every diagram is
     shown by this page; the class names are the grammar the legend
     teaches: a double-ruled accent block is Savant, a plain block is our
     code, a dashed block is something refused or not read. */
  :global(.diagram) {
    margin: 0;
    min-width: 0;
  }
  :global(.diagram svg) {
    display: block;
    width: 100%;
    height: auto;
    max-width: 560px;
    margin: 0 auto;
  }
  :global(.diagram figcaption) {
    font-size: 13px;
    line-height: 1.55;
    color: var(--dim);
    margin-top: 12px;
    max-width: 560px;
    margin-inline: auto;
  }
  :global(.diagram figcaption strong) {
    color: var(--text);
    font-family: var(--serif);
    font-weight: 600;
  }
  :global(.diagram text) {
    font:
      400 13px/1.2 'DM Sans Variable',
      sans-serif;
    fill: var(--text);
  }
  :global(.diagram .t-strong) {
    font-weight: 650;
    font-size: 15px;
  }
  :global(.diagram .t-big) {
    font-weight: 650;
    font-size: 17px;
  }
  :global(.diagram .t-small) {
    font-size: 12px;
  }
  :global(.diagram .t-dim) {
    fill: var(--dim);
  }
  :global(.diagram .t-mid) {
    text-anchor: middle;
  }
  :global(.diagram .box) {
    fill: var(--surface);
    stroke: var(--line);
  }
  :global(.diagram .box-savant) {
    fill: var(--accent-soft);
    stroke: var(--accent);
    stroke-width: 2;
  }
  :global(.diagram .box-savant-inner) {
    fill: none;
    stroke: var(--accent);
    stroke-width: 1;
  }
  :global(.diagram .box-yes) {
    fill: var(--accent-soft);
    stroke: var(--accent);
  }
  :global(.diagram .box-dashed) {
    fill: var(--surface);
    stroke: var(--dim);
    stroke-dasharray: 4 3;
  }
  :global(.diagram .badge) {
    fill: var(--sunken);
    stroke: var(--line);
  }
  :global(.diagram .rule) {
    stroke: var(--line);
  }
  :global(.diagram .tick) {
    stroke: var(--dim);
    stroke-width: 1;
  }
  :global(.diagram .arrow) {
    stroke: var(--dim);
    stroke-width: 1.5;
    fill: none;
  }
  :global(.diagram .arrow-dashed) {
    stroke-dasharray: 4 3;
  }
  :global(.diagram .fill-dim) {
    fill: var(--dim);
  }
  :global(.diagram .glyph) {
    stroke: var(--text);
    stroke-width: 1.7;
    fill: none;
    stroke-linecap: round;
    stroke-linejoin: round;
  }
  :global(.diagram .glyph-no) {
    stroke: var(--accent);
  }
</style>
