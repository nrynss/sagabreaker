<script lang="ts">
  import { ArrowLeft, ArrowUpRight, BookOpen, Map, MessageCircle, RotateCcw } from '@lucide/svelte'
  import { selectableLimits, type OpeningAnswer, type OpeningChoice } from './opening'

  let {
    title,
    chapters,
    busy = false,
    error = '',
    onchoose,
  }: {
    title: string
    chapters: readonly { ordinal: number; title: string; uncertain: boolean }[]
    busy?: boolean
    error?: string
    onchoose: (answer: OpeningAnswer) => void
  } = $props()

  let dialog: HTMLDialogElement
  let first = $state<HTMLButtonElement>()
  let step = $state<'question' | 'chapter'>('question')
  let picked = $state(1)
  const limits = $derived(selectableLimits(chapters))
  const firstCertain = $derived(limits.find((ordinal) => ordinal > 0))

  $effect(() => {
    if (!dialog || dialog.open) return
    try {
      dialog.showModal()
    } catch {
      // jsdom (and older browsers) can lack showModal: an open dialog
      // still renders and remains operable.
      dialog.open = true
    }
  })
  $effect(() => {
    if (!dialog?.open) return
    // A fresh focus target for each step, without stealing focus from a
    // second render of the same step.
    void step
    queueMicrotask(() => first?.focus())
  })

  function choose(choice: OpeningChoice, through: number) {
    if (busy) return
    onchoose({ choice, through })
  }

  function pickChapter() {
    if (!limits.includes(picked)) return
    choose('returning', picked)
  }
</script>

<dialog
  bind:this={dialog}
  class="opening"
  aria-labelledby="opening-title"
  oncancel={(event) => event.preventDefault()}
