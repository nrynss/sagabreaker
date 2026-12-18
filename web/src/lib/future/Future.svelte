<script lang="ts">
  import { onMount } from 'svelte'
  import { Library } from '@lucide/svelte'
  import Voices from '../voices/Voices.svelte'

  onMount(() => {
    const previous = document.title
    document.title = 'Sagabreaker · What comes next'
    return () => {
      document.title = previous
    }
  })

  type Item = { title: string; now: string; next: string }

  const groups: { id: string; title: string; items: Item[] }[] = [
    {
      id: 'books',
      title: 'Your books',
      items: [
        {
          title: 'Say where the chapters are',
          now: 'Some books arrive as one long chapter, because their headings are not ones we recognise. The storyline then puts every scene in chapter 1, and a spoiler limit has nothing to step through.',
          next: 'When you upload a book, you will see the chapters we found and can choose how to split it: by Stave, Act, Scene, Book or numbered heading, or by marking the breaks yourself, with a preview before anything is saved.',
        },
      ],
    },
    {
      id: 'atlas',
      title: 'The atlas',
      items: [
        {
          title: 'A calmer storyline',
          now: 'Minor characters fold into one muted band, each line is named where it enters, and pointing at a name lights its whole line.',
          next: 'The dense-case layout continues to be measured in a real browser as more books are added.',
        },
        {
          title: 'A relationship diagram you can zoom',
          now: 'The diagram is drawn at full size and scrolls, but characters with no relationship are drawn in one long row beside it.',
          next: 'Unconnected characters will be listed beneath the diagram, and you will be able to zoom in, zoom out and fit it to the screen.',
        },
        {
          title: 'Illustrations that keep to a spoiler limit',
          now: 'The scenes and portraits Savant draws come from the whole book, so they are hidden entirely once a spoiler limit is set: a drawing may show something you have not read yet.',
          next: 'Each drawing will be checked against the limit, so a chapter’s scene appears once you reach it and a portrait once its character does. The richer drawing style has shipped; a live run still has to check how it reads.',
        },
        {
          title: 'More relationships, and a scene in every chapter',
          now: 'Most books show only a handful of relationship changes, and some chapters have no scene at all.',
          next: 'We will measure which chapters and relationships are missing on every book, and ask again where the coverage is thin.',
        },
        {
          title: 'An atlas that finishes on its own',
          now: 'A failed part of a long book is now retried with a different request, and every later reader shares the result. A failed whole-book stage is still tried again only when someone next opens the book.',
          next: 'The server will retry a failed stage by itself, a few times, so every book is complete without anyone waiting.',
        },
      ],
    },
    {
      id: 'landed',
      title: 'Just landed',
      items: [
        {
          title: 'The Mahabharata’s full atlas (T9.18)',
          now: 'Scenes, detailed beats and continuity read the Mahabharata in 2 parts at a volume boundary (chapters 1–1223 and 1224–2108), one call at a time behind the 5M input gate. The live run took 9 calls and 16.0M input tokens: one half of the beats failed our quote checks twice and committed on a retry with a restated rule and fewer items.',
          next: 'Fresh readers have opened the full atlas since with no new Savant call. A failed part is retried alone; finished parts are kept.',
        },
        {
          title: 'No spoilers when long books are combined',
          now: 'Two entries become one character only when they share a personal name, checked pairwise across the merged group. A shared title such as "Captain" is never enough, even when the whole book is open, and a chain of names cannot join its ends.',
          next: 'The live Mahabharata atlas combines 52 scenes from both halves under one cast of 20.',
        },
      ],
    },
  ]
</script>

<main class="future" aria-label="What comes next">
  <div class="inner">
    <div class="head">
      <p class="eyebrow">What comes next</p>
      <h1>What Sagabreaker does not do yet</h1>
      <p class="lede">
        These are the gaps we know about, in the order a reader is likely to notice them. Each one
        says what happens today and what we plan instead. None of them has a date.
      </p>
      <div class="actions">
        <a class="cta primary" href="/"><Library size={18} />Browse the library</a>
        <a class="cta secondary" href="/savant">Savant in numbers</a>
      </div>
    </div>

    <Voices />

    {#each groups as group}
      <section aria-labelledby={`${group.id}-title`}>
        <h2 id={`${group.id}-title`}>{group.title}</h2>
        <ul class="items">
          {#each group.items as item}
            <li>
              <h3>{item.title}</h3>
              <p><span class="tag">Today</span>{item.now}</p>
              <p><span class="tag next">Next</span>{item.next}</p>
            </li>
          {/each}
        </ul>
      </section>
    {/each}

    <div class="foot">
      <p>
        Want to see how it works now? <a href="/architecture">Read how it is built</a>.
      </p>
    </div>
  </div>
</main>

<style>
  .future {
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
  section {
    padding: clamp(28px, 4vw, 52px) 0;
    border-top: 1px solid var(--line);
    display: grid;
    grid-template-columns: minmax(0, 0.5fr) minmax(0, 1.5fr);
    gap: clamp(20px, 3vw, 48px);
    align-items: start;
  }
  h2 {
    font:
      550 clamp(26px, 3vw, 36px) / 1.2 var(--serif);
    letter-spacing: -0.03em;
    text-wrap: balance;
  }
  .items {
    list-style: none;
    margin: 0;
    padding: 0;
    display: grid;
    gap: 28px;
  }
  .items li {
    padding-left: 16px;
    border-left: 2px solid var(--accent);
  }
  h3 {
    font:
      600 19px / 1.3 var(--serif);
    margin: 0 0 8px;
  }
  .items p {
    font-size: 15px;
    line-height: 1.65;
    color: var(--dim);
    margin: 0;
    max-width: 68ch;
  }
  .items p + p {
    margin-top: 8px;
  }
  .tag {
    display: inline-block;
    margin-right: 8px;
    padding: 1px 8px;
    border-radius: 999px;
    font-size: 12px;
    font-weight: 600;
    color: var(--dim);
    background: var(--sunken);
    border: 1px solid var(--line);
  }
  .tag.next {
    color: var(--accent);
    background: var(--accent-soft);
    border-color: var(--accent);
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
  }
  .foot a {
    color: var(--accent);
    font-weight: 600;
  }
  @media (max-width: 900px) {
    section {
      grid-template-columns: 1fr;
    }
  }
</style>
