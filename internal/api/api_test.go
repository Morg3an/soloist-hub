package api

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"soloist-hub/internal/auth"
	"soloist-hub/internal/bus"
	"soloist-hub/internal/state"
	"soloist-hub/internal/store"
	"soloist-hub/internal/upstream"
	"soloist-hub/internal/webapi"
)

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *fakeClock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

// fakeSender records commands; it answers with err, or publishes confirm on the bus.
type fakeSender struct {
	mu      sync.Mutex
	sent    []upstream.Command
	err     error
	confirm upstream.Event
	bus     *bus.Bus[upstream.Event]
}

func (f *fakeSender) Send(_ context.Context, cmd upstream.Command) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, cmd)
	if f.err == nil && f.confirm != nil {
		f.bus.Publish(f.confirm)
	}
	return f.err
}

func (f *fakeSender) last() (upstream.Command, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.sent) == 0 {
		return upstream.Command{}, 0
	}
	return f.sent[len(f.sent)-1], len(f.sent)
}

type env struct {
	t     *testing.T
	s     *Server
	h     http.Handler
	db    *store.Store
	bus   *bus.Bus[upstream.Event]
	st    *state.State
	up    *fakeSender
	clock *fakeClock
	pace  bool // advance the clock 2s per call, to stay within the control rate limit
}

const (
	loopback = "127.0.0.1:50000"
	lan      = "192.168.1.20:50000"
	host     = "hub.lan:8443"
)

var certEnd = time.Date(2028, 1, 16, 12, 0, 0, 0, time.UTC)

func newEnv(t *testing.T) *env {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	c := &fakeClock{t: time.Now()}
	b := bus.New[upstream.Event]()
	st := state.New(c)
	go st.Run(ctx, b.Subscribe(64, bus.Block).C)
	up := &fakeSender{bus: b}
	s := New(Config{Hosts: []string{"127.0.0.1", "::1", "localhost", "hub.lan"}, Port: "8443", MaxVolume: 80, CertEnd: certEnd}, db, st, b, up, c, slog.New(slog.DiscardHandler))
	s.confirmTimeout = 50 * time.Millisecond
	e := &env{t: t, s: s, h: s.Handler(), db: db, bus: b, st: st, up: up, clock: c}
	e.playing(40)
	return e
}

// playing puts the state into "connected, logged in, playing at volume v".
func (e *env) playing(v int) {
	e.bus.Publish(upstream.Connected{})
	e.bus.Publish(upstream.AuthState{LoggedIn: true, IsActive: true})
	e.bus.Publish(upstream.PlaybackState{Status: "playing", Volume: v})
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		if sn := e.st.Snapshot(); sn.LoggedIn && sn.Volume == v {
			return
		}
	}
	e.t.Fatal("state never caught up")
}

func (e *env) token(scopes ...string) string {
	e.t.Helper()
	secret, hash := auth.NewSecret(auth.TokenPrefix)
	if _, err := e.db.CreateToken(context.Background(), "t-"+strings.Join(scopes, "-"), hash, scopes, time.Time{}, e.clock.Now()); err != nil {
		e.t.Fatal(err)
	}
	return secret
}

type call struct {
	method, path, body string
	from               string // RemoteAddr; default loopback
	host               string // default hub.lan:8443
	hdr                map[string]string
	cert               *x509.Certificate // client certificate on the connection
}

func (e *env) do(c call) *httptest.ResponseRecorder {
	e.t.Helper()
	r := httptest.NewRequest(c.method, "https://hub.lan:8443"+c.path, strings.NewReader(c.body))
	r.RemoteAddr, r.Host = loopback, host
	if c.from != "" {
		r.RemoteAddr = c.from
	}
	if c.host != "" {
		r.Host = c.host
	}
	if c.cert != nil {
		r.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{c.cert}}
	}
	if c.body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	for k, v := range c.hdr {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, r)
	if e.pace {
		e.clock.add(2 * time.Second)
	}
	return w
}

func bearer(tok string) map[string]string { return map[string]string{"Authorization": "Bearer " + tok} }

func expect(t *testing.T, w *httptest.ResponseRecorder, want int) {
	t.Helper()
	if w.Code != want {
		t.Fatalf("status %d, want %d: %s", w.Code, want, w.Body)
	}
}

// probe is a request that passes validation on each route, so only auth, scope and rate
// limits decide the outcome.
func probe(rt route) call {
	method, path, _ := strings.Cut(rt.pattern, " ")
	c := call{method: method, path: strings.ReplaceAll(path, "{id}", "999")}
	switch rt.pattern {
	case "POST /api/v1/commands":
		c.body = `{"command":"pause"}`
	case "POST /api/v1/admin/tokens":
		c.body = `{"name":"x"}`
	case "POST /api/v1/admin/pairing-codes":
		c.body = `{"scopes":"read"}`
	case "POST /api/v1/session":
		c.body = `{"token":"shub_wrong"}`
	case "POST /api/v1/intent":
		c.body = `{"text":"pause"}`
	case "GET /api/v1/search":
		c.path += "?q=x"
	}
	return c
}

// TestEveryRoute is the per-endpoint security suite (AGENTS.md rule 3): every route in the
// table, including ones added later, must refuse missing credentials (401), missing scope
// (403) and too many requests (429), and must write audit entries.
func TestEveryRoute(t *testing.T) {
	for _, rt := range routes {
		t.Run(rt.pattern, func(t *testing.T) {
			e := newEnv(t)
			e.up.err = upstream.ErrNotConnected // commands fail fast; only the chain is under test
			c := probe(rt)
			if rt.scope != public {
				expect(t, e.do(c), http.StatusUnauthorized)

				wrong := auth.Search // a scope only the search route needs
				if rt.scope == auth.Search {
					wrong = auth.Read
				}
				c.hdr = bearer(e.token(wrong))
				w := e.do(c)
				expect(t, w, http.StatusForbidden)
				if !strings.Contains(w.Body.String(), "scope") {
					t.Fatalf("403 without scope message: %s", w.Body)
				}
				c.hdr = bearer(e.token(auth.Admin))
			}
			if rt.pattern == "GET /api/v1/events" {
				return // streams; its 429 (stream cap) is in TestSSE
			}
			got429 := false
			for range 200 {
				if w := e.do(c); w.Code == http.StatusTooManyRequests {
					if w.Header().Get("Retry-After") == "" {
						t.Fatal("429 without Retry-After")
					}
					got429 = true
					break
				}
			}
			if !got429 {
				t.Fatal("never rate-limited")
			}
			log, err := e.db.AuditLog(context.Background(), 1000, false)
			if err != nil {
				t.Fatal(err)
			}
			var n429 int
			for _, a := range log {
				if a.Action == rt.pattern && a.Result == "429" {
					n429++
				}
			}
			if rt.pattern != "GET /api/v1/health" && n429 == 0 {
				t.Fatal("429 not audited")
			}
		})
	}
}

