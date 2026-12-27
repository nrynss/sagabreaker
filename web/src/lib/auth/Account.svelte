<script lang="ts">
  import type { FetchLike } from '../atlas/storyline/api'
  import { startEmailSignIn, verifyEmailSignIn, signOut } from './api'
  import { track } from '../posthog'

  /**
   * Header sign-in control (T9.1): hidden unless the server reports
   * email sign-in enabled. Signed out: "Sign in with email" opens a
   * small panel — email field, then a single paste-friendly code
   * field. Signed in: an account chip (the stored address) with
   * Sign out. All session truth lives server-side (cookies); this
   * component only mirrors the host app's session state props and
   * reports transitions back through the callbacks.
   */
  interface Props {
    emailEnabled: boolean
    accountEmail: string | null
    onSignedIn: (email: string) => void
    onSignedOut: () => void
    fetchFn?: FetchLike
  }
  let { emailEnabled, accountEmail, onSignedIn, onSignedOut, fetchFn }: Props = $props()

  let open = $state(false)
  let email = $state('')
  let code = $state('')
  let stage = $state<'email' | 'code'>('email')
  let busy = $state(false)
  let error = $state('')

  async function submitStart(event: SubmitEvent) {
    event.preventDefault()
    if (busy || !email.trim()) return
    busy = true
    error = ''
    try {
      await startEmailSignIn(email.trim(), fetchFn)
      track('sign_in_code_requested')
      stage = 'code'
    } catch {
      error = 'Could not send a code. Check the address and try again.'
    }
    busy = false
  }

  async function submitVerify(event: SubmitEvent) {
    event.preventDefault()
    if (busy || !code.trim()) return
    busy = true
    error = ''
    try {
      const verified = await verifyEmailSignIn(email.trim(), code.trim(), fetchFn)
      open = false
      code = ''
      stage = 'email'
      onSignedIn(verified.email)
    } catch {
      error = 'That code is not right, has expired or has been used up.'
    }
    busy = false
  }

  async function submitSignOut() {
    if (busy) return
    busy = true
    error = ''
    try {
      await signOut(fetchFn)
    } catch {
      // The revoke did not reach the server: keep the signed-in
      // chip (the session is still live server-side) and say so.
      // Only a server-confirmed sign-out clears the local state.
      error = 'Sign-out did not reach the server. You are still signed in.'
      busy = false
      return
    }
    busy = false
    onSignedOut()
  }
</script>

{#if accountEmail}
  <span class="account-chip">
    <span class="account-email" title="Signed in">{accountEmail}</span>
    <button type="button" class="account-signout" disabled={busy} onclick={submitSignOut}>
      Sign out
    </button>
    {#if error}<span class="account-error" role="alert">{error}</span>{/if}
  </span>
{:else if emailEnabled}
  <div class="account">
    <button
      type="button"
      class="account-toggle"
      aria-expanded={open}
      onclick={() => {
        open = !open
        error = ''
      }}
    >
      Sign in with email
    </button>
    {#if open}
      <div class="account-panel">
        {#if stage === 'email'}
          <form onsubmit={submitStart}>
            <label>
              Email
              <input
                type="email"
                aria-label="Email"
                autocomplete="email"
                required
                bind:value={email}
              />
            </label>
            <button type="submit" disabled={busy || !email.trim()}>
              {busy ? 'Sending…' : 'Send code'}
            </button>
          </form>
        {:else}
          <form onsubmit={submitVerify}>
            <label>
              Sign-in code
              <input
                type="text"
                aria-label="Sign-in code"
                autocomplete="one-time-code"
                inputmode="numeric"
                required
                bind:value={code}
              />
            </label>
            <button type="submit" disabled={busy || !code.trim()}>
              {busy ? 'Verifying…' : 'Verify code'}
            </button>
          </form>
          <button
            type="button"
            class="account-back"
            onclick={() => {
              stage = 'email'
              code = ''
              error = ''
            }}
          >
            Use a different email
          </button>
        {/if}
        {#if error}<span class="account-error" role="alert">{error}</span>{/if}
      </div>
    {/if}
  </div>
{/if}

<style>
  .account {
    position: relative;
  }
  .account-toggle,
  .account-signout {
    font-size: 14px;
    font-weight: 550;
    padding: 6px 10px;
    border-radius: 8px;
    color: var(--dim);
  }
  .account-toggle:hover,
  .account-signout:hover {
    background: var(--sunken);
  }
  .account-chip {
    display: flex;
    align-items: center;
    gap: 8px;
    font-size: 14px;
  }
  .account-email {
    color: var(--dim);
    max-width: 220px;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
  }
  .account-panel {
    position: absolute;
    right: 0;
    top: calc(100% + 10px);
    z-index: 40;
    min-width: 270px;
    display: flex;
    flex-direction: column;
    gap: 8px;
    padding: 14px;
    border: 1px solid var(--line);
    border-radius: 12px;
    background: var(--surface);
    box-shadow: 0 12px 32px rgb(0 0 0 / 18%);
  }
  .account-panel form {
    display: flex;
    flex-direction: column;
    gap: 8px;
    align-items: stretch;
  }
  .account-panel label {
    display: flex;
    flex-direction: column;
    gap: 4px;
    font-size: 13px;
    color: var(--dim);
  }
  .account-back {
    align-self: flex-start;
    font-size: 13px;
    color: var(--dim);
    text-decoration: underline;
  }
  .account-error {
    font-size: 13px;
    color: var(--accent);
  }
</style>
