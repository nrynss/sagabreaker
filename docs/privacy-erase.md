# Privacy erasure (T6.1)

`DELETE /works/{work}` erases a book and everything derived from it,
so no later read, cache hit or healing path can resurrect it. The
implementation is `internal/reader/erase.go` (orchestration) over
`internal/store/erase.go` (persisted ledger), with maker/commit gates
in `internal/analysis`.

## Order of operations

1. **Revoke and block.** One store transaction flags a private work
   `erasing`, records the erasure operation, and snapshots the
   per-work cache-key inventory. From that commit, every access path
   for the footprint — work/original reads, session scope, snapshots,
   cast/detail/scene and stage-projection reads,
   session/analysis/stage creation, stage and call writes, question
   visibility, charge reservation — refuses it as `404 not_found`,
   indistinguishable from a missing or foreign book. Active reader
   Views are cancelled (cause `ErrErased`), detail jobs for the work
   are cancelled, and question workers stop with their views.
2. **Cancel** active Keel stage jobs for the footprint.
3. **Invalidate cache.** Every inventoried key is invalidated from
   the eraser, outside every maker (see the boundary below).
4. **Delete rows and blobs.** Private work: the `works` row
   (cascading chapters, sessions, messages, questions, analyses,
   jobs, calls, raw replies, evidence and all cast/beat/scene
   projections, plus the un-cascaded `thread_beats` table) and the
   mediastore original. The same transaction first scrubs
   `jobs.result` (sets it NULL) for the footprint's Keel stage
   jobs — a completed `RunAsync` stores its projection bytes as
   the job result in the runner's table, beyond any cascade; the
   scrub set is every job ever linked from the footprint's stage
   rows (current `keel_job_id` plus the append-only
   `stage_keel_jobs` linkage that retains ids a later `RunAsync`
   overwrote), each expanded over the runner's `root_id` attempt
   lineage, other owners' jobs are untouched. The same scrub also
   sweeps **legacy orphans**: stage-kind jobs whose id is
   referenced by no `analysis_jobs.keel_job_id` and no
   `stage_keel_jobs` row — jobs superseded before the append-only
   linkage existed, with distinct roots no expansion can reach.
   They are unreadable by design (the owner-facing job surface is
   latest-only), so nulling their retained results is
   privacy-positive and cannot break a read; referenced jobs of
   any owner are never swept.
   Public edition (see below): only the caller's analyses and
   sessions (and only the caller's job results are scrubbed).

Makers are gated at three points in `analysis.Stages` — prepare,
maker entry/each attempt, and after the provider returns, before the
validated write — plus publish. The store writes they would use are
themselves erasure-guarded, and `CommitStageScoped` re-reads the
scope inside its write transaction (the scope query refuses erased
works). A maker racing revocation therefore either commits entirely
before it (and is then invalidated and deleted) or fails closed,
stores no cache entry, and can never resurrect the work. Work ids
are random and never reused, so a deleted work's cache keys are
unreachable even if an entry were orphaned.

## Cache-key inventory

There is no separate registry to drift: `analysis.Stages.prepare`
creates the durable stage row — which carries the Keel cache key —
before `GetOrMake` can run a maker, so every key a maker can mint
is already persisted in `analysis_jobs.cache_key` before it can
store an entry. `BeginErase` snapshots those keys (per owner+work)
into `erase_cache_keys` in the revoking transaction; resume unions
in anything still found in stage rows. Question Q&A mints no Keel
cache entries (it streams through admission with the question id as
its billing reference), and recap/detail/overview/scenes all run as
stage rows, so stage rows are the complete inventory source.

## One-cache-instance boundary

Keel's `Cache.Invalidate` waits for in-flight `GetOrMake` calls on
**the same Cache instance** to finish before deleting, so a write a
maker lands precedes the delete and cannot recreate the entry. The
guarantee covers one Cache instance only. The HTTP wiring therefore
shares one Cache (and one job Runner) between the Stages
coordinator, the atlas/recap services and the eraser. An eraser
handed a different Cache instance over the same store would not
wait for this process's makers; across processes there is no
in-flight maker to wait for, and durable revocation plus row
deletion keep any orphaned entry unreachable.

## State machine and restart resume

`erase_operations` persists `revoked → invalidated → erased → done`
with `phase` naming the next step (`cache → rows → blob → done`);
any failure records `failed` at the current phase instead of
dropping the operation. Each phase runs through the Keel erase
tracker (targets: one per cache key, then rows, then the original
blob) when a runner is configured, so confirmed targets are
ledgered in the job record, an interrupted job resumes with only
the unconfirmed targets (rebuilt from the persisted ref), and the
eraser adopts an identical in-flight job rather than duplicating
it. Without a runner the same targets run directly. On startup the
HTTP wiring replays every non-done operation (`ResumeIncomplete`)
before serving; access stays revoked throughout. A retried
`DELETE` continues from the persisted phase, and deleting an
already-erased book by its owner answers `204` again.
`inference_charges` are intentionally retained: they are the
content-free hashed spend ledger (reader/work hashes, rates, usage)
the daily budget accounting depends on, and their references stop
resolving to any call once the rows are gone.

## Public editions: footprint semantics

Erasing a **private** work deletes it whole. Erasing on a **public**
edition deletes only the caller's footprint: their analyses (and
all cascaded projections), sessions, messages and questions, and
their caller-scoped cache keys. The edition row, its original blob,
other readers' sessions and analyses, and shared whole-work
(`public`-scoped) cache entries are preserved — a caller-scoped
key is never a shared key's alias, and a shared entry is
edition-derived corpus data other owners legitimately reuse. The
caller can still read the public edition afterwards and start a
fresh footprint; removing the edition itself is a corpus-admin
operation, not this endpoint. A second owner of a private copy of
the same bytes (different work id, different keys) is untouched
throughout.

## Limits

- Freelist reclamation is best-effort and ordered before the done
  transition: the store issues a `VACUUM` outside any transaction,
  then commits `done`. A crash between them leaves the operation
  erased/failed; the resume replays (blob delete is idempotent),
  VACUUMs again, and finishes — there is no window where an
  operation is `done` but was never vacuumed. If the VACUUM itself
  fails (locked database, read-only file) it is ignored and the
  transition still commits: the payload is logically gone, only
  unreclaimed pages remain until a later VACUUM.
- Provider-side retention is out of scope: the provider may retain
  submitted turns under its own policy (`docs/provider.md`); local
  erasure removes everything the service itself stored or cached.
- Cancellation of a running provider call is cooperative; a maker
  blocked in a transport that ignores its context still fails
  closed at the commit-time gates above once it returns.
- If the HTTP request driving a synchronous `DELETE` disconnects
  mid-phase, the operation persists as `failed` at that phase and
  the next `DELETE`/startup resume continues it. The underlying
  Keel erase job, if started, may also complete its targets in the
  background; every target is idempotent, so the outcomes converge.
- Usage events (PostHog, when the build has a token) are outside erasure, so
  they must never hold anything worth erasing. `web/src/lib/posthog.ts` keeps
  session replay, click capture, heatmaps and surveys off, cuts the query from
  page addresses, and sends no email address and no book, question or answer
  text. Errors go without their message, which can quote what was being read. Events do hold counts, chapter numbers and, for a published book, its id.