func TestHostAllowlistAndHeaders(t *testing.T) {
	e := newEnv(t)
	tok := e.token(auth.Read)
	for _, h := range []string{"evil.example", "evil.example:8443", "hub.lan.evil.example", "192.168.1.99:8443"} {
		w := e.do(call{method: "GET", path: "/api/v1/state", host: h, hdr: bearer(tok)})
		expect(t, w, http.StatusMisdirectedRequest)
	}
	for _, h := range []string{"127.0.0.1:8443", "[::1]:8443", "localhost", "HUB.LAN:8443"} {
		expect(t, e.do(call{method: "GET", path: "/api/v1/state", host: h, hdr: bearer(tok)}), http.StatusOK)
	}
	w := e.do(call{method: "GET", path: "/api/v1/state"}) // 401 responses carry the headers too
	for k, want := range map[string]string{
		"Content-Security-Policy":   "frame-ancestors 'none'",
		"Strict-Transport-Security": "max-age=",
		"X-Content-Type-Options":    "nosniff",
		"Referrer-Policy":           "no-referrer",
		"Cache-Control":             "no-store",
		"X-Request-Id":              "",
	} {
		if got := w.Header().Get(k); got == "" || !strings.Contains(got, want) {
			t.Errorf("%s = %q, want it to contain %q", k, got, want)
		}
	}
	log, _ := e.db.AuditLog(context.Background(), 100, false)
	var rejected int
	for _, a := range log {
		if a.Target == "host" && a.Result == "421" {
			rejected++
		}
	}
	if rejected != 4 {
		t.Fatalf("%d bad-Host requests audited, want 4", rejected)
	}
}

