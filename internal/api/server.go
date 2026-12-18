// Package api is the hub's authenticated HTTPS API. Every route goes through route(), which
// runs the middleware chain from docs/architecture.md §3.6 in order: request id → client IP →
// Host allowlist → authn → CSRF → Origin → rate limit → scope → handler → audit.
package api

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"soloist-hub/internal/auth"
	"soloist-hub/internal/bus"
	"soloist-hub/internal/clock"
	"soloist-hub/internal/ratelimit"
	"soloist-hub/internal/state"
	"soloist-hub/internal/store"
	"soloist-hub/internal/upstream"
	"soloist-hub/internal/webapi"
)

const (
	sessionCookie   = "__Host-shub_session"
	sessionPrefix   = "shs_"
	sessionIdle     = 12 * time.Hour
	sessionLifetime = 7 * 24 * time.Hour
	maxBody         = 4 << 10 // every request body is a small JSON object
	maxSSE          = 4       // concurrent event streams per identity

	// Images: Spotify's CDNs only (covers on i.scdn.co, playlist covers on other subdomains).
	csp = "default-src 'self'; img-src 'self' https://*.scdn.co https://*.spotifycdn.com; connect-src 'self'; " +
		"frame-ancestors 'none'; base-uri 'none'"
)

// Sender sends a control command to Soloist (upstream.Client in production).
type Sender interface {
	Send(ctx context.Context, cmd upstream.Command) error
}

// Config is the hub's API configuration.
type Config struct {
	Hosts     []string // Host header allowlist: the server certificate's names and IPs
	Port      string   // listening port, for the Origin allowlist
	MaxVolume int      // volume ceiling for every caller, admin included
	Web       fs.FS    // built dashboard (web.Files()); nil serves none

	// For /status; each may be empty.
	Version   string                // hub build
	Upstream  func() upstream.Stats // Soloist client counters
	HashesLog string                // soloist-hashes.log, for the Soloist build and expiry
	CertEnd   time.Time             // the server certificate's NotAfter
	ClientCAs *x509.CertPool        // the hub's CA, for client certificates; nil: admin only from loopback
	Spotify   *webapi.Client        // nil: no Spotify app set up (docs/architecture.md §3.7)
}

// Server serves the API. Create it with New.
type Server struct {
	cfg     Config
	origins []string
	db      *store.Store
	state   *state.State
	bus     *bus.Bus[upstream.Event]
	up      Sender
	clock   clock.Clock
	log     *slog.Logger

	confirmTimeout, keepalive, sseWrite time.Duration
	started                             time.Time

	lockout               *ratelimit.Lockout // failed credentials per IP
	login, public, audit  *ratelimit.Limiter // per IP
	read, control, volume *ratelimit.Limiter // per identity
	searches              *ratelimit.Limiter // per identity; each miss is a Spotify request

	sseMu sync.Mutex
	sse   map[string]int
}

// New returns a server. Rate limits are the defaults from docs/security.md §4.
func New(cfg Config, db *store.Store, st *state.State, b *bus.Bus[upstream.Event], up Sender, c clock.Clock, log *slog.Logger) *Server {
	s := &Server{
		cfg: cfg, db: db, state: st, bus: b, up: up, clock: c, log: log,
		confirmTimeout: 2 * time.Second,
		keepalive:      25 * time.Second,
		sseWrite:       10 * time.Second,
		started:        c.Now(),
		lockout:        ratelimit.NewLockout(c, 5, 5),
		login:          ratelimit.New(c, 5, 5),
		public:         ratelimit.New(c, 60, 10),
		audit:          ratelimit.New(c, 60, 30),
		read:           ratelimit.New(c, 120, 20),
		control:        ratelimit.New(c, 30, 5),
		volume:         ratelimit.New(c, 60, 10),
		searches:       ratelimit.New(c, 20, 10), // burst 10: a Library visit plus a typed search
		sse:            map[string]int{},
	}
	for _, h := range cfg.Hosts {
		hp := net.JoinHostPort(h, cfg.Port)
		if cfg.Port == "443" {
			hp = h
			if strings.Contains(h, ":") {
				hp = "[" + h + "]"
			}
		}
		s.origins = append(s.origins, "https://"+hp)
	}
	return s
}

