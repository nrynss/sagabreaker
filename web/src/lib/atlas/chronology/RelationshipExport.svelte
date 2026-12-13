<script lang="ts">
  import type { RelationEdge, RelationSceneRef, RelationTransition } from '../relationships/fold'
  import {
    buildRelationshipGraph,
    MERMAID_MAX_EDGES,
    MERMAID_MAX_NODES,
    type RelationshipSliderPosition,
  } from './mermaid'

  let {
    characters = [],
    transitions = [],
    edges,
    scenes = [],
    slider,
    scopeKey,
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
  } = $props()

  let status = $state('')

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
    }
  })

  const result = $derived(
    buildRelationshipGraph({ characters, transitions, edges, scenes, slider }),
  )

  async function copyMermaid() {
    if (!result.text) return
    try {
      const clipboard = navigator.clipboard
      if (!clipboard?.writeText) throw new Error('clipboard unavailable')
      await clipboard.writeText(result.text)
      status = 'Mermaid copied.'
    } catch {
      status = 'Copy unavailable — select the Mermaid text and copy it manually.'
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
      status = 'Download unavailable — select the Mermaid text and save it manually.'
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
