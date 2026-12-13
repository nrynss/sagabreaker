-- Email accounts (T9.1): one row per signed-in address. The id is
-- derived from the canonical (wholly lower-cased) address
-- (`em-<first 32 hex of SHA-256>`), so the same address always resolves
-- to the same account; the display address (domain lower-cased) is
-- stored once, when the first sign-in completes.
CREATE TABLE accounts (
    id TEXT PRIMARY KEY NOT NULL,
    email TEXT NOT NULL CHECK(length(email) > 0),
    created_at INTEGER NOT NULL CHECK(created_at > 0)
);

-- One pending one-time code per sign-in flow. pending_key is the
-- SHA-256 of the flow's saga_reader cookie value, so a flow can only
-- ever replace, guess at or burn its own code. Only a hash of the code
-- (bound to the raw cookie value, which is never stored) is kept:
-- a copy of this table cannot be brute-forced over the million codes.
-- A suppressed send (rate limit, email disabled) stores a random
-- unmatchable hash in the same shape, so the row, the response and
-- the attempt counting look identical either way.
CREATE TABLE email_codes (
    pending_key TEXT PRIMARY KEY NOT NULL,
    account_id TEXT NOT NULL,
    email TEXT NOT NULL,
    code_hash TEXT NOT NULL,
    attempts INTEGER NOT NULL DEFAULT 0 CHECK(attempts >= 0),
    expires_at INTEGER NOT NULL,
    created_at INTEGER NOT NULL
);

-- Account sessions: only the SHA-256 of the bearer token is stored.
-- A session lives 30 days from sign-in (see httpapi auth); deleting
-- the row (sign-out or expiry sweep on read) revokes it immediately.
CREATE TABLE account_sessions (
    token_hash TEXT PRIMARY KEY NOT NULL,
    account_id TEXT NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    created_at INTEGER NOT NULL,
    expires_at INTEGER NOT NULL
);
CREATE INDEX account_sessions_account ON account_sessions(account_id);
