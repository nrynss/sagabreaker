CREATE TABLE questions (
    id TEXT PRIMARY KEY NOT NULL,
    owner TEXT NOT NULL,
    request_key TEXT NOT NULL,
    session_id TEXT NOT NULL REFERENCES reading_sessions(id) ON DELETE CASCADE,
    scope_revision INTEGER NOT NULL,
    input TEXT NOT NULL,
    revision INTEGER NOT NULL,
    snapshot TEXT NOT NULL,
    raw_reply BLOB,
    UNIQUE(owner, request_key)
);
CREATE INDEX questions_by_session ON questions(session_id, scope_revision);

CREATE TABLE question_deltas (
    question_id TEXT NOT NULL REFERENCES questions(id) ON DELETE CASCADE,
    revision INTEGER NOT NULL,
    delta TEXT NOT NULL,
    PRIMARY KEY(question_id, revision)
);
