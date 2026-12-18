package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"soloist-hub/internal/health"
)

// notify shows a desktop notification (a seam for tests).
var notify = func(title, body, urgency string) error {
	return exec.Command("notify-send", "-a", "soloist-hub", "-u", urgency, title, body).Run() // #nosec G204 -- fixed command, our own text
}

// expiryAlert is run daily by soloist-hub-expiry.timer: a desktop notification 14 days before
// the Soloist build expires, then every day from 3 days before, at most once a day.
func expiryAlert(_ context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("expiry-alert", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dbPath := dbFlag(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	dir := filepath.Dir(*dbPath)
	b, ok := health.SoloistBuild(filepath.Join(dir, "soloist-hashes.log"))
	if !ok {
		_, err := fmt.Fprintln(stdout, "no Soloist build in soloist-hashes.log; nothing to check")
		return err
	}
	now := time.Now()
	statePath := filepath.Join(dir, "expiry-alert.state")
	raw, _ := os.ReadFile(statePath) // #nosec G304 -- fixed path in the hub's data dir; missing = never alerted
	headsUp, lastDay := parseAlertState(string(raw))
	days := b.DaysLeft(now)
	if !alertDue(days, b.ExpiresAt.Unix() == headsUp, lastDay == now.Format(time.DateOnly)) {
		_, err := fmt.Fprintf(stdout, "Soloist %s: %d days left, no alert today\n", b.Version, days)
		return err
	}
	title, urgency := fmt.Sprintf("Soloist build expires in %d days", days), "normal"
	switch {
	case days <= 0:
		title, urgency = "Soloist build expired", "critical"
	case days == 1:
		title, urgency = "Soloist build expires within a day", "critical"
	case days <= 3:
		urgency = "critical"
	}
	body := "Soloist " + b.Version + " stops on " + b.ExpiresAt.Local().Format("Mon 2 Jan 15:04") +
		". Download a new build from developer.spotify.com and log its hashes (README)."
	if err := notify(title, body, urgency); err != nil {
		return fmt.Errorf("notify-send: %w", err)
	}
	_, _ = fmt.Fprintln(stdout, title)
	state := fmt.Sprintf("%d %s\n", b.ExpiresAt.Unix(), now.Format(time.DateOnly))
	return os.WriteFile(statePath, []byte(state), 0o600)
}

// alertDue: the heads-up once per build within 14 days, then daily from 3 days before;
// never twice on one day.
func alertDue(days int, headsUpGiven, alertedToday bool) bool {
	return !alertedToday && (days <= 3 || (days <= 14 && !headsUpGiven))
}

// parseAlertState reads "<expiry of the build the heads-up was for, Unix> <last alert day>".
func parseAlertState(s string) (headsUp int64, lastDay string) {
	f := strings.Fields(s)
	if len(f) != 2 {
		return 0, ""
	}
	headsUp, _ = strconv.ParseInt(f[0], 10, 64)
	return headsUp, f[1]
}