// login opens a session with a token and returns the cookie and CSRF token.
func (e *env) login(body string) (*http.Cookie, string) {
	e.t.Helper()
	w := e.do(call{method: "POST", path: "/api/v1/session", body: body})
	expect(e.t, w, http.StatusCreated)
	var out struct {
		CSRF string `json:"csrf_token"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	cookies := w.Result().Cookies()
	if len(cookies) != 1 || out.CSRF == "" {
		e.t.Fatalf("login gave %d cookies, csrf %q", len(cookies), out.CSRF)
	}
	return cookies[0], out.CSRF
}

func TestSessionCookieAndCSRF(t *testing.T) {
	e := newEnv(t)
	tok := e.token(auth.Read, auth.Control)
	w := e.do(call{method: "POST", path: "/api/v1/session", body: `{"token":"` + tok + `"}`})
	expect(t, w, http.StatusCreated)
	sc := w.Header().Get("Set-Cookie")
	for _, want := range []string{"__Host-shub_session=shs_", "Path=/", "Secure", "HttpOnly", "SameSite=Strict", "Max-Age="} {
		if !strings.Contains(sc, want) {
			t.Errorf("Set-Cookie %q lacks %q", sc, want)
		}
	}
	if strings.Contains(sc, "Domain") {
		t.Errorf("Set-Cookie %q has a Domain", sc)
	}

	cookie, csrf := e.login(`{"token":"` + tok + `"}`)
	withCookie := func(extra map[string]string) map[string]string {
		h := map[string]string{"Cookie": cookie.Name + "=" + cookie.Value}
		for k, v := range extra {
			h[k] = v
		}
		return h
	}
	expect(t, e.do(call{method: "GET", path: "/api/v1/state", hdr: withCookie(nil)}), http.StatusOK)
	pause := call{method: "POST", path: "/api/v1/commands", body: `{"command":"pause"}`}
	for name, hdr := range map[string]map[string]string{
		"no token":    withCookie(nil),
		"wrong token": withCookie(map[string]string{"X-CSRF-Token": "nope"}),
	} {
		pause.hdr = hdr
		if w := e.do(pause); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "CSRF") {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	if _, n := e.up.last(); n != 0 {
		t.Fatal("a command was sent without a valid CSRF token")
	}
	pause.hdr = withCookie(map[string]string{"X-CSRF-Token": csrf})
	expect(t, e.do(pause), http.StatusAccepted)

	// Logout ends the session.
	expect(t, e.do(call{method: "DELETE", path: "/api/v1/session", hdr: withCookie(map[string]string{"X-CSRF-Token": csrf})}), http.StatusNoContent)
	expect(t, e.do(call{method: "GET", path: "/api/v1/state", hdr: withCookie(nil)}), http.StatusUnauthorized)

	// Sessions expire after 12 h idle.
	cookie, _ = e.login(`{"token":"` + tok + `"}`)
	e.clock.add(sessionIdle + time.Second)
	expect(t, e.do(call{method: "GET", path: "/api/v1/state", hdr: withCookie(nil)}), http.StatusUnauthorized)
}

func TestOriginChecks(t *testing.T) {
	e := newEnv(t)
	tok := e.token(auth.Control)
	for name, hdr := range map[string]map[string]string{
		"foreign origin":    {"Origin": "https://evil.example"},
		"other port":        {"Origin": "https://hub.lan:9999"},
		"plain http":        {"Origin": "http://hub.lan:8443"},
		"cross-site fetch":  {"Sec-Fetch-Site": "cross-site"},
		"same-site fetch":   {"Sec-Fetch-Site": "same-site"},
		"null origin":       {"Origin": "null"},
		"foreign on stream": {"Origin": "https://evil.example", "path": "/api/v1/events"},
	} {
		c := call{method: "POST", path: "/api/v1/commands", body: `{"command":"pause"}`, hdr: bearer(tok)}
		if p := hdr["path"]; p != "" {
			c = call{method: "GET", path: p, hdr: bearer(tok)}
		}
		for k, v := range hdr {
			if k != "path" {
				c.hdr[k] = v
			}
		}
		if w := e.do(c); w.Code != http.StatusForbidden {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	ok := bearer(tok)
	ok["Origin"], ok["Sec-Fetch-Site"] = "https://hub.lan:8443", "same-origin"
	expect(t, e.do(call{method: "POST", path: "/api/v1/commands", body: `{"command":"pause"}`, hdr: ok}), http.StatusAccepted)
}

func TestLoginLockoutAndPairing(t *testing.T) {
	e := newEnv(t)
	good := e.token(auth.Read)
	for range 6 {
		e.do(call{method: "GET", path: "/api/v1/state", hdr: bearer(auth.TokenPrefix + "guess")})
	}
	expect(t, e.do(call{method: "GET", path: "/api/v1/state", hdr: bearer(good)}), http.StatusTooManyRequests)
	expect(t, e.do(call{method: "GET", path: "/api/v1/state", hdr: bearer(good), from: lan}), http.StatusOK)
	e.clock.add(time.Minute)
	expect(t, e.do(call{method: "GET", path: "/api/v1/state", hdr: bearer(good)}), http.StatusOK)

	code, hash := auth.NewPairingCode()
	if err := e.db.CreatePairingCode(context.Background(), hash, []string{auth.Read, auth.Control}, e.clock.Now().Add(5*time.Minute), e.clock.Now()); err != nil {
		t.Fatal(err)
	}
	body := `{"code":"` + strings.ToLower(code) + `","name":"phone"}`
	w := e.do(call{method: "POST", path: "/api/v1/session", body: body, from: lan})
	expect(t, w, http.StatusCreated)
	expect(t, e.do(call{method: "POST", path: "/api/v1/session", body: body, from: lan}), http.StatusUnauthorized)

	// A paired device shows up as a token, and revoking it ends the session.
	cookie := map[string]string{"Cookie": w.Result().Cookies()[0].String()}
	expect(t, e.do(call{method: "GET", path: "/api/v1/state", hdr: cookie, from: lan}), http.StatusOK)
	toks, err := e.db.Tokens(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	paired := toks[0] // newest first
	if paired.Name != "phone (paired)" || strings.Join(paired.Scopes, ",") != "read,control" || paired.ExpiresAt.IsZero() {
		t.Fatalf("paired token = %+v", paired)
	}
	if err := e.db.RevokeToken(context.Background(), paired.ID, e.clock.Now()); err != nil {
		t.Fatal(err)
	}
	expect(t, e.do(call{method: "GET", path: "/api/v1/state", hdr: cookie, from: lan}), http.StatusUnauthorized)
	for _, bad := range []string{`{}`, `{"token":"x","code":"y"}`, `{"token":"x","extra":1}`, `{"code":"x","name":"a\u0000b"}`} {
		expect(t, e.do(call{method: "POST", path: "/api/v1/session", body: bad, from: "10.9.9.9:1"}), http.StatusBadRequest)
	}
}

func TestCommands(t *testing.T) {
	e := newEnv(t)
	e.pace = true
	control := e.token(auth.Control)
	// The dashboard reads the ceiling from /status to cap its volume slider.
	if w := e.do(call{method: "GET", path: "/api/v1/status", hdr: bearer(e.token(auth.Read))}); !strings.Contains(w.Body.String(), `"max_volume":80`) {
		t.Fatalf("status without max_volume: %s", w.Body)
	}
	ctlVol := e.token(auth.Control, auth.Volume)
	admin := e.token(auth.Admin)
	track := "spotify:track:6rqhFgbbKwnb9MLmUQDhG6"
	album := "spotify:album:6rqhFgbbKwnb9MLmUQDhG6"
	cases := []struct {
		name, tok, body, from string
		want                  int
		sent                  upstream.Command
	}{
		{"pause", control, `{"command":"pause"}`, "", 202, upstream.Command{Name: "pause"}},
		{"unknown command", control, `{"command":"get_state"}`, "", 400, upstream.Command{}},
		{"raw frame field", control, `{"command":"pause","type":"command"}`, "", 400, upstream.Command{}},
		{"extra arg", control, `{"command":"pause","args":{"uri":"` + track + `"}}`, "", 400, upstream.Command{}},
		{"missing arg", control, `{"command":"seek"}`, "", 400, upstream.Command{}},
		{"seek", control, `{"command":"seek","args":{"position_ms":0}}`, "", 202, upstream.Command{Name: "seek", PositionMs: ptr[int64](0)}},
		{"negative seek", control, `{"command":"seek","args":{"position_ms":-1}}`, "", 400, upstream.Command{}},
		{"play album", control, `{"command":"play","args":{"uri":"` + album + `"}}`, "", 202, upstream.Command{Name: "play", URI: album}},
		{"queue album", control, `{"command":"add_to_queue","args":{"uri":"` + album + `"}}`, "", 400, upstream.Command{}},
		{"queue bad uri", control, `{"command":"add_to_queue","args":{"uri":"spotify:track:x\"}"}}`, "", 400, upstream.Command{}},
		{"shuffle off", control, `{"command":"set_shuffle","args":{"enabled":false}}`, "", 202, upstream.Command{Name: "set_shuffle", Enabled: ptr(false)}},
		{"volume needs scope", control, `{"command":"set_volume","args":{"volume":45}}`, "", 403, upstream.Command{}},
		{"volume ok", ctlVol, `{"command":"set_volume","args":{"volume":60}}`, "", 202, upstream.Command{Name: "set_volume", Volume: ptr(60)}},
		{"volume step", ctlVol, `{"command":"set_volume","args":{"volume":61}}`, "", 422, upstream.Command{}},
		{"volume ceiling", ctlVol, `{"command":"set_volume","args":{"volume":81}}`, "", 422, upstream.Command{}},
		{"mute in one step", ctlVol, `{"command":"set_volume","args":{"volume":0}}`, "", 202, upstream.Command{Name: "set_volume", Volume: ptr(0)}},
		{"volume range", ctlVol, `{"command":"set_volume","args":{"volume":-1}}`, "", 400, upstream.Command{}},
		{"admin big step", admin, `{"command":"set_volume","args":{"volume":80}}`, "", 202, upstream.Command{Name: "set_volume", Volume: ptr(80)}},
		{"admin ceiling", admin, `{"command":"set_volume","args":{"volume":81}}`, "", 422, upstream.Command{}},
		{"admin step over lan", admin, `{"command":"set_volume","args":{"volume":61}}`, lan, 422, upstream.Command{}},
		{"activate needs admin", control, `{"command":"activate"}`, "", 403, upstream.Command{}},
		{"activate over lan", admin, `{"command":"activate"}`, lan, 403, upstream.Command{}},
		{"activate", admin, `{"command":"activate"}`, "", 202, upstream.Command{Name: "activate"}},
		{"admin controls over lan", admin, `{"command":"skip_next"}`, lan, 202, upstream.Command{Name: "skip_next"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e.playing(40)
			_, before := e.up.last()
			w := e.do(call{method: "POST", path: "/api/v1/commands", body: c.body, hdr: bearer(c.tok), from: c.from})
			expect(t, w, c.want)
			got, after := e.up.last()
			if c.want != 202 {
				if after != before {
					t.Fatalf("refused command was sent: %+v", got)
				}
				return
			}
			gj, _ := json.Marshal(got)
			wj, _ := json.Marshal(c.sent)
			if string(gj) != string(wj) {
				t.Fatalf("sent %s, want %s", gj, wj)
			}
		})
	}

	// Above the ceiling (set from a Spotify app), turning it down is still allowed.
	e.playing(100)
	expect(t, e.do(call{method: "POST", path: "/api/v1/commands", body: `{"command":"set_volume","args":{"volume":90}}`, hdr: bearer(ctlVol)}), 202)
	e.playing(85)
	expect(t, e.do(call{method: "POST", path: "/api/v1/commands", body: `{"command":"set_volume","args":{"volume":86}}`, hdr: bearer(ctlVol)}), 422)

	// Upstream outcomes map to clear statuses, and confirmation is reported.
	for err, want := range map[error]int{
		upstream.ErrNotConnected:                     503,
		upstream.ErrNoAck:                            504,
		context.DeadlineExceeded:                     504,
		&upstream.SoloistError{Message: "no device"}: 502,
		errors.New("boom"):                           502,
	} {
		e.up.err = err
		expect(t, e.do(call{method: "POST", path: "/api/v1/commands", body: `{"command":"skip_prev"}`, hdr: bearer(admin)}), want)
	}
	e.up.err, e.up.confirm = nil, upstream.PlaybackChanged{Status: "paused"}
	w := e.do(call{method: "POST", path: "/api/v1/commands", body: `{"command":"pause"}`, hdr: bearer(admin)})
	if !strings.Contains(w.Body.String(), `"confirmed_by":"playback_changed"`) {
		t.Fatalf("not confirmed: %s", w.Body)
	}

	log, _ := e.db.AuditLog(context.Background(), 1000, false)
	var refused, confirmed bool
	for _, a := range log {
		refused = refused || (a.Target == "get_state" && a.Result == "400")
		confirmed = confirmed || (a.Target == "pause" && a.Args["confirmed_by"] == "playback_changed")
		if raw, _ := json.Marshal(a); strings.Contains(string(raw), "shub_") || strings.Contains(string(raw), "shs_") {
			t.Fatalf("secret in audit log: %s", raw)
		}
	}
	if !refused || !confirmed {
		t.Fatalf("audit log missing entries: refused=%v confirmed=%v", refused, confirmed)
	}
}

func ptr[T any](v T) *T { return &v }

func TestAdminTokens(t *testing.T) {
	e := newEnv(t)
	e.pace = true
	admin := e.token(auth.Admin)
	expect(t, e.do(call{method: "GET", path: "/api/v1/admin/tokens", hdr: bearer(admin), from: lan}), http.StatusForbidden)

	w := e.do(call{method: "POST", path: "/api/v1/admin/tokens", body: `{"name":"phone","scopes":"control,read"}`, hdr: bearer(admin)})
	expect(t, w, http.StatusCreated)
	var created struct {
		ID    int64  `json:"id"`
		Token string `json:"token"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &created)
	expect(t, e.do(call{method: "GET", path: "/api/v1/state", hdr: bearer(created.Token)}), http.StatusOK)
	if w := e.do(call{method: "GET", path: "/api/v1/admin/tokens", hdr: bearer(admin)}); strings.Contains(w.Body.String(), "shub_") {
		t.Fatalf("token list leaks a secret: %s", w.Body)
	}
	for _, bad := range []string{`{"name":""}`, `{"name":"x","scopes":"root"}`, `{"name":"x","expires_days":-1}`} {
		expect(t, e.do(call{method: "POST", path: "/api/v1/admin/tokens", body: bad, hdr: bearer(admin)}), http.StatusBadRequest)
	}
	id := strings.TrimSpace(strings.Split(w.Body.String(), ",")[0][len(`{"id":`):])
	expect(t, e.do(call{method: "DELETE", path: "/api/v1/admin/tokens/" + id, hdr: bearer(admin)}), http.StatusNoContent)
	expect(t, e.do(call{method: "GET", path: "/api/v1/state", hdr: bearer(created.Token)}), http.StatusUnauthorized)
	expect(t, e.do(call{method: "GET", path: "/api/v1/admin/audit?limit=5", hdr: bearer(admin)}), http.StatusOK)
}

