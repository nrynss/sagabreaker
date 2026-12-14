<script lang="ts">
  import Diagram from './Diagram.svelte'
</script>

<Diagram
  id="parts"
  title="A work too long for one call"
  description="A flow from top to bottom. The permitted text is too long for one call, so your limit is applied first and the text is then cut at volume or chapter breaks. Four parts are drawn in a two-by-two grid, each labelled as its own call with its own check. A rule under them says the cost is reserved for all of it before the first call. One last call then combines the checked results and never sees the book. The last block says the reader is told that Savant read this in N parts. A note under the drawing says a failed part is named and finished parts are kept."
  caption="Two to four parts, each checked against its own text, and one last call that only chooses among what was already checked."
  height={450}
>
  <defs>
    <marker
      id="parts-arrow"
      viewBox="0 0 10 10"
      refX="9"
      refY="5"
      markerWidth="6"
      markerHeight="6"
      orient="auto"
    >
      <path d="M0 0 10 5 0 10z" class="fill-dim" />
    </marker>
  </defs>

  <rect class="box" x="20" y="16" width="320" height="60" rx="9" />
  <text class="t-strong" x="32" y="42">Too long for one call</text>
  <text x="32" y="61">the limit applies first, then the cut</text>

  <path class="arrow" d="M180 76V100" marker-end="url(#parts-arrow)" />

  <rect class="box-savant" x="20" y="100" width="150" height="52" rx="8" />
  <text class="t-strong" x="34" y="124">Part 1</text>
  <text class="t-small" x="34" y="142">own call, own check</text>

  <rect class="box-savant" x="190" y="100" width="150" height="52" rx="8" />
  <text class="t-strong" x="204" y="124">Part 2</text>
  <text class="t-small" x="204" y="142">own call, own check</text>

  <rect class="box-savant" x="20" y="160" width="150" height="52" rx="8" />
  <text class="t-strong" x="34" y="184">Part 3</text>
  <text class="t-small" x="34" y="202">own call, own check</text>

  <rect class="box-savant" x="190" y="160" width="150" height="52" rx="8" />
  <text class="t-strong" x="204" y="184">Part 4</text>
  <text class="t-small" x="204" y="202">own call, own check</text>

  <path class="rule" d="M20 224H340" />
  <text class="t-small t-dim t-mid" x="180" y="242">cost reserved for all of it, before the first call</text>

  <path class="arrow" d="M180 252V274" marker-end="url(#parts-arrow)" />

  <rect class="box-savant" x="20" y="274" width="320" height="60" rx="9" />
  <text class="t-strong" x="32" y="300">One last call combines</text>
  <text x="32" y="319">the checked results &mdash; never the book</text>

  <path class="arrow" d="M180 334V358" marker-end="url(#parts-arrow)" />

  <rect class="box" x="20" y="358" width="320" height="60" rx="9" />
  <text class="t-strong" x="32" y="384">The reader is told</text>
  <text x="32" y="403">Savant read this in N parts</text>

  <text class="t-small t-dim" x="20" y="438">A failed part is named; finished parts are kept.</text>
</Diagram>
