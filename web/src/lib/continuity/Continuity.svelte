<script lang="ts">
  import { ArrowUpRight, ChevronDown, ChevronUp } from '@lucide/svelte'
  import {
    continuityKindLabel,
    type ContinuityEvidence,
    type ContinuityFinding,
  } from './api'

  let {
    findings = null,
    error = '',
    onOpenPassage,
    onRetry,
  }: {
    /** Tentative findings at the current stopping point; null = not loaded yet. */
    findings?: ContinuityFinding[] | null
    error?: string
    /** Host opens a passage: (finding, which anchor, evidence). */
    onOpenPassage?: (
      finding: ContinuityFinding,
      which: 'a' | 'b' | 'alternative',
      evidence: ContinuityEvidence,
    ) => void
    onRetry?: () => void | Promise<void>
  } = $props()

  // On demand (T9.30): the column shows one compact line for real
  // findings only. None, a check that has not run, and a check still
  // loading all render nothing at all, so no book carries an empty
  // continuity block. The list opens in place, one click away, and its
  // passage buttons stay wired to the host reader.
  let open = $state(false)
  const count = $derived(findings?.length ?? 0)

  function evidenceLabel(evidence: ContinuityEvidence, which: string): string {
    return (
      'Open passage ' + which + ' in chapter ' + evidence.chapter + ': ' + (evidence.quote || 'evidence')
    )
  }
</script>

