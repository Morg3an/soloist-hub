package store

import (
	"context"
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
