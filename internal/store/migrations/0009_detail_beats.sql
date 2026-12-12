-- Detail (enrichment) layer for one (analysis, reading limit): finer
-- beats under published parent beats, the events they record, ordered
-- thread membership and thread status overlays. This layer is additive:
-- recording it never rewrites cast rows (characters/beats/threads from
-- the overview stage), and replaying an overview keeps the same stable
-- IDs, so detail references stay valid. References to cast characters,
-- threads and overview beats carry no foreign key (a full cast replace
-- re-inserts identical IDs; a cascade would destroy detail rows) and
-- are validated inside the write transaction instead. Detail beats and
-- events are keyed by Go-assigned stable IDs unique within the limit.
CREATE TABLE detail_beats (
    analysis_id TEXT NOT NULL REFERENCES analyses(id) ON DELETE CASCADE,
    through_chapter INTEGER NOT NULL DEFAULT 0 CHECK(through_chapter >= 0),
    stable_id TEXT NOT NULL CHECK(length(stable_id) > 0),
    local_key TEXT NOT NULL DEFAULT '' CHECK(length(local_key) > 0),
    ordinal INTEGER NOT NULL CHECK(ordinal >= 0),
    title TEXT NOT NULL CHECK(length(trim(title)) > 0),
    kind TEXT NOT NULL CHECK(kind IN
        ('introduction', 'discovery', 'choice', 'reversal', 'reunion',
         'resolution', 'turning_point', 'other')),
    importance TEXT NOT NULL CHECK(importance IN ('major', 'supporting', 'minor')),
    chapter INTEGER NOT NULL CHECK(chapter > 0),
    reveal_chapter INTEGER NOT NULL CHECK(reveal_chapter > 0),
    chronology_chapter INTEGER NOT NULL DEFAULT 0 CHECK(chronology_chapter >= 0),
    evidence_id TEXT NOT NULL REFERENCES evidence(id) ON DELETE CASCADE,
    stage_revision INTEGER NOT NULL DEFAULT 0 CHECK(stage_revision >= 0),
    UNIQUE(analysis_id, through_chapter, stable_id)
);
CREATE INDEX detail_beats_by_analysis ON detail_beats(analysis_id, through_chapter, ordinal);

CREATE TABLE detail_beat_characters (
    analysis_id TEXT NOT NULL,
    through_chapter INTEGER NOT NULL DEFAULT 0 CHECK(through_chapter >= 0),
    beat_id TEXT NOT NULL,
    character_id TEXT NOT NULL,
    ordinal INTEGER NOT NULL CHECK(ordinal >= 0),
    PRIMARY KEY(analysis_id, through_chapter, beat_id, character_id),
    FOREIGN KEY(analysis_id, through_chapter, beat_id)
        REFERENCES detail_beats(analysis_id, through_chapter, stable_id) ON DELETE CASCADE
);

CREATE TABLE beat_children (
    analysis_id TEXT NOT NULL,
    through_chapter INTEGER NOT NULL DEFAULT 0 CHECK(through_chapter >= 0),
    parent_source TEXT NOT NULL CHECK(parent_source IN ('overview', 'detail')),
    parent_id TEXT NOT NULL CHECK(length(parent_id) > 0),
    child_id TEXT NOT NULL CHECK(length(child_id) > 0),
    ordinal INTEGER NOT NULL CHECK(ordinal >= 0),
    PRIMARY KEY(analysis_id, through_chapter, parent_source, parent_id, child_id),
    UNIQUE(analysis_id, through_chapter, child_id),
    FOREIGN KEY(analysis_id, through_chapter, child_id)
        REFERENCES detail_beats(analysis_id, through_chapter, stable_id) ON DELETE CASCADE
);
CREATE INDEX beat_children_by_parent ON beat_children(analysis_id, through_chapter, parent_source, parent_id, ordinal);

-- An event records what happened; a beat records what changed. At most
-- one primary event per detail beat in this layer.
CREATE TABLE detail_events (
    analysis_id TEXT NOT NULL,
    through_chapter INTEGER NOT NULL DEFAULT 0 CHECK(through_chapter >= 0),
    stable_id TEXT NOT NULL CHECK(length(stable_id) > 0),
    local_key TEXT NOT NULL DEFAULT '' CHECK(length(local_key) > 0),
    beat_id TEXT NOT NULL,
    ordinal INTEGER NOT NULL CHECK(ordinal >= 0),
    title TEXT NOT NULL CHECK(length(trim(title)) > 0),
    chapter INTEGER NOT NULL CHECK(chapter > 0),
    evidence_id TEXT NOT NULL REFERENCES evidence(id) ON DELETE CASCADE,
    UNIQUE(analysis_id, through_chapter, stable_id),
    UNIQUE(analysis_id, through_chapter, beat_id),
    FOREIGN KEY(analysis_id, through_chapter, beat_id)
        REFERENCES detail_beats(analysis_id, through_chapter, stable_id) ON DELETE CASCADE
);

-- Ordered thread membership in telling order. beat_source distinguishes
-- published overview beats from detail beats, whose stable IDs live in
-- different namespaces. Ordinal is the telling-order rank assigned when
-- the row was written; readers re-sort by passage position.
CREATE TABLE thread_beats (
    analysis_id TEXT NOT NULL,
    through_chapter INTEGER NOT NULL DEFAULT 0 CHECK(through_chapter >= 0),
    thread_id TEXT NOT NULL CHECK(length(thread_id) > 0),
    beat_source TEXT NOT NULL CHECK(beat_source IN ('overview', 'detail')),
    beat_id TEXT NOT NULL CHECK(length(beat_id) > 0),
    ordinal INTEGER NOT NULL CHECK(ordinal >= 0),
    PRIMARY KEY(analysis_id, through_chapter, thread_id, beat_source, beat_id)
);
CREATE INDEX thread_beats_by_thread ON thread_beats(analysis_id, through_chapter, thread_id, ordinal);

-- Thread status overlay for one limit. Absence means open. A resolution
-- recorded here is only ever written with a reveal chapter inside the
-- limit it was generated under, so a restricted projection can never
-- show a thread resolved by a later reveal.
CREATE TABLE thread_status (
    analysis_id TEXT NOT NULL REFERENCES analyses(id) ON DELETE CASCADE,
    through_chapter INTEGER NOT NULL DEFAULT 0 CHECK(through_chapter >= 0),
    thread_id TEXT NOT NULL CHECK(length(thread_id) > 0),
    status TEXT NOT NULL CHECK(status IN ('open', 'resolved')),
    resolved_chapter INTEGER NOT NULL DEFAULT 0 CHECK(resolved_chapter >= 0),
    evidence_id TEXT REFERENCES evidence(id) ON DELETE SET NULL,
    stage_revision INTEGER NOT NULL DEFAULT 0 CHECK(stage_revision >= 0),
    PRIMARY KEY(analysis_id, through_chapter, thread_id)
);
