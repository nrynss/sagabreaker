-- Append-only stage -> Keel job linkage (T6.1 round 3).
-- analysis_jobs.keel_job_id holds only the LATEST RunAsync attempt:
-- a second RunAsync for the same stage overwrites it, orphaning the
-- first job's id. The first job's row in the runner's jobs table
-- still retains its result bytes (the stage projection) until
-- scrubbed at erasure, and its id would otherwise be unrecoverable
-- from the store. This table appends every linkage SetStageKeelJob
-- records (same transaction), so erasure can scrub (and revocation
-- can cancel) superseded attempts too. The owner-facing resolution
-- surface (Stages.JobResult/CancelJob) intentionally stays
-- latest-only; this table is an internal bookkeeping ledger.
CREATE TABLE stage_keel_jobs (
    analysis_job_id TEXT NOT NULL REFERENCES analysis_jobs(id) ON DELETE CASCADE,
    keel_job_id TEXT NOT NULL,
    PRIMARY KEY(analysis_job_id, keel_job_id)
);
CREATE INDEX stage_keel_jobs_by_keel ON stage_keel_jobs(keel_job_id);
