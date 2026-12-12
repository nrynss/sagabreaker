-- Scenes and relationship changes for one (analysis, reading limit):
-- ordered scenes bounded by exact start/end evidence passages, who
-- participates in each and in what role (present, mentioned or
-- recollected), and cited relationship transitions between stable
-- cast characters effective from a scene or chapter. Like the detail
-- layer (0009), references to cast characters carry no foreign key
-- (an overview replay replaces cast rows under the same stable IDs
-- and must not cascade-delete scenes); references are validated
-- inside the write transaction, and UpsertCast deletes this whole
-- layer when a cast replace changes the character ID set.
CREATE TABLE scenes (
    analysis_id TEXT NOT NULL REFERENCES analyses(id) ON DELETE CASCADE,
    through_chapter INTEGER NOT NULL DEFAULT 0 CHECK(through_chapter >= 0),
    stable_id TEXT NOT NULL CHECK(length(stable_id) > 0),
    local_key TEXT NOT NULL DEFAULT '' CHECK(length(local_key) > 0),
    ordinal INTEGER NOT NULL CHECK(ordinal >= 0),
    location TEXT NOT NULL DEFAULT '',
    start_chapter INTEGER NOT NULL CHECK(start_chapter > 0),
    start_evidence_id TEXT NOT NULL REFERENCES evidence(id) ON DELETE CASCADE,
    end_chapter INTEGER NOT NULL CHECK(end_chapter > 0),
    end_evidence_id TEXT NOT NULL REFERENCES evidence(id) ON DELETE CASCADE,
    stage_revision INTEGER NOT NULL DEFAULT 0 CHECK(stage_revision >= 0),
    UNIQUE(analysis_id, through_chapter, stable_id)
);
CREATE INDEX scenes_by_analysis ON scenes(analysis_id, through_chapter, ordinal);

-- Participation roles are enforced here so a mention or recollection
-- can never be stored as presence: role is 'present' only for a
-- physically participating character.
CREATE TABLE scene_participants (
    analysis_id TEXT NOT NULL,
    through_chapter INTEGER NOT NULL DEFAULT 0 CHECK(through_chapter >= 0),
    scene_id TEXT NOT NULL,
    character_id TEXT NOT NULL CHECK(length(character_id) > 0),
    role TEXT NOT NULL CHECK(role IN ('present', 'mention', 'recollection')),
    ordinal INTEGER NOT NULL CHECK(ordinal >= 0),
    PRIMARY KEY(analysis_id, through_chapter, scene_id, character_id),
    FOREIGN KEY(analysis_id, through_chapter, scene_id)
        REFERENCES scenes(analysis_id, through_chapter, stable_id) ON DELETE CASCADE
);
CREATE INDEX scene_participants_by_character ON scene_participants(analysis_id, through_chapter, character_id, role);

-- One row per cited transition. Direction 'mutual' edges are keyed by
-- the unordered character pair when folded; 'directed' edges
-- (mentor, subordinate, and a 'none' ending either form) by the
-- ordered pair. scene_id empty means the transition is effective
-- from its evidence passage alone; otherwise it is effective in
-- that scene and its evidence lies inside the scene range.
CREATE TABLE relationship_changes (
    analysis_id TEXT NOT NULL REFERENCES analyses(id) ON DELETE CASCADE,
    through_chapter INTEGER NOT NULL DEFAULT 0 CHECK(through_chapter >= 0),
    stable_id TEXT NOT NULL CHECK(length(stable_id) > 0),
    local_key TEXT NOT NULL DEFAULT '' CHECK(length(local_key) > 0),
    ordinal INTEGER NOT NULL CHECK(ordinal >= 0),
    from_character_id TEXT NOT NULL CHECK(length(from_character_id) > 0),
    to_character_id TEXT NOT NULL CHECK(length(to_character_id) > 0),
    kind TEXT NOT NULL CHECK(kind IN
        ('ally', 'enemy', 'kin', 'romantic', 'rival', 'mentor',
         'subordinate', 'estranged', 'none')),
    direction TEXT NOT NULL CHECK(direction IN ('mutual', 'directed')),
    scene_id TEXT NOT NULL DEFAULT '',
    chapter INTEGER NOT NULL CHECK(chapter > 0),
    evidence_id TEXT NOT NULL REFERENCES evidence(id) ON DELETE CASCADE,
    stage_revision INTEGER NOT NULL DEFAULT 0 CHECK(stage_revision >= 0),
    UNIQUE(analysis_id, through_chapter, stable_id),
    CHECK(from_character_id <> to_character_id),
    CHECK ((direction='mutual' AND kind NOT IN ('mentor','subordinate')) OR (direction='directed' AND kind IN ('mentor','subordinate','none')))
);
CREATE INDEX relationship_changes_by_pair ON relationship_changes(analysis_id, through_chapter, from_character_id, to_character_id);
CREATE INDEX relationship_changes_by_scene ON relationship_changes(analysis_id, through_chapter, scene_id);
