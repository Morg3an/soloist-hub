package webapi

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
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
	if q.Get("code_challenge_method") != "S256" || q.Get("scope") != "playlist-read-private user-library-read" || q.Get("redirect_uri") != redirect || q.Get("client_id") == "" || len(q.Get("state")) < 22 {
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

// connected returns a client signed in with access token "at1"; later refreshes give "at2", ….
func connected(t *testing.T, search http.HandlerFunc) *Client {
	t.Helper()
	f := &fakeSpotify{replies: []string{
		`{"access_token":"at1","refresh_token":"rt1","expires_in":3600}`,
		`{"access_token":"at2","expires_in":3600}`,
	}}
	c := newClient(t, &memKV{m: map[string][]byte{}}, 'k', f)
	srv := httptest.NewServer(search)
	t.Cleanup(srv.Close)
	c.APIURL = srv.URL
	u, _ := url.Parse(c.Begin(time.Unix(0, 0)))
	if err := c.Finish(context.Background(), u.Query().Get("state"), "c", time.Unix(0, 0)); err != nil {
		t.Fatal(err)
	}
	return c
}

const id22 = "0123456789abcdefghijkl"

// One of each kind, plus entries that must be dropped: null, wrong kind, a taken-down album.
var searchAnswer = `{
 "tracks": {"items": [
  {"uri": "spotify:track:` + id22 + `", "name": "Song", "explicit": true, "duration_ms": 200000,
   "artists": [{"name": "A"}, {"name": "B"}],
   "album": {"name": "Record", "images": [{"url": "https://i.scdn.co/image/big"}, {"url": "https://i.scdn.co/image/small"}, {"url": "https://evil.example/x"}, {"url": "https://i.scdn.co.evil.example/x"}, {"url": "http://i.scdn.co/x"}]}},
  {"uri": "spotify:artist:` + id22 + `", "name": "Wrong kind"}]},
 "albums": {"items": [
  {"uri": "spotify:album:` + id22 + `", "name": "Record", "artists": [{"name": "A"}], "images": [{"url": "https://i.scdn.co/image/a"}]},
  {"uri": "spotify:album:` + id22 + `", "name": ""}]},
 "playlists": {"items": [null,
  {"uri": "spotify:playlist:` + id22 + `", "name": "Mix", "owner": {"display_name": "Someone"}, "images": [{"url": "https://mosaic.scdn.co/640/x"}]}]},
 "episodes": {"items": [
  {"uri": "spotify:episode:` + id22 + `", "name": "Ep", "explicit": false, "duration_ms": 1000, "images": [{"url": "https://i.scdn.co/image/e"}]}]}
}`

func TestSearch(t *testing.T) {
	ctx := context.Background()
	t0 := time.Unix(1000, 0)
	var calls []*http.Request
	reply := []func(w http.ResponseWriter){}
	c := connected(t, func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r)
		if len(reply) > 0 {
			reply[0](w)
			reply = reply[1:]
			return
		}
		_, _ = io.WriteString(w, searchAnswer)
	})

	r, err := c.Search(ctx, "Song", t0)
	if err != nil {
		t.Fatal(err)
	}
	q := calls[0].URL.Query()
	if calls[0].URL.Path != "/search" || q.Get("q") != "Song" || q.Get("type") != "track,album,playlist,episode" || q.Get("limit") != "5" || q.Has("market") ||
		calls[0].Header.Get("Authorization") != "Bearer at1" {
		t.Fatalf("request %v %q", q, calls[0].Header.Get("Authorization"))
	}
	want := Results{
		Tracks:    []Item{{URI: "spotify:track:" + id22, Name: "Song", Artists: []string{"A", "B"}, Album: "Record", Explicit: true, DurationMS: 200000, Image: "https://i.scdn.co/image/small"}},
		Albums:    []Item{{URI: "spotify:album:" + id22, Name: "Record", Artists: []string{"A"}, Image: "https://i.scdn.co/image/a"}},
		Playlists: []Item{{URI: "spotify:playlist:" + id22, Name: "Mix", Owner: "Someone", Image: "https://mosaic.scdn.co/640/x"}},
		Episodes:  []Item{{URI: "spotify:episode:" + id22, Name: "Ep", DurationMS: 1000, Image: "https://i.scdn.co/image/e"}},
	}
	if !reflect.DeepEqual(r, want) {
		t.Fatalf("results\n got %+v\nwant %+v", r, want)
	}

	if _, err := c.Search(ctx, "song", t0.Add(59*time.Second)); err != nil || len(calls) != 1 {
		t.Fatalf("same search within a minute must come from the cache: %v, %d calls", err, len(calls))
	}
	if _, err := c.Search(ctx, "song", t0.Add(time.Minute)); err != nil || len(calls) != 2 {
		t.Fatalf("cache must expire: %v, %d calls", err, len(calls))
	}

	// Spotify says slow down: nothing goes out until Retry-After has passed.
	reply = append(reply, func(w http.ResponseWriter) {
		w.Header().Set("Retry-After", "7")
		w.WriteHeader(http.StatusTooManyRequests)
	})
	t1 := t0.Add(2 * time.Minute)
	var slow *SlowDown
	if _, err := c.Search(ctx, "x", t1); !errors.As(err, &slow) || slow.Wait != 7*time.Second {
		t.Fatalf("429: %v", err)
	}
	if _, err := c.Search(ctx, "y", t1.Add(6*time.Second)); !errors.As(err, &slow) || slow.Wait != time.Second || len(calls) != 3 {
		t.Fatalf("during the wait: %v, %d calls", err, len(calls))
	}
	if _, err := c.Search(ctx, "y", t1.Add(7*time.Second)); err != nil || len(calls) != 4 {
		t.Fatalf("after the wait: %v, %d calls", err, len(calls))
	}

	// A 401 (token revoked before it expired) refreshes once and retries.
	reply = append(reply, func(w http.ResponseWriter) { w.WriteHeader(http.StatusUnauthorized) })
	if _, err := c.Search(ctx, "z", t1.Add(8*time.Second)); err != nil || len(calls) != 6 || calls[5].Header.Get("Authorization") != "Bearer at2" {
		t.Fatalf("401 retry: %v, %d calls", err, len(calls))
	}
	reply = append(reply, func(w http.ResponseWriter) { w.WriteHeader(http.StatusForbidden) })
	if _, err := c.Search(ctx, "w", t1.Add(9*time.Second)); err == nil || strings.Contains(err.Error(), "at2") {
		t.Fatalf("403: %v", err)
	}
}

