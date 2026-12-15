package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"soloist-hub/internal/bus"
	"soloist-hub/internal/clock"
	"soloist-hub/internal/logx"
	"soloist-hub/internal/state"
	"soloist-hub/internal/upstream"
)

func watch(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("watch", flag.ContinueOnError)
	fs.SetOutput(stderr)
	ws := fs.String("ws", "", "Soloist WebSocket `addr:port` (loopback only); default: read ws.addr/ws.port from -data-dir")
	dataDir := fs.String("data-dir", defaultSoloistDataDir(), "Soloist data directory")
	verbose := fs.Bool("v", false, "debug logging")
	if err := fs.Parse(args); err != nil {
		return err
	}
	resolve, err := upstream.Resolver(*ws, *dataDir)
	if err != nil {
		return err
	}
	level := slog.LevelWarn // keep the live line readable
	if *verbose {
		level = slog.LevelDebug
	}
	log := slog.New(slog.NewTextHandler(stderr, &slog.HandlerOptions{Level: level, ReplaceAttr: logx.ReplaceAttr}))

	b := bus.New[upstream.Event]()
	st := state.New(clock.Real{})
	sub := b.Subscribe(256, bus.Block)
	go st.Run(ctx, sub.C)
	go func() { _ = upstream.New(resolve, b.Publish, log).Run(ctx) }()

	tty := isTerminal(stdout)
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	var last string
	for {
		select {
		case <-ctx.Done():
			if tty {
				_, _ = fmt.Fprintln(stdout)
			}
			return ctx.Err()
		case <-tick.C:
		}
		sn := st.Snapshot()
		head, pos := render(sn, sn.PositionAt(time.Now()))
		switch {
		case tty:
			_, err = fmt.Fprintf(stdout, "\r\x1b[K%s%s", head, pos)
		case head != last: // piped: one line per change, not per tick
			_, err = fmt.Fprintf(stdout, "%s%s\n", head, pos)
		}
		if err != nil {
			return err // stdout closed (e.g. `watch | head`)
		}
		last = head
	}
}

// render returns the status line without and with the (fast-changing) position part.
func render(sn state.Snapshot, posMs int64) (head, pos string) {
	switch {
	case !sn.Connected:
		return "○ soloist: disconnected, reconnecting…", ""
	case !sn.LoggedIn:
		return fmt.Sprintf("○ %s: not logged in (select it in a Spotify app)", clean(sn.DeviceName)), ""
	case sn.Item.URI == "":
		return fmt.Sprintf("■ %s: nothing playing", clean(sn.DeviceName)), ""
	}
	icon := map[string]string{"playing": "▶", "paused": "⏸", "buffering": "…", "idle": "■"}[sn.Status]
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s", icon, clean(sn.Item.Decorations.Identity.Name))
	var artists []string
	for _, c := range sn.Item.Decorations.Creators {
		artists = append(artists, clean(c.Entity.Decorations.Identity.Name))
	}
	if len(artists) > 0 {
		fmt.Fprintf(&b, " — %s", strings.Join(artists, ", "))
	}
	fmt.Fprintf(&b, "  │ vol %d │ shuffle %s │ repeat %s", sn.Volume, onOff(sn.Options.Shuffle), sn.Options.Repeat)
	if !sn.IsActive {
		b.WriteString(" │ not active")
	}
	if len(sn.Queue.Upcoming) > 0 {
		fmt.Fprintf(&b, " │ next: %s", clean(sn.Queue.Upcoming[0].Item.Decorations.Identity.Name))
	}
	return b.String(), fmt.Sprintf("  │ %s / %s", mmss(posMs), mmss(sn.Item.Decorations.Playback.DurationMs))
}

// clean drops control characters so metadata can't inject terminal escape sequences.
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
}

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

func mmss(ms int64) string {
	s := ms / 1000
	return fmt.Sprintf("%d:%02d", s/60, s%60)
}

func defaultSoloistDataDir() string {
	if d := os.Getenv("XDG_DATA_HOME"); d != "" {
		return filepath.Join(d, "soloist")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "share", "soloist")
}

func isTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}