>
  {#if step === 'question'}
    <h2 id="opening-title">What brings you to this book?</h2>
    <p class="lede">{title}</p>
    <div class="choices">
      <button
        bind:this={first}
        class="choice"
        disabled={busy || !firstCertain}
        title={firstCertain ? undefined : 'Chapter 1 has an uncertain boundary and cannot be a limit.'}
        onclick={() => choose('starting', 1)}
      >
        <span class="glyph"><BookOpen size={19} /></span>
        <span>
          <strong>Starting it</strong>
          <small>
            {firstCertain
              ? 'Begin at chapter 1. Savant reads only as far as you go.'
              : 'Chapter 1 has an uncertain boundary, so it cannot be a limit.'}
          </small>
        </span>
        <span class="arrow"><ArrowUpRight size={15} /></span>
      </button>
      <button
        class="choice"
        disabled={busy || limits.length === 0}
        onclick={() => {
          picked = limits.find((ordinal) => ordinal > 0) ?? 1
          step = 'chapter'
        }}
      >
        <span class="glyph"><RotateCcw size={19} /></span>
        <span>
          <strong>Coming back to it</strong>
          <small>Pick the chapter you reached. You'll get a recap, then the text.</small>
        </span>
        <span class="arrow"><ArrowUpRight size={15} /></span>
      </button>
      <button class="choice" disabled={busy} onclick={() => choose('whole', 0)}>
        <span class="glyph"><Map size={19} /></span>
        <span>
          <strong>Read it, or don't mind spoilers</strong>
          <small>Open the atlas for the whole book.</small>
        </span>
        <span class="arrow"><ArrowUpRight size={15} /></span>
      </button>
      <button
        class="choice"
        disabled={busy || !firstCertain}
        title={firstCertain ? undefined : 'Chapter 1 has an uncertain boundary and cannot be a limit.'}
        onclick={() => choose('looking', 1)}
      >
        <span class="glyph"><MessageCircle size={19} /></span>
        <span>
          <strong>Just looking around</strong>
          <small>
            {firstCertain
              ? 'Turn to any chapter, with Ask open. Savant reads only chapter 1 until you say more.'
              : 'Chapter 1 has an uncertain boundary, so it cannot be a limit.'}
          </small>
        </span>
        <span class="arrow"><ArrowUpRight size={15} /></span>
      </button>
    </div>
    <p class="honest">
      This chooses how far Savant reads and what the atlas and recap can draw on — it is not a
      guarantee: the model may already know a famous book. You can change the limit in Ask at any
      time.
    </p>
  {:else}
    <div class="row">
      <button
        bind:this={first}
        class="icon back"
        aria-label="Back to opening question"
        disabled={busy}
        onclick={() => (step = 'question')}
      >
        <ArrowLeft size={18} />
      </button>
      <h2 id="opening-title">Where did you stop?</h2>
    </div>
    <p class="lede">Choose a chapter for your recap and reading limit.</p>
    <div class="chapters">
      {#each chapters as chapter}
        <button
          class="chapter"
          disabled={busy || !limits.includes(chapter.ordinal)}
          aria-current={picked === chapter.ordinal ? 'true' : undefined}
          onclick={() => (picked = chapter.ordinal)}
        >
          <span>{String(chapter.ordinal).padStart(2, '0')}</span>
          <span>{chapter.title}</span>
          {#if !limits.includes(chapter.ordinal)}<small>boundary uncertain — not a limit</small>{/if}
        </button>
      {/each}
    </div>
    <p class="honest">The recap stops at this chapter. You can raise the limit later in Ask.</p>
    <button class="proceed" disabled={busy || !limits.includes(picked)} onclick={pickChapter}>
      {busy ? 'Setting your limit…' : 'Recap from chapter ' + picked}
    </button>
  {/if}
  {#if error}<p class="error" role="alert">{error}</p>{/if}
  {#if busy}<p class="busy" role="status">Setting your reading limit…</p>{/if}
</dialog>

<style>
  .opening {
    width: min(94vw, 540px);
    max-height: 88dvh;
    overflow: auto;
    padding: 26px 28px 22px;
    border: 1px solid var(--line);
    border-radius: 16px;
    background: var(--ground);
    color: var(--text);
    box-shadow: 0 18px 50px #28180724;
    animation: arrive 0.28s cubic-bezier(0.2, 0.8, 0.2, 1);
  }
  .opening::backdrop {
    background: #14110c9c;
  }
  @keyframes arrive {
    from {
      opacity: 0;
      transform: translateY(8px);
    }
  }
  h2 {
    font: 650 25px/1.2 var(--serif);
    letter-spacing: -0.02em;
    margin: 0 0 8px;
  }
  .row {
    display: flex;
    align-items: center;
    gap: 10px;
  }
  .lede {
    color: var(--dim);
    font-size: 14px;
    margin: 0 0 20px;
  }
  .choices {
    display: grid;
    gap: 8px;
  }
  .choice {
    width: 100%;
    align-items: center;
    gap: 13px;
    text-align: left;
    padding: 12px 13px;
    border: 1px solid var(--line);
    border-radius: 10px;
    background: var(--surface);
    transition:
      background 0.15s,
      border-color 0.15s;
  }
  .choice:hover:not(:disabled) {
    background: var(--accent-soft);
    border-color: var(--accent);
  }
  .choice .glyph {
    display: flex;
    color: var(--accent);
  }
  .choice .arrow {
    display: flex;
    color: var(--dim);
    margin-left: auto;
  }
  .choice span {
    display: grid;
    gap: 2px;
    min-width: 0;
  }
  .choice strong {
    font-size: 15px;
    font-weight: 650;
  }
  .choice small {
    color: var(--dim);
    font-size: 13px;
    line-height: 1.4;
  }
  .honest {
    color: var(--dim);
    font-size: 13px;
    line-height: 1.55;
    margin: 18px 0 0;
    padding-top: 14px;
    border-top: 1px solid var(--line);
  }
  .chapters {
    display: grid;
    gap: 6px;
    margin-bottom: 16px;
  }
  .chapter {
    width: 100%;
    justify-content: flex-start;
    gap: 12px;
    padding: 10px 12px;
    border: 1px solid var(--line);
    border-radius: 8px;
    background: var(--surface);
    font-size: 14px;
  }
  .chapter span:first-child {
    color: var(--accent);
    font-variant-numeric: tabular-nums;
  }
  .chapter[aria-current='true'] {
    border-color: var(--accent);
    background: var(--accent-soft);
  }
  .chapter small {
    color: var(--dim);
    font-size: 12px;
    margin-left: auto;
  }
  .back {
    color: var(--accent);
  }
  .proceed {
    width: 100%;
    padding: 11px;
    border-radius: 9px;
    background: var(--accent);
    color: var(--ground);
    font-weight: 650;
  }
  .error {
    color: var(--rust);
    font-size: 13px;
    margin: 12px 0 0;
  }
  .busy {
    color: var(--dim);
    font-size: 13px;
    margin: 10px 0 0;
  }
  @media (max-width: 480px) {
    .opening {
      padding: 20px 18px 18px;
    }
    h2 {
      font-size: 22px;
    }
    .choice small {
      font-size: 12px;
    }
  }
  @media (prefers-reduced-motion: reduce) {
    .opening {
      animation: none;
    }
  }
</style>
