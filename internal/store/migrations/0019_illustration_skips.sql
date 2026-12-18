-- Chapters a whole-book illustration run deliberately left undrawn: a unit
-- whose text is too short to hold a scene, or one whose single retry still
-- came back without a usable drawing. A skip is not a drawing and never
-- references evidence; it exists so the read path can say honestly how many
-- chapters have no scene instead of hiding the rest of the book. One row per
-- (analysis, reading limit, chapter); a later successful drawing of the same
-- chapter deletes its row. Erasing the work deletes the analysis and these
-- rows cascade with it.
CREATE TABLE illustration_skips (
    analysis_id TEXT NOT NULL REFERENCES analyses(id) ON DELETE CASCADE,
    through_chapter INTEGER NOT NULL DEFAULT 0 CHECK(through_chapter >= 0),
    chapter INTEGER NOT NULL CHECK(chapter > 0),
    stage_revision INTEGER NOT NULL DEFAULT 0 CHECK(stage_revision >= 0),
    PRIMARY KEY (analysis_id, through_chapter, chapter)
);