func TestBodyLimits(t *testing.T) {
	e := newEnv(t)
	tok := e.token(auth.Control)
	big := `{"command":"pause","args":{"uri":"` + strings.Repeat("a", maxBody) + `"}}`
	expect(t, e.do(call{method: "POST", path: "/api/v1/commands", body: big, hdr: bearer(tok)}), http.StatusRequestEntityTooLarge)
	expect(t, e.do(call{method: "POST", path: "/api/v1/commands", body: `{"command":"pause"}{}`, hdr: bearer(tok)}), http.StatusBadRequest)
	c := call{method: "POST", path: "/api/v1/commands", body: `{"command":"pause"}`, hdr: bearer(tok)}
	c.hdr["Content-Type"] = "text/plain"
	expect(t, e.do(c), http.StatusUnsupportedMediaType)
	expect(t, e.do(call{method: "GET", path: "/api/v1/queue?limit=81", hdr: bearer(e.token(auth.Read))}), http.StatusBadRequest)
}

// Browsers use HTTP/2, where a write deadline left set resets an idle stream.
func TestSSEStaysOpenOverHTTP2(t *testing.T) {
	e := newEnv(t)
	e.s.sseWrite = 100 * time.Millisecond
	srv := httptest.NewUnstartedServer(e.h)
	srv.EnableHTTP2 = true
	srv.StartTLS()
	defer srv.Close()
	r, _ := http.NewRequest("GET", srv.URL+"/api/v1/events", nil)
	r.Host = host
	r.Header.Set("Authorization", "Bearer "+e.token(auth.Read))
	resp, err := srv.Client().Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.ProtoMajor != 2 {
		t.Fatalf("got %s, want HTTP/2", resp.Proto)
	}
	br := bufio.NewReader(resp.Body)
	read := func() string {
		for {
			line, err := br.ReadString('\n')
			if err != nil {
				return "error: " + err.Error()
			}
			if name, ok := strings.CutPrefix(line, "event: "); ok {
				return strings.TrimSpace(name)
			}
		}
	}
	if ev := read(); ev != "snapshot" {
		t.Fatalf("first event %q", ev)
	}
	time.Sleep(4 * e.s.sseWrite) // idle past the write deadline
	e.bus.Publish(upstream.TrackChanged{})
	if ev := read(); ev != "track_changed" {
		t.Fatalf("stream died while idle: %s", ev)
	}
}

