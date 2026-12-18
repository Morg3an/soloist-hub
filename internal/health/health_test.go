package health

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSoloistBuild(t *testing.T) {
	path := filepath.Join(t.TempDir(), "soloist-hashes.log")
	if _, ok := SoloistBuild(path); ok {
		t.Fatal("ok without a log")
	}
	log := "2026-09-01 2.0.0.20+1788000000 aaaa soloist.tar.gz\n" +
		"garbage\n" +
		"2026-12-14 2.0.0.26+1797228068 bbbb soloist\n" +
		"2026-12-14 <script>+1797228068 cccc soloist\n" + // not a version: ignored
		"2026-12-14 2.0.0.27+12 dddd soloist\n" // not a plausible build time: ignored
	if err := os.WriteFile(path, []byte(log), 0o600); err != nil {
		t.Fatal(err)
	}
	b, ok := SoloistBuild(path)
	if !ok || b.Version != "2.0.0.26" || b.BuiltAt != time.Unix(1797228068, 0).UTC() || b.ExpiresAt.Sub(b.BuiltAt) != 90*24*time.Hour {
		t.Fatalf("got %+v %v", b, ok)
	}
}

func TestDaysLeft(t *testing.T) {
	exp := time.Date(2027, 3, 1, 12, 0, 0, 0, time.UTC)
	b := Build{ExpiresAt: exp}
	for _, c := range []struct {
		before time.Duration
		want   int
	}{{14 * 24 * time.Hour, 14}, {13*24*time.Hour + time.Second, 14}, {time.Second, 1}, {0, 0}, {-time.Second, 0}, {-25 * time.Hour, -1}} {
		if got := b.DaysLeft(exp.Add(-c.before)); got != c.want {
			t.Errorf("%v before expiry: %d days, want %d", c.before, got, c.want)
		}
	}
}
