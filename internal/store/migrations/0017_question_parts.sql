-- Checked replies for one part of a question that needed several calls. A
-- retry of the same question in the same session reuses them, so finished
-- parts are paid for once. They leave with the session, as questions do.
CREATE TABLE question_parts (
    session_id TEXT NOT NULL REFERENCES reading_sessions(id) ON DELETE CASCADE,
    part_key TEXT NOT NULL,
    reply TEXT NOT NULL,
    PRIMARY KEY(session_id, part_key)
);
