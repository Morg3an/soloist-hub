package main

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"soloist-hub/internal/store"
)

func defaultDBPath() string {
	if d := os.Getenv("XDG_DATA_HOME"); d != "" {
		return filepath.Join(d, "soloist-hub", "hub.db")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "share", "soloist-hub", "hub.db")
}

func dbFlag(fs *flag.FlagSet) *string { return fs.String("db", defaultDBPath(), "hub database") }

func history(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("history", flag.ContinueOnError)
	fs.SetOutput(stderr)
	limit := fs.Int("limit", 20, "number of plays (1-1000)")
	dbPath := dbFlag(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *limit < 1 || *limit > 1000 {
		return errors.New("-limit must be 1-1000")
	}
	db, err := store.OpenExisting(ctx, *dbPath)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	rows, err := db.History(ctx, *limit)
	if err != nil {
		return err
	}
	tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	for _, r := range rows {
		mark := "play"
		if r.Skipped {
			mark = "skip"
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", r.StartedAt.Local().Format("2006-01-02 15:04"), mark, mmss(r.ListenedMs), title(r.Name, r.Artists))
	}
	return tw.Flush()
}

func stats(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 || args[0] != "top" {
		return errors.New("usage: soloist-hub stats top [-days 30] [-limit 10]")
	}
	fs := flag.NewFlagSet("stats top", flag.ContinueOnError)
	fs.SetOutput(stderr)
	days := fs.Int("days", 30, "look-back window in days (1-36500)")
	limit := fs.Int("limit", 10, "entries per list (1-100)")
	dbPath := dbFlag(fs)
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if *days < 1 || *days > 36500 || *limit < 1 || *limit > 100 {
		return errors.New("-days must be 1-36500 and -limit 1-100")
	}
	db, err := store.OpenExisting(ctx, *dbPath)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	since := store.FirstDay(time.Now(), *days, time.Local) // calendar days, as on the dashboard
	tracks, err := db.TopTracks(ctx, since, *limit)
	if err != nil {
		return err
	}
	artists, err := db.TopArtists(ctx, since, *limit)
	if err != nil {
		return err
	}
	tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	for _, list := range []struct {
		head string
		rows []store.Top
	}{{"Top tracks", tracks}, {"Top artists", artists}} {
		_, _ = fmt.Fprintf(tw, "%s, last %d days (today included)\n", list.head, *days)
		for i, t := range list.rows {
			_, _ = fmt.Fprintf(tw, "%3d.\t%s\t%d plays\t%s\n", i+1, title(t.Name, t.Artists), t.Plays, hms(t.ListenedMs))
		}
		_, _ = fmt.Fprintln(tw)
	}
	return tw.Flush()
}

func data(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: soloist-hub data export [-format csv|json] | data purge -yes")
	}
	fs := flag.NewFlagSet("data "+args[0], flag.ContinueOnError)
	fs.SetOutput(stderr)
	dbPath := dbFlag(fs)
	switch args[0] {
	case "export":
		format := fs.String("format", "csv", "csv or json")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if *format != "csv" && *format != "json" {
			return errors.New("-format must be csv or json")
		}
		db, err := store.OpenExisting(ctx, *dbPath)
		if err != nil {
			return err
		}
		defer func() { _ = db.Close() }()
		if *format == "json" {
			return exportJSON(ctx, db, stdout)
		}
		return exportCSV(ctx, db, stdout)
	case "purge":
		yes := fs.Bool("yes", false, "really delete all listening history")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if !*yes {
			return errors.New("this deletes all listening history; rerun with -yes (export it first if you want a copy)")
		}
		db, err := store.OpenExisting(ctx, *dbPath)
		if err != nil {
			return err
		}
		defer func() { _ = db.Close() }()
		n, err := db.Purge(ctx)
		if err != nil {
			return err
		}
		if err := auditCLI(ctx, db, "data purge", "", map[string]any{"plays": n}); err != nil {
			return err
		}
		_, err = fmt.Fprintf(stdout, "deleted %d plays\n", n)
		return err
	}
	return fmt.Errorf("unknown data command %q", args[0])
}

var csvHeader = []string{"started_at", "ended_at", "uri", "entity_type", "name", "artists", "album", "listened_ms", "completed", "skipped", "seeks", "source", "context_uri"}

func exportCSV(ctx context.Context, db *store.Store, w io.Writer) error {
	cw := csv.NewWriter(w)
	if err := cw.Write(csvHeader); err != nil {
		return err
	}
	err := db.Each(ctx, func(r store.Row) error {
		return cw.Write([]string{
			r.StartedAt.UTC().Format(time.RFC3339), r.EndedAt.UTC().Format(time.RFC3339),
			r.URI, r.EntityType, csvSafe(r.Name), csvSafe(r.Artists), csvSafe(r.Album),
			strconv.FormatInt(r.ListenedMs, 10), strconv.FormatBool(r.Completed),
			strconv.FormatBool(r.Skipped), strconv.Itoa(r.Seeks), r.Source, r.ContextURI,
		})
	})
	cw.Flush()
	return errors.Join(err, cw.Error())
}

// csvSafe neutralises spreadsheet formula injection (a title like "=HYPERLINK(…)").
func csvSafe(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}

type exportRow struct {
	StartedAt  time.Time `json:"started_at"`
	EndedAt    time.Time `json:"ended_at"`
	URI        string    `json:"uri"`
	EntityType string    `json:"entity_type"`
	Name       string    `json:"name"`
	Artists    string    `json:"artists"`
	Album      string    `json:"album"`
	ListenedMs int64     `json:"listened_ms"`
	Completed  bool      `json:"completed"`
	Skipped    bool      `json:"skipped"`
	Seeks      int       `json:"seeks"`
	Source     string    `json:"source"`
	ContextURI string    `json:"context_uri"`
}

func exportJSON(ctx context.Context, db *store.Store, w io.Writer) error {
	enc := json.NewEncoder(w)
	sep := "["
	err := db.Each(ctx, func(r store.Row) error {
		if _, err := io.WriteString(w, sep); err != nil {
			return err
		}
		sep = ","
		return enc.Encode(exportRow{
			r.StartedAt.UTC(), r.EndedAt.UTC(), r.URI, r.EntityType, r.Name, r.Artists, r.Album,
			r.ListenedMs, r.Completed, r.Skipped, r.Seeks, r.Source, r.ContextURI,
		})
	})
	if err != nil {
		return err
	}
	if sep == "[" {
		_, err = io.WriteString(w, "[]\n")
	} else {
		_, err = io.WriteString(w, "]\n")
	}
	return err
}

func title(name, artists string) string {
	if artists == "" {
		return clean(name)
	}
	return clean(name) + " — " + clean(artists)
}

func hms(ms int64) string {
	d := time.Duration(ms) * time.Millisecond
	return fmt.Sprintf("%d:%02d:%02d", int(d.Hours()), int(d.Minutes())%60, int(d.Seconds())%60)
}
