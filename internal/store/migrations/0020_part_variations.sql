-- Part request variations (#150 retry chain, T9.34).
--
-- Every stage row records the request variation that produced it ('' is
-- the default request), so a failed variation can be recognised by
-- edition and prompt version without hashing the whole request again.
ALTER TABLE analysis_jobs ADD COLUMN variation TEXT NOT NULL DEFAULT '';

-- A deliberate operator reset bumps a work's epoch; failures recorded
-- under an older epoch stop matching, so the next reader may retry the
-- variation chain without deleting any stage row or saved reply.
CREATE TABLE part_variation_epoch (
    work_id TEXT PRIMARY KEY NOT NULL,
    epoch   INTEGER NOT NULL DEFAULT 0 CHECK(epoch >= 0)
);
