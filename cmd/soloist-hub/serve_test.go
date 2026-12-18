package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"soloist-hub/internal/auth"
	"soloist-hub/internal/logx"
	"soloist-hub/internal/store"
)

// syncBuf is a log buffer the test can read while serve writes to it.
type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }

func (s *syncBuf) String() string { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

// runServe starts serve (Soloist unreachable) and waits until it is serving. stop cancels it
// and fails the test unless it exits cleanly.
func runServe(t *testing.T, dir string, listen string) (logs *syncBuf, stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	logs = &syncBuf{}
	done := make(chan error, 1)
	go func() {
		done <- serve(ctx, []string{
			"-ws", "127.0.0.1:1", "-db", filepath.Join(dir, "hub.db"),
			"-tls-dir", filepath.Join(dir, "tls"), "-listen", listen,
		}, logs)
	}()
	for deadline := time.Now().Add(5 * time.Second); !strings.Contains(logs.String(), "soloist-hub serving"); time.Sleep(20 * time.Millisecond) {
		select {
		case err := <-done:
			t.Fatalf("serve exited early: %v\n%s", err, logs.String())
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("serve did not start:\n%s", logs.String())
		}
	}
	return logs, func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("serve: %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("serve did not stop")
		}
	}
}

// serve must start without `cert init` (it makes a loopback certificate) and exit cleanly.
func TestServeCreatesCertAndStops(t *testing.T) {
	dir := t.TempDir()
	_, stop := runServe(t, dir, "127.0.0.1:0")
	if _, err := os.Stat(filepath.Join(dir, "tls", "ca.pem")); err != nil {
		t.Fatalf("no certificate created: %v", err)
	}
	stop()
}

// A LAN address that isn't up (Wi-Fi not connected yet, another network) or isn't in the
// certificate must not stop the hub: loopback keeps serving.
func TestServeLoopbackPlusAbsentLANAddress(t *testing.T) {
	dir := t.TempDir()
	const lan = "10.255.255.1" // private, not on any test machine
	if _, err := auth.InitCerts(filepath.Join(dir, "tls"), []string{lan}, time.Now()); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, port, _ := net.SplitHostPort(l.Addr().String())
	_ = l.Close()

	// Bad syntax, or a first (required) address that isn't in the certificate.
	for _, bad := range []string{"127.0.0.1:" + port + ",10.255.255.1:1", ":" + port, "192.168.77.77:" + port, "nope"} {
		if err := serve(context.Background(), []string{"-ws", "127.0.0.1:1", "-db", filepath.Join(dir, "hub.db"), "-tls-dir", filepath.Join(dir, "tls"), "-listen", bad}, &bytes.Buffer{}); err == nil {
			t.Errorf("-listen %q accepted", bad)
		}
	}

	logs, stop := runServe(t, dir, "127.0.0.1:"+port+","+lan+":"+port+",192.168.77.77:"+port+",:"+port)
	defer stop()
	if n := strings.Count(logs.String(), "skipping listen address"); n != 2 {
		t.Fatalf("%d addresses skipped, want 2 (not in the certificate):\n%s", n, logs.String())
	}
	pool := x509.NewCertPool()
	ca, _ := os.ReadFile(filepath.Join(dir, "tls", "ca.pem"))
	pool.AppendCertsFromPEM(ca)
	c := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}}, Timeout: 5 * time.Second}
	resp, err := c.Get("https://127.0.0.1:" + port + "/api/v1/health")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("health over loopback: %d", resp.StatusCode)
	}
}

func TestSpotifyNeedsClientIDAndKey(t *testing.T) {
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	creds := t.TempDir()
	for _, c := range []struct {
		name, id, creds string
		key             []byte
		on              bool
	}{
		{"no client ID", "", creds, make([]byte, 32), false},
		{"no credential", "0123456789abcdef0123456789abcdef", "", nil, false},
		{"short key", "0123456789abcdef0123456789abcdef", creds, make([]byte, 16), false},
		{"both", "0123456789abcdef0123456789abcdef", creds, make([]byte, 32), true},
	} {
		t.Setenv("SPOTIFY_APP_CLIENT_ID", c.id)
		t.Setenv("CREDENTIALS_DIRECTORY", c.creds)
		if c.key != nil {
			if err := os.WriteFile(filepath.Join(creds, "webapi-key"), c.key, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		var logs bytes.Buffer
		got := spotify(db, "8443", slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{ReplaceAttr: logx.ReplaceAttr})))
		if (got != nil) != c.on {
			t.Errorf("%s: spotify on = %v, want %v (log: %s)", c.name, got != nil, c.on, logs.String())
		}
	}
}

func TestVersionPrefersRelease(t *testing.T) {
	if v := version(); v == "" {
		t.Fatal("empty version without a release tag")
	}
	release = "v1.0.0"
	t.Cleanup(func() { release = "" })
	if v := version(); v != "v1.0.0" {
		t.Fatalf("version %q, want the release tag", v)
	}
}