// NewHTTPServer wraps h in an HTTPS server: TLS 1.3 only, bounded headers and timeouts.
// There is no overall WriteTimeout because of SSE; route() sets a per-request deadline.
// A client certificate from clientCAs is asked for but optional; authn checks it, so an
// expired or revoked one only loses admin instead of failing the whole connection.
// Naming the CA in the request keeps browsers from offering unrelated certificates.
func NewHTTPServer(addr string, h http.Handler, cert tls.Certificate, clientCAs *x509.CertPool, log *slog.Logger) *http.Server {
	tc := &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{cert}}
	if clientCAs != nil {
		tc.ClientAuth, tc.ClientCAs = tls.RequestClientCert, clientCAs
	}
	return &http.Server{
		Addr:              addr,
		Handler:           h,
		TLSConfig:         tc,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    16 << 10,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}
}

// identity is an authenticated caller.
type identity struct {
	kind      string // token | session
	name      string
	key       string // rate-limit and SSE key; a token's sessions share the token's key
	scopes    []string
	loopback  bool
	cert      string // name of a valid client certificate on this connection, if any
	hash      []byte // to re-check validity on long-lived streams
	sessionID int64
	csrfHash  []byte
}

// can reports whether the caller has scope want. admin implies every other scope, but
// admin itself only counts from loopback or with a valid client certificate.
func (id *identity) can(want string) bool {
	if want == auth.Admin {
		return (id.loopback || id.cert != "") && slices.Contains(id.scopes, auth.Admin)
	}
	return auth.Has(id.scopes, want)
}

// req is one request on its way through the chain; handlers fill in the audit fields.
type req struct {
	w         http.ResponseWriter
	r         *http.Request
	id        *identity // nil on public routes
	ip        string
	rid       string
	now       time.Time
	status    int
	target    string
	args      map[string]any
	skipAudit bool // skip the audit entry (successful health checks)
}

func (q *req) json(status int, v any) {
	q.status = status
	q.w.Header().Set("Content-Type", "application/json")
	q.w.WriteHeader(status)
	_ = json.NewEncoder(q.w).Encode(v)
}

func (q *req) fail(status int, msg string) { q.json(status, map[string]string{"error": msg}) }

// decode reads a single JSON object of at most maxBody bytes with no unknown fields.
func (q *req) decode(v any) bool {
	if mt, _, _ := strings.Cut(q.r.Header.Get("Content-Type"), ";"); strings.TrimSpace(mt) != "application/json" {
		q.fail(http.StatusUnsupportedMediaType, "Content-Type must be application/json")
		return false
	}
	dec := json.NewDecoder(http.MaxBytesReader(q.w, q.r.Body, maxBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil || dec.More() {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			q.fail(http.StatusRequestEntityTooLarge, "request body too large")
		} else {
			q.fail(http.StatusBadRequest, "invalid JSON body")
		}
		return false
	}
	return true
}

func (q *req) rateLimited(lim *ratelimit.Limiter, key string) bool {
	ok, wait := lim.Allow(key)
	if !ok {
		q.w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds()+0.999)))
		q.fail(http.StatusTooManyRequests, "rate limit exceeded")
	}
	return !ok
}

// Route access levels besides the scopes in internal/auth.
const (
	public = ""     // no credentials
	authed = "auth" // any valid credentials; the handler checks scopes itself
)

type handler func(*Server, *req)

// Handler returns the API's HTTP handler.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	for _, rt := range routes {
		mux.Handle(rt.pattern, s.route(rt))
	}
	mux.Handle("GET /", s.static())
	return s.headers(mux)
}

type route struct {
	pattern string
	scope   string
	limit   func(*Server) *ratelimit.Limiter // nil: the handler rate-limits
	h       handler
}

