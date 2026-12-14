<script lang="ts">
  import Diagram from './Diagram.svelte'
</script>

<Diagram
  id="safe"
  title="What is never sent, and what a call costs"
  description="Two lists. The first, headed never sent to Savant, has three rows, each marked with a crossed circle: text past your limit, because only the chapters you allowed are sent; a conversation to continue, because no conversation and no previous response is sent; and a wider scope than you chose, because a peek never widens your own session. The second list, headed before a call goes out, has three rows, each marked with a tick: the cost is reserved first, as an upper bound held before dispatch; it is settled from what was used, meaning input, cached input and output; and unpriced calls are blocked, while a call that may be billed is never replayed. A note under the drawing says reading a stored atlas costs nothing."
  caption="The scope you chose is the whole of what is sent, and no call leaves before its cost has been held."
  height={420}
>
  <text class="t-strong" x="20" y="14">Never sent to Savant</text>

  <rect class="box" x="20" y="28" width="320" height="48" rx="8" />
  <circle class="glyph glyph-no" cx="46" cy="52" r="10" />
  <path class="glyph glyph-no" d="M39 59 53 45" />
  <text class="t-strong" x="68" y="48">Text past your limit</text>
  <text class="t-small t-dim" x="68" y="65">only the chapters you allowed are sent</text>

  <rect class="box" x="20" y="84" width="320" height="48" rx="8" />
  <circle class="glyph glyph-no" cx="46" cy="108" r="10" />
  <path class="glyph glyph-no" d="M39 115 53 101" />
  <text class="t-strong" x="68" y="104">A conversation to continue</text>
  <text class="t-small t-dim" x="68" y="121">no conversation, no previous response</text>

  <rect class="box" x="20" y="140" width="320" height="48" rx="8" />
  <circle class="glyph glyph-no" cx="46" cy="164" r="10" />
  <path class="glyph glyph-no" d="M39 171 53 157" />
  <text class="t-strong" x="68" y="160">A wider scope than you chose</text>
  <text class="t-small t-dim" x="68" y="177">a peek never widens your own session</text>

  <text class="t-strong" x="20" y="212">Before a call goes out</text>

  <rect class="box" x="20" y="226" width="320" height="48" rx="8" />
  <path class="glyph" d="M38 251 44 257 55 245" />
  <text class="t-strong" x="68" y="246">The cost is reserved first</text>
  <text class="t-small t-dim" x="68" y="263">an upper bound, held before dispatch</text>

  <rect class="box" x="20" y="282" width="320" height="48" rx="8" />
  <path class="glyph" d="M38 307 44 313 55 301" />
  <text class="t-strong" x="68" y="302">Settled from what was used</text>
  <text class="t-small t-dim" x="68" y="319">input, cached input and output</text>

  <rect class="box" x="20" y="338" width="320" height="48" rx="8" />
  <path class="glyph" d="M38 363 44 369 55 357" />
  <text class="t-strong" x="68" y="358">Unpriced calls are blocked</text>
  <text class="t-small t-dim" x="68" y="375">a call that may be billed is never replayed</text>

  <text class="t-small t-dim" x="20" y="406">Reading a stored atlas costs nothing.</text>
</Diagram>
