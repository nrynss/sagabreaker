<script lang="ts">
  import { svgDataUrl, type AtlasIllustration } from './api'

  let {
    illustration,
    size = 'scene',
    onOpen,
  }: {
    illustration: AtlasIllustration
    /** Scene drawings are wide; portraits are small beside a name. */
    size?: 'scene' | 'portrait'
    /** Opens the verified quote's passage; absent renders the quote as text. */
    onOpen?: (illustration: AtlasIllustration) => void
  } = $props()

  const src = $derived(svgDataUrl(illustration.svg))
</script>

<figure class="illustration" data-kind={illustration.kind} data-size={size}>
  <!-- An image element with a data: URL, never innerHTML: SVG in an
       image cannot run scripts. The caption is the alt text and is
       repeated below, so nothing depends on the picture alone
       (WCAG 2.2 AA). -->
  <img src={src} alt={illustration.caption} loading="lazy" decoding="async" />
  <figcaption>
    <span class="credit">Drawn by Savant</span>
    <span class="caption">{illustration.caption}</span>
    {#if illustration.quote}
      {#if onOpen}
        <button
          type="button"
          class="quote"
          aria-label={`Open passage in chapter ${illustration.chapter}: ${illustration.quote}`}
          onclick={() => onOpen(illustration)}
        >
          <q>{illustration.quote}</q>
          <span class="chapter">Chapter {illustration.chapter}</span>
        </button>
      {:else}
        <q class="quote-text">{illustration.quote}</q>
      {/if}
    {/if}
  </figcaption>
</figure>

<style>
  .illustration {
    margin: 0;
    padding: 0;
    display: flex;
    flex-direction: column;
    gap: 6px;
    max-width: 100%;
  }
  img {
    display: block;
    width: 100%;
    max-width: 34rem;
    height: auto;
    border: 1px solid var(--line);
    border-radius: 10px;
    background: var(--sunken);
  }
  figcaption {
    display: flex;
    flex-direction: column;
    gap: 2px;
    font-size: 13px;
    line-height: 1.45;
    color: var(--dim);
  }
  .credit {
    font: 600 11px/1.3 'DM Sans Variable', sans-serif;
    letter-spacing: 0.04em;
    text-transform: uppercase;
    color: var(--accent);
  }
  .caption {
    color: var(--text);
  }
  .quote,
  .quote-text {
    margin: 0;
    font-family: var(--serif);
    color: var(--dim);
    text-align: left;
  }
  .quote {
    border: 0;
    background: none;
    padding: 2px 0;
    display: flex;
    flex-wrap: wrap;
    gap: 6px;
    align-items: baseline;
    cursor: pointer;
  }
  .quote:hover q {
    text-decoration: underline;
  }
  .quote:focus-visible {
    outline: 3px solid var(--teal);
    outline-offset: 2px;
    border-radius: 4px;
  }
  .chapter {
    font: 600 12px/1.3 'DM Sans Variable', sans-serif;
    color: var(--teal);
    white-space: nowrap;
  }
  [data-size='portrait'] {
    flex-direction: row;
    align-items: flex-start;
    gap: 8px;
  }
  [data-size='portrait'] img {
    width: 3.5rem;
    height: 3.5rem;
    object-fit: cover;
    flex: none;
    border-radius: 8px;
  }
  [data-size='portrait'] figcaption {
    font-size: 12px;
  }
</style>