func TestSSE(t *testing.T) {
	e := newEnv(t)
	e.s.keepalive = 50 * time.Millisecond
	srv := httptest.NewServer(e.h)
	defer srv.Close()
	tok := e.token(auth.Read)
	open := func() (*http.Response, *bufio.Reader) {
		r, _ := http.NewRequest("GET", srv.URL+"/api/v1/events", nil)
		r.Host = host
		r.Header.Set("Authorization", "Bearer "+tok)
		resp, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		return resp, bufio.NewReader(resp.Body)
	}
	nextEvent := func(br *bufio.Reader) string {
		for {
			line, err := br.ReadString('\n')
			if err != nil {
				return "EOF"
			}
			if name, ok := strings.CutPrefix(line, "event: "); ok && name != "ping\n" {
				return strings.TrimSpace(name)
			}
		}
	}
	resp, br := open()
	defer func() { _ = resp.Body.Close() }()
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("Content-Type %q", ct)
	}
	if ev := nextEvent(br); ev != "snapshot" {
		t.Fatalf("first event %q", ev)
	}
	e.bus.Publish(upstream.CommandResult{Command: "pause"}) // not for clients
	e.bus.Publish(upstream.TrackChanged{})
	if ev := nextEvent(br); ev != "track_changed" {
		t.Fatalf("got %q, want track_changed", ev)
	}

	var extra []*http.Response
	for range maxSSE - 1 {
		r, b := open()
		extra = append(extra, r)
		nextEvent(b)
	}
	r5, _ := open()
	if r5.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("5th stream: %d", r5.StatusCode)
	}
	_ = r5.Body.Close()
	for _, r := range extra {
		_ = r.Body.Close()
	}

	// Revoking the token ends its stream at the next keepalive.
	toks, _ := e.db.Tokens(context.Background())
	for _, tk := range toks {
		_ = e.db.RevokeToken(context.Background(), tk.ID, e.clock.Now())
	}
	done := make(chan string, 1)
	go func() { done <- nextEvent(br) }()
	select {
	case ev := <-done:
		if ev != "EOF" {
			t.Fatalf("stream went on after revocation: %q", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("stream not closed after revocation")
	}
}

func TestTLSOnly13(t *testing.T) {
	dir := t.TempDir()
	if _, err := auth.InitCerts(dir, nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	cert, _, err := auth.LoadServer(dir)
	if err != nil {
		t.Fatal(err)
	}
	srv := NewHTTPServer("127.0.0.1:0", http.NotFoundHandler(), cert, nil, slog.New(slog.DiscardHandler))
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.ServeTLS(ln, "", "") }()
	defer func() { _ = srv.Close() }()
	for v, wantOK := range map[uint16]bool{tls.VersionTLS12: false, tls.VersionTLS13: true} {
		c, err := tls.Dial("tcp", ln.Addr().String(), &tls.Config{MinVersion: v, MaxVersion: v, InsecureSkipVerify: true}) //nolint:gosec // test: checking the server's versions
		if (err == nil) != wantOK {
			t.Errorf("TLS %x: err=%v, want ok=%v", v, err, wantOK)
		}
		if c != nil {
			_, _ = io.WriteString(c, "")
			_ = c.Close()
		}
	}
}

func TestStatusAndStats(t *testing.T) {
	e := newEnv(t)
	log := filepath.Join(t.TempDir(), "soloist-hashes.log")
	if err := os.WriteFile(log, []byte("2026-12-14 2.0.0.26+1797228068 abc soloist\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.s.cfg.Version, e.s.cfg.HashesLog = "abc123", log
	e.s.cfg.Upstream = func() upstream.Stats { return upstream.Stats{Connects: 2, Events: 9} }
	tok := bearer(e.token(auth.Read))

	var st struct {
		Hub      struct{ Version string }
		Upstream upstream.Stats
		Soloist  struct {
			Version   string
			ExpiresAt time.Time `json:"expires_at"`
		}
	}
	w := e.do(call{method: "GET", path: "/api/v1/status", hdr: tok})
	expect(t, w, http.StatusOK)
	if err := json.Unmarshal(w.Body.Bytes(), &st); err != nil || st.Hub.Version != "abc123" || st.Upstream.Events != 9 ||
		st.Soloist.Version != "2.0.0.26" || !st.Soloist.ExpiresAt.Equal(time.Unix(1797228068, 0).Add(90*24*time.Hour)) {
		t.Fatalf("status %s (%v)", w.Body, err)
	}

	it := upstream.Entity{URI: "spotify:track:6rqhFgbbKwnb9MLmUQDhG6", EntityType: "track"}
	it.Decorations.Identity.Name = "Song"
	it.Decorations.VisualIdentity.Cover = []upstream.Image{{URL: "https://i.scdn.co/image/x", Size: "small"}}
	at := e.clock.Now().Add(-time.Hour)
	if err := e.db.SavePlay(context.Background(), store.Play{Item: it, StartedAt: at, EndedAt: at.Add(time.Minute), ListenedMs: 60_000, Completed: true}); err != nil {
		t.Fatal(err)
	}
	// A minute before the week's first local midnight: outside both overview and top lists.
	n := e.clock.Now().In(time.Local)
	old := time.Date(n.Year(), n.Month(), n.Day()-6, 0, 0, 0, 0, time.Local).Add(-time.Minute)
	it2 := it
	it2.URI = "spotify:track:0000000000000000000old"
	if err := e.db.SavePlay(context.Background(), store.Play{Item: it2, StartedAt: old, EndedAt: old.Add(time.Minute), ListenedMs: 60_000, Completed: true}); err != nil {
		t.Fatal(err)
	}
	if w := e.do(call{method: "GET", path: "/api/v1/stats/top-tracks?days=7", hdr: tok}); strings.Contains(w.Body.String(), "old") {
		t.Errorf("top-tracks?days=7 counts a play from before the week: %s", w.Body)
	}
	for path, want := range map[string]string{
		"/api/v1/stats/overview?days=7":   `"plays":1`,
		"/api/v1/history":                 `"cover":[{"url":"https://i.scdn.co/image/x","size":"small"}]`,
		"/api/v1/stats/top-tracks":        `"uri":"spotify:track:6rqhFgbbKwnb9MLmUQDhG6"`,
		"/api/v1/stats/overview?days=367": `"error"`,
	} {
		if w := e.do(call{method: "GET", path: path, hdr: tok}); !strings.Contains(w.Body.String(), want) {
			t.Errorf("%s: %s, want %s", path, w.Body, want)
		}
	}
}

func TestAdminPairingCodesAndSessions(t *testing.T) {
	e := newEnv(t)
	e.pace = true
	admin := e.token(auth.Admin)
	expect(t, e.do(call{method: "POST", path: "/api/v1/admin/pairing-codes", body: `{}`, hdr: bearer(admin), from: lan}), http.StatusForbidden)
	expect(t, e.do(call{method: "POST", path: "/api/v1/admin/pairing-codes", body: `{"scopes":"root"}`, hdr: bearer(admin)}), http.StatusBadRequest)

	w := e.do(call{method: "POST", path: "/api/v1/admin/pairing-codes", body: `{"scopes":"control,read"}`, hdr: bearer(admin)})
	expect(t, w, http.StatusCreated)
	var pc struct {
		Code   string
		Scopes []string
		URLs   []string
	}
	if err := json.Unmarshal(w.Body.Bytes(), &pc); err != nil || len(pc.Code) != 9 {
		t.Fatalf("pairing code %s (%v)", w.Body, err)
	}
	// Only the LAN name gets a link; loopback addresses mean nothing on a phone.
	if len(pc.URLs) != 1 || pc.URLs[0] != "https://hub.lan:8443/#/pair/"+pc.Code {
		t.Fatalf("urls %v", pc.URLs)
	}
	log, _ := e.db.AuditLog(context.Background(), 10, false)
	if b, _ := json.Marshal(log); strings.Contains(string(b), pc.Code) || !strings.Contains(string(b), "control,read") {
		t.Fatalf("audit log leaks the code or misses the scopes: %s", b)
	}

	w = e.do(call{method: "POST", path: "/api/v1/session", body: `{"code":"` + pc.Code + `","name":"phone"}`, hdr: map[string]string{"User-Agent": "test-phone"}})
	expect(t, w, http.StatusCreated)
	w = e.do(call{method: "GET", path: "/api/v1/admin/sessions", hdr: bearer(admin)})
	expect(t, w, http.StatusOK)
	if !strings.Contains(w.Body.String(), `"name":"phone"`) || !strings.Contains(w.Body.String(), `"ua":"test-phone"`) {
		t.Fatalf("sessions %s", w.Body)
	}
	// A used code is gone.
	expect(t, e.do(call{method: "POST", path: "/api/v1/session", body: `{"code":"` + pc.Code + `"}`}), http.StatusUnauthorized)

	for _, c := range []struct {
		tok, from string
		admin     bool
	}{{admin, "", true}, {admin, lan, false}, {e.token(auth.Read), "", false}} {
		w := e.do(call{method: "GET", path: "/api/v1/status", hdr: bearer(c.tok), from: c.from})
		var st struct {
			You      struct{ Admin bool }
			Settings struct {
				PlayThresholdMs int `json:"play_threshold_ms"`
			}
			Cert struct {
				ExpiresAt time.Time `json:"expires_at"`
			}
		}
		if err := json.Unmarshal(w.Body.Bytes(), &st); err != nil || st.You.Admin != c.admin || st.Settings.PlayThresholdMs != 30_000 || !st.Cert.ExpiresAt.Equal(certEnd) {
			t.Fatalf("status from %q: %s (%v), want admin %v", c.from, w.Body, err, c.admin)
		}
	}
}

func TestSpotifySignIn(t *testing.T) {
	e := newEnv(t)
	admin := e.token(auth.Admin)
	// Spotify not set up: the admin endpoints say so, /status too.
	expect(t, e.do(call{method: "POST", path: "/api/v1/admin/spotify/login", hdr: bearer(admin)}), http.StatusServiceUnavailable)

	var forms []url.Values
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		forms = append(forms, r.PostForm)
		_, _ = io.WriteString(w, `{"access_token":"at","refresh_token":"rt","expires_in":3600}`)
	}))
	t.Cleanup(fake.Close)
	sp, err := webapi.New("0123456789abcdef0123456789abcdef", "https://127.0.0.1:8443/oauth/callback", make([]byte, 32), e.db)
	if err != nil {
		t.Fatal(err)
	}
	sp.TokenURL = fake.URL
	e.s.cfg.Spotify = sp
	connected := func() bool {
		var st struct {
			Spotify struct{ Configured, Connected bool }
		}
		w := e.do(call{method: "GET", path: "/api/v1/status", hdr: bearer(admin)})
		if err := json.Unmarshal(w.Body.Bytes(), &st); err != nil || !st.Spotify.Configured {
			t.Fatalf("status %s", w.Body)
		}
		return st.Spotify.Connected
	}

	w := e.do(call{method: "POST", path: "/api/v1/admin/spotify/login", hdr: bearer(admin)})
	expect(t, w, http.StatusOK)
	var login struct{ URL string }
	_ = json.Unmarshal(w.Body.Bytes(), &login)
	u, err := url.Parse(login.URL)
	if err != nil || u.Host != "accounts.spotify.com" {
		t.Fatalf("login url %q", login.URL)
	}
	state := u.Query().Get("state")
	const code = "AQDsecretcode123"
	cb := func(query, from string) *httptest.ResponseRecorder {
		return e.do(call{method: "GET", path: "/oauth/callback?" + query, from: from})
	}
	expect(t, cb("state="+state+"&code="+code, lan), http.StatusForbidden) // loopback only
	expect(t, cb("error=access_denied&state="+state, ""), http.StatusBadRequest)
	expect(t, cb("state=wrong&code="+code, ""), http.StatusUnauthorized)
	if connected() || len(forms) != 0 {
		t.Fatal("connected before a valid callback")
	}
	w = cb("state="+state+"&code="+code, "")
	expect(t, w, http.StatusSeeOther)
	if w.Header().Get("Location") != "/#/settings" || !connected() || forms[0].Get("code") != code {
		t.Fatalf("callback: %v, Location %q, forms %v", w.Code, w.Header().Get("Location"), forms)
	}
	expect(t, cb("state="+state+"&code="+code, ""), http.StatusUnauthorized) // state is single-use

	log, _ := e.db.AuditLog(context.Background(), 100, false)
	for _, a := range log {
		if b, _ := json.Marshal(a); strings.Contains(string(b), code) || strings.Contains(string(b), state) {
			t.Fatalf("code or state in the audit log: %s", b)
		}
	}

	expect(t, e.do(call{method: "DELETE", path: "/api/v1/admin/spotify", hdr: bearer(admin), from: lan}), http.StatusForbidden)
	expect(t, e.do(call{method: "DELETE", path: "/api/v1/admin/spotify", hdr: bearer(admin)}), http.StatusNoContent)
	if connected() {
		t.Fatal("still connected after disconnect")
	}
}

