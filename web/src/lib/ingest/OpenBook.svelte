<script lang="ts">
  import { onDestroy } from 'svelte'
  import { BookPlus, X } from '@lucide/svelte'
  import {
    OVERSIZE_TOKEN_ESTIMATE,
    estimateTokens,
    formatCount,
    formatTokenPercent,
    openWork,
    type Work,
  } from './client'
  let {
    onopen,
    label = 'Open book',
  }: {
    /** `format` lets the host label EPUB archive-byte sizes honestly. */
    onopen: (work: Work, format: 'epub' | 'text' | 'id') => void
    /** Visible trigger text; the accessible name stays "Open book". */
    label?: string
  } = $props()
  let dialog: HTMLDialogElement
  let method = $state('Paste')
  let text = $state('')
  let title = $state('')
  let files = $state<FileList>()
  let id = $state('')
  let through = $state<number>()
  let error = $state('')
  let saving = $state(false)
  let request: AbortController | undefined
  // Debounced UTF-8 byte count of the pasted text (T9.3 token
  // estimate): recomputed 300 ms after the last keystroke burst.
  let pasteBytes = $state(0)
  $effect(() => {
    const value = text
    if (!value) {
      pasteBytes = 0
      return
    }
    const timer = setTimeout(() => {
      pasteBytes = new TextEncoder().encode(value).length
    }, 300)
    return () => clearTimeout(timer)
  })
  const selectedFile = $derived(files?.[0])
  const isEpubFile = $derived(!!selectedFile && selectedFile.name.toLowerCase().endsWith('.epub'))
  const estimate = $derived.by<{ name: string; bytes: number } | null>(() => {
    if (method === 'Upload' && selectedFile)
      return { name: selectedFile.name, bytes: selectedFile.size }
    if (method === 'Paste' && pasteBytes > 0)
      return { name: title.trim() || 'Pasted text', bytes: pasteBytes }
    return null
  })

  function cancel() {
    request?.abort()
    saving = false
    error = ''
  }
  onDestroy(cancel)
  async function submit(event: SubmitEvent) {
    event.preventDefault()
    if (saving) return
    const controller = new AbortController()
    request = controller
    saving = true
    error = ''
    try {
      const input =
        method === 'Paste' ? { text, title } : method === 'Upload' ? { file: files![0] } : { id }
      const work = await openWork(input, through ?? 0, controller.signal)
      if (controller.signal.aborted || !dialog.open) return
      dialog.close()
      onopen(
        work,
        method === 'Upload'
          ? files![0].name.toLowerCase().endsWith('.epub')
            ? 'epub'
            : 'text'
          : method === 'Paste'
            ? 'text'
            : 'id',
      )
      text = title = id = ''
      through = undefined
      if (files) files = new DataTransfer().files
    } catch (e) {
      if (!controller.signal.aborted) error = e instanceof Error ? e.message : 'Cannot open this book.'
    } finally {
      if (!controller.signal.aborted) saving = false
    }
  }
</script>

<button class="open" aria-label="Open book" title="Open book" onclick={() => dialog.showModal()}>
  <BookPlus size={18} /><span>{label}</span>
