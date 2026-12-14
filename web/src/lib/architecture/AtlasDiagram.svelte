<script lang="ts">
  import Diagram from './Diagram.svelte'
</script>

<Diagram
  id="atlas"
  title="Building the atlas"
  description="A flow from top to bottom. Extraction starts as a background job. The overview stage asks Savant for the cast, beats and threads of the permitted text. Every quote in what comes back is checked against the book inside your limit; three outcomes are listed side by side — exact, which is kept, and ambiguous and rejected, which refuse the candidate. What survives is saved, and reading it back makes no call to Savant. A dashed arrow leads to three later stages, drawn side by side: beats, what changed; scenes, who was there; and continuity, hypotheses."
  caption="Nothing is published until its quotes are found in the book, and a saved atlas is read back for free."
  height={470}
>
  <defs>
    <marker
      id="atlas-arrow"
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
  <text class="t-strong" x="32" y="42">Extraction starts</text>
  <text x="32" y="61">a background job, never in your way</text>

  <path class="arrow" d="M180 76V100" marker-end="url(#atlas-arrow)" />

  <rect class="box" x="20" y="100" width="320" height="60" rx="9" />
  <text class="t-strong" x="32" y="126">Overview stage</text>
  <text x="32" y="145">Savant returns cast, beats, threads</text>

  <path class="arrow" d="M180 160V184" marker-end="url(#atlas-arrow)" />

  <rect class="box" x="20" y="184" width="320" height="60" rx="9" />
  <text class="t-strong" x="32" y="210">Every quote is checked</text>
  <text x="32" y="229">against the book, inside your limit</text>

  <rect class="box-yes" x="20" y="252" width="100" height="44" rx="8" />
  <text class="t-strong" x="32" y="272">exact</text>
  <text class="t-small" x="32" y="288">kept</text>

  <rect class="box-dashed" x="130" y="252" width="100" height="44" rx="8" />
  <text class="t-strong" x="142" y="272">ambiguous</text>
  <text class="t-small" x="142" y="288">refused</text>

  <rect class="box-dashed" x="240" y="252" width="100" height="44" rx="8" />
  <text class="t-strong" x="252" y="272">rejected</text>
  <text class="t-small" x="252" y="288">refused</text>

  <path class="arrow" d="M180 296V320" marker-end="url(#atlas-arrow)" />

  <rect class="box" x="20" y="320" width="320" height="60" rx="9" />
  <text class="t-strong" x="32" y="346">Saved</text>
  <text x="32" y="365">reads come back with no call to Savant</text>

  <path class="arrow arrow-dashed" d="M180 380V404" marker-end="url(#atlas-arrow)" />
  <text class="t-small t-dim" x="192" y="396">later stages</text>

  <rect class="box" x="20" y="404" width="100" height="48" rx="8" />
  <text class="t-strong t-mid" x="70" y="425">beats</text>
  <text class="t-small t-dim t-mid" x="70" y="442">what changed</text>

  <rect class="box" x="130" y="404" width="100" height="48" rx="8" />
  <text class="t-strong t-mid" x="180" y="425">scenes</text>
  <text class="t-small t-dim t-mid" x="180" y="442">who was there</text>

  <rect class="box" x="240" y="404" width="100" height="48" rx="8" />
  <text class="t-strong t-mid" x="290" y="425">continuity</text>
  <text class="t-small t-dim t-mid" x="290" y="442">hypotheses</text>
</Diagram>
