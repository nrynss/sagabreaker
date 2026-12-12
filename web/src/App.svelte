<script lang="ts">
  import { onMount, tick } from 'svelte'
  import { ShortcutDispatcher, ShortcutRegistry } from '@nrynss/chaaya/shortcuts'
  import { theme, themeToggleLabel } from '@nrynss/chaaya/theme'
  import {
    ArrowUp,
    ArrowUpRight,
    BookOpen,
    ChevronDown,
    ChevronLeft,
    ChevronRight,
    Keyboard,
    List,
    Map,
    MessageCircle,
    Moon,
    Orbit,
    Sun,
    X,
  } from '@lucide/svelte'
  import Atlas from './lib/Atlas.svelte'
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

  const tabs = ['Contents', 'Atlas', 'Ask']
  const media = window.matchMedia('(max-width: 900px)')
  let mobile = $state(media.matches)
  let tab = $state(1)
  let palette = $state(theme.resolved)
  let help: HTMLDialogElement
  let passage: HTMLDialogElement
  let input: HTMLInputElement
  let history: HTMLDivElement
  let tablist = $state<HTMLDivElement>()
  let center: HTMLElement
  const mode = fixtureState(new URLSearchParams(location.search).get('state'))
  let selection = $state({ work: 0, chapter: 0, character: -1, thread: -1 })
  let book = $derived(books[selection.work])
  let chapter = $derived(selection.chapter)
  let section = $derived(book.chapters[chapter])
  let analysis = $derived(selection.work === 0 ? mode : 'empty')
  let mapped = $derived(analysis === 'ready' || analysis === 'partial')
  let available = $derived(mapped && (analysis === 'ready' || chapter < 2))

  let highlight = $state(-1)

  function activateTab(index: number) {
    tab = index
    tablist?.querySelectorAll('button')[index].focus()
  }
  function showAtlas() {
    if (tab !== 1) activateTab(1)
  }
  function choose(index: number) {
    if (index < 0 || index >= book.chapters.length) return
    selection.chapter = index
    highlight = -1
    if (!passage.open) showAtlas()
    passage.scrollTop = 0
    center.scrollTop = 0
  }
  function switchWork(index: number) {
    selection = { work: index, chapter: 0, character: -1, thread: -1 }
    messages = []
    draft = ''
    choose(0)
  }
  function tabKey(event: KeyboardEvent) {
    const next = (
      { ArrowLeft: (tab + 2) % 3, ArrowRight: (tab + 1) % 3, Home: 0, End: 2 } as Record<string, number>
    )[event.key]
    if (next === undefined) return
    event.preventDefault()
    activateTab(next)
  }
  let messages = $state<{ question: string; match: ReturnType<typeof findPassage> | undefined }[]>([])
  let draft = $state('')
  let prompts = $derived(Object.keys(examples[book.id]))
  async function ask(value: string) {
    const question = value.trim()
    if (!question) return
    messages.push({ question, match: findPassage(book, chapter, question) })
    draft = ''
    await tick()
    history.scrollTop = history.scrollHeight
    input.focus()
  }
  async function read(index: number, quote?: string) {
    choose(index)
    if (quote) highlight = section.text.split('\n\n').indexOf(quote)
    await tick()
    passage.showModal()
    passage.querySelector('.highlight')?.scrollIntoView({ block: 'center' })
  }

  const shortcuts = new ShortcutRegistry()
  function bind(key: string, description: string, action: () => void) {
    shortcuts.register({
      key,
      id: key,
      description,
      handler: (event) => {
        if (help.open || passage.open) return
        event.preventDefault()
        action()
      },
    })
  }
  bind('[', 'Previous chapter', () => choose(chapter - 1))
  bind(']', 'Next chapter', () => choose(chapter + 1))
  bind('r', 'Read chapter', () => read(chapter))
  bind('/', 'Ask a question', async () => {
    tab = 2
    await tick()
    input.focus()
  })
  onMount(() => {
    const resize = () => {
      mobile = media.matches
    }
    media.addEventListener('change', resize)
    const detach = theme.subscribe(() => (palette = theme.resolved))
    const dispatcher = new ShortcutDispatcher(shortcuts)
    dispatcher.start(window)
    return () => {
      dispatcher.stop()
      detach()
      media.removeEventListener('change', resize)
    }
  })
</script>