func TestSearch(t *testing.T) {
	e := newEnv(t)
	tok := e.token(auth.Search)
	get := func(q string) *httptest.ResponseRecorder {
		e.clock.add(3 * time.Second) // the search class refills one request per 3 s
		return e.do(call{method: "GET", path: "/api/v1/search?q=" + url.QueryEscape(q), hdr: bearer(tok)})
	}
	expect(t, get("x"), http.StatusServiceUnavailable) // Spotify not set up
	for _, bad := range []string{"", "   ", strings.Repeat("é", 251), "a\x00b", "line\nbreak"} {
		expect(t, get(bad), http.StatusBadRequest)
	}

	tokens := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"access_token":"at","refresh_token":"rt","expires_in":3600}`)
	}))
	t.Cleanup(tokens.Close)
	slow := false
	search := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if slow {
			w.Header().Set("Retry-After", "30")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = io.WriteString(w, `{"tracks":{"items":[{"uri":"spotify:track:0123456789abcdefghijkl","name":"Song","explicit":true}]}}`)
	}))
	t.Cleanup(search.Close)
	sp, err := webapi.New("0123456789abcdef0123456789abcdef", "https://127.0.0.1:8443/oauth/callback", make([]byte, 32), e.db)
	if err != nil {
		t.Fatal(err)
	}
	sp.TokenURL, sp.APIURL = tokens.URL, search.URL
	e.s.cfg.Spotify = sp
	w := get("x")
	expect(t, w, http.StatusServiceUnavailable)
	if !strings.Contains(w.Body.String(), "Settings") {
		t.Fatalf("not connected: %s", w.Body)
	}

	u, _ := url.Parse(sp.Begin(e.clock.Now()))
	if err := sp.Finish(context.Background(), u.Query().Get("state"), "c", e.clock.Now()); err != nil {
		t.Fatal(err)
	}
	w = get("  lofi beats ")
	expect(t, w, http.StatusOK)
	var r webapi.Results
	if err := json.Unmarshal(w.Body.Bytes(), &r); err != nil || len(r.Tracks) != 1 || !r.Tracks[0].Explicit || r.Albums == nil {
		t.Fatalf("results %s", w.Body)
	}
	log, _ := e.db.AuditLog(context.Background(), 10, false)
	if log[0].Action != "GET /api/v1/search" || log[0].Args["q"] != "lofi beats" {
		t.Fatalf("audit %+v", log[0])
	}

	slow = true
	w = get("something new")
	expect(t, w, http.StatusServiceUnavailable)
	if w.Header().Get("Retry-After") != "30" {
		t.Fatalf("Retry-After %q", w.Header().Get("Retry-After"))
	}
}

func TestIntent(t *testing.T) {
	e := newEnv(t)
	e.playing(30)
	say := func(tok, text string) *httptest.ResponseRecorder {
		e.clock.add(3 * time.Second) // the search/intent class refills one request per 3 s
		return e.do(call{method: "POST", path: "/api/v1/intent", body: `{"text":` + strconv.Quote(text) + `}`, hdr: bearer(tok)})
	}
	sent := func(n int) []upstream.Command {
		t.Helper()
		e.up.mu.Lock()
		defer e.up.mu.Unlock()
		if len(e.up.sent) < n {
			t.Fatalf("sent %d commands, want at least %d", len(e.up.sent), n)
		}
		return e.up.sent[len(e.up.sent)-n:]
	}
	ctl := e.token(auth.Control, auth.Volume)

	w := say(ctl, "pause")
	expect(t, w, http.StatusAccepted)
	if c := sent(1)[0]; c.Name != "pause" || !strings.Contains(w.Body.String(), `"reply":"Paused"`) {
		t.Fatalf("pause: %+v %s", c, w.Body)
	}
	expect(t, say(ctl, "repeat one"), http.StatusAccepted) // context off first, then track on
	if c := sent(2); c[0].Name != "set_repeat_context" || *c[0].Enabled || c[1].Name != "set_repeat_track" || !*c[1].Enabled {
		t.Fatalf("repeat one: %+v %+v", c[0], c[1])
	}
	for _, v := range []struct {
		text     string
		from, to int
	}{{"volume up", 30, 40}, {"volume up", 75, 80}, {"volume down", 5, 0}, {"volume 50", 30, 50}} {
		e.playing(v.from)
		expect(t, say(ctl, v.text), http.StatusAccepted)
		if c := sent(1)[0]; c.Name != "set_volume" || *c.Volume != v.to {
			t.Fatalf("%s from %d: %+v", v.text, v.from, c)
		}
	}
	e.playing(80)
	expect(t, say(ctl, "volume up"), http.StatusUnprocessableEntity) // at the ceiling
	expect(t, say(ctl, "volume 90"), http.StatusUnprocessableEntity) // above it: same rail as the slider
	e.playing(30)
	expect(t, say(ctl, "volume 70"), http.StatusUnprocessableEntity) // more than 20 up at once
	w = say(ctl, "make it louder")
	expect(t, w, http.StatusBadRequest)
	if !strings.Contains(w.Body.String(), "shuffle on|off") {
		t.Fatalf("unknown text should list the commands: %s", w.Body)
	}
	expect(t, say(ctl, ""), http.StatusBadRequest)

	// Each command needs the scopes of what it does.
	_, before := e.up.last()
	expect(t, say(e.token(auth.Control), "volume 40"), http.StatusForbidden)
	expect(t, say(e.token(auth.Search), "next"), http.StatusForbidden)
	expect(t, say(ctl, "play something"), http.StatusForbidden) // no search scope
	if _, after := e.up.last(); after != before {
		t.Fatal("a refused intent sent a command")
	}

	// play / queue <name> search Spotify, then send play / add_to_queue.
	answer := `{"tracks":{"items":[{"uri":"spotify:track:0123456789abcdefghijkl","name":"Blue Song","artists":[{"name":"A"}]}]},
	 "albums":{"items":[{"uri":"spotify:album:0123456789abcdefghijkl","name":"Blue","artists":[{"name":"A"}]}]}}`
	e.connectSpotify(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("q") == "nothing" {
			_, _ = io.WriteString(w, `{}`)
			return
		}
		_, _ = io.WriteString(w, answer)
	})
	all := e.token(auth.Control, auth.Search)
	w = say(all, "play blue")
	expect(t, w, http.StatusAccepted)
	var got struct {
		Reply        string
		Item         webapi.Item
		Alternatives []webapi.Item
	}
	_ = json.Unmarshal(w.Body.Bytes(), &got)
	if c := sent(1)[0]; c.Name != "play" || c.URI != "spotify:album:0123456789abcdefghijkl" || got.Reply != "Playing Blue – A" || len(got.Alternatives) != 1 {
		t.Fatalf("play blue: %+v %s", c, w.Body)
	}
	expect(t, say(all, "queue blue"), http.StatusAccepted)
	if c := sent(1)[0]; c.Name != "add_to_queue" || c.URI != "spotify:track:0123456789abcdefghijkl" {
		t.Fatalf("queue blue: %+v", c)
	}
	expect(t, say(all, "play nothing"), http.StatusNotFound)

	log, _ := e.db.AuditLog(context.Background(), 1, false)
	if log[0].Action != "POST /api/v1/intent" || log[0].Args["text"] != "play nothing" {
		t.Fatalf("audit %+v", log[0])
	}
}

// connectSpotify gives the hub a signed-in Spotify account whose Web API is api.
func (e *env) connectSpotify(api http.HandlerFunc) {
	e.t.Helper()
	srv := httptest.NewServer(api)
	e.t.Cleanup(srv.Close)
	tokens := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"access_token":"at","refresh_token":"rt","expires_in":3600}`)
	}))
	e.t.Cleanup(tokens.Close)
	sp, err := webapi.New("0123456789abcdef0123456789abcdef", "https://127.0.0.1:8443/oauth/callback", make([]byte, 32), e.db)
	if err != nil {
		e.t.Fatal(err)
	}
	sp.TokenURL, sp.APIURL = tokens.URL, srv.URL
	u, _ := url.Parse(sp.Begin(e.clock.Now()))
	if err := sp.Finish(context.Background(), u.Query().Get("state"), "c", e.clock.Now()); err != nil {
		e.t.Fatal(err)
	}
	e.s.cfg.Spotify = sp
}