var routes = []route{
	{"GET /api/v1/health", public, func(s *Server) *ratelimit.Limiter { return s.public }, (*Server).health},
	{"GET /api/v1/status", auth.Read, readLimit, (*Server).status},
	{"GET /api/v1/state", auth.Read, readLimit, (*Server).getState},
	{"GET /api/v1/queue", auth.Read, readLimit, (*Server).queue},
	{"GET /api/v1/events", auth.Read, readLimit, (*Server).events},
	{"POST /api/v1/commands", authed, nil, (*Server).command},
	// Shares the search class; each command it runs also counts against control/volume.
	{"POST /api/v1/intent", authed, spotifyLimit, (*Server).intent},
	{"GET /api/v1/history", auth.Read, readLimit, (*Server).history},
	{"GET /api/v1/stats/top-tracks", auth.Read, readLimit, (*Server).topTracks},
	{"GET /api/v1/stats/top-artists", auth.Read, readLimit, (*Server).topArtists},
	{"GET /api/v1/stats/overview", auth.Read, readLimit, (*Server).overview},
	{"GET /api/v1/search", auth.Search, spotifyLimit, (*Server).search},
	{"GET /api/v1/library/playlists", auth.Search, spotifyLimit, (*Server).libraryPlaylists},
	{"GET /api/v1/library/albums", auth.Search, spotifyLimit, (*Server).libraryAlbums},
	{"POST /api/v1/session", public, func(s *Server) *ratelimit.Limiter { return s.login }, (*Server).createSession},
	{"DELETE /api/v1/session", auth.Read, readLimit, (*Server).deleteSession},
	// Admin reads use the read class: one Access page load is three of them, and the control
	// class (burst 5) is shared with playback commands. Admin writes stay in control.
	{"GET /api/v1/admin/tokens", auth.Admin, readLimit, (*Server).listTokens},
	{"POST /api/v1/admin/tokens", auth.Admin, controlLimit, (*Server).createToken},
	{"DELETE /api/v1/admin/tokens/{id}", auth.Admin, controlLimit, (*Server).revokeToken},
	{"GET /api/v1/admin/audit", auth.Admin, readLimit, (*Server).auditLog},
	{"POST /api/v1/admin/pairing-codes", auth.Admin, controlLimit, (*Server).createPairingCode},
	{"GET /api/v1/admin/sessions", auth.Admin, readLimit, (*Server).listSessions},
	{"POST /api/v1/admin/spotify/login", auth.Admin, controlLimit, (*Server).spotifyLogin},
	{"DELETE /api/v1/admin/spotify", auth.Admin, controlLimit, (*Server).spotifyDisconnect},
	// Spotify sends the browser back here. A cross-site navigation carries no SameSite=Strict
	// cookie, so the credential is the single-use state from spotify/login; loopback only.
	{"GET /oauth/callback", public, func(s *Server) *ratelimit.Limiter { return s.login }, (*Server).spotifyCallback},
}

func readLimit(s *Server) *ratelimit.Limiter { return s.read }

// spotifyLimit is the search/intent/library class: each request may be a Spotify call.
func spotifyLimit(s *Server) *ratelimit.Limiter { return s.searches }
func controlLimit(s *Server) *ratelimit.Limiter { return s.control }

