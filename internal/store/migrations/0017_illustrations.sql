-- Illustrations for one (analysis, reading limit): the most important
-- scene of each chapter (or part of a very long book) and portraits of
-- the main characters, each drawn as cleaned SVG and anchored by one
-- exact verified quote. Only whole-book readings record or read this
-- layer for now (through_chapter = 0): a scene drawn from the whole
-- book may show something a limited reader has not reached, so the
-- atlas layer hides the layer under any limit. Rows reference cast
-- characters for portraits without a foreign key (an overview replay
-- re-inserts identical cast IDs); membership is validated in the write
-- transaction and UpsertCast deletes this layer when the character ID
-- set changes. An illustration whose quote does not resolve exact is
-- dropped before this table, leaving no row behind.
CREATE TABLE illustrations (
    analysis_id TEXT NOT NULL REFERENCES analyses(id) ON DELETE CASCADE,
    through_chapter INTEGER NOT NULL DEFAULT 0 CHECK(through_chapter >= 0),
    stable_id TEXT NOT NULL CHECK(length(stable_id) > 0),
    local_key TEXT NOT NULL DEFAULT '' CHECK(length(local_key) > 0),
    kind TEXT NOT NULL CHECK(kind IN ('scene', 'portrait')),
    ordinal INTEGER NOT NULL CHECK(ordinal >= 0),
    chapter INTEGER NOT NULL CHECK(chapter > 0),
    caption TEXT NOT NULL CHECK(length(caption) > 0),
    svg TEXT NOT NULL CHECK(length(svg) > 0),
    quote_evidence_id TEXT NOT NULL REFERENCES evidence(id) ON DELETE CASCADE,
    character_id TEXT NOT NULL DEFAULT '',
    stage_revision INTEGER NOT NULL DEFAULT 0 CHECK(stage_revision >= 0),
    UNIQUE(analysis_id, through_chapter, stable_id),
    CHECK ((kind = 'scene' AND character_id = '') OR (kind = 'portrait' AND character_id <> ''))
);
CREATE INDEX illustrations_by_chapter ON illustrations(analysis_id, through_chapter, chapter, ordinal);
CREATE INDEX illustrations_by_character ON illustrations(analysis_id, through_chapter, character_id);
