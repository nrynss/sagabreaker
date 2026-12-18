<script lang="ts">
  import { voices } from './voices'

  let { limit = voices.length, more = false }: { limit?: number; more?: boolean } = $props()

  const shown = $derived(voices.slice(0, limit))
</script>

<section class="voices" id="voices" aria-labelledby="voices-title">
  <div class="voices-head">
    <p class="eyebrow"><span class="soon">Coming soon</span> Read it in another voice</p>
    <h2 id="voices-title">Me read whole book. Me tell you.</h2>
    <p class="lede">
      Soon Savant will retell a chapter, or a whole book, in a voice you choose, with every line
      linked back to the passage it came from. We asked it for a caveman first. Each original
      below is from the book on our shelf; the caveman lines are Savant&rsquo;s own, unedited.
    </p>
  </div>
  <ul class="cards">
    {#each shown as v}
      <li class="card">
        <blockquote class="original">
          <p>{v.original}</p>
          <footer><cite>{v.book}</cite><span>{v.where}</span></footer>
        </blockquote>
        <p class="caveman"><span class="who" aria-hidden="true">🪨</span><span class="sr-only">In caveman: </span>{v.caveman}</p>
      </li>
    {/each}
  </ul>
  {#if more && limit < voices.length}
    <p class="more"><a href="/future#voices">All {voices.length} lines, caveman style</a></p>
  {/if}
</section>

<style>
  .voices {
    scroll-margin-top: 76px;
    padding: clamp(32px, 5vw, 64px) 0;
    border-top: 1px solid var(--line);
  }
  .voices-head {
    max-width: 68ch;
    margin-bottom: clamp(20px, 3vw, 32px);
  }
  .eyebrow {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 10px;
    margin: 0 0 10px;
    font-size: 13px;
    font-weight: 600;
    letter-spacing: 0.04em;
    text-transform: uppercase;
    color: var(--accent);
  }
  .soon {
    padding: 2px 10px;
    border-radius: 999px;
    background: var(--accent);
    color: var(--ground);
    letter-spacing: 0.06em;
  }
  h2 {
    font:
      600 clamp(30px, 4.4vw, 52px) / 1.08 var(--serif);
    letter-spacing: -0.03em;
    text-wrap: balance;
    margin: 0;
  }
  .lede {
    font-size: clamp(15px, 1.5vw, 18px);
    line-height: 1.65;
    color: var(--dim);
    margin: 14px 0 0;
  }
  .cards {
    list-style: none;
    margin: 0;
    padding: 0;
    display: grid;
    grid-template-columns: repeat(auto-fill, minmax(min(100%, 320px), 1fr));
    gap: 16px;
  }
  .card {
    display: flex;
    flex-direction: column;
    gap: 16px;
    padding: 22px 22px 24px;
    border: 1px solid var(--line);
    border-radius: 14px;
    background: var(--surface);
  }
  .original {
    margin: 0;
    padding-bottom: 16px;
    border-bottom: 1px dashed var(--line);
  }
  .original p {
    margin: 0;
    font:
      italic 400 15px / 1.6 var(--book);
    color: var(--dim);
    white-space: pre-line;
  }
  .original footer {
    display: flex;
    flex-wrap: wrap;
    gap: 4px 8px;
    margin-top: 10px;
    font-size: 12.5px;
    color: var(--dim);
  }
  .original cite {
    font-style: normal;
    font-weight: 600;
    color: var(--text);
  }
  .original footer span::before {
    content: '·';
    margin-right: 8px;
  }
  .caveman {
    margin: 0;
    font:
      650 clamp(19px, 1.9vw, 22px) / 1.35 var(--serif);
    letter-spacing: -0.01em;
    color: var(--accent);
  }
  .who {
    margin-right: 8px;
  }
  .more {
    margin: 20px 0 0;
  }
  .more a {
    color: var(--accent);
    font-weight: 600;
  }
  .sr-only {
    position: absolute;
    width: 1px;
    height: 1px;
    overflow: hidden;
    clip: rect(0 0 0 0);
    white-space: nowrap;
  }
</style>
