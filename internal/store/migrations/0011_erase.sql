-- Erasure (T6.1): revocation flag plus a persisted operation ledger.
-- works.erasing blocks every owner-scoped access path (Work, Original,
-- Scope, Snapshot, stage writes) from the moment an erasure begins, so a
-- maker that is mid-write cannot commit into the work afterwards.
ALTER TABLE works ADD COLUMN erasing INTEGER NOT NULL DEFAULT 0 CHECK(erasing IN (0,1));

-- One row per erasure of one owner's footprint on one work. work_id is
-- deliberately not a foreign key: for a private work the works row is
-- deleted mid-erasure, and this ledger must survive it so the cleanup
-- can resume after a restart. It carries no book content -- only ids,
-- the original blob id, the edition hash and the state machine position.
-- state: revoked -> invalidated -> erased -> done, or failed (with phase
-- naming where it failed; a failed operation is resumable, not terminal).
-- phase: cache -> rows -> blob -> done (blob is skipped for public
-- reader-footprint erasures, which never own the shared blob).
-- kind: private (whole work) or public_reader (one reader's footprint
-- on a shared public edition; the edition, its blob and other readers'
-- analyses/sessions are preserved).
CREATE TABLE erase_operations (
    id TEXT PRIMARY KEY NOT NULL,
    owner TEXT NOT NULL CHECK(length(owner) > 0),
    work_id TEXT NOT NULL,
    kind TEXT NOT NULL CHECK(kind IN ('private','public_reader')),
    state TEXT NOT NULL CHECK(state IN ('revoked','invalidated','erased','done','failed')),
    phase TEXT NOT NULL DEFAULT 'cache' CHECK(phase IN ('cache','rows','blob','done')),
    original_id TEXT NOT NULL DEFAULT '',
    edition_hash TEXT NOT NULL DEFAULT '',
    public INTEGER NOT NULL DEFAULT 0 CHECK(public IN (0,1)),
    keel_job_id TEXT NOT NULL DEFAULT '',
    error TEXT NOT NULL DEFAULT ''
);
CREATE INDEX erase_operations_owner_work ON erase_operations(owner, work_id, state);

-- Per-work Keel cache-key inventory, snapshotted in the same write
-- transaction that revokes access. Stage rows are created before the
-- cache maker runs (analysis.Stages.prepare), so every key a maker can
-- mint for the work is already inventoried here before it can store an
-- entry; the refresh on resume unions in anything found in stage rows.
-- Keys are SHA-256 hex digests (keel/cache.Key), never content.
CREATE TABLE erase_cache_keys (
    operation_id TEXT NOT NULL REFERENCES erase_operations(id) ON DELETE CASCADE,
    cache_key TEXT NOT NULL,
    owner_scope TEXT NOT NULL DEFAULT '',
    PRIMARY KEY(operation_id, cache_key)
);
