-- Append-only: never edit a migration once it has been applied anywhere (AGENTS.md rule 9).
-- Secrets (tokens, session cookies, CSRF tokens, pairing codes) are stored only as SHA-256 hashes.

CREATE TABLE tokens (
    id           INTEGER PRIMARY KEY,
    name         TEXT NOT NULL,
    hash         BLOB NOT NULL UNIQUE,
    scopes       TEXT NOT NULL,    -- comma-separated, see internal/auth
    created_at   INTEGER NOT NULL,
    last_used_at INTEGER,
    expires_at   INTEGER,          -- NULL = never
    revoked_at   INTEGER
) STRICT;

CREATE TABLE sessions (
    id           INTEGER PRIMARY KEY,
    hash         BLOB NOT NULL UNIQUE,
    csrf_hash    BLOB NOT NULL,
    token_id     INTEGER REFERENCES tokens (id) ON DELETE CASCADE, -- pairing creates a hidden token; NULL only if none
    name         TEXT NOT NULL,
    scopes       TEXT NOT NULL,
    created_at   INTEGER NOT NULL,
    last_seen_at INTEGER NOT NULL,
    expires_at   INTEGER NOT NULL, -- absolute lifetime
    ua           TEXT NOT NULL DEFAULT '',
    ip           TEXT NOT NULL DEFAULT ''
) STRICT;

CREATE TABLE pairing_codes (
    hash       BLOB PRIMARY KEY,
    scopes     TEXT NOT NULL,
    created_at INTEGER NOT NULL,
    expires_at INTEGER NOT NULL,
    used_at    INTEGER
) STRICT;

CREATE TABLE audit_log (
    id         INTEGER PRIMARY KEY,
    at         INTEGER NOT NULL,
    actor      TEXT NOT NULL,      -- token name, session name, or the client IP when anonymous
    actor_kind TEXT NOT NULL,      -- token | session | anonymous | cli
    action     TEXT NOT NULL,      -- e.g. "POST /api/v1/commands", "token create"
    target     TEXT NOT NULL DEFAULT '',
    args_json  TEXT NOT NULL DEFAULT '{}',
    result     TEXT NOT NULL,
    ip         TEXT NOT NULL DEFAULT ''
) STRICT;

CREATE INDEX audit_log_at ON audit_log (at);

-- The audit log is append-only from the app's perspective; only retention may delete old rows.
CREATE TRIGGER audit_log_no_update BEFORE UPDATE ON audit_log
BEGIN
    SELECT RAISE(ABORT, 'audit_log is append-only');
END;

CREATE TRIGGER audit_log_retention_only BEFORE DELETE ON audit_log
WHEN old.at > CAST(unixepoch('subsec') * 1000 AS INTEGER) - 90 * 86400000
BEGIN
    SELECT RAISE(ABORT, 'audit_log rows younger than 90 days cannot be deleted');
END;
