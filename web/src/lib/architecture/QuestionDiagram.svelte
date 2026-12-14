<script lang="ts">
  import Diagram from './Diagram.svelte'
</script>

<Diagram
  id="ask"
  title="A question, from asking to a verified quote"
  description="Four numbered steps, top to bottom. Step one: your limit is applied first, so only chapters one to N are in scope. Step two: one call to Savant carries the permitted text and your question. Step three: every quote is checked against the book inside your limit, and three outcomes are listed side by side — exact, which links to the passage, and ambiguous and rejected, which do not. Step four: the passage opens in place with the exact words highlighted. A note under the drawing says that if the text cannot support an answer, the reader says so."
  caption="One call out, and nothing becomes a link until our code has found its words in the book."
  height={420}
>
  <defs>
    <marker
      id="ask-arrow"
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
  <circle class="badge" cx="46" cy="46" r="13" />
  <text class="t-strong t-mid" x="46" y="51">1</text>
  <text class="t-strong" x="70" y="42">Your limit is applied first</text>
  <text x="70" y="61">only chapters 1 to N are in scope</text>

  <path class="arrow" d="M180 76V100" marker-end="url(#ask-arrow)" />

  <rect class="box" x="20" y="100" width="320" height="60" rx="9" />
  <circle class="badge" cx="46" cy="130" r="13" />
  <text class="t-strong t-mid" x="46" y="135">2</text>
  <text class="t-strong" x="70" y="126">One call to Savant</text>
  <text x="70" y="145">the permitted text and your question</text>

  <path class="arrow" d="M180 160V184" marker-end="url(#ask-arrow)" />

  <rect class="box" x="20" y="184" width="320" height="60" rx="9" />
  <circle class="badge" cx="46" cy="214" r="13" />
  <text class="t-strong t-mid" x="46" y="219">3</text>
  <text class="t-strong" x="70" y="210">Every quote is checked</text>
  <text x="70" y="229">against the book, inside your limit</text>

  <rect class="box-yes" x="20" y="252" width="100" height="44" rx="8" />
  <text class="t-strong" x="32" y="272">exact</text>
  <text class="t-small" x="32" y="288">links</text>

  <rect class="box-dashed" x="130" y="252" width="100" height="44" rx="8" />
  <text class="t-strong" x="142" y="272">ambiguous</text>
  <text class="t-small" x="142" y="288">no link</text>

  <rect class="box-dashed" x="240" y="252" width="100" height="44" rx="8" />
  <text class="t-strong" x="252" y="272">rejected</text>
  <text class="t-small" x="252" y="288">no link</text>

  <path class="arrow" d="M180 296V320" marker-end="url(#ask-arrow)" />

  <rect class="box" x="20" y="320" width="320" height="60" rx="9" />
  <circle class="badge" cx="46" cy="350" r="13" />
  <text class="t-strong t-mid" x="46" y="355">4</text>
  <text class="t-strong" x="70" y="346">The passage opens in place</text>
  <text x="70" y="365">the exact words, highlighted</text>

  <text class="t-small t-dim" x="20" y="402">If the text cannot support an answer, the reader says so.</text>
</Diagram>
