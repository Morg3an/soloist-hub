package store

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"soloist-hub/internal/upstream"
)

var t0 = time.UnixMilli(1_797_240_000_000)

func entity(uri, name string, artists ...string) upstream.Entity {
	e := upstream.Entity{URI: uri, EntityType: "track"}
	e.Decorations.Identity.Name = name
	e.Decorations.Playback.DurationMs = 200_000
	for _, a := range artists {
		var c upstream.Ref
		c.Entity.URI = "spotify:artist:" + a
		c.Entity.Decorations.Identity.Name = a
		e.Decorations.Creators = append(e.Decorations.Creators, c)
	}
	return e
}

func open(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "sub", "hub.db")
	s, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s, path
}

func play(e upstream.Entity, at time.Time, completed, skipped bool) Play {
	return Play{Item: e, StartedAt: at, EndedAt: at.Add(time.Minute), ListenedMs: 60_000, Completed: completed, Skipped: skipped, Source: "context"}
}

func TestOpenPermissionsAndMigrateTwice(t *testing.T) {
	s, path := open(t)
	for p, want := range map[string]os.FileMode{path: 0o600, filepath.Dir(path): 0o700} {
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm() != want {
			t.Errorf("%s mode %v, want %v", p, fi.Mode().Perm(), want)
		}
	}
	_ = s.Close()
	s2, err := Open(context.Background(), path) // already migrated: no-op
	if err != nil {
		t.Fatal(err)
	}
	var v int
	_ = s2.db.QueryRow("PRAGMA user_version").Scan(&v)
	if names, _ := fs.Glob(migrations, "migrations/*.sql"); v != len(names) {
		t.Fatalf("user_version %d, want %d", v, len(names))
	}
	_, _ = s2.db.Exec("PRAGMA user_version = 99")
	_ = s2.Close()
	if _, err := Open(context.Background(), path); err == nil {
		t.Fatal("opened a database newer than the binary")
	}
}

func TestOpenExisting(t *testing.T) {
	if _, err := OpenExisting(context.Background(), filepath.Join(t.TempDir(), "none.db")); !errors.Is(err, ErrNoDB) {
		t.Fatalf("err = %v, want ErrNoDB", err)
	}
}

