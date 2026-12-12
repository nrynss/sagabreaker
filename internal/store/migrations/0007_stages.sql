-- Extraction stage identity: one logical stage job per analysis and cache
-- key (owner-or-public, edition, model, prompts, schema, range, registry,
-- reader limit). Legacy jobs keep a NULL cache key.
ALTER TABLE analysis_jobs ADD COLUMN cache_key TEXT;
ALTER TABLE analysis_jobs ADD COLUMN scope_key TEXT NOT NULL DEFAULT '';
ALTER TABLE analysis_jobs ADD COLUMN session_id TEXT NOT NULL DEFAULT '';
ALTER TABLE analysis_jobs ADD COLUMN owner_scope TEXT NOT NULL DEFAULT '';
ALTER TABLE analysis_jobs ADD COLUMN stage_version TEXT NOT NULL DEFAULT '';
ALTER TABLE analysis_jobs ADD COLUMN prompt_version TEXT NOT NULL DEFAULT '';
ALTER TABLE analysis_jobs ADD COLUMN schema_name TEXT NOT NULL DEFAULT '';
ALTER TABLE analysis_jobs ADD COLUMN schema_hash TEXT NOT NULL DEFAULT '';
ALTER TABLE analysis_jobs ADD COLUMN model TEXT NOT NULL DEFAULT '';
ALTER TABLE analysis_jobs ADD COLUMN range_lo INTEGER NOT NULL DEFAULT 0 CHECK(range_lo >= 0);
ALTER TABLE analysis_jobs ADD COLUMN range_hi INTEGER NOT NULL DEFAULT 0 CHECK(range_hi >= range_lo);
ALTER TABLE analysis_jobs ADD COLUMN registry_hash TEXT NOT NULL DEFAULT '';
ALTER TABLE analysis_jobs ADD COLUMN through_chapter INTEGER NOT NULL DEFAULT 0 CHECK(through_chapter >= 0);
ALTER TABLE analysis_jobs ADD COLUMN status TEXT NOT NULL DEFAULT 'pending'
    CHECK(status IN ('pending','running','validated','committed','failed','uncertain'));
ALTER TABLE analysis_jobs ADD COLUMN keel_job_id TEXT NOT NULL DEFAULT '';
ALTER TABLE analysis_jobs ADD COLUMN error TEXT NOT NULL DEFAULT '';
ALTER TABLE analysis_jobs ADD COLUMN validated_projection BLOB;
CREATE UNIQUE INDEX analysis_jobs_stage_key ON analysis_jobs(analysis_id, cache_key);
CREATE INDEX analysis_jobs_status ON analysis_jobs(status);
UPDATE analysis_jobs SET status = 'committed' WHERE revision IS NOT NULL;