</button>
<dialog bind:this={dialog} aria-label="Open book" onclose={cancel}>
  <div class="row">
    <h2>Open book</h2>
    <button class="icon" aria-label="Close" onclick={() => dialog.close()}><X size={20} /></button>
  </div>
  <div class="methods">
    {#each ['Paste', 'Upload', 'Book ID'] as option}
      <button
        aria-pressed={option === method}
        disabled={saving}
        onclick={() => {
          method = option
          error = ''
        }}
      >
        {option}
      </button>
    {/each}
  </div>
  <form onsubmit={submit}>
    {#if method === 'Book ID'}
      <label>
        Public or private book ID<input
          required
          pattern={'[a-f0-9]{32}'}
          bind:value={id}
          placeholder="32-character book ID"
        />
      </label>
      <small>Use this browser to reopen private imports.</small>
    {:else if method === 'Paste'}
      <label>Title<input maxlength="120" bind:value={title} placeholder="Untitled" /></label>
      <label>
        Book text<textarea rows="6" required bind:value={text} placeholder="Paste your story here…"
        ></textarea>
      </label>
    {:else}
      <label>UTF-8 text or EPUB file<input
          type="file"
          required
          accept=".txt,.epub,text/plain,application/epub+zip"
          bind:files
        /></label>
    {/if}
    {#if estimate}
      <p class="estimate" role="status">
        {estimate.name} · {formatCount(estimate.bytes)} bytes · ~{formatCount(
          estimateTokens(estimate.bytes),
        )} tokens (≈{formatTokenPercent(estimate.bytes)} of Savant's 4M context — upper-bound
        estimate, 1 token ≈ 1 byte)
      </p>
      {#if estimateTokens(estimate.bytes) >= OVERSIZE_TOKEN_ESTIMATE}
        <p class="oversize" role="alert">
          Oversize warning: ~{formatCount(estimateTokens(estimate.bytes))} tokens is at or above
          3,900,000 tokens, close to Savant's 4M context limit once instructions and output are
          added. The book can still be imported and read, but whole-book atlas extraction may not
          fit in one call.
        </p>
      {/if}
    {/if}
    {#if method === 'Upload' && isEpubFile}
      <p class="estimate">
        EPUB files are compressed archives, so this estimate uses the compressed file size — the
        extracted text inside may be larger and use more tokens than shown.
      </p>
    {/if}
    {#if method !== 'Book ID'}<small>
        Up to 5 MiB. Stored privately on the library server. Keep your browser cookie to access it.
      </small>{/if}
    <label>
      Read through chapter<input
        type="number"
        min="1"
        step="1"
        placeholder="Whole book"
        bind:value={through}
      />
    </label>
    {#if error}<p role="alert">{error}</p>{/if}
    <button class="read" disabled={saving}>{saving ? 'Opening and indexing…' : 'Start reading'}</button>
  </form>
</dialog>

<style>
  .open {
    font-size: 14px;
    color: var(--accent);
    font-weight: 600;
    padding: 9px;
    white-space: nowrap;
  }
  .open:hover {
    background: var(--accent-soft);
    border-radius: 8px;
  }
  dialog {
    width: min(92vw, 500px);
  }
  .methods {
    display: flex;
    gap: 8px;
    border-bottom: 1px solid var(--line);
    margin: 16px 0;
  }
  .methods button {
    border-bottom: 2px solid transparent;
    font-size: 14px;
    padding: 9px 12px;
  }
  button[aria-pressed='true'] {
    color: var(--accent);
    border-color: currentColor;
  }
  form {
    display: grid;
    gap: 14px;
    box-shadow: none;
    padding: 0;
    border: none;
    background: none;
  }
  form:focus-within {
    outline: none;
  }
  label {
    display: grid;
    gap: 6px;
    font-weight: 600;
    font-size: 14px;
    min-width: 0;
  }
  input,
  textarea {
    width: 100%;
    max-width: 100%;
    box-sizing: border-box;
    padding: 10px;
    border: 1px solid var(--line);
    border-radius: 6px;
    font:
      400 16px 'DM Sans Variable',
      sans-serif;
    background: var(--surface);
    color: var(--text);
  }
  textarea {
    resize: vertical;
  }
  input:focus,
  textarea:focus {
    outline: 2px solid var(--teal);
  }
  small {
    text-align: left;
  }
  .read {
    width: 100%;
    height: auto;
    padding: 12px;
  }
  p {
    color: var(--accent);
    margin: 0;
    font-size: 14px;
  }
  .estimate {
    color: var(--dim);
    font-size: 13px;
    overflow-wrap: anywhere;
  }
  .oversize {
    font-weight: 600;
  }
  @media (max-width: 720px) {
    .open span {
      display: none;
    }
  }
</style>
