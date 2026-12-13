<script lang="ts">
  import { onDestroy } from 'svelte'
  import { BookPlus, X } from '@lucide/svelte'
  import { openWork, type Work } from './client'
  let { onopen }: { onopen: (work: Work) => void } = $props()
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
      onopen(work)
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
  <BookPlus size={18} /><span>Open book</span>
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
  @media (max-width: 720px) {
    .open span {
      display: none;
    }
  }
</style>
