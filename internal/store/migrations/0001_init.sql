-- Append-only: never edit a migration once it has been applied anywhere (AGENTS.md rule 9).
-- Times are Unix milliseconds (UTC).

CREATE TABLE tracks (
    uri           TEXT PRIMARY KEY,
    entity_type   TEXT NOT NULL,              -- track | episode | …
    name          TEXT NOT NULL,
    album_uri     TEXT NOT NULL DEFAULT '',   -- parent entity (album, or show for episodes)
    album_name    TEXT NOT NULL DEFAULT '',
    creators_json TEXT NOT NULL DEFAULT '[]', -- [{"uri":…,"name":…}]
    cover_json    TEXT NOT NULL DEFAULT '[]', -- [{"url":…,"size":…}]
    duration_ms   INTEGER NOT NULL DEFAULT 0,
    explicit      INTEGER NOT NULL DEFAULT 0,
    first_seen_at INTEGER NOT NULL,
    last_seen_at  INTEGER NOT NULL
) STRICT;

CREATE TABLE plays (
    id          INTEGER PRIMARY KEY,
    track_uri   TEXT NOT NULL REFERENCES tracks(uri) ON DELETE CASCADE,
    started_at  INTEGER NOT NULL,
    ended_at    INTEGER NOT NULL,
    listened_ms INTEGER NOT NULL,
    completed   INTEGER NOT NULL,             -- met the play threshold (≥ 30 s or ≥ 50 %)
    skipped     INTEGER NOT NULL,             -- next track started before the threshold
    seeks       INTEGER NOT NULL DEFAULT 0,
    source      TEXT NOT NULL DEFAULT '',     -- context | queue | autoplay | '' (unknown)
    context_uri TEXT NOT NULL DEFAULT '',
    device_name TEXT NOT NULL DEFAULT ''
) STRICT;

CREATE INDEX plays_started_at ON plays (started_at);

CREATE TABLE kv (
    key   TEXT PRIMARY KEY,
    value BLOB NOT NULL
) STRICT;
