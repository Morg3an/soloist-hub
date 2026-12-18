// Package store is the hub's SQLite database: listening history now, tokens/audit later.
package store

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	_ "modernc.org/sqlite" // registers the "sqlite" driver (pure Go, no cgo)

	"soloist-hub/internal/upstream"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Store wraps the database. It is safe for concurrent use.
type Store struct {
	db *sql.DB
}

// Play is one listening session, as produced by internal/logger.
type Play struct {
	Item                           upstream.Entity
	StartedAt, EndedAt             time.Time
	ListenedMs                     int64
	Completed, Skipped             bool
	Seeks                          int
	Source, ContextURI, DeviceName string
}

// Open opens (creating if needed, mode 0600 in a 0700 dir) and migrates the database.
func Open(ctx context.Context, path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("create db dir: %w", err)
	}
	// Create the file ourselves so it is 0600; SQLite gives -wal/-shm the same mode.
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return nil, fmt.Errorf("open db dir: %w", err)
	}
	f, err := root.OpenFile(filepath.Base(path), os.O_RDONLY|os.O_CREATE, 0o600)
	_ = root.Close()
	if err != nil {
		return nil, fmt.Errorf("create db: %w", err)
	}
	_ = f.Close()
	// _txlock=immediate: every transaction here writes, so it takes the write lock at BEGIN
	// (concurrent migrations wait for each other instead of both running).
	db, err := sql.Open("sqlite", path+"?_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)&_txlock=immediate")
	if err != nil {
		return nil, fmt.Errorf("open db: %w", err)
	}
	db.SetMaxOpenConns(1) // one writer; keeps SQLite locking simple
	if err := migrate(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}
	return &Store{db: db}, nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

func migrate(ctx context.Context, db *sql.DB) error {
	names, err := fs.Glob(migrations, "migrations/*.sql")
	if err != nil {
		return err
	}
	slices.Sort(names)
	var have int
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&have); err != nil {
		return fmt.Errorf("read schema version: %w", err)
	}
	if have > len(names) {
		return fmt.Errorf("database schema v%d is newer than this binary (v%d)", have, len(names))
	}
	for i, name := range names[have:] {
		v := have + i + 1
		if want := fmt.Sprintf("migrations/%04d_", v); len(name) < len(want) || name[:len(want)] != want {
			return fmt.Errorf("migration %s out of sequence, want prefix %s", name, want)
		}
		body, err := migrations.ReadFile(name)
		if err != nil {
			return err
		}
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		// Another process (CLI or a restarted hub) may have applied it while we waited for the lock.
		var now int
		if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&now); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("read schema version: %w", err)
		}
		if now >= v {
			_ = tx.Rollback()
			continue
		}
		if _, err := tx.ExecContext(ctx, string(body)); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("apply %s: %w", name, err)
		}
		if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", v)); err != nil {
			_ = tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("apply %s: %w", name, err)
		}
	}
	return nil
}

type creator struct {
	URI  string `json:"uri"`
	Name string `json:"name"`
}

