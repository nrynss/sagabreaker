<script lang="ts">
  import Diagram from './Diagram.svelte'
</script>

<Diagram
  id="sys"
  title="The whole system"
  description="Four blocks, top to bottom. Your browser, the reader, sits at the top. Below it the Go service, which applies your limit, checks quotes and saves results. In the middle, drawn larger than the rest, SubQ Savant, the model, which reads the whole permitted text in one call. At the bottom, side by side, SQLite, holding works, chapters, the atlas, quotes and charges, and the stored originals, the book text you opened. Arrows join the browser to the service and the service to Savant; a line down the left edge joins the service to the two stores."
  caption="Savant reads the text; our code applies your limit, checks every quote and keeps the results."
  height={410}
>
  <defs>
    <marker
      id="sys-arrow"
      viewBox="0 0 10 10"
      refX="9"
      refY="5"
      markerWidth="6"
      markerHeight="6"
      orient="auto-start-reverse"
    >
      <path d="M0 0 10 5 0 10z" class="fill-dim" />
    </marker>
  </defs>

  <rect class="box" x="40" y="16" width="300" height="60" rx="9" />
  <text class="t-strong" x="52" y="41">Your browser</text>
  <text x="52" y="61">the reader: book text, atlas, Ask</text>

  <path class="arrow" d="M190 76V104" marker-start="url(#sys-arrow)" marker-end="url(#sys-arrow)" />
  <text class="t-small t-dim" x="202" y="94">asks, answers</text>

  <rect class="box" x="40" y="104" width="300" height="60" rx="9" />
  <text class="t-strong" x="52" y="129">Go service &mdash; one binary</text>
  <text x="52" y="149">applies the limit, checks quotes, saves</text>

  <path class="arrow" d="M190 164V196" marker-start="url(#sys-arrow)" marker-end="url(#sys-arrow)" />
  <text class="t-small t-dim" x="202" y="184">permitted text + question</text>

  <rect class="box-savant" x="40" y="196" width="300" height="92" rx="9" />
  <rect class="box-savant-inner" x="45" y="201" width="290" height="82" rx="6" />
  <text class="t-big" x="52" y="226">SubQ Savant</text>
  <text x="52" y="247">the model &middot; 4M-token window</text>
  <text x="52" y="267">reads the whole permitted text in one call</text>

  <path class="arrow" d="M40 134H22V353H40" marker-end="url(#sys-arrow)" />

  <rect class="box" x="40" y="320" width="145" height="66" rx="9" />
  <text class="t-strong" x="52" y="344">SQLite</text>
  <text class="t-small" x="52" y="362">works, chapters,</text>
  <text class="t-small" x="52" y="377">atlas, quotes, charges</text>

  <rect class="box" x="195" y="320" width="145" height="66" rx="9" />
  <text class="t-strong" x="207" y="344">Stored originals</text>
  <text class="t-small" x="207" y="362">the book text</text>
  <text class="t-small" x="207" y="377">you opened</text>
</Diagram>