<header>
  <div class="brand">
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
  </div>
  <label class="work">
    <BookOpen size={17} />
    <select
      aria-label="Select work"
      value={selection.work}
      onchange={(e) => switchWork(Number(e.currentTarget.value))}
    >
      {#each books as option, i}<option value={i}>{option.title}</option>{/each}
    </select>
    <ChevronDown size={15} />
  </label>
  <div class="tools">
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
      aria-label={themeToggleLabel(palette)}
      title={themeToggleLabel(palette)}
      onclick={() => theme.set(palette === 'light' ? 'dark' : 'light')}
    >
      {#if palette === 'dark'}<Sun size={19} />{:else}<Moon size={18} />{/if}
    </button>
  </div>
</header>
{#if mobile}
  <div bind:this={tablist} role="tablist" aria-label="Reader" class="tabs">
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
        {#if i === 0}<List size={17} />{:else if i === 1}<Map size={16} />{:else}<MessageCircle
            size={16}
          />{/if}
        {name}
      </button>
    {/each}
  </div>
{/if}
{#snippet arrows()}
  <div class="arrows">
    <button
      class="icon"
      aria-label="Previous chapter"
      disabled={chapter === 0}
      onclick={() => choose(chapter - 1)}
    >
      <ChevronLeft size={17} />
    </button>
    <button
      class="icon"
      aria-label="Next chapter"
      disabled={chapter === book.chapters.length - 1}
      onclick={() => choose(chapter + 1)}
    >
      <ChevronRight size={17} />
    </button>
  </div>
{/snippet}
<div class="layout">
  <div
    id="panel0"
    role={mobile ? 'tabpanel' : 'navigation'}
    aria-label="Contents"
    hidden={mobile && tab !== 0}
    class="sidebar"
  >
    <h2 class="label">Chapters</h2>
    {#each book.chapters as item, i}
      <button class="item" aria-current={chapter === i ? 'step' : undefined} onclick={() => choose(i)}>
        <span>{String(i + 1).padStart(2, '0')}</span>{item.title}
      </button>
    {/each}
    {#if mapped}
      <h2 class="label">Characters</h2>
      {#each cast as person, i}
        <button
          class="item person"
          aria-pressed={selection.character === i}
          onclick={() => {
            selection.character = selection.character === i ? -1 : i
            showAtlas()
          }}
        >
          <b>{person.name[0]}</b>{person.name}
        </button>
      {/each}
    {/if}
  </div>
  <main
    bind:this={center}
    id="panel1"
    role={mobile ? 'tabpanel' : undefined}
    aria-label="Atlas"
    hidden={mobile && tab !== 1}
  >
    <div class="spread">
      <div class="row">
        <h1>Story atlas</h1>
        <span class="count">{book.chapters.length} chapters</span>
      </div>
      {#if states[analysis]}<p class="status" role="status">{states[analysis]}</p>{/if}
      {#if mapped}
        <Atlas
          {chapter}
          thread={selection.thread}
          partial={analysis === 'partial'}
          select={choose}
          focusThread={(i) => (selection.thread = selection.thread === i ? -1 : i)}
        />
      {/if}
      <article>
        <div class="row">
          <span class="label">Chapter {String(chapter + 1).padStart(2, '0')}</span>{@render arrows()}
        </div>
        <div class="page">
          <div class="description">
            <h2>{section.title}</h2>
            <p>
              {available
                ? summaries[chapter]
                : section.text.split('\n\n')[0].slice(0, 250) +
                  (section.text.split('\n\n')[0].length > 250 ? '…' : '')}
            </p>
            <button class="read" onclick={() => read(chapter)}>
              <BookOpen size={16} />Read chapter
            </button>
          </div>
          {#if selection.work === 0}<div class="art"><Ferry /></div>{/if}
        </div>
        {#if available}
          {#each [cast[selection.character], threads[selection.thread]] as focus}
            {#if focus}
              <p class="focus">
                <strong>{focus.name}</strong>
                {focus.notes[chapter]}
                <button
                  aria-label={'Clear ' + focus.name}
                  onclick={() => {
                    if ('color' in focus) selection.thread = -1
                    else selection.character = -1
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
  <div
    id="panel2"
    role={mobile ? 'tabpanel' : 'complementary'}
    aria-label="Ask"
    hidden={mobile && tab !== 2}
    class="qa"
  >
    <h2><MessageCircle size={20} />Ask the book</h2>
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
          <button class="cite" onclick={() => read(match.index, match.paragraph)}>
            Chapter {match.index + 1}<ArrowUpRight size={15} />
          </button>
        {:else}
          <p>No matching passage found. Try a name or phrase from the text.</p>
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
      <button aria-label="Send question" disabled={!draft.trim()}><ArrowUp size={19} /></button>
    </form>
    <small>Whole book · Offline passage search</small>
  </div>
</div>
<dialog bind:this={help} aria-label="Keyboard shortcuts">
  <div class="row">
    <h2>Keyboard shortcuts</h2>
    <button class="icon" aria-label="Close shortcuts" onclick={() => help.close()}><X /></button>
  </div>
  {#each shortcuts.list() as shortcut}<p class="row">
      {shortcut.description}<kbd>{shortcut.key}</kbd>
    </p>{/each}
</dialog>
<dialog class="drawer" bind:this={passage} aria-label="Chapter text">
  <div class="row">
    <span class="label">Chapter {chapter + 1}</span>{@render arrows()}
    <button class="icon" aria-label="Close chapter" onclick={() => passage.close()}>
      <X size={20} />
    </button>
  </div>
  <h2>{section.title}</h2>
  {#each section.text.split('\n\n') as paragraph, i}
    <p class:highlight={highlight === i}>{paragraph}</p>
  {/each}
</dialog>