{#if count > 0}
  <section class="continuity" aria-label="Possible continuity issues">
    <button
      class="continuity-line"
      aria-expanded={open}
      onclick={() => (open = !open)}
    >
      <span class="count">{count}</span>
      <span>possible continuity {count === 1 ? 'issue' : 'issues'}</span>
      <span class="chev">
        {#if open}<ChevronUp size={15} aria-hidden="true" />{:else}<ChevronDown
            size={15}
            aria-hidden="true"
          />{/if}
      </span>
    </button>
    {#if open}
      <div class="continuity-body">
        <p class="note">Hypotheses to check, not verdicts</p>
        <ul>
          {#each findings as finding (finding.id)}
            <li class="card">
              <div class="badges">
                <span class="kind" data-kind={finding.kind}>{continuityKindLabel(finding.kind)}</span>
                <span class="tentative">Tentative</span>
                {#if finding.character_names.length > 0}
                  <span class="who">{finding.character_names.join(', ')}</span>
                {/if}
              </div>
              <p class="claim">{finding.claim}</p>
              <div class="anchors">
                {#if onOpenPassage}
                  <button
                    class="cite"
                    aria-label={evidenceLabel(finding.evidence_a, 'A')}
                    onclick={() =>
                      onOpenPassage(finding, 'a', finding.evidence_a)}
                  >
                    A · Chapter {finding.evidence_a.chapter}<ArrowUpRight size={14} />
                  </button>
                  <button
                    class="cite"
                    aria-label={evidenceLabel(finding.evidence_b, 'B')}
                    onclick={() =>
                      onOpenPassage(finding, 'b', finding.evidence_b)}
                  >
                    B · Chapter {finding.evidence_b.chapter}<ArrowUpRight size={14} />
                  </button>
                {:else}
                  <span class="static">A · Chapter {finding.evidence_a.chapter}</span>
                  <span class="static">B · Chapter {finding.evidence_b.chapter}</span>
                {/if}
              </div>
              <p class="quote">{finding.evidence_a.quote}</p>
              <p class="quote">{finding.evidence_b.quote}</p>
              {#if finding.alternative}
                <div class="alternative">
                  <p class="alt-head">
                    Possible explanation
                    {#if finding.alternative.recollection}
                      <span class="recollection" data-recollection="true">Recollection scene</span>
                    {/if}
                  </p>
                  <p class="alt-text">{finding.alternative.text}</p>
                  {#if onOpenPassage && finding.alternative.chapter !== undefined}
                    <button
                      class="cite"
                      aria-label={evidenceLabel(
                        {
                          quote: finding.alternative.quote ?? '',
                          chapter: finding.alternative.chapter,
                          passage: finding.alternative.passage,
                        },
                        'alternative',
                      )}
                      onclick={() =>
                        onOpenPassage(finding, 'alternative', {
                          quote: finding.alternative?.quote ?? '',
                          chapter: finding.alternative?.chapter ?? 0,
                          passage: finding.alternative?.passage,
                          evidence_id: finding.alternative?.evidence_id,
                        })}
                    >
                      Explanation · Chapter {finding.alternative.chapter}<ArrowUpRight size={14} />
                    </button>
                  {/if}
                </div>
              {/if}
            </li>
          {/each}
        </ul>
      </div>
    {/if}
  </section>
{:else if error}
  <p class="continuity-error" role="alert">
    {error}
    {#if onRetry}
      <button class="retry" onclick={() => void onRetry()}>Retry</button>
    {/if}
  </p>
{/if}

<style>
  .continuity {
    margin: 0;
  }
  .continuity-line {
    display: flex;
    align-items: center;
    gap: 7px;
    width: 100%;
    min-height: 36px;
    padding: 7px 11px;
    border: 1px solid var(--line);
    border-radius: 8px;
    background: var(--ground);
    font-size: 13px;
    font-weight: 600;
    text-align: left;
    justify-content: flex-start;
    color: var(--text);
  }
  .continuity-line:hover {
    background: var(--sunken);
  }
  .continuity-line .count {
    color: var(--accent);
    font-variant-numeric: tabular-nums;
  }
  .chev {
    display: flex;
    margin-left: auto;
    color: var(--dim);
  }
  .continuity-error {
    display: flex;
    align-items: center;
    gap: 8px;
    flex-wrap: wrap;
    margin: 0;
    font-size: 13px;
    color: var(--dim);
  }
  .continuity-body {
    padding: 10px 2px 0;
  }
  .note {
    margin: 0 0 8px;
    font-size: 12px;
    font-weight: 600;
    color: var(--dim);
  }
  .badges {
    display: flex;
    align-items: center;
    gap: 6px;
    flex-wrap: wrap;
    margin-bottom: 6px;
  }
  .kind,
  .tentative {
    font-size: 12px;
    font-weight: 600;
    border: 1px solid var(--line);
    border-radius: 999px;
    padding: 2px 8px;
  }
  .kind {
    color: var(--accent);
  }
  .tentative {
    color: var(--dim);
  }
  .who {
    font-size: 12px;
    color: var(--dim);
  }
  .card {
    border: 1px solid var(--line);
    border-radius: 8px;
    padding: 10px 12px;
    margin: 0 0 10px;
  }
  ul {
    list-style: none;
    margin: 0;
    padding: 0;
  }
  .claim {
    margin: 0 0 6px;
    font: 15px/1.5 var(--serif);
    white-space: pre-wrap;
  }
  .anchors {
    display: flex;
    gap: 8px;
    flex-wrap: wrap;
    margin-bottom: 6px;
  }
  .card .quote {
    margin: 4px 0;
    padding-left: 10px;
    border-left: 2px solid var(--line);
    color: var(--dim);
    font: 13px/1.5 var(--serif);
    white-space: pre-wrap;
  }
  .alternative {
    margin-top: 8px;
    padding-top: 8px;
    border-top: 1px solid var(--line);
  }
  .alt-head {
    margin: 0 0 4px;
    font-size: 13px;
    font-weight: 600;
    color: var(--dim);
  }
  .recollection {
    font-size: 12px;
    font-weight: 600;
    color: var(--accent);
    border: 1px solid var(--line);
    border-radius: 999px;
    padding: 2px 8px;
    margin-left: 6px;
  }
  .alt-text {
    margin: 0 0 6px;
    font: 14px/1.5 var(--serif);
    white-space: pre-wrap;
  }
  .static {
    font-size: 13px;
    color: var(--dim);
  }
</style>