// headers sets the security headers on every response and enforces the Host allowlist
// (DNS rebinding defence) before any routing.
func (s *Server) headers(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Strict-Transport-Security", "max-age=31536000")
		h.Set("Content-Security-Policy", csp)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		h.Set("Cache-Control", "no-store")
		host := r.Host
		if hp, _, err := net.SplitHostPort(host); err == nil {
			host = hp
		}
		if !slices.Contains(s.cfg.Hosts, strings.ToLower(strings.Trim(host, "[]"))) {
			q := &req{w: w, r: r, ip: clientIP(r), now: s.clock.Now(), target: "host"}
			q.fail(http.StatusMisdirectedRequest, "unknown Host")
			s.writeAudit(q, "reject "+r.Method)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// clientIP is the TCP peer. There are no trusted proxies, so forwarding headers are ignored.
func clientIP(r *http.Request) string {
	ip, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return ip
}

func (s *Server) route(rt route) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b := make([]byte, 8)
		_, _ = rand.Read(b)
		q := &req{w: w, r: r, ip: clientIP(r), rid: hex.EncodeToString(b), now: s.clock.Now()}
		w.Header().Set("X-Request-Id", q.rid)
		if rt.pattern != "GET /api/v1/events" {
			_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(30 * time.Second))
		}
		defer func() { s.writeAudit(q, rt.pattern) }()

		if rt.scope != public && !s.authn(q) {
			return
		}
		if unsafe := r.Method != http.MethodGet && r.Method != http.MethodHead; unsafe || rt.pattern == "GET /api/v1/events" {
			if unsafe && q.id != nil && q.id.kind == "session" && !s.csrfOK(q) {
				q.fail(http.StatusForbidden, "missing or invalid X-CSRF-Token")
				return
			}
			if !s.originOK(r) {
				q.fail(http.StatusForbidden, "cross-origin request refused")
				return
			}
		}
		if rt.limit != nil {
			key := q.ip
			if q.id != nil {
				key = q.id.key
			}
			if q.rateLimited(rt.limit(s), key) {
				return
			}
		}
		if rt.scope != public && rt.scope != authed && !q.id.can(rt.scope) {
			q.fail(http.StatusForbidden, "token lacks scope "+rt.scope+adminHint(q, rt.scope))
			return
		}
		rt.h(s, q)
	})
}

func adminHint(q *req, scope string) string {
	if scope == auth.Admin && !q.id.can(auth.Admin) && slices.Contains(q.id.scopes, auth.Admin) {
		return " (admin from another device needs a client certificate: soloist-hub cert issue)"
	}
	return ""
}

var errBadCredentials = errors.New("invalid credentials")

// lockedOut answers 429 with Retry-After while this IP is locked out after bad credentials.
func (s *Server) lockedOut(q *req) bool {
	blocked, wait := s.lockout.Blocked(q.ip)
	if blocked {
		q.w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds()+0.999)))
		q.fail(http.StatusTooManyRequests, "too many failed logins")
	}
	return blocked
}

// authn resolves the caller from a bearer token or the session cookie, with a per-IP
// lockout on bad credentials.
func (s *Server) authn(q *req) bool {
	if s.lockedOut(q) {
		return false
	}
	id, err := s.identify(q.r, q.now)
	if err == nil {
		id.loopback = net.ParseIP(q.ip).IsLoopback()
		if id.cert, err = s.clientCert(q); err != nil {
			s.log.Error("client certificate lookup failed", "err", err, "request_id", q.rid)
			q.fail(http.StatusInternalServerError, "internal error")
			return false
		}
		q.id = id
		return true
	}
	if errors.Is(err, errBadCredentials) {
		s.lockout.Fail(q.ip)
	} else if err != errNoCredentials {
		s.log.Error("authentication lookup failed", "err", err, "request_id", q.rid)
		q.fail(http.StatusInternalServerError, "internal error")
		return false
	}
	q.w.Header().Set("WWW-Authenticate", `Bearer realm="soloist-hub"`)
	q.fail(http.StatusUnauthorized, "authentication required")
	return false
}

var errNoCredentials = errors.New("no credentials")

// clientCert returns the name of the client certificate on this connection if it is from
// the hub's CA, unexpired and not revoked; "" otherwise (it is an extra factor, never a
// credential on its own, so a bad one is no error).
func (s *Server) clientCert(q *req) (string, error) {
	if s.cfg.ClientCAs == nil || q.r.TLS == nil || len(q.r.TLS.PeerCertificates) == 0 {
		return "", nil
	}
	serial, err := auth.VerifyClient(s.cfg.ClientCAs, q.r.TLS.PeerCertificates[0], q.now)
	if err != nil {
		return "", nil
	}
	name, err := s.db.ValidClientCert(q.r.Context(), serial, q.now)
	if errors.Is(err, store.ErrNotFound) {
		return "", nil
	}
	return name, err
}

