package webapi

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"soloist-hub/internal/store"
)

type memKV struct {
	mu sync.Mutex
	m  map[string][]byte
}

func (k *memKV) GetKV(_ context.Context, key string) ([]byte, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	v, ok := k.m[key]
	if !ok {
		return nil, store.ErrNotFound
	}
	return v, nil
}

func (k *memKV) PutKV(_ context.Context, key string, v []byte) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.m[key] = v
	return nil
}

func (k *memKV) DeleteKV(_ context.Context, key string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	delete(k.m, key)
	return nil
}

// fakeSpotify is the token endpoint: it records each form and answers with the next reply.
type fakeSpotify struct {
	forms   []url.Values
	auth    []string
	replies []string // JSON bodies; a body starting with "400 " is sent with that status
}

func (f *fakeSpotify) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	f.forms = append(f.forms, r.PostForm)
	f.auth = append(f.auth, r.Header.Get("Authorization"))
	body := f.replies[0]
	f.replies = f.replies[1:]
	if b, ok := strings.CutPrefix(body, "400 "); ok {
		w.WriteHeader(http.StatusBadRequest)
		body = b
	}
	_, _ = w.Write([]byte(body))
}

const redirect = "https://127.0.0.1:8443/oauth/callback"

func newClient(t *testing.T, kv *memKV, key byte, f *fakeSpotify) *Client {
	t.Helper()
	c, err := New("0123456789abcdef0123456789abcdef", redirect, []byte(strings.Repeat(string(rune(key)), 32)), kv)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	c.TokenURL = srv.URL
	return c
}

func TestSignInAndRefresh(t *testing.T) {
	ctx := context.Background()
	t0 := time.Unix(1_800_000_000, 0)
	kv := &memKV{m: map[string][]byte{}}
	f := &fakeSpotify{replies: []string{
		`{"access_token":"at1","refresh_token":"rt1","expires_in":3600}`,
		`{"access_token":"at2","refresh_token":"rt2","expires_in":3600}`, // rotates the refresh token
		`{"access_token":"at3","expires_in":3600}`,                       // keeps it
		`400 {"error":"invalid_grant","error_description":"Refresh token revoked"}`,
	}}
	c := newClient(t, kv, 'k', f)

	u, err := url.Parse(c.Begin(t0))
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if q.Get("code_challenge_method") != "S256" || q.Get("redirect_uri") != redirect || q.Get("client_id") == "" || len(q.Get("state")) < 22 {
		t.Fatalf("authorize URL %s", u)
	}
	if !errors.Is(c.Finish(ctx, "wrong", "code1", t0), ErrBadState) || len(f.forms) != 0 {
		t.Fatal("a wrong state must fail without calling Spotify")
	}
	if !errors.Is(c.Finish(ctx, q.Get("state"), "code1", t0.Add(loginTTL)), ErrBadState) {
		t.Fatal("an expired sign-in must fail")
	}
	if err := c.Finish(ctx, q.Get("state"), "code1", t0); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(c.Finish(ctx, q.Get("state"), "code1", t0), ErrBadState) {
		t.Fatal("a state must work once")
	}
	got := f.forms[0]
	sum := sha256.Sum256([]byte(got.Get("code_verifier")))
	if got.Get("grant_type") != "authorization_code" || got.Get("code") != "code1" || got.Get("redirect_uri") != redirect ||
		got.Get("client_id") == "" || base64.RawURLEncoding.EncodeToString(sum[:]) != q.Get("code_challenge") || f.auth[0] != "" {
		t.Fatalf("code exchange form %v, Authorization %q", got, f.auth[0])
	}
	if strings.Contains(string(kv.m[refreshKey]), "rt1") {
		t.Fatal("refresh token stored in plain text")
	}

	for _, s := range []struct {
		at                  time.Duration
		access, sentRefresh string
	}{
		{time.Minute, "at1", ""},      // cached
		{time.Hour, "at2", "rt1"},     // expires a minute early: refresh
		{2 * time.Hour, "at3", "rt2"}, // the rotated token is the one sent
	} {
		calls := len(f.forms)
		if tok, err := c.AccessToken(ctx, t0.Add(s.at)); err != nil || tok != s.access {
			t.Fatalf("at +%v: %q, %v; want %s", s.at, tok, err, s.access)
		}
		if s.sentRefresh != "" && (len(f.forms) != calls+1 || f.forms[calls].Get("grant_type") != "refresh_token" || f.forms[calls].Get("refresh_token") != s.sentRefresh) {
			t.Fatalf("at +%v: refresh forms %v", s.at, f.forms[calls:])
		}
	}
	// Not rotated last time, so rt2 is sent again; Spotify says it was revoked.
	if _, err := c.AccessToken(ctx, t0.Add(3*time.Hour)); !errors.Is(err, ErrNotConnected) || f.forms[3].Get("refresh_token") != "rt2" {
		t.Fatalf("after invalid_grant: %v, form %v", err, f.forms[3])
	}
	if ok, _ := c.Connected(ctx); ok {
		t.Fatal("still connected after Spotify revoked the token")
	}
}

func TestWrongKeyCantDecrypt(t *testing.T) {
	ctx := context.Background()
	kv := &memKV{m: map[string][]byte{}}
	f := &fakeSpotify{replies: []string{`{"access_token":"at1","refresh_token":"rt-secret","expires_in":3600}`}}
	a := newClient(t, kv, 'a', f)
	u, _ := url.Parse(a.Begin(time.Unix(0, 0)))
	if err := a.Finish(ctx, u.Query().Get("state"), "c", time.Unix(0, 0)); err != nil {
		t.Fatal(err)
	}
	b := newClient(t, kv, 'b', &fakeSpotify{})
	_, err := b.AccessToken(ctx, time.Unix(0, 0))
	if err == nil || strings.Contains(err.Error(), "rt-secret") || len(kv.m) != 1 {
		t.Fatalf("other key: %v (stored token must stay for the right key)", err)
	}
}

func TestNewRejectsBadConfig(t *testing.T) {
	for _, c := range []struct {
		id  string
		key int
	}{{"", 32}, {"has space in it 0123456789", 32}, {"0123456789abcdef0123456789abcdef", 16}} {
		if _, err := New(c.id, redirect, make([]byte, c.key), &memKV{}); err == nil {
			t.Errorf("New(%q, %d-byte key) accepted", c.id, c.key)
		}
	}
}
