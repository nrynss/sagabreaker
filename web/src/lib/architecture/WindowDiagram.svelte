<script lang="ts">
  import Diagram from './Diagram.svelte'
</script>

<Diagram
  id="win"
  title="One call against fragments"
  description="Two bars of the same width. The top bar is Savant's four-million-token window. About the left third of it is filled and labelled 30%: the King James Bible, 1,209,002 tokens, sent in one call and answered in 31 seconds. The rest of the bar is labelled room for the answer and Savant's reasoning. The bottom bar is the same book cut into chunks: three small pieces are filled and labelled as the only fragments that reach the model, and the rest of the book is dashed and labelled as never read."
  caption="The whole book is what Savant reads; the window still has to hold the answer and its reasoning."
  height={300}
>
  <text class="t-strong" x="20" y="14">Savant&rsquo;s window &mdash; 4,000,000 tokens</text>

  <rect class="box" x="20" y="26" width="320" height="36" rx="7" />
  <rect class="box-yes" x="20" y="26" width="97" height="36" rx="7" />
  <text class="t-strong t-mid" x="68" y="49">30%</text>
  <text class="t-small t-dim" x="127" y="42">room for the answer</text>
  <text class="t-small t-dim" x="127" y="57">and Savant&rsquo;s reasoning</text>

  <path class="tick" d="M68 62V78" />
  <text class="t-strong" x="20" y="94">The King James Bible</text>
  <text x="20" y="112">1,209,002 tokens in one call</text>
  <text class="t-small t-dim" x="20" y="128">answered in 31 seconds</text>

  <path class="rule" d="M20 150H340" />

  <text class="t-strong" x="20" y="172">The usual way: cut the book up</text>
  <text class="t-strong" x="20" y="190">and retrieve a few pieces</text>

  <rect class="box-dashed" x="20" y="204" width="320" height="36" rx="7" />
  <rect class="box-yes" x="30" y="204" width="24" height="36" rx="5" />
  <rect class="box-yes" x="78" y="204" width="24" height="36" rx="5" />
  <rect class="box-yes" x="126" y="204" width="24" height="36" rx="5" />
  <text class="t-small t-dim" x="168" y="226">the rest of the book</text>

  <text x="20" y="260">Only these fragments reach the model</text>
  <text class="t-small t-dim" x="20" y="278">Everything else is never read</text>
</Diagram>