func (s *Server) identify(r *http.Request, now time.Time) (*identity, error) {
	if h := r.Header.Get("Authorization"); h != "" {
		tok, ok := strings.CutPrefix(h, "Bearer ")
		if !ok || !strings.HasPrefix(tok, auth.TokenPrefix) || len(tok) > 128 {
			return nil, errBadCredentials
		}
		hash := auth.Hash(tok)
		t, err := s.db.ValidToken(r.Context(), hash, now)
		if errors.Is(err, store.ErrNotFound) {
			return nil, errBadCredentials
		}
		if err != nil {
			return nil, err
		}
		return &identity{kind: "token", name: t.Name, key: fmt.Sprintf("token:%d", t.ID), scopes: t.Scopes, hash: hash}, nil
	}
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return nil, errNoCredentials
	}
	if !strings.HasPrefix(c.Value, sessionPrefix) || len(c.Value) > 128 {
		return nil, errBadCredentials
	}
	hash := auth.Hash(c.Value)
	sess, err := s.db.ValidSession(r.Context(), hash, sessionIdle, now)
	if errors.Is(err, store.ErrNotFound) {
		return nil, errBadCredentials
	}
	if err != nil {
		return nil, err
	}
	key := fmt.Sprintf("session:%d", sess.ID)
	if sess.TokenID != 0 {
		key = fmt.Sprintf("token:%d", sess.TokenID)
	}
	return &identity{kind: "session", name: sess.Name, key: key, scopes: sess.Scopes, hash: hash, sessionID: sess.ID, csrfHash: sess.CSRFHash}, nil
}

// stillValid re-checks a long-lived stream's credentials (revocation, expiry).
func (s *Server) stillValid(ctx context.Context, id *identity) bool {
	now := s.clock.Now()
	if id.kind == "token" {
		_, err := s.db.ValidToken(ctx, id.hash, now)
		return err == nil
	}
	_, err := s.db.ValidSession(ctx, id.hash, sessionIdle, now)
	return err == nil
}

func (s *Server) csrfOK(q *req) bool {
	tok := q.r.Header.Get("X-CSRF-Token")
	return tok != "" && subtle.ConstantTimeCompare(auth.Hash(tok), q.id.csrfHash) == 1
}

// originOK refuses browser requests from other origins. Clients that send neither header
// (curl, apps) are allowed: they need a bearer token, which a foreign page doesn't have.
func (s *Server) originOK(r *http.Request) bool {
	if o := r.Header.Get("Origin"); o != "" && !slices.Contains(s.origins, strings.ToLower(o)) {
		return false
	}
	site := r.Header.Get("Sec-Fetch-Site")
	return site == "" || site == "same-origin" || site == "none"
}

// writeAudit appends the request to the audit log. Failed requests are capped per IP so a
// flood of bad requests can't grow the database without bound; the overflow is only logged.
func (s *Server) writeAudit(q *req, action string) {
	if q.skipAudit {
		return
	}
	if q.status == 0 {
		q.status = http.StatusOK
	}
	e := store.AuditEntry{At: q.now, Actor: q.ip, ActorKind: "anonymous", Action: action, Target: q.target, Args: q.args, Result: strconv.Itoa(q.status), IP: q.ip}
	if q.id != nil {
		e.Actor, e.ActorKind = q.id.name, q.id.kind
		if q.id.cert != "" {
			if e.Args == nil {
				e.Args = map[string]any{}
			}
			e.Args["client_cert"] = q.id.cert
		}
	}
	if q.rid != "" {
		if e.Args == nil {
			e.Args = map[string]any{}
		}
		e.Args["request_id"] = q.rid
	}
	if q.status >= 400 {
		if ok, _ := s.audit.Allow(q.ip); !ok {
			s.log.Warn("audit entry dropped: too many failed requests from one IP", "ip", q.ip, "action", action, "status", q.status)
			return
		}
	}
	// The request's context may already be cancelled (client gone); the entry must still land.
	if err := s.db.Audit(context.WithoutCancel(q.r.Context()), e); err != nil {
		s.log.Error("audit write failed", "err", err, "action", action)
	}
}
