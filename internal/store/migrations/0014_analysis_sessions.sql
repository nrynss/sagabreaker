-- Session-bound analysis provisioning (T8.2): an HTTP-provisioned
-- analysis records the reading session it was created for, and at most
-- one provisioned analysis exists per (owner, session, work). Legacy
-- analyses (corpus precompute, tests) keep session_id = '' and are
-- outside the unique index, so their creation semantics are unchanged.
ALTER TABLE analyses ADD COLUMN session_id TEXT NOT NULL DEFAULT '';
CREATE UNIQUE INDEX analyses_session_key ON analyses(owner, session_id, work_id) WHERE session_id <> '';
