// Package logx redacts secrets from log output (AGENTS.md rule 2). Code must still never log
// secrets on purpose; this is the net under that rule, applied to every slog handler.
package logx

import (
	"log/slog"
	"regexp"
)

// Soloist API keys, hub tokens, hub session cookies and anything after "Bearer ".
var secret = regexp.MustCompile(`(spak_|shub_|shs_)[A-Za-z0-9_-]+|(?i:bearer)\s+\S+`)

// Redact replaces every secret in s with "[REDACTED]".
func Redact(s string) string { return secret.ReplaceAllString(s, "[REDACTED]") }

// ReplaceAttr is a slog.HandlerOptions.ReplaceAttr that redacts string and error values.
func ReplaceAttr(_ []string, a slog.Attr) slog.Attr {
	switch v := a.Value.Any().(type) {
	case string:
		a.Value = slog.StringValue(Redact(v))
	case error:
		a.Value = slog.StringValue(Redact(v.Error()))
	}
	return a
}
