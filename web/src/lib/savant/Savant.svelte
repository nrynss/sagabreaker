<script lang="ts">
  import { onMount } from 'svelte'
  import { Library } from '@lucide/svelte'
  import { books, byDay, stages, takenAt, totals } from './data'

  onMount(() => {
    const previous = document.title
    document.title = 'Sagabreaker · Savant in production'
    return () => {
      document.title = previous
    }
  })

  const n = (value: number) => value.toLocaleString('en-US')
  const millions = (value: number) => `${(value / 1_000_000).toFixed(2)} million`
  const pct = (part: number, whole: number) => `${Math.round((part / whole) * 100)}%`

  const reused = totals.stageResults - totals.stageResultsCalled
  const maxDayTokens = Math.max(...byDay.map((d) => d.inputTokens))

  const tiles = [
    {
      value: n(totals.calls),
      label: 'calls to Savant',
      note: `${millions(totals.inputTokens)} tokens read, ${millions(totals.outputTokens)} written`,
    },
    {
      value: `${(totals.largestCall / 1_000_000).toFixed(2)}M`,
      label: 'tokens in the largest single call',
      note: `the whole Mahabharata, ${pct(totals.largestCall, totals.windowTokens)} of the window; ${totals.callsOver3M} calls went over 3M`,
    },
    {
      value: n(totals.passagesQuoted),
      label: 'passages quoted',
      note: `each found word for word in the book before it was kept, and linked ${n(totals.quoteLinks)} times across readings`,
    },
    {
      value: n(totals.sceneDrawings + totals.portraitDrawings),
      label: 'drawings made by Savant',
      note: `${n(totals.sceneDrawings)} chapter scenes and ${n(totals.portraitDrawings)} portraits, drawn as SVG`,
    },
    {
      value: pct(reused, totals.stageResults),
      label: 'of atlas results served without a call',
      note: `${n(reused)} of ${n(totals.stageResults)} came from a saved answer`,
    },
  ]

  const faults = [
    {
      title: 'Quotes that are not the book',
      body: 'Every quote in a beats answer was a single comma, or the two characters ":{". On the second half of the Mahabharata, every quote came back moved into the next field behind a colon. Nothing could be matched, so the stage was refused; a retry with the rule restated and fewer items was kept.',
    },
    {
      title: 'Quotes dressed up',
      body: 'A "text:" label before each quote, a quote wrapped in a small JSON object, or blank anchors around it. The matcher now removes those wrappers, and only the book’s own words are kept.',
    },
    {
      title: 'Empty lists after long thought',
      body: 'Asked for the scenes of a story collection, Savant reasoned for about 20,000 tokens and returned no scenes, twice. A later run returned them.',
    },
    {
      title: 'More than was asked',
      body: '44 beats against a limit of 40, or an event naming no beat. We now keep what fits and drop the faulty item, instead of refusing the whole answer.',
    },
  ]
</script>

