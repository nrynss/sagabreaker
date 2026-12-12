-- Cast projection for one (analysis, reading limit). Stable character,
-- beat and thread IDs are assigned by Go (see internal/atlas) and are
-- unique within their analysis and limit; the same ID may be reused for
-- the same reconciled identity in another limit. Evidence rows are
-- recorded in the evidence table and referenced from here.
CREATE TABLE characters (
    analysis_id TEXT NOT NULL REFERENCES analyses(id) ON DELETE CASCADE,
    through_chapter INTEGER NOT NULL DEFAULT 0 CHECK(through_chapter >= 0),
    stable_id TEXT NOT NULL CHECK(length(stable_id) > 0),
    local_key TEXT NOT NULL DEFAULT '' CHECK(length(local_key) > 0),
    ordinal INTEGER NOT NULL CHECK(ordinal >= 0),
    name TEXT NOT NULL CHECK(length(trim(name)) > 0),
    unresolved INTEGER NOT NULL DEFAULT 0 CHECK(unresolved IN (0, 1)),
    first_chapter INTEGER NOT NULL CHECK(first_chapter > 0),
    first_evidence_id TEXT NOT NULL REFERENCES evidence(id) ON DELETE CASCADE,
    stage_revision INTEGER NOT NULL DEFAULT 0 CHECK(stage_revision >= 0),
    UNIQUE(analysis_id, through_chapter, stable_id)
);
CREATE INDEX characters_by_analysis ON characters(analysis_id, through_chapter, ordinal);

CREATE TABLE aliases (
    analysis_id TEXT NOT NULL,
    through_chapter INTEGER NOT NULL DEFAULT 0 CHECK(through_chapter >= 0),
    character_id TEXT NOT NULL,
    ordinal INTEGER NOT NULL CHECK(ordinal >= 0),
    name TEXT NOT NULL CHECK(length(trim(name)) > 0),
    context TEXT NOT NULL DEFAULT '',
    chapter INTEGER NOT NULL CHECK(chapter > 0),
    evidence_id TEXT NOT NULL REFERENCES evidence(id) ON DELETE CASCADE,
    UNIQUE(analysis_id, through_chapter, character_id, name),
    FOREIGN KEY(analysis_id, through_chapter, character_id)
        REFERENCES characters(analysis_id, through_chapter, stable_id) ON DELETE CASCADE
);
CREATE INDEX aliases_by_character ON aliases(analysis_id, through_chapter, character_id, ordinal);

CREATE TABLE appearances (
    analysis_id TEXT NOT NULL,
    through_chapter INTEGER NOT NULL DEFAULT 0 CHECK(through_chapter >= 0),
    character_id TEXT NOT NULL,
    kind TEXT NOT NULL CHECK(kind IN ('first_known')),
    chapter INTEGER NOT NULL CHECK(chapter > 0),
    evidence_id TEXT NOT NULL REFERENCES evidence(id) ON DELETE CASCADE,
    UNIQUE(analysis_id, through_chapter, character_id, kind),
    FOREIGN KEY(analysis_id, through_chapter, character_id)
        REFERENCES characters(analysis_id, through_chapter, stable_id) ON DELETE CASCADE
);

CREATE TABLE threads (
    analysis_id TEXT NOT NULL REFERENCES analyses(id) ON DELETE CASCADE,
    through_chapter INTEGER NOT NULL DEFAULT 0 CHECK(through_chapter >= 0),
    stable_id TEXT NOT NULL CHECK(length(stable_id) > 0),
    local_key TEXT NOT NULL DEFAULT '' CHECK(length(local_key) > 0),
    ordinal INTEGER NOT NULL CHECK(ordinal >= 0),
    title TEXT NOT NULL CHECK(length(trim(title)) > 0),
    chapter INTEGER NOT NULL CHECK(chapter > 0),
    evidence_id TEXT NOT NULL REFERENCES evidence(id) ON DELETE CASCADE,
    UNIQUE(analysis_id, through_chapter, stable_id)
);
CREATE INDEX threads_by_analysis ON threads(analysis_id, through_chapter, ordinal);

CREATE TABLE beats (
    analysis_id TEXT NOT NULL REFERENCES analyses(id) ON DELETE CASCADE,
    through_chapter INTEGER NOT NULL DEFAULT 0 CHECK(through_chapter >= 0),
    stable_id TEXT NOT NULL CHECK(length(stable_id) > 0),
    local_key TEXT NOT NULL DEFAULT '' CHECK(length(local_key) > 0),
    ordinal INTEGER NOT NULL CHECK(ordinal >= 0),
    title TEXT NOT NULL CHECK(length(trim(title)) > 0),
    kind TEXT NOT NULL CHECK(kind IN
        ('introduction', 'discovery', 'choice', 'reversal', 'reunion',
         'resolution', 'turning_point', 'other')),
    chapter INTEGER NOT NULL CHECK(chapter > 0),
    reveal_chapter INTEGER NOT NULL CHECK(reveal_chapter > 0),
    evidence_id TEXT NOT NULL REFERENCES evidence(id) ON DELETE CASCADE,
    UNIQUE(analysis_id, through_chapter, stable_id)
);
CREATE INDEX beats_by_analysis ON beats(analysis_id, through_chapter, ordinal);

CREATE TABLE beat_characters (
    analysis_id TEXT NOT NULL,
    through_chapter INTEGER NOT NULL DEFAULT 0 CHECK(through_chapter >= 0),
    beat_id TEXT NOT NULL,
    character_id TEXT NOT NULL,
    ordinal INTEGER NOT NULL CHECK(ordinal >= 0),
    PRIMARY KEY(analysis_id, through_chapter, beat_id, character_id),
    FOREIGN KEY(analysis_id, through_chapter, beat_id)
        REFERENCES beats(analysis_id, through_chapter, stable_id) ON DELETE CASCADE,
    FOREIGN KEY(analysis_id, through_chapter, character_id)
        REFERENCES characters(analysis_id, through_chapter, stable_id) ON DELETE CASCADE
);

CREATE TABLE beat_threads (
    analysis_id TEXT NOT NULL,
    through_chapter INTEGER NOT NULL DEFAULT 0 CHECK(through_chapter >= 0),
    beat_id TEXT NOT NULL,
    thread_id TEXT NOT NULL,
    ordinal INTEGER NOT NULL CHECK(ordinal >= 0),
    PRIMARY KEY(analysis_id, through_chapter, beat_id, thread_id),
    FOREIGN KEY(analysis_id, through_chapter, beat_id)
        REFERENCES beats(analysis_id, through_chapter, stable_id) ON DELETE CASCADE,
    FOREIGN KEY(analysis_id, through_chapter, thread_id)
        REFERENCES threads(analysis_id, through_chapter, stable_id) ON DELETE CASCADE
);
