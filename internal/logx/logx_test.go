package logx

import (
	"bytes"
	"errors"
	"log/slog"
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