func TestSearchNotConnected(t *testing.T) {
	c := newClient(t, &memKV{m: map[string][]byte{}}, 'k', &fakeSpotify{})
	if _, err := c.Search(context.Background(), "x", time.Unix(0, 0)); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("got %v", err)
	}
}

func TestLibrary(t *testing.T) {
	ctx := context.Background()
	t0 := time.Unix(1000, 0)
	var got []string
	c := connected(t, func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.URL.Path+"?"+r.URL.RawQuery)
		switch {
		case r.URL.Path == "/me/playlists" && r.URL.Query().Get("offset") == "0":
			_, _ = io.WriteString(w, `{"next":"https://api.spotify.com/v1/me/playlists?offset=50&limit=50","items":[null,
			  {"uri":"spotify:playlist:`+id22+`","name":"Mine","owner":{"display_name":"Me"},"images":[{"url":"https://mosaic.scdn.co/60/x"}]}]}`)
		case r.URL.Path == "/me/playlists":
			_, _ = io.WriteString(w, `{"next":null,"items":[]}`)
		case r.URL.Path == "/me/albums":
			_, _ = io.WriteString(w, `{"next":null,"items":[null,{"added_at":"2026-01-01T00:00:00Z",
			  "album":{"uri":"spotify:album:`+id22+`","name":"Record","artists":[{"name":"A"}],"images":[{"url":"https://i.scdn.co/image/a"}]}}]}`)
		default:
			w.WriteHeader(http.StatusForbidden) // e.g. a scope the account never granted
		}
	})

	p, err := c.Playlists(ctx, 0, t0)
	want := Page{Items: []Item{{URI: "spotify:playlist:" + id22, Name: "Mine", Owner: "Me", Image: "https://mosaic.scdn.co/60/x"}}, Next: 50}
	if err != nil || !reflect.DeepEqual(p, want) {
		t.Fatalf("playlists: %+v %v", p, err)
	}
	if p, err := c.Playlists(ctx, 50, t0); err != nil || p.Next != 0 || len(p.Items) != 0 {
		t.Fatalf("last page: %+v %v", p, err)
	}
	a, err := c.Albums(ctx, 0, t0)
	if err != nil || !reflect.DeepEqual(a, Page{Items: []Item{{URI: "spotify:album:" + id22, Name: "Record", Artists: []string{"A"}, Image: "https://i.scdn.co/image/a"}}}) {
		t.Fatalf("albums: %+v %v", a, err)
	}
	wantCalls := []string{"/me/playlists?limit=50&offset=0", "/me/playlists?limit=50&offset=50", "/me/albums?limit=50&offset=0"}
	if !reflect.DeepEqual(got, wantCalls) {
		t.Fatalf("requests %v", got)
	}
	c.APIURL += "/forbidden"
	if _, err := c.Albums(ctx, 0, t0); !errors.Is(err, ErrNotAllowed) {
		t.Fatalf("403: %v", err)
	}
}
