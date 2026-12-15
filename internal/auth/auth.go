// Package auth holds the hub's credential primitives: secrets, scopes, pairing codes and the
// private CA / server certificate. Storage lives in internal/store; enforcement in internal/api.
package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
)

// Scopes, from least to most powerful. admin implies all others.
const (
	Read    = "read"
	Control = "control"
	Volume  = "volume"
	Search  = "search"
	Admin   = "admin"
)

var allScopes = []string{Read, Control, Volume, Search, Admin}

// TokenPrefix marks hub bearer tokens (and lets gitleaks find leaked ones).
const TokenPrefix = "shub_"

// NewSecret returns prefix + 32 random bytes (base64url) and the SHA-256 hash to store.
func NewSecret(prefix string) (secret string, hash []byte) {
	b := make([]byte, 32)
	_, _ = rand.Read(b) // crypto/rand.Read never fails (Go ≥ 1.24)
	secret = prefix + base64.RawURLEncoding.EncodeToString(b)
	return secret, Hash(secret)
}

// Hash is the stored form of a secret. Secrets are high-entropy, so a fast hash is enough.
func Hash(secret string) []byte {
	h := sha256.Sum256([]byte(secret))
	return h[:]
}

// ParseScopes validates a comma-separated scope list and returns it sorted and de-duplicated.
func ParseScopes(s string) ([]string, error) {
	var out []string
	for _, sc := range strings.Split(s, ",") {
		sc = strings.TrimSpace(sc)
		if !slices.Contains(allScopes, sc) {
			return nil, fmt.Errorf("unknown scope %q (want %s)", sc, strings.Join(allScopes, ", "))
		}
		if !slices.Contains(out, sc) {
			out = append(out, sc)
		}
	}
	slices.Sort(out)
	return out, nil
}

// Has reports whether scopes grant want. admin grants everything.
func Has(scopes []string, want string) bool {
	return slices.Contains(scopes, want) || slices.Contains(scopes, Admin)
}

// Crockford base32 without I, L, O, U: easy to read aloud and type on a phone.
const codeAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// PairingTTL is how long a pairing code can be used.
const PairingTTL = 5 * time.Minute

// NewPairingCode returns an 8-character code formatted XXXX-XXXX (40 bits) and its hash.
func NewPairingCode() (code string, hash []byte) {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	for i := range b {
		b[i] = codeAlphabet[b[i]&31] // 256 is a multiple of 32: no modulo bias
	}
	code = string(b[:4]) + "-" + string(b[4:])
	return code, Hash(NormalizeCode(code))
}

// NormalizeCode turns user input ("abcd efgh", "ABCD-EFGH") into the hashed form.
func NormalizeCode(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '-' || r == ' ' {
			return -1
		}
		return r
	}, strings.ToUpper(s))
}

// ValidName accepts a short human label for a token or session: 1-64 bytes, printable
// only (no control, format or bidi characters that could disguise a name in a listing).
func ValidName(n string) bool {
	if n == "" || len(n) > 64 {
		return false
	}
	for _, r := range n {
		if !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}
