-- Tentative continuity findings for one (analysis, reading limit):
-- possible timeline, knowledge, object or identity conflicts, each
-- anchored by two independent verified passages and optionally an
-- alternative explanation with its own verified passage. Status is
-- 'tentative' by construction (the only value the CHECK admits and
-- the only one Go ever writes): a finding is a hypothesis to check
-- against its two passages, never a verdict. Findings are additive
-- like the scenes layer: recording them never rewrites cast rows,
-- references to cast characters carry no foreign key (an overview
-- replay re-inserts identical cast IDs), and the atlas read path
-- drops any finding whose characters are no longer in the cast.
-- Unsupported candidates never reach this table: only findings
-- whose anchors all resolved exact inside the limit are recorded,
-- so suppressed findings leave no row (and no count) behind.
CREATE TABLE continuity_findings (
    analysis_id TEXT NOT NULL REFERENCES analyses(id) ON DELETE CASCADE,
    through_chapter INTEGER NOT NULL DEFAULT 0 CHECK(through_chapter >= 0),
    stable_id TEXT NOT NULL CHECK(length(stable_id) > 0),
    local_key TEXT NOT NULL DEFAULT '' CHECK(length(local_key) > 0),
    ordinal INTEGER NOT NULL CHECK(ordinal >= 0),
    kind TEXT NOT NULL CHECK(kind IN ('timeline', 'knowledge', 'object', 'identity')),
    status TEXT NOT NULL DEFAULT 'tentative' CHECK(status = 'tentative'),
    claim TEXT NOT NULL CHECK(length(claim) > 0),
    character_ids TEXT NOT NULL DEFAULT '[]',
    evidence_a_id TEXT NOT NULL REFERENCES evidence(id) ON DELETE CASCADE,
    evidence_b_id TEXT NOT NULL REFERENCES evidence(id) ON DELETE CASCADE,
    alt_text TEXT NOT NULL DEFAULT '',
    alt_evidence_id TEXT REFERENCES evidence(id) ON DELETE SET NULL,
    recollection INTEGER NOT NULL DEFAULT 0 CHECK(recollection IN (0, 1)),
    stage_revision INTEGER NOT NULL DEFAULT 0 CHECK(stage_revision >= 0),
    UNIQUE(analysis_id, through_chapter, stable_id),
    CHECK(evidence_a_id <> evidence_b_id)
);
CREATE INDEX continuity_by_analysis ON continuity_findings(analysis_id, through_chapter, ordinal);
CREATE INDEX continuity_by_kind ON continuity_findings(analysis_id, through_chapter, kind);