<main class="savant" aria-label="Savant in production">
  <div class="inner">
    <div class="head">
      <p class="eyebrow">SubQ Savant · subq-savant-1.4</p>
      <h1>What Savant did on the live site</h1>
      <p class="lede">
        Every number here comes from the production database behind sagabreaker.nryn.dev, read on
        {takenAt}. It counts real calls from real readers and from us filling in the library, the
        failures as well as the successes.
      </p>
      <div class="actions">
        <a class="cta primary" href="/"><Library size={18} />Browse the library</a>
        <a class="cta secondary" href="/architecture">How it is built</a>
      </div>
    </div>

    <ul class="tiles" aria-label="Totals">
      {#each tiles as tile}
        <li class="tile">
          <span class="value">{tile.value}</span>
          <span class="label">{tile.label}</span>
          <span class="note">{tile.note}</span>
        </li>
      {/each}
    </ul>

    <section aria-labelledby="days-title">
      <div class="prose">
        <h2 id="days-title">Tokens read, day by day</h2>
        <p>
          On 14 December the Mahabharata and the King James Bible first went to Savant whole. The
          biggest days were 17 and 18 December, when every book got its drawings and the Mahabharata
          its full atlas. {n(totals.reasoningTokens)} of the {n(totals.outputTokens)} tokens
          Savant wrote were reasoning, and {n(totals.cachedTokens)} input tokens were served from
          SubQ&rsquo;s prompt cache.
        </p>
      </div>
      <table class="days">
        <caption class="sr-only">Calls and input tokens per day</caption>
        <thead>
          <tr><th scope="col">Day</th><th scope="col">Calls</th><th scope="col">Input tokens</th></tr>
        </thead>
        <tbody>
          {#each byDay as day}
            <tr>
              <th scope="row">{day.day}</th>
              <td class="num">{n(day.calls)}</td>
              <td>
                <span class="bar-row">
                  <span
                    class="bar"
                    style={`width: ${Math.max(1, (day.inputTokens / maxDayTokens) * 60)}%`}
                    aria-hidden="true"
                  ></span>
                  <span class="num">{n(day.inputTokens)}</span>
                </span>
              </td>
            </tr>
          {/each}
        </tbody>
      </table>
    </section>

    <section aria-labelledby="stages-title">
      <div class="prose">
        <h2 id="stages-title">Each stage, run by run</h2>
        <p>
          A run counts here when it called Savant. Committed means every quote in the answer was
          checked and the result saved. Refused means our checks rejected the answer, and a later
          reader&rsquo;s run tried again. Unknown means the stream ended before an answer arrived,
          which includes runs cut off when we restarted the server.
        </p>
      </div>
      <!-- A scrolling table region must take keyboard focus so it can be scrolled. -->
      <!-- svelte-ignore a11y_no_noninteractive_tabindex -->
      <div class="table-wrap" role="region" aria-label="Stage runs, scrollable" tabindex="0">
        <table>
          <caption class="sr-only">Stage runs that called Savant, by outcome</caption>
          <thead>
            <tr>
              <th scope="col">Stage</th>
              <th scope="col">Runs</th>
              <th scope="col">Committed</th>
              <th scope="col">Refused</th>
              <th scope="col">Unknown</th>
            </tr>
          </thead>
          <tbody>
            {#each stages as row}
              <tr>
                <th scope="row">{row.stage}<span class="what">{row.what}</span></th>
                <td class="num">{row.runs}</td>
                <td class="num">{row.committed}</td>
                <td class="num">{row.refused}</td>
                <td class="num">{row.unknown}</td>
              </tr>
            {/each}
          </tbody>
        </table>
      </div>
    </section>

    <section aria-labelledby="faults-title">
      <div class="prose">
        <h2 id="faults-title">What Savant got wrong</h2>
        <p>
          Refused runs were not timeouts. These are the answers our checks turned away, and what
          the app does about each now.
        </p>
      </div>
      <ul class="faults">
        {#each faults as fault}
          <li>
            <strong>{fault.title}</strong>
            <span>{fault.body}</span>
          </li>
        {/each}
      </ul>
    </section>

    <section class="wide" aria-labelledby="books-title">
      <div class="prose">
        <h2 id="books-title">The atlas of every public book</h2>
        <p>
          Counts for a whole-book reading. Every book has its overview, scenes, beats, continuity
          and drawings saved; the Mahabharata&rsquo;s later stages read it in two halves. The
          Mahabharata has one scene drawing per parva, not per chapter. Anywhere else, a zero or a
          short drawings count is a stage that failed our checks and has not run again yet.
          Portraits are those in each book&rsquo;s current reading; 20 more from earlier
          readings count in the total above.
        </p>
      </div>
      <!-- A scrolling table region must take keyboard focus so it can be scrolled. -->
      <!-- svelte-ignore a11y_no_noninteractive_tabindex -->
      <div class="table-wrap" role="region" aria-label="Atlas contents, scrollable" tabindex="0">
        <table class="books">
          <caption class="sr-only">Atlas contents per public book</caption>
          <thead>
            <tr>
              <th scope="col">Book</th>
              <th scope="col">Chapters</th>
              <th scope="col">Characters</th>
              <th scope="col">Beats</th>
              <th scope="col">Detail beats</th>
              <th scope="col">Scenes</th>
              <th scope="col">Relationship changes</th>
              <th scope="col">Continuity findings</th>
              <th scope="col">Scene drawings</th>
              <th scope="col">Portraits</th>
            </tr>
          </thead>
          <tbody>
            {#each books as book}
              <tr>
                <th scope="row">{book.title}</th>
                <td class="num">{n(book.chapters)}</td>
                <td class="num">{book.characters}</td>
                <td class="num">{book.beats}</td>
                <td class="num">{book.detailBeats}</td>
                <td class="num">{book.scenes}</td>
                <td class="num">{book.relations}</td>
                <td class="num">{book.findings}</td>
                <td class="num">{book.sceneDrawings}</td>
                <td class="num">{book.portraits}</td>
              </tr>
            {/each}
          </tbody>
        </table>
      </div>
    </section>

    <div class="foot">
      <p>
        {n(totals.readings)} readings were opened by {n(totals.readers)} readers. A reading that
        finds a saved atlas loads it without calling Savant, which is why the call count is so
        much smaller than the number of results shown. <a href="/architecture">Read how it is built</a>.
      </p>
    </div>
  </div>
</main>

<style>
  .savant {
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
  .head {
    padding: clamp(8px, 2vw, 24px) 0 clamp(24px, 3vw, 36px);
  }
  .eyebrow {
    margin: 0 0 10px;
    font-size: 13px;
    font-weight: 600;
    letter-spacing: 0.04em;
    text-transform: uppercase;
    color: var(--accent);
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
  .tiles {
    list-style: none;
    margin: 0 0 clamp(12px, 2vw, 24px);
    padding: 0;
    display: grid;
    grid-template-columns: repeat(5, minmax(0, 1fr));
    border-top: 1px solid var(--line);
  }
  .tile {
    display: flex;
    flex-direction: column;
    gap: 4px;
    padding: 20px clamp(12px, 2vw, 24px) 20px 0;
  }
  .tile + .tile {
    padding-left: clamp(12px, 2vw, 24px);
    border-left: 1px solid var(--line);
  }
  .value {
    font:
      550 clamp(28px, 3.4vw, 40px) / 1.1 var(--serif);
    letter-spacing: -0.03em;
    color: var(--accent);
    font-variant-numeric: tabular-nums;
  }
  .label {
    font-weight: 600;
    font-size: 15px;
  }
  .note {
    font-size: 13px;
    line-height: 1.5;
    color: var(--dim);
  }
  section {
    padding: clamp(28px, 4vw, 52px) 0;
    border-top: 1px solid var(--line);
    display: grid;
    grid-template-columns: minmax(0, 0.82fr) minmax(0, 1.18fr);
    gap: clamp(20px, 3vw, 48px);
    align-items: start;
  }
  section.wide {
    grid-template-columns: 1fr;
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
  .table-wrap {
    min-width: 0;
    overflow-x: auto;
  }
  .table-wrap:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: 2px;
  }
  table {
    width: 100%;
    border-collapse: collapse;
    font-size: 14px;
  }
  th,
  td {
    text-align: left;
    padding: 10px 12px 10px 0;
    border-bottom: 1px solid var(--line);
    vertical-align: top;
  }
  thead th {
    font-size: 12px;
    font-weight: 600;
    color: var(--dim);
    text-transform: uppercase;
    letter-spacing: 0.04em;
  }
  tbody th {
    font-weight: 600;
  }
  .num {
    font-variant-numeric: tabular-nums;
    text-align: right;
  }
  thead th:not(:first-child) {
    text-align: right;
  }
  .days thead th:last-child {
    text-align: left;
  }
  .what {
    display: block;
    font-weight: 400;
    font-size: 13px;
    color: var(--dim);
  }
  .bar-row {
    display: flex;
    align-items: center;
    gap: 10px;
  }
  .bar {
    display: block;
    height: 10px;
    border-radius: 3px;
    background: var(--accent);
    flex: none;
  }
  .books th,
  .books td {
    white-space: nowrap;
  }
  .books tbody th {
    white-space: normal;
    min-width: 18ch;
  }
  .books thead th {
    white-space: normal;
    vertical-align: bottom;
  }
  .faults {
    list-style: none;
    margin: 0;
    padding: 0;
    display: grid;
    gap: 16px;
  }
  .faults li {
    display: flex;
    flex-direction: column;
    gap: 4px;
    padding-left: 14px;
    border-left: 2px solid var(--accent);
  }
  .faults strong {
    font-family: var(--serif);
    font-weight: 600;
    font-size: 17px;
  }
  .faults span {
    font-size: 15px;
    line-height: 1.6;
    color: var(--dim);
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
  .sr-only {
    position: absolute;
    width: 1px;
    height: 1px;
    overflow: hidden;
    clip: rect(0 0 0 0);
    white-space: nowrap;
  }
  @media (max-width: 900px) {
    section {
      grid-template-columns: 1fr;
    }
    .tiles {
      grid-template-columns: repeat(2, minmax(0, 1fr));
    }
    .tile:nth-child(odd) {
      padding-left: 0;
      border-left: 0;
    }
    .tile:nth-child(n + 3) {
      border-top: 1px solid var(--line);
    }
  }
  @media (max-width: 420px) {
    .tiles {
      grid-template-columns: 1fr;
    }
    .tile + .tile {
      padding-left: 0;
      border-left: 0;
      border-top: 1px solid var(--line);
    }
  }
</style>
