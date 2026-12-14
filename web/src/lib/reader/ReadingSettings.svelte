<script lang="ts">
  import { tick } from 'svelte'
  import { Type, X } from '@lucide/svelte'
  import {
    type LineSpacing,
    type Margins,
    type PageTheme,
    type ReadingSettings,
    type TextSize,
  } from './reading-settings'

  let {
    settings,
    onChange,
  }: {
    settings: ReadingSettings
    onChange: (next: ReadingSettings) => void
  } = $props()

  let open = $state(false)
  let trigger: HTMLButtonElement
  let panel = $state<HTMLDivElement>()
  let top = $state(0)
  let left = $state(0)

  const sizes: { value: TextSize; label: string }[] = [
    { value: 'small', label: 'Small' },
    { value: 'medium', label: 'Medium' },
    { value: 'large', label: 'Large' },
  ]
  const spacings: { value: LineSpacing; label: string }[] = [
    { value: 'compact', label: 'Compact' },
    { value: 'cozy', label: 'Cozy' },
    { value: 'roomy', label: 'Roomy' },
  ]
  const marginOptions: { value: Margins; label: string }[] = [
    { value: 'narrow', label: 'Narrow' },
    { value: 'medium', label: 'Medium' },
    { value: 'wide', label: 'Wide' },
  ]
  const themes: { value: PageTheme; label: string }[] = [
    { value: 'light', label: 'Light' },
    { value: 'sepia', label: 'Sepia' },
    { value: 'dark', label: 'Dark' },
  ]

  function place() {
    const rect = trigger.getBoundingClientRect()
    const width = 286
    const height = 340
    left = Math.min(Math.max(8, rect.right - width), Math.max(8, window.innerWidth - width - 8))
    const below = rect.bottom + 8
    top = below + height > window.innerHeight ? Math.max(8, rect.top - height - 8) : below
  }

  // A fixed popover still lives inside the scrolling pane's DOM;
  // focusing a control would scroll that pane. Move it to <body> so
  // it escapes the container visually and for focus/keyboard use.
  function portal(node: HTMLElement) {
    document.body.appendChild(node)
    return {
      destroy() {
        node.remove()
      },
    }
  }

  function panelControls(): HTMLElement[] {
    if (!panel) return []
    return Array.from(
      panel.querySelectorAll<HTMLElement>(
        'button:not([disabled]), [href], input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])',
      ),
    )
  }

  function toggle() {
    if (open) {
      open = false
      return
    }
    place()
    open = true
    // Move focus into the non-modal popover so keyboard users land on
    // its first control rather than continuing through the page.
    void tick().then(() => panelControls()[0]?.focus())
  }

  function close() {
    open = false
    trigger.focus()
  }

  function choose<K extends keyof ReadingSettings>(key: K, value: ReadingSettings[K]) {
    if (settings[key] === value) return
    onChange({ ...settings, [key]: value })
  }

  function onWindowClick(event: MouseEvent) {
    if (!open) return
    const target = event.target as Node
    if (!panel?.contains(target) && !trigger?.contains(target)) open = false
  }

  function onWindowKey(event: KeyboardEvent) {
    if (!open) return
    if (event.key === 'Escape') {
      close()
      return
    }
    // Non-modal, but focus stays in the popover while it is open:
    // Tab from the last control wraps to the first (and Shift+Tab back).
    if (event.key !== 'Tab') return
    const controls = panelControls()
    if (!controls.length) return
    const first = controls[0]
    const last = controls[controls.length - 1]
    const active = document.activeElement
    if (event.shiftKey && (active === first || !panel?.contains(active))) {
      event.preventDefault()
      last.focus()
    } else if (!event.shiftKey && (active === last || !panel?.contains(active))) {
      event.preventDefault()
      first.focus()
    }
  }
</script>

<svelte:window onclick={onWindowClick} onkeydown={onWindowKey} />

<button
  bind:this={trigger}
  class="icon settings-trigger"
  class:active={open}
  aria-label="Reading settings"
  aria-expanded={open}
  title="Reading settings"
  onclick={toggle}
>
  <Type size={18} />
</button>

{#if open}
  <div
    bind:this={panel}
    use:portal
    class="settings-panel"
    role="dialog"
    aria-modal="false"
    aria-label="Reading settings"
    style:top="{top}px"
    style:left="{left}px"
  >
    <div class="panel-head">
      <h2>Reading settings</h2>
      <button class="icon" aria-label="Close reading settings" onclick={close}>
        <X size={16} />
      </button>
    </div>
    <div class="group">
      <span class="group-label" id="settings-size">Text size</span>
      <div class="segmented" role="group" aria-labelledby="settings-size">
        {#each sizes as option}
          <button
            aria-pressed={settings.textSize === option.value}
            onclick={() => choose('textSize', option.value)}>{option.label}</button
          >
        {/each}
      </div>
    </div>
    <div class="group">
      <span class="group-label" id="settings-spacing">Line spacing</span>
      <div class="segmented" role="group" aria-labelledby="settings-spacing">
        {#each spacings as option}
          <button
            aria-pressed={settings.lineSpacing === option.value}
            onclick={() => choose('lineSpacing', option.value)}>{option.label}</button
          >
        {/each}
      </div>
    </div>
    <div class="group">
      <span class="group-label" id="settings-margins">Margins</span>
      <div class="segmented" role="group" aria-labelledby="settings-margins">
        {#each marginOptions as option}
          <button
            aria-pressed={settings.margins === option.value}
            onclick={() => choose('margins', option.value)}>{option.label}</button
          >
        {/each}
      </div>
    </div>
    <div class="group">
      <span class="group-label" id="settings-theme">Page theme</span>
      <div class="segmented themes" role="group" aria-labelledby="settings-theme">
        {#each themes as option}
          <button
            aria-pressed={settings.theme === option.value}
            onclick={() => choose('theme', option.value)}
          >
            <span class="swatch {option.value}" aria-hidden="true"></span>{option.label}
          </button>
        {/each}
      </div>
    </div>
  </div>
{/if}
