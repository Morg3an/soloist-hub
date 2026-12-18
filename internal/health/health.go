// Package health tells what the hub can know about the Soloist build without running it.
package health

import (
	"bufio"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Lifetime of a Soloist build: it exits with code 10 once it is older (AGENTS.md).
const Lifetime = 90 * 24 * time.Hour

type Build struct {
	Version   string    `json:"version"`
	BuiltAt   time.Time `json:"built_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

var version = regexp.MustCompile(`^[0-9][0-9A-Za-z.-]{0,31}$`)

// SoloistBuild reads the newest entry of soloist-hashes.log, which is written when a Soloist
// release is installed: "<date> <version>+<build> <sha256> <file>", build = Unix seconds.
// ok is false when the log is missing or has no valid entry.
func SoloistBuild(path string) (b Build, ok bool) {
	f, err := os.Open(path) // #nosec G304 -- fixed path under the hub's data dir
	if err != nil {
		return Build{}, false
	}
	defer func() { _ = f.Close() }()
	sc := bufio.NewScanner(io.LimitReader(f, 1<<20))
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 2 {
			continue
		}
		v, build, found := strings.Cut(fields[1], "+")
		secs, err := strconv.ParseInt(build, 10, 64)
		if !found || err != nil || !version.MatchString(v) || secs < 1_500_000_000 || secs > 4_000_000_000 {
			continue
		}
		at := time.Unix(secs, 0).UTC()
		b, ok = Build{Version: v, BuiltAt: at, ExpiresAt: at.Add(Lifetime)}, true
	}
	return b, ok
}

// DaysLeft is whole days until the build expires, rounded up (the dashboard's rule):
// 1 on its last day, 0 or less once expired.
func (b Build) DaysLeft(now time.Time) int {
	d := b.ExpiresAt.Sub(now)
	days := int(d / (24 * time.Hour))
	if d%(24*time.Hour) > 0 {
		days++
	}
	return days
}
