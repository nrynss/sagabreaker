<script lang="ts">
  import { segmentAnswerByMentions, type ResolvedMention } from './api'

  let {
    text,
    mentions = [],
    selectedCharacterId = null,
    onSelectCharacter,
  }: {
    text: string
    mentions?: readonly ResolvedMention[]
    selectedCharacterId?: string | null
    onSelectCharacter?: (characterId: string) => void
  } = $props()

  const segments = $derived(segmentAnswerByMentions(text, mentions))
</script>

<p class="answer-mentions">
  {#each segments as segment, i (i)}
    {#if segment.mention?.resolved && segment.mention.character_id}
      <button
        type="button"
        class="mention"
        class:selected={selectedCharacterId === segment.mention.character_id}
        aria-pressed={selectedCharacterId === segment.mention.character_id}
        aria-label={`Select ${segment.text} from the answer`}
        onclick={() => onSelectCharacter?.(segment.mention!.character_id!)}
      >{segment.text}</button>
    {:else if segment.mention}
      <span class="mention-inert" title={segment.mention.ambiguous ? 'Ambiguous name' : undefined}>{segment.text}</span>
    {:else}{segment.text}{/if}
  {/each}
</p>

<style>
  .answer-mentions {
    font: 18px/1.5 var(--serif);
    white-space: pre-wrap;
    margin: 0 0 10px;
  }
  .mention {
    color: var(--accent);
    font: inherit;
    text-decoration: underline;
    text-decoration-thickness: 1px;
    text-underline-offset: 3px;
    padding: 0 1px;
    border-radius: 4px;
  }
  .mention:hover {
    background: var(--sunken);
  }
  .mention.selected {
    background: var(--accent-soft);
    font-weight: 600;
  }
  .mention-inert {
    color: var(--dim);
  }
</style>
