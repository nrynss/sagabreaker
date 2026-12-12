-- Analysis supplies both owner and work. The same words can be exact in a
-- short prefix but ambiguous later, so keep counts and links scope-specific.
CREATE TABLE evidence (
    id TEXT PRIMARY KEY NOT NULL,
    analysis_id TEXT NOT NULL REFERENCES analyses(id) ON DELETE CASCADE,
    through_chapter INTEGER NOT NULL CHECK(through_chapter > 0),
    status TEXT NOT NULL CHECK(status IN ('exact','ambiguous','rejected')),
    passage TEXT,
    CHECK((status = 'exact' AND passage IS NOT NULL AND json_valid(passage))
       OR (status <> 'exact' AND passage IS NULL))
);
CREATE INDEX evidence_by_analysis ON evidence(analysis_id, through_chapter, status);
