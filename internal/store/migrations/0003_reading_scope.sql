-- Existing sessions and messages were whole-work by definition.
ALTER TABLE reading_sessions ADD COLUMN through_chapter INTEGER NOT NULL DEFAULT 0 CHECK(through_chapter >= 0);
ALTER TABLE reading_sessions ADD COLUMN scope_revision INTEGER NOT NULL DEFAULT 1 CHECK(scope_revision > 0);
ALTER TABLE messages ADD COLUMN scope_revision INTEGER NOT NULL DEFAULT 1 CHECK(scope_revision > 0);
CREATE INDEX messages_by_scope ON messages(session_id, scope_revision, seq);
