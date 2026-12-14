<script lang="ts">
  import Diagram from './Diagram.svelte'
</script>

<Diagram
  id="win"
  title="One call against fragments"
  description="Three bars of the same width. The top bar is Savant's four-million-token window, filled almost to the end and labelled 91%: the Mahabharata, 3.63 million tokens, sent in one call and answered in 126 seconds. The small space left is labelled room for the answer. The second bar is the same window filled to 30%: the King James Bible, 1,209,002 tokens, answered in 31 seconds. The bottom bar is a book cut into chunks: three small pieces are filled and labelled as the only fragments that reach the model, and the rest of the book is dashed and labelled as never read."
  caption="The whole book is what Savant reads; the window still has to hold the answer and its reasoning."
  height={352}
>
  <text class="t-strong" x="20" y="14">Savant&rsquo;s window: 4,000,000 tokens</text>

  <rect class="box" x="20" y="26" width="320" height="36" rx="7" />
  <rect class="box-yes" x="20" y="26" width="290" height="36" rx="7" />
  <text class="t-strong t-mid" x="165" y="49">91%</text>
  <text class="t-small t-dim" x="340" y="80" text-anchor="end">room for the answer</text>
  <path class="tick" d="M325 62V68" />

  <path class="tick" d="M68 62V78" />
  <text class="t-strong" x="20" y="94">The Mahabharata</text>
  <text x="20" y="112">3.63 million tokens in one call</text>
  <text class="t-small t-dim" x="20" y="128">answered in 126 seconds</text>

  <rect class="box" x="20" y="146" width="320" height="36" rx="7" />
  <rect class="box-yes" x="20" y="146" width="97" height="36" rx="7" />
  <text class="t-strong t-mid" x="68" y="169">30%</text>
  <text class="t-small" x="127" y="161">The King James Bible</text>
  <text class="t-small t-dim" x="127" y="176">1,209,002 tokens, 31 seconds</text>

  <path class="rule" d="M20 202H340" />

  <text class="t-strong" x="20" y="224">The usual way: cut the book up</text>
  <text class="t-strong" x="20" y="242">and retrieve a few pieces</text>

  <rect class="box-dashed" x="20" y="256" width="320" height="36" rx="7" />
  <rect class="box-yes" x="30" y="256" width="24" height="36" rx="5" />
  <rect class="box-yes" x="78" y="256" width="24" height="36" rx="5" />
  <rect class="box-yes" x="126" y="256" width="24" height="36" rx="5" />
  <text class="t-small t-dim" x="168" y="278">the rest of the book</text>

  <text x="20" y="312">Only these fragments reach the model</text>
  <text class="t-small t-dim" x="20" y="330">Everything else is never read</text>
</Diagram>
