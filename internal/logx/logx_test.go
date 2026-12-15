package logx

import (
	"bytes"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestRedact(t *testing.T) {
	for in, want := range map[string]string{
		"key spak_AbC-12_x end":             "key [REDACTED] end",
		"tok=shub_q3p_-Zz":                  "tok=[REDACTED]",
		"cookie shs_abc; next":              "cookie [REDACTED]; next",
		"Authorization: Bearer abc.def-ghi": "Authorization: [REDACTED]",
		"plain message":                     "plain message",
	} {
		if got := Redact(in); got != want {
			t.Errorf("Redact(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestReplaceAttr(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{ReplaceAttr: ReplaceAttr}))
	log.Info("auth failed for shub_secret1", "err", errors.New("bad token shub_secret2"), "hdr", "bearer x")
	if out := buf.String(); strings.Contains(out, "secret") || strings.Contains(out, "bearer x") {
		t.Fatalf("secret in log: %s", out)
	}
}

// Every slog handler in the repo must redact (AGENTS.md rule 2). Keep each handler
// constructor on one line so this check can see its options.
func TestEveryHandlerRedacts(t *testing.T) {
	ctor := regexp.MustCompile(`slog\.New(JSON|Text)Handler\(.*`)
	seen := 0
	err := filepath.WalkDir("../..", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == "node_modules" || d.Name() == ".git") {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		src, err := os.ReadFile(path) // #nosec G304 -- walking this repo's own sources
		if err != nil {
			return err
		}
		for _, line := range ctor.FindAllString(string(src), -1) {
			seen++
			if !strings.Contains(line, "ReplaceAttr: logx.ReplaceAttr") {
				t.Errorf("%s: slog handler without logx.ReplaceAttr: %s", path, line)
			}
		}
		return nil
	})
	if err != nil || seen == 0 {
		t.Fatalf("walked the repo: %v, %d handlers found", err, seen)
	}
}
