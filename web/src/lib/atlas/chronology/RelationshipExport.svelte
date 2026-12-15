<script lang="ts">
  import { onMount } from 'svelte'
  import type { RelationEdge, RelationSceneRef, RelationTransition } from '../relationships/fold'
  import {
    buildRelationshipGraph,
    MERMAID_MAX_EDGES,
    MERMAID_MAX_NODES,
    type RelationshipSliderPosition,
  } from './mermaid'
  import {
    decodeMermaidRenderedSvg,
    mermaidPreviewKey,
    mermaidRenderText,
    mermaidTheme,
    sanitizeMermaidSvg,
    mermaidAtNaturalSize,
    type MermaidLoader,
    type MermaidModuleLike,
  } from './mermaidRender'

  /**
   * Rendered preview (T9.2): the Mermaid library is lazy-loaded by
   * the dynamic `import('mermaid')` in `loadModuleImpl` below —
   * never on reader load and never merely for mounting this panel.
   * The first render attempt happens only when the preview area
   * actually scrolls into view (IntersectionObserver), or when the
   * reader clicks "Render diagram preview" (the no-IntersectionObserver
   * path, and an explicit retry after a failure). Rendering uses
   * `securityLevel: 'strict'` and the returned SVG is sanitised
   * (see mermaidRender.ts) before insertion; any load/render/
   * sanitise failure falls back to the code preview with a status
   * line, and the code stays copyable/downloadable exactly as before.
   */
  let {
    characters = [],
    transitions = [],
    edges,
    scenes = [],
    slider,
    scopeKey,
    loadMermaid,
  }: {
    /** Scoped visible cast — only these characters can be exported. */
    characters?: readonly { id: string; name: string }[]
    /** Scoped transitions (already through-filtered by the host). */
    transitions?: readonly RelationTransition[]
    /** Pre-folded edges, used only when no transitions are supplied. */
    edges?: readonly RelationEdge[]
    scenes?: readonly RelationSceneRef[]
    slider?: RelationshipSliderPosition | null
    // Changing scope clears the copy/download status so no message
    // from a previous scope can linger over a new graph.
    scopeKey?: string
    /** Injectable Mermaid loader (tests); defaults to the lazy dynamic import. */
    loadMermaid?: MermaidLoader
  } = $props()

  let status = $state('')

  // --- Rendered diagram preview (T9.2) -------------------------------
  // Declared before the scope effect below so a scope switch can
  // clear/invalidate the preview through the same state.
  let previewSvg = $state<string | null>(null)
  let previewState = $state<'idle' | 'loading' | 'ready' | 'unavailable'>('idle')
  let previewVisible = $state(false)
  let previewTheme = $state(mermaidTheme())
  let previewAnchor: HTMLElement | null = $state(null)
  let modulePromise: Promise<MermaidModuleLike> | null = null
  let initializedTheme = ''
  let renderGeneration = 0
  let attemptedKey = ''

  /**
   * Drop any rendered/attempted preview and invalidate in-flight
   * renders (generation bump): a late-resolving stale render must
   * never resurrect a diagram for a scope/text that has moved on.
   */
  function clearPreview() {
    renderGeneration++
    attemptedKey = ''
    previewSvg = null
    previewState = 'idle'
  }

  let scopePrimed = false
  let lastScopeKey: string | undefined
  $effect.pre(() => {
    const sk = scopeKey
    if (!scopePrimed) {
      scopePrimed = true
      lastScopeKey = sk
      return
    }
    if (sk !== undefined && sk !== lastScopeKey) {
      lastScopeKey = sk
      status = ''
      clearPreview()
    }
  })

  const result = $derived(
    buildRelationshipGraph({ characters, transitions, edges, scenes, slider }),
  )

  async function loadModuleImpl(): Promise<MermaidModuleLike> {
    if (loadMermaid) return loadMermaid()
    return (await import('mermaid')).default as unknown as MermaidModuleLike
  }

  function loadModule(): Promise<MermaidModuleLike> {
    if (!modulePromise) {
      modulePromise = loadModuleImpl()
      // A failed chunk load may be retried by a later text change.
      modulePromise.then(undefined, () => {
        modulePromise = null
      })
    }
    return modulePromise
  }

  async function renderPreview(
    text: string,
    theme: 'default' | 'dark' = previewTheme,
  ) {
    // The key covers the original exporter text + theme; a text or
    // theme change produces a new key and re-renders. The text
    // handed to Mermaid is the entity-decoded render form (see
    // mermaidRenderText) — the code preview below is untouched.
    const key = mermaidPreviewKey(text, theme)
    if (key === attemptedKey) return
    attemptedKey = key
    const generation = ++renderGeneration
    previewState = 'loading'
    previewSvg = null
    try {
      const mod = await loadModule()
      if (generation !== renderGeneration) return
      if (initializedTheme !== theme) {
        // htmlLabels:false (global in Mermaid >=11, plus the legacy
        // flowchart key) keeps node/edge labels as SVG <text>:
        // Mermaid's default foreignObject HTML labels are exactly
        // what the sanitiser strips, which would blank the diagram.
        // wrap:false stops Mermaid's word wrapper from splitting
        // labels around entity placeholders.
        mod.initialize({
          startOnLoad: false,
          securityLevel: 'strict',
          theme,
          htmlLabels: false,
          flowchart: { htmlLabels: false, wrap: false },
        })
        initializedTheme = theme
      }
      const { svg } = await mod.render(key, mermaidRenderText(text))
      if (generation !== renderGeneration) return
      const clean = sanitizeMermaidSvg(decodeMermaidRenderedSvg(svg))
      if (!clean) throw new Error('unusable rendered svg')
      previewSvg = mermaidAtNaturalSize(clean)
      previewState = 'ready'
    } catch {
      if (generation !== renderGeneration) return
      previewSvg = null
      previewState = 'unavailable'
    }
  }

  // First attempt only once the preview area is on screen (or the
  // reader clicks the render button); later attempts follow the
  // export text and theme. An empty/refused graph never attempts a
  // render and clears any previous diagram (invalidating in-flight
  // renders via the generation bump in clearPreview).
  $effect(() => {
    const text = result.text
    const visible = previewVisible
    const count = result.nodeCount
    const theme = previewTheme
    if (!text || count === 0) {
      clearPreview()
      return
    }
    if (!visible) return
    void renderPreview(text, theme)
  })

  onMount(() => {
    let observer: IntersectionObserver | undefined
    if (typeof IntersectionObserver !== 'undefined' && previewAnchor) {
      observer = new IntersectionObserver((entries) => {
        if (entries.some((entry) => entry.isIntersecting)) {
          previewVisible = true
          observer?.disconnect()
        }
      })
      observer.observe(previewAnchor)
    }
    // Theme reactivity: Chaaya toggles `data-theme` on <html>; the
    // MutationObserver feeds previewTheme, which the render effect
    // above depends on, so a toggle re-renders in the new theme.
    let themeObserver: MutationObserver | undefined
    if (typeof MutationObserver !== 'undefined' && typeof document !== 'undefined') {
      themeObserver = new MutationObserver(() => {
        previewTheme = mermaidTheme()
      })
      themeObserver.observe(document.documentElement, {
        attributes: true,
        attributeFilter: ['data-theme'],
      })
    }
    return () => {
      observer?.disconnect()
      themeObserver?.disconnect()
    }
  })

  const previewMessage = $derived(
    result.nodeCount === 0 && !result.error
      ? 'No characters in this scope, so there is no diagram to preview.'
      : previewState === 'loading'
        ? 'Rendering diagram preview…'
        : previewState === 'unavailable'
          ? 'Diagram preview unavailable. Copy the code below.'
          : '',
  )

  async function copyMermaid() {
    if (!result.text) return
    try {
      const clipboard = navigator.clipboard
      if (!clipboard?.writeText) throw new Error('clipboard unavailable')
      await clipboard.writeText(result.text)
      status = 'Mermaid copied.'
    } catch {
      status = 'Copy unavailable. Select the Mermaid text and copy it manually.'
    }
  }

  function downloadMermaid() {
    if (!result.text) return
    try {
      if (typeof URL.createObjectURL !== 'function') throw new Error('download unavailable')
      const blob = new Blob([result.text], { type: 'text/plain;charset=utf-8' })
      const url = URL.createObjectURL(blob)
      const anchor = document.createElement('a')
      anchor.href = url
      anchor.download = 'relationship-graph.mmd'
      document.body.appendChild(anchor)
      anchor.click()
      anchor.remove()
      URL.revokeObjectURL(url)
      status = 'Mermaid download started.'
    } catch {
      status = 'Download unavailable. Select the Mermaid text and save it manually.'
    }
  }