func TestLibrary(t *testing.T) {
	e := newEnv(t)
	tok := e.token(auth.Search)
	get := func(path string) *httptest.ResponseRecorder {
		e.clock.add(3 * time.Second) // the Spotify class refills one request per 3 s
		return e.do(call{method: "GET", path: path, hdr: bearer(tok)})
	}
	expect(t, get("/api/v1/library/playlists"), http.StatusServiceUnavailable) // Spotify not set up
	expect(t, get("/api/v1/library/albums?offset=-1"), http.StatusBadRequest)
	expect(t, get("/api/v1/library/albums?offset=x"), http.StatusBadRequest)

	e.connectSpotify(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/me/albums" { // connected before the hub asked for user-library-read
			w.WriteHeader(http.StatusForbidden)
			return
		}
		_, _ = io.WriteString(w, `{"next":"more","items":[{"uri":"spotify:playlist:0123456789abcdefghijkl","name":"Mine","owner":{"display_name":"Me"}}]}`)
	})
	w := get("/api/v1/library/playlists?offset=50")
	expect(t, w, http.StatusOK)
	var p webapi.Page
	if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil || len(p.Items) != 1 || p.Next != 100 {
		t.Fatalf("playlists page %s", w.Body)
	}
	w = get("/api/v1/library/albums")
	expect(t, w, http.StatusServiceUnavailable)
	if !strings.Contains(w.Body.String(), "connects Spotify again") {
		t.Fatalf("not allowed: %s", w.Body)
	}
	log, _ := e.db.AuditLog(context.Background(), 2, false)
	if log[1].Action != "GET /api/v1/library/playlists" || log[1].Args["offset"] != float64(50) {
		t.Fatalf("audit %+v", log[1])
	}
}