// SavePlay upserts the track's metadata and records the play, atomically.
func (s *Store) SavePlay(ctx context.Context, p Play) error {
	d := p.Item.Decorations
	creators := []creator{}
	for _, c := range d.Creators {
		creators = append(creators, creator{c.Entity.URI, c.Entity.Decorations.Identity.Name})
	}
	creatorsJSON, err := json.Marshal(creators)
	if err != nil {
		return err
	}
	cover := d.VisualIdentity.Cover
	if cover == nil {
		cover = []upstream.Image{}
	}
	coverJSON, err := json.Marshal(cover)
	if err != nil {
		return err
	}
	var album upstream.Entity
	if d.Parent != nil {
		album = d.Parent.Entity
	}
	now := p.EndedAt.UnixMilli()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO tracks (uri, entity_type, name, album_uri, album_name, creators_json, cover_json,
		                    duration_ms, explicit, first_seen_at, last_seen_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (uri) DO UPDATE SET
			entity_type = excluded.entity_type, name = excluded.name, album_uri = excluded.album_uri,
			album_name = excluded.album_name, creators_json = excluded.creators_json,
			cover_json = excluded.cover_json, duration_ms = excluded.duration_ms,
			explicit = excluded.explicit, last_seen_at = excluded.last_seen_at`,
		p.Item.URI, p.Item.EntityType, d.Identity.Name, album.URI, album.Decorations.Identity.Name,
		string(creatorsJSON), string(coverJSON), d.Playback.DurationMs,
		slices.Contains(d.Playback.ContentRatings, "explicit"), now, now,
	); err != nil {
		return fmt.Errorf("save track: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO plays (track_uri, started_at, ended_at, listened_ms, completed, skipped, seeks,
		                   source, context_uri, device_name)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		p.Item.URI, p.StartedAt.UnixMilli(), now, p.ListenedMs, p.Completed, p.Skipped, p.Seeks,
		p.Source, p.ContextURI, p.DeviceName,
	); err != nil {
		return fmt.Errorf("save play: %w", err)
	}
	return tx.Commit()
}

// Row is one play joined with its track, for history and export.
type Row struct {
	StartedAt, EndedAt time.Time
	URI, EntityType    string
	Name, Artists      string // Artists: comma-separated
	Album, Source      string
	ContextURI         string
	ListenedMs         int64
	Completed, Skipped bool
	Seeks              int
	CoverJSON          string // [{"url":…,"size":…}] as Soloist sent it
}

const rowSelect = `
	SELECT p.started_at, p.ended_at, t.uri, t.entity_type, t.name,
	       coalesce((SELECT group_concat(json_extract(value, '$.name'), ', ') FROM json_each(t.creators_json)), ''),
	       t.album_name, p.source, p.context_uri, p.listened_ms, p.completed, p.skipped, p.seeks,
	       t.cover_json
	FROM plays p JOIN tracks t ON t.uri = p.track_uri`

// History returns the most recent plays and skips, newest first.
func (s *Store) History(ctx context.Context, limit int) ([]Row, error) {
	var rows []Row
	err := s.query(ctx, func(r Row) error { rows = append(rows, r); return nil },
		rowSelect+` WHERE p.completed OR p.skipped ORDER BY p.started_at DESC LIMIT ?`, limit)
	return rows, err
}

// Each calls fn for every play (including ones that are neither played nor skipped), oldest first.
func (s *Store) Each(ctx context.Context, fn func(Row) error) error {
	return s.query(ctx, fn, rowSelect+` ORDER BY p.started_at`)
}

func (s *Store) query(ctx context.Context, fn func(Row) error, q string, args ...any) error {
	rs, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return fmt.Errorf("query plays: %w", err)
	}
	defer func() { _ = rs.Close() }()
	for rs.Next() {
		var r Row
		var started, ended int64
		if err := rs.Scan(&started, &ended, &r.URI, &r.EntityType, &r.Name, &r.Artists, &r.Album,
			&r.Source, &r.ContextURI, &r.ListenedMs, &r.Completed, &r.Skipped, &r.Seeks, &r.CoverJSON); err != nil {
			return fmt.Errorf("scan play: %w", err)
		}
		r.StartedAt, r.EndedAt = time.UnixMilli(started), time.UnixMilli(ended)
		if err := fn(r); err != nil {
			return err
		}
	}
	return rs.Err()
}

// Top is one ranked entry: a track (Name + Artists, with cover) or an artist (Name only).
type Top struct {
	URI, Name, Artists string
	Plays              int
	ListenedMs         int64
	CoverJSON          string // "[]" for artists
}

// TopTracks and TopArtists rank completed plays started at or after since.
func (s *Store) TopTracks(ctx context.Context, since time.Time, limit int) ([]Top, error) {
	return s.top(ctx, `
		SELECT t.uri, t.name,
		       coalesce((SELECT group_concat(json_extract(value, '$.name'), ', ') FROM json_each(t.creators_json)), ''),
		       count(*), sum(p.listened_ms), t.cover_json
		FROM plays p JOIN tracks t ON t.uri = p.track_uri
		WHERE p.completed AND p.started_at >= ?
		GROUP BY t.uri ORDER BY count(*) DESC, sum(p.listened_ms) DESC LIMIT ?`, since, limit)
}

func (s *Store) TopArtists(ctx context.Context, since time.Time, limit int) ([]Top, error) {
	return s.top(ctx, `
		SELECT json_extract(c.value, '$.uri'), json_extract(c.value, '$.name'), '', count(*), sum(p.listened_ms), '[]'
		FROM plays p JOIN tracks t ON t.uri = p.track_uri, json_each(t.creators_json) c
		WHERE p.completed AND p.started_at >= ?
		GROUP BY json_extract(c.value, '$.uri') ORDER BY count(*) DESC, sum(p.listened_ms) DESC LIMIT ?`, since, limit)
}

func (s *Store) top(ctx context.Context, q string, since time.Time, limit int) ([]Top, error) {
	rs, err := s.db.QueryContext(ctx, q, since.UnixMilli(), limit)
	if err != nil {
		return nil, fmt.Errorf("query top: %w", err)
	}
	defer func() { _ = rs.Close() }()
	var out []Top
	for rs.Next() {
		var t Top
		if err := rs.Scan(&t.URI, &t.Name, &t.Artists, &t.Plays, &t.ListenedMs, &t.CoverJSON); err != nil {
			return nil, fmt.Errorf("scan top: %w", err)
		}
		out = append(out, t)
	}
	return out, rs.Err()
}

// Overview is the listening in a range of days, bucketed in a time zone.
type Overview struct {
	ListenedMs int64          `json:"listened_ms"` // every play, counted or not
	Plays      int            `json:"plays"`       // counted plays (≥ 30 s or ≥ 50 %)
	Skipped    int            `json:"skipped"`
	Sources    map[string]int `json:"sources"` // counted plays by source; "" = unknown
	Daily      []Day          `json:"daily"`   // oldest first, empty days included
	Heatmap    [7][24]int64   `json:"heatmap"` // listened ms by weekday (Monday first) and hour
}

type Day struct {
	Date       string `json:"date"` // YYYY-MM-DD in the requested zone
	ListenedMs int64  `json:"listened_ms"`
}

// FirstDay is the start of a stats window of days calendar days in loc, today included:
// the one window rule for the overview, the top lists and `stats top`.
func FirstDay(now time.Time, days int, loc *time.Location) time.Time {
	now = now.In(loc)
	return time.Date(now.Year(), now.Month(), now.Day()-(days-1), 0, 0, 0, 0, loc)
}

// Overview covers the last days calendar days in loc, today included. A play counts in the
// day and hour it started. shortcut: a play crossing midnight or an hour lands in its start
// bucket; split by time if long sessions make the heatmap look wrong.
func (s *Store) Overview(ctx context.Context, days int, now time.Time, loc *time.Location) (Overview, error) {
	now = now.In(loc)
	first := FirstDay(now, days, loc)
	o := Overview{Sources: map[string]int{}}
	index := map[string]int{}
	for d := first; !d.After(now); d = d.AddDate(0, 0, 1) {
		index[d.Format(time.DateOnly)] = len(o.Daily)
		o.Daily = append(o.Daily, Day{Date: d.Format(time.DateOnly)})
	}
	rs, err := s.db.QueryContext(ctx, `
		SELECT started_at, listened_ms, completed, skipped, source FROM plays
		WHERE started_at >= ? AND started_at <= ?`, first.UnixMilli(), now.UnixMilli())
	if err != nil {
		return o, fmt.Errorf("query overview: %w", err)
	}
	defer func() { _ = rs.Close() }()
	for rs.Next() {
		var started, ms int64
		var completed, skipped bool
		var source string
		if err := rs.Scan(&started, &ms, &completed, &skipped, &source); err != nil {
			return o, fmt.Errorf("scan overview: %w", err)
		}
		t := time.UnixMilli(started).In(loc)
		o.ListenedMs += ms
		if completed {
			o.Plays++
			o.Sources[source]++
		}
		if skipped {
			o.Skipped++
		}
		o.Daily[index[t.Format(time.DateOnly)]].ListenedMs += ms
		o.Heatmap[(int(t.Weekday())+6)%7][t.Hour()] += ms
	}
	return o, rs.Err()
}

// Purge deletes all listening history (plays and tracks) and vacuums the file so the
// deleted rows don't linger in free pages. It returns the number of plays deleted.
func (s *Store) Purge(ctx context.Context) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `DELETE FROM plays`)
	if err != nil {
		return 0, fmt.Errorf("purge plays: %w", err)
	}
	n, _ := res.RowsAffected()
	if _, err := tx.ExecContext(ctx, `DELETE FROM tracks`); err != nil {
		return 0, fmt.Errorf("purge tracks: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	if _, err := s.db.ExecContext(ctx, `VACUUM`); err != nil {
		return n, fmt.Errorf("vacuum: %w", err)
	}
	_, err = s.db.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`)
	return n, err
}

// ErrNoDB is returned by OpenExisting when there is no database yet.
var ErrNoDB = errors.New("no listening history yet (run `soloist-hub serve` first)")

// OpenExisting is Open for read commands: it never creates a database.
func OpenExisting(ctx context.Context, path string) (*Store, error) {
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return nil, ErrNoDB
	}
	return Open(ctx, path)
}
