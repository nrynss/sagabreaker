<script lang="ts">
  import { ArrowUpRight } from '@lucide/svelte'
  import {
    continuityKindLabel,
    type ContinuityEvidence,
    type ContinuityFinding,
  } from './api'

  let {
    findings = null,
    loading = false,
    error = '',
    stageStatus,
    onOpenPassage,
    onRetry,
  }: {
    /** Tentative findings at the current stopping point; null = not loaded yet. */
    findings?: ContinuityFinding[] | null
    loading?: boolean
    error?: string
    /**
     * Continuity stage status at this scope. Only a committed stage
     * counts as "ran" for the empty copy; anything else — a pending
     * stage, no stage row (''), or undefined when the host has not
     * provisioned/loaded an atlas yet — means the check hasn't run
     * for this edition (T9.3 round 2). Demo hosts with ran fixture
     * data pass "committed".
     */
    stageStatus?: string
    /** Host opens a passage: (finding, which anchor, evidence). */
    onOpenPassage?: (
      finding: ContinuityFinding,
      which: 'a' | 'b' | 'alternative',
      evidence: ContinuityEvidence,
    ) => void
    onRetry?: () => void | Promise<void>
  } = $props()

  function evidenceLabel(evidence: ContinuityEvidence, which: string): string {
    return (
      'Open passage ' + which + ' in chapter ' + evidence.chapter + ': ' + (evidence.quote || 'evidence')
    )
  }
</script>

<section class="continuity" aria-label="Possible continuity issues">
  <div class="continuity-head">
    <h3>Possible continuity issues</h3>
    <span class="note">Hypotheses to check, not verdicts</span>
  </div>
  {#if loading}
    <p role="status">Checking passages against each other…</p>
  {:else if error}
    <p role="alert">{error}</p>
    {#if onRetry}
      <button class="retry" onclick={() => void onRetry()}>Retry</button>
    {/if}
  {:else if !findings || findings.length === 0}
    <p class="empty">
      {stageStatus === 'running' || stageStatus === 'validated'
        ? 'Continuity check is running in the background.'
        : stageStatus === 'failed'
          ? 'Continuity check did not finish for this edition.'
          : stageStatus !== 'committed'
            ? "Continuity check hasn't run for this edition."
            : 'No tentative continuity findings at this stopping point.'}
    </p>
  {:else}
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
  {/if}
</section>

<style>
  .continuity {
    margin-bottom: 18px;
  }
  .continuity-head {
    display: flex;
    align-items: baseline;
    gap: 8px;
    flex-wrap: wrap;
  }
  .note {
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
  .continuity ul {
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
  .empty {
    color: var(--dim);
    font-size: 14px;
  }
  .static {
    font-size: 13px;
    color: var(--dim);
  }
</style>