func TestSaveHistoryTopPurge(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	a := entity("spotify:track:a", "Song A", "X", "Y")
	b := entity("spotify:track:b", "Song B", "X")
	ep := upstream.Entity{URI: "spotify:episode:e", EntityType: "episode"}
	ep.Decorations.Identity.Name = "Episode"
	ep.Decorations.Parent = &upstream.Ref{Entity: upstream.Entity{URI: "spotify:show:s", EntityType: "show"}}
	ep.Decorations.Parent.Entity.Decorations.Identity.Name = "Show"
	ep.Decorations.Playback.ContentRatings = []string{"explicit"}

	for _, p := range []Play{
		play(a, t0.Add(-40*24*time.Hour), true, false), // outside a 30-day window
		play(a, t0, true, false),
		play(a, t0.Add(time.Hour), true, false),
		play(b, t0.Add(2*time.Hour), true, false),
		play(b, t0.Add(3*time.Hour), false, true),  // skip: in history, not in top
		play(b, t0.Add(4*time.Hour), false, false), // neither: export only
		play(ep, t0.Add(5*time.Hour), true, false),
	} {
		if err := s.SavePlay(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	a.Decorations.Identity.Name = "Song A (renamed)"
	if err := s.SavePlay(ctx, play(a, t0.Add(6*time.Hour), true, false)); err != nil {
		t.Fatal(err)
	}

	h, err := s.History(ctx, 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(h) != 3 || h[0].Name != "Song A (renamed)" || h[0].Artists != "X, Y" || h[1].EntityType != "episode" || h[1].Album != "Show" || !h[2].Skipped {
		t.Fatalf("history %+v", h)
	}

	since := t0.Add(-30 * 24 * time.Hour)
	tracks, err := s.TopTracks(ctx, since, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(tracks) != 3 || tracks[0].Name != "Song A (renamed)" || tracks[0].Plays != 3 || tracks[1].Plays != 1 {
		t.Fatalf("top tracks %+v", tracks)
	}
	artists, err := s.TopArtists(ctx, since, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(artists) != 2 || artists[0].Name != "X" || artists[0].Plays != 4 || artists[1].Name != "Y" || artists[1].Plays != 3 {
		t.Fatalf("top artists %+v", artists)
	}

	if tracks[0].URI != "spotify:track:a" || tracks[0].CoverJSON != "[]" || artists[0].URI != "spotify:artist:X" {
		t.Fatalf("top entries without uri/cover: %+v %+v", tracks[0], artists[0])
	}

	var all int
	if err := s.Each(ctx, func(Row) error { all++; return nil }); err != nil {
		t.Fatal(err)
	}
	if all != 8 {
		t.Fatalf("export saw %d plays, want 8", all)
	}
	stop := errors.New("stop")
	if err := s.Each(ctx, func(Row) error { return stop }); !errors.Is(err, stop) {
		t.Fatalf("Each should return fn's error, got %v", err)
	}

	n, err := s.Purge(ctx)
	if err != nil || n != 8 {
		t.Fatalf("purge = %d, %v", n, err)
	}
	var left int
	_ = s.db.QueryRow("SELECT (SELECT count(*) FROM plays) + (SELECT count(*) FROM tracks)").Scan(&left)
	if left != 0 {
		t.Fatalf("%d rows left after purge", left)
	}
}

func TestOverview(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	loc := time.FixedZone("EAT", 3*3600)
	now := time.Date(2026, 12, 15, 16, 0, 0, 0, loc) // a Tuesday
	a := entity("spotify:track:a", "Song A", "X")
	for _, p := range []Play{
		play(a, time.Date(2026, 12, 8, 23, 59, 0, 0, loc), true, false), // 8 days ago: outside a week
		play(a, time.Date(2026, 12, 9, 0, 0, 0, 0, loc), true, false),   // first minute of the week
		play(a, time.Date(2026, 12, 15, 14, 30, 0, 0, loc), true, false),
		play(a, time.Date(2026, 12, 15, 14, 40, 0, 0, loc), false, true),
		play(a, time.Date(2026, 12, 15, 0, 30, 0, 0, time.UTC), false, false), // 03:30 local
	} {
		if err := s.SavePlay(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	o, err := s.Overview(ctx, 7, now, loc)
	if err != nil {
		t.Fatal(err)
	}
	if len(o.Daily) != 7 || o.Daily[0].Date != "2026-12-09" || o.Daily[6].Date != "2026-12-15" {
		t.Fatalf("days %+v", o.Daily)
	}
	if o.Plays != 2 || o.Skipped != 1 || o.ListenedMs != 4*60_000 || o.Sources["context"] != 2 {
		t.Fatalf("totals %+v", o)
	}
	if o.Daily[0].ListenedMs != 60_000 || o.Daily[6].ListenedMs != 3*60_000 {
		t.Fatalf("daily %+v", o.Daily)
	}
	if o.Heatmap[1][14] != 2*60_000 || o.Heatmap[1][3] != 60_000 || o.Heatmap[2][0] != 60_000 {
		t.Fatalf("heatmap Tue 14h=%d Tue 3h=%d Wed 0h=%d", o.Heatmap[1][14], o.Heatmap[1][3], o.Heatmap[2][0])
	}
	one, err := s.Overview(ctx, 1, now, loc)
	if err != nil || len(one.Daily) != 1 || one.Plays != 1 {
		t.Fatalf("one day: %+v %v", one, err)
	}
}

// Two processes opening a database that needs migrating (CLI + restarted hub after an
// upgrade) must both succeed: the second sees the first's migration and skips it.
func TestConcurrentOpenMigratesOnce(t *testing.T) {
	for range 20 {
		path := filepath.Join(t.TempDir(), "hub.db")
		// An existing WAL database behind on migrations, as after an upgrade.
		old, err := sql.Open("sqlite", path+"?_pragma=journal_mode(WAL)")
		if err == nil {
			err = old.Ping()
		}
		if err != nil {
			t.Fatal(err)
		}
		_ = old.Close()
		errs := make(chan error, 4)
		for range 4 {
			go func() {
				s, err := Open(context.Background(), path)
				if err == nil {
					err = s.Close()
				}
				errs <- err
			}()
		}
		for range 4 {
			if err := <-errs; err != nil {
				t.Fatalf("concurrent open: %v", err)
			}
		}
	}
}