</script>

<section class="relationship-export" aria-labelledby="relationship-export-title">
  <h3 id="relationship-export-title">Export relationships</h3>
  <p class="note">
    Exports the currently visible cast and relationships at this scope as Mermaid text
    ({MERMAID_MAX_NODES} nodes and {MERMAID_MAX_EDGES} edges maximum). Labels are escaped, so a
    character name cannot inject Mermaid directives.
  </p>
  <p class="counts">
    {result.nodeCount} {result.nodeCount === 1 ? 'node' : 'nodes'} · {result.edgeCount}
    {result.edgeCount === 1 ? 'edge' : 'edges'}
  </p>
  {#if result.warning}
    <p class="warning">Warning: {result.warning}</p>
  {/if}
  {#if result.error}
    <p class="error" role="alert">{result.error}</p>
  {/if}
  <div class="preview" bind:this={previewAnchor} data-testid="mermaid-preview">
    {#if previewSvg}
      <div
        class="preview-svg"
        role="img"
        aria-label="Relationship diagram preview with {result.nodeCount}
          {result.nodeCount === 1 ? 'node' : 'nodes'} and {result.edgeCount}
          {result.edgeCount === 1 ? 'edge' : 'edges'}. The Mermaid code below
          is the same graph as text."
      >
        {@html previewSvg}
      </div>
    {/if}
    {#if previewMessage}
      <p class="preview-status" aria-live="polite">{previewMessage}</p>
    {/if}
    {#if result.text && result.nodeCount > 0 && previewState !== 'ready' && previewState !== 'loading'}
      <button
        type="button"
        class="tool preview-button"
        onclick={() => {
          previewVisible = true
          // An explicit click retries even the same text.
          attemptedKey = ''
          if (result.text) void renderPreview(result.text)
        }}
      >
        Render diagram preview
      </button>
    {/if}
  </div>
  <!-- A <pre>, not a <textarea>: the export text is read/copy
       selected output, and a second textbox role would collide
       with the Ask box's accessible name in the host app. -->
  <pre
    id="mermaid-export-text"
    class="mermaid-text"
    aria-label="Mermaid graph text"
    aria-describedby="mermaid-export-status"
  >{result.text ?? ''}</pre>
  <div class="actions">
    <button type="button" class="tool" disabled={!result.text} onclick={downloadMermaid}>
      Download Mermaid
    </button>
    <button type="button" class="tool" disabled={!result.text} onclick={() => void copyMermaid()}>
      Copy Mermaid
    </button>
  </div>
  <p id="mermaid-export-status" class="status" aria-live="polite">{status}</p>
</section>

<style>
  .relationship-export {
    margin-top: 20px;
    border-top: 1px solid var(--line);
    padding-top: 16px;
  }
  .relationship-export h3 {
    font-size: 18px;
    margin-bottom: 10px;
  }
  .note,
  .counts {
    color: var(--dim);
    font-size: 13px;
  }
  .warning {
    color: var(--accent);
    font-size: 14px;
    font-weight: 600;
  }
  .error {
    color: var(--accent);
    font-size: 14px;
  }
  .preview {
    margin-bottom: 10px;
  }
  .preview-svg {
    overflow: auto;
    max-height: 70vh;
    border: 1px solid var(--line);
    border-radius: 8px;
    background: var(--surface);
    padding: 8px 10px;
  }
  /* Natural size, never shrunk to the panel: a wide graph scrolls
     sideways so its labels stay readable; a small one fills the width. */
  .preview-svg :global(svg) {
    display: block;
    max-width: none !important;
    min-width: 100%;
    height: auto;
  }
  .preview-status {
    font-size: 13px;
    color: var(--accent);
    margin: 0 0 8px;
  }
  .preview-button {
    margin-bottom: 2px;
  }
  .mermaid-text {
    width: 100%;
    min-height: 8lh;
    overflow: auto;
    white-space: pre;
    font-family: ui-monospace, monospace;
    font-size: 12px;
    border: 1px solid var(--line);
    border-radius: 8px;
    background: var(--surface);
    color: var(--text);
    padding: 8px 10px;
  }
  .actions {
    display: flex;
    flex-wrap: wrap;
    gap: 8px;
    margin-top: 10px;
  }
  .tool {
    border: 1px solid var(--line);
    border-radius: 8px;
    padding: 6px 10px;
    font-size: 13px;
    color: var(--text);
    background: var(--surface);
  }
  .tool:hover:enabled {
    background: var(--sunken);
  }
  .tool:disabled {
    opacity: 0.55;
  }
  .status {
    min-height: 1.2em;
    font-size: 13px;
    color: var(--accent);
    margin: 8px 0 0;
  }
</style>
