<script lang="ts">
  import Illustration from './Illustration.svelte'
  import type { AtlasIllustration } from './api'

  let {
    portraits = [],
    selectedCharacterId = null,
    onOpen,
  }: {
    portraits?: AtlasIllustration[]
    selectedCharacterId?: string | null
    onOpen?: (illustration: AtlasIllustration) => void
  } = $props()
</script>

{#if portraits.length}
  <section class="portraits" aria-label="Character portraits drawn by Savant">
    <h3>Characters, drawn</h3>
    <ul>
      {#each portraits as portrait (portrait.id)}
        <li class:selected={!!portrait.character_id && portrait.character_id === selectedCharacterId}>
          {#if portrait.character_name}<p class="who">{portrait.character_name}</p>{/if}
          <Illustration illustration={portrait} size="portrait" {onOpen} />
        </li>
      {/each}
    </ul>
  </section>
{/if}

<style>
  .portraits {
    margin-top: 18px;
  }
  h3 {
    font-size: 15px;
    margin: 0 0 8px;
  }
  ul {
    list-style: none;
    margin: 0;
    padding: 0;
    display: grid;
    grid-template-columns: repeat(auto-fill, minmax(15rem, 1fr));
    gap: 10px;
  }
  li {
    margin: 0;
    padding: 8px;
    border: 1px solid var(--line);
    border-radius: 10px;
    background: var(--ground);
  }
  li.selected {
    border-color: var(--teal);
    background: var(--sunken);
  }
  .who {
    margin: 0 0 4px;
    font: 600 13px/1.3 'DM Sans Variable', sans-serif;
    color: var(--text);
  }
</style>
