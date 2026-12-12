CREATE TABLE works (
    id TEXT PRIMARY KEY NOT NULL,
    owner TEXT NOT NULL CHECK(length(owner) > 0),
    title TEXT NOT NULL,
    edition_hash TEXT NOT NULL,
    size_bytes INTEGER NOT NULL CHECK(size_bytes > 0),
    original_id TEXT UNIQUE NOT NULL REFERENCES media(id),
    public INTEGER NOT NULL DEFAULT 0 CHECK(public IN (0,1))
);

-- Ordinals start at one. Offsets are half-open ranges in the original bytes.
CREATE TABLE volumes (
    work_id TEXT NOT NULL REFERENCES works(id) ON DELETE CASCADE,
    ordinal INTEGER NOT NULL CHECK(ordinal > 0),
    title TEXT NOT NULL,
    start_byte INTEGER NOT NULL CHECK(start_byte >= 0),
    end_byte INTEGER NOT NULL CHECK(end_byte > start_byte),
    PRIMARY KEY(work_id, ordinal)
);

CREATE TABLE chapters (
    work_id TEXT NOT NULL,
    ordinal INTEGER NOT NULL CHECK(ordinal > 0),
    volume INTEGER NOT NULL,
    title TEXT NOT NULL,
    start_byte INTEGER NOT NULL CHECK(start_byte >= 0),
    end_byte INTEGER NOT NULL CHECK(end_byte > start_byte),
    uncertain INTEGER NOT NULL DEFAULT 0 CHECK(uncertain IN (0,1)),
    PRIMARY KEY(work_id, ordinal),
    FOREIGN KEY(work_id, volume) REFERENCES volumes(work_id, ordinal) ON DELETE CASCADE
);

-- Readers of the same public work have distinct private sessions and analyses.
CREATE TABLE reading_sessions (
    id TEXT PRIMARY KEY NOT NULL,
    work_id TEXT NOT NULL REFERENCES works(id) ON DELETE CASCADE,
    owner TEXT NOT NULL CHECK(length(owner) > 0)
);

CREATE TABLE messages (
    seq INTEGER PRIMARY KEY,
    session_id TEXT NOT NULL REFERENCES reading_sessions(id) ON DELETE CASCADE,
    role TEXT NOT NULL CHECK(role IN ('user','assistant')),
    body TEXT NOT NULL
);
CREATE INDEX messages_by_session ON messages(session_id, seq);

CREATE TABLE analyses (
    id TEXT PRIMARY KEY NOT NULL,
    work_id TEXT NOT NULL REFERENCES works(id) ON DELETE CASCADE,
    owner TEXT NOT NULL CHECK(length(owner) > 0),
    revision INTEGER NOT NULL DEFAULT 0 CHECK(revision >= 0)
);

-- One logical job per requested stage. Execution attempts can be retried
-- independently of this identity. A revision is published only once.
CREATE TABLE analysis_jobs (
    id TEXT PRIMARY KEY NOT NULL,
    analysis_id TEXT NOT NULL REFERENCES analyses(id) ON DELETE CASCADE,
    stage TEXT NOT NULL,
    revision INTEGER,
    projection BLOB,
    CHECK((revision IS NULL AND projection IS NULL) OR
          (revision IS NOT NULL AND revision > 0 AND projection IS NOT NULL AND json_valid(CAST(projection AS TEXT)))),
    UNIQUE(analysis_id, revision)
);

CREATE TABLE model_calls (
    id TEXT PRIMARY KEY NOT NULL,
    job_id TEXT NOT NULL REFERENCES analysis_jobs(id) ON DELETE CASCADE,
    model TEXT NOT NULL
);
CREATE TABLE raw_replies (
    call_id TEXT PRIMARY KEY NOT NULL REFERENCES model_calls(id) ON DELETE CASCADE,
    body BLOB NOT NULL
);
