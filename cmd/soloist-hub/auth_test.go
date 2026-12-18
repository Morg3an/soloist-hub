package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"soloist-hub/internal/auth"
	"soloist-hub/internal/store"
)

func TestTokenPairCertCommands(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "hub.db")
	tk := func(ctx context.Context, a []string, o, e *bytes.Buffer) error { return token(ctx, a, o, e) }
	pr := func(ctx context.Context, a []string, o, e *bytes.Buffer) error { return pair(ctx, a, o, e) }
	ct := func(ctx context.Context, a []string, o, e *bytes.Buffer) error { return cert(ctx, a, o, e) }

	out, err := run(t, tk, "create", "-db", db, "-name", "phone", "-scopes", "control,read")
	secret := regexp.MustCompile(`shub_[A-Za-z0-9_-]{43}`).FindString(out)
	if err != nil || secret == "" {
		t.Fatalf("token create: %v\n%s", err, out)
	}
	for _, bad := range [][]string{{"create", "-db", db}, {"create", "-db", db, "-name", "x", "-scopes", "root"}, {"create", "-db", db, "-name", "a\x1bb"}, {"nope"}, {}} {
		if _, err := run(t, tk, bad...); err == nil {
			t.Errorf("token %q accepted", bad)
		}
	}
	out, err = run(t, tk, "list", "-db", db)
	if err != nil || !strings.Contains(out, "phone") || !strings.Contains(out, "control,read") || strings.Contains(out, "shub_") {
		t.Fatalf("token list: %v\n%s", err, out)
	}
	if out, err = run(t, tk, "revoke", "-db", db, "-id", "1"); err != nil {
		t.Fatalf("revoke: %v %s", err, out)
	}
	if _, err := run(t, tk, "revoke", "-db", db, "-id", "1"); err == nil {
		t.Fatal("double revoke accepted")
	}

	out, err = run(t, pr, "-db", db, "-scopes", "read,control")
	code := regexp.MustCompile(`[0-9A-Z]{4}-[0-9A-Z]{4}`).FindString(out)
	if err != nil || code == "" {
		t.Fatalf("pair: %v\n%s", err, out)
	}

	s, err := store.Open(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	if _, err := s.ValidToken(context.Background(), auth.Hash(secret), time.Now()); err == nil {
		t.Fatal("revoked token still valid")
	}
	if sc, err := s.UsePairingCode(context.Background(), auth.Hash(auth.NormalizeCode(code)), time.Now()); err != nil || len(sc) != 2 {
		t.Fatalf("pairing code: %v %v", sc, err)
	}
	log, _ := s.AuditLog(context.Background(), 10, false)
	if len(log) != 3 || log[0].Action != "pair" || log[2].Action != "token create" {
		t.Fatalf("audit log: %+v", log)
	}

	out, err = run(t, ct, "init", "-dir", filepath.Join(dir, "tls"), "-host", "192.168.1.10,hub.lan")
	if err != nil || !strings.Contains(out, "hub.lan") || !strings.Contains(out, "ca.pem") {
		t.Fatalf("cert init: %v\n%s", err, out)
	}
}

func TestClientCertCommands(t *testing.T) {
	dir := t.TempDir()
	db, tlsDir, p12 := filepath.Join(dir, "hub.db"), filepath.Join(dir, "tls"), filepath.Join(dir, "pixel.p12")
	ct := func(ctx context.Context, a []string, o, e *bytes.Buffer) error { return cert(ctx, a, o, e) }
	if _, err := run(t, ct, "issue", "-dir", tlsDir, "-db", db, "-name", "pixel", "-out", p12); err == nil {
		t.Fatal("issue without a CA accepted")
	}
	if _, err := run(t, ct, "init", "-dir", tlsDir); err != nil {
		t.Fatal(err)
	}
	out, err := run(t, ct, "issue", "-dir", tlsDir, "-db", db, "-name", "pixel", "-out", p12)
	if err != nil || !strings.Contains(out, "password, shown once: ") {
		t.Fatalf("issue: %v\n%s", err, out)
	}
	if fi, err := os.Stat(p12); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("p12 file: %v %v", fi, err)
	}
	if _, err := run(t, ct, "issue", "-dir", tlsDir, "-db", db, "-name", "pixel", "-out", p12); err == nil {
		t.Fatal("overwrote an existing p12 file")
	}
	if _, err := run(t, ct, "issue", "-dir", tlsDir, "-db", db, "-name", "../x", "-out", filepath.Join(dir, "x.p12")); err == nil {
		t.Fatal("bad name accepted")
	}
	out, err = run(t, ct, "list", "-db", db)
	if err != nil || !strings.Contains(out, "pixel") || !strings.Contains(out, "active") || strings.Contains(out, "password") {
		t.Fatalf("list: %v\n%s", err, out)
	}
	if _, err := run(t, ct, "revoke", "-db", db, "-id", "1"); err != nil {
		t.Fatal(err)
	}
	if _, err := run(t, ct, "revoke", "-db", db, "-id", "1"); err == nil {
		t.Fatal("double revoke accepted")
	}
	if out, _ = run(t, ct, "list", "-db", db); !strings.Contains(out, "revoked") {
		t.Fatalf("list after revoke:\n%s", out)
	}
	s, err := store.Open(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	log, _ := s.AuditLog(context.Background(), 10, false)
	if len(log) != 2 || log[0].Action != "cert revoke" || log[1].Action != "cert issue" {
		t.Fatalf("audit log: %+v", log)
	}
}
