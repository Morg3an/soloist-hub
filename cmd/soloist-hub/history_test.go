package main

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"soloist-hub/internal/store"
	"soloist-hub/internal/upstream"
)

func seed(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "hub.db")
	db, err := store.Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	e := upstream.Entity{URI: "spotify:track:a", EntityType: "track"}
	e.Decorations.Identity.Name = "=HYPERLINK(\"x\")"
	e.Decorations.Creators = []upstream.Ref{{Entity: upstream.Entity{URI: "spotify:artist:x", Decorations: upstream.Decorations{Identity: upstream.Identity{Name: "Artist"}}}}}
	now := time.Now()
	for _, skipped := range []bool{false, true} {
		if err := db.SavePlay(context.Background(), store.Play{Item: e, StartedAt: now, EndedAt: now, ListenedMs: 61_000, Completed: !skipped, Skipped: skipped}); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

func run(t *testing.T, fn func(context.Context, []string, *bytes.Buffer, *bytes.Buffer) error, args ...string) (string, error) {
	t.Helper()
	var out, errOut bytes.Buffer
	err := fn(context.Background(), args, &out, &errOut)
	return out.String(), err
}

func TestReadCommands(t *testing.T) {
	db := seed(t)
	h := func(ctx context.Context, a []string, o, e *bytes.Buffer) error { return history(ctx, a, o, e) }
	s := func(ctx context.Context, a []string, o, e *bytes.Buffer) error { return stats(ctx, a, o, e) }
	d := func(ctx context.Context, a []string, o, e *bytes.Buffer) error { return data(ctx, a, o, e) }

	out, err := run(t, h, "-db", db)
	if err != nil || !strings.Contains(out, "play") || !strings.Contains(out, "skip") || !strings.Contains(out, "1:01") {
		t.Fatalf("history: %v\n%s", err, out)
	}
	out, err = run(t, s, "top", "-db", db, "-days", "7")
	if err != nil || !strings.Contains(out, "1 plays") || !strings.Contains(out, "Artist") {
		t.Fatalf("stats: %v\n%s", err, out)
	}

	out, err = run(t, d, "export", "-db", db)
	if err != nil {
		t.Fatal(err)
	}
	recs, err := csv.NewReader(strings.NewReader(out)).ReadAll()
	if err != nil || len(recs) != 3 || recs[1][4] != `'=HYPERLINK("x")` {
		t.Fatalf("csv %v: %q", err, recs)
	}
	out, err = run(t, d, "export", "-format", "json", "-db", db)
	var rows []exportRow
	if err != nil || json.Unmarshal([]byte(out), &rows) != nil || len(rows) != 2 || rows[0].Name != `=HYPERLINK("x")` {
		t.Fatalf("json %v: %s", err, out)
	}

	if _, err := run(t, d, "purge", "-db", db); err == nil {
		t.Fatal("purge without -yes should refuse")
	}
	if out, err := run(t, d, "purge", "-yes", "-db", db); err != nil || out != "deleted 2 plays\n" {
		t.Fatalf("purge: %v %q", err, out)
	}
	if out, err := run(t, d, "export", "-format", "json", "-db", db); err != nil || out != "[]\n" {
		t.Fatalf("empty json export: %v %q", err, out)
	}
	audited, err := store.OpenExisting(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	log, err := audited.AuditLog(context.Background(), 1, false)
	_ = audited.Close()
	if err != nil || len(log) != 1 || log[0].Action != "data purge" || log[0].Args["plays"] != float64(2) {
		t.Fatalf("purge audit entry: %v %+v", err, log)
	}

	for _, bad := range [][]string{{"-limit", "0"}, {"-limit", "1001"}} {
		if _, err := run(t, h, append(bad, "-db", db)...); err == nil {
			t.Errorf("history %v accepted", bad)
		}
	}
	for _, bad := range [][]string{{}, {"bottom"}, {"top", "-days", "0"}, {"top", "-limit", "101"}} {
		if _, err := run(t, s, append(bad, "-db", db)...); err == nil {
			t.Errorf("stats %v accepted", bad)
		}
	}
	for _, bad := range [][]string{{}, {"export", "-format", "xml"}, {"nuke"}} {
		if _, err := run(t, d, append(bad, "-db", db)...); err == nil {
			t.Errorf("data %v accepted", bad)
		}
	}
	if _, err := run(t, h, "-db", filepath.Join(t.TempDir(), "missing.db")); !errors.Is(err, store.ErrNoDB) {
		t.Fatalf("missing db: %v", err)
	}
}

func TestCSVSafe(t *testing.T) {
	for in, want := range map[string]string{"": "", "Song": "Song", "=1+1": "'=1+1", "+x": "'+x", "-x": "'-x", "@x": "'@x", "\tx": "'\tx", "a=b": "a=b"} {
		if got := csvSafe(in); got != want {
			t.Errorf("csvSafe(%q) = %q, want %q", in, got, want)
		}
	}
}
