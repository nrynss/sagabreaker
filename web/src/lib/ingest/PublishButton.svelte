<script lang="ts">
  import { publishWork, type PublishReceipt } from './client'
  import { track } from '../posthog'

  /**
   * Operator publish affordance (T9.2) for the header work switcher.
   * Rendered only when the server reported this signed-in account
   * as an operator (`/auth/session` `operator:true`) and a remote
   * work is open; the endpoint re-checks the allowlist and exact
   * ownership server-side, so a stale or forged client state can at
   * most produce the generic refusal shown here. Publishing is
   * idempotent server-side; a repeat success reports the same
   * published state.
   */
  let {
    workId,
    operator,
    publishFn,
  }: {
    workId: string | null
    operator: boolean
    /** Injectable publish call (tests); defaults to the real client. */
    publishFn?: (workId: string) => Promise<PublishReceipt>
  } = $props()

  let published = $state(false)
  let busy = $state(false)
  let error = $state('')

  let lastWorkId: string | null = null
  $effect.pre(() => {
    if (workId !== lastWorkId) {
      lastWorkId = workId
      published = false
      busy = false
      error = ''
    }
  })

  async function publish() {
    if (!workId || busy) return
    busy = true
    error = ''
    try {
      const run = publishFn ?? ((id: string) => publishWork(id))
      await run(workId)
      published = true
      track('work_published', { work_id: workId })
    } catch (e) {
      error = e instanceof Error && e.message ? e.message : 'Publish unavailable.'
    } finally {
      busy = false
    }
  }
</script>

{#if operator && workId}
  <span class="publish">
    {#if published}
      <span class="publish-done" role="status">Published, visible to everyone</span>
    {:else}
      <button type="button" class="publish-button" disabled={busy} onclick={() => void publish()}>
        {busy ? 'Publishing…' : 'Publish'}
      </button>
    {/if}
    {#if error}<span class="publish-error" role="alert">{error}</span>{/if}
  </span>
{/if}

<style>
  .publish {
    display: inline-flex;
    align-items: center;
    gap: 8px;
  }
  .publish-button {
    font-size: 14px;
    font-weight: 600;
    color: var(--accent);
    padding: 9px 12px;
    border-radius: 8px;
    border: 1px solid var(--line);
    background: var(--surface);
    white-space: nowrap;
  }
  .publish-button:hover:enabled {
    background: var(--accent-soft);
  }
  .publish-button:disabled {
    opacity: 0.55;
  }
  .publish-done {
    font-size: 13px;
    font-weight: 600;
    color: var(--accent);
    white-space: nowrap;
  }
  .publish-error {
    font-size: 13px;
    color: var(--accent);
  }
</style>
