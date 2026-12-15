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