// A client certificate makes an admin token count from the LAN (docs/security.md "mTLS"):
// only one from the hub's CA, recorded, unexpired and unrevoked, and never more scopes.
func TestClientCertAdmin(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	dir, other := t.TempDir(), t.TempDir()
	for _, d := range []string{dir, other} {
		if _, err := auth.InitCerts(d, nil, e.clock.Now()); err != nil {
			t.Fatal(err)
		}
	}
	pool, err := auth.LoadCA(dir)
	if err != nil {
		t.Fatal(err)
	}
	e.s.cfg.ClientCAs = pool
	issue := func(d, name string, record bool) (*x509.Certificate, int64) {
		c, _, err := auth.IssueClient(d, name, e.clock.Now())
		if err != nil {
			t.Fatal(err)
		}
		var id int64
		if record {
			id, err = e.db.CreateClientCert(ctx, c.SerialNumber.Text(16), name, c.NotAfter, e.clock.Now())
			if err != nil {
				t.Fatal(err)
			}
		}
		return c, id
	}
	pixel, pixelID := issue(dir, "pixel", true)
	unrecorded, _ := issue(dir, "stray", false)
	foreign, _ := issue(other, "pixel", false)
	admin, reader := e.token(auth.Admin), e.token(auth.Read)
	tokens := func(tok string, c *x509.Certificate) *httptest.ResponseRecorder {
		return e.do(call{method: "GET", path: "/api/v1/admin/tokens", hdr: bearer(tok), from: lan, cert: c})
	}

	w := tokens(admin, nil)
	expect(t, w, http.StatusForbidden)
	if !strings.Contains(w.Body.String(), "client certificate") {
		t.Errorf("403 doesn't say how to get admin: %s", w.Body)
	}
	expect(t, tokens(admin, pixel), http.StatusOK)
	expect(t, tokens(admin, unrecorded), http.StatusForbidden)
	expect(t, tokens(admin, foreign), http.StatusForbidden)
	expect(t, tokens(reader, pixel), http.StatusForbidden) // a cert adds no scopes
	var st struct {
		You struct{ Admin bool } `json:"you"`
	}
	w = e.do(call{method: "GET", path: "/api/v1/status", hdr: bearer(admin), from: lan, cert: pixel})
	if expect(t, w, http.StatusOK); json.Unmarshal(w.Body.Bytes(), &st) != nil || !st.You.Admin {
		t.Errorf("/status doesn't report admin with a cert: %s", w.Body)
	}
	// Spotify sends the browser back to 127.0.0.1, so sign-in stays on the hub's computer.
	expect(t, e.do(call{method: "POST", path: "/api/v1/admin/spotify/login", hdr: bearer(admin), from: lan, cert: pixel}), http.StatusForbidden)

	log, _ := e.db.AuditLog(ctx, 100, false)
	found := false
	for _, a := range log {
		found = found || (a.Action == "GET /api/v1/admin/tokens" && a.Result == "200" && a.Args["client_cert"] == "pixel")
	}
	if !found {
		t.Error("audit entry doesn't name the client certificate")
	}

	if err := e.db.RevokeClientCert(ctx, pixelID, e.clock.Now()); err != nil {
		t.Fatal(err)
	}
	expect(t, tokens(admin, pixel), http.StatusForbidden)

	fresh, _ := issue(dir, "tablet", true)
	expect(t, tokens(admin, fresh), http.StatusOK)
	e.clock.add(auth.ClientValidity + time.Hour)
	expect(t, tokens(admin, fresh), http.StatusForbidden) // expired
}

// Over a real TLS connection the client certificate reaches the handler; one the CA
// rejects (or none) still connects, it just doesn't count.
func TestTLSClientCert(t *testing.T) {
	dir, other := t.TempDir(), t.TempDir()
	for _, d := range []string{dir, other} {
		if _, err := auth.InitCerts(d, nil, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	cert, _, _ := auth.LoadServer(dir)
	pool, _ := auth.LoadCA(dir)
	srv := NewHTTPServer("127.0.0.1:0", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, strconv.Itoa(len(r.TLS.PeerCertificates)))
	}), cert, pool, slog.New(slog.DiscardHandler))
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.ServeTLS(ln, "", "") }()
	defer func() { _ = srv.Close() }()
	get := func(d string) string {
		cfg := &tls.Config{RootCAs: pool, ServerName: "localhost", MinVersion: tls.VersionTLS13}
		if d != "" {
			c, k, err := auth.IssueClient(d, "pixel", time.Now())
			if err != nil {
				t.Fatal(err)
			}
			cfg.Certificates = []tls.Certificate{{Certificate: [][]byte{c.Raw}, PrivateKey: k}}
		}
		client := &http.Client{Transport: &http.Transport{TLSClientConfig: cfg}}
		resp, err := client.Get("https://" + ln.Addr().String() + "/")
		if err != nil {
			t.Fatalf("cert from %q: %v", d, err)
		}
		defer func() { _ = resp.Body.Close() }()
		b, _ := io.ReadAll(resp.Body)
		return string(b)
	}
	if got := get(""); got != "0" {
		t.Errorf("no cert: handler saw %s", got)
	}
	if got := get(dir); got != "1" {
		t.Errorf("hub cert: handler saw %s", got)
	}
	if got := get(other); got != "1" { // passed on; authn's VerifyClient rejects it
		t.Errorf("foreign cert: handler saw %s", got)
	}
}
