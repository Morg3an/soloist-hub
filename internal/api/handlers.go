package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"soloist-hub/internal/auth"
	"soloist-hub/internal/health"
	"soloist-hub/internal/logger"
	"soloist-hub/internal/store"
	"soloist-hub/internal/webapi"
)

func (s *Server) health(q *req) {
	q.skipAudit = true // liveness probes would flood the audit log; failures are still audited
	q.json(http.StatusOK, map[string]bool{"ok": true})
}

// status: hub, upstream and Soloist build state.
func (s *Server) status(q *req) {
	snap := s.state.Snapshot()
	out := map[string]any{
		"upstream_connected": snap.Connected,
		"logged_in":          snap.LoggedIn,
		"events_dropped":     s.bus.Dropped(),
		"events_blocked":     s.bus.Blocked(), // times the logger made upstream wait
		"max_volume":         s.cfg.MaxVolume,
		"hub":                map[string]any{"version": s.cfg.Version, "started_at": s.started},
		// The caller, so the dashboard shows admin pages only where they work (loopback).
		"you": map[string]any{"name": q.id.name, "scopes": q.id.scopes, "admin": q.id.can(auth.Admin)},
		// Fixed rules, shown read-only on the Settings page.
		"settings": map[string]any{
			"volume_step":       maxVolumeStep, // the ceiling is max_volume above
			"play_threshold_ms": logger.PlayThreshold, "session_idle_hours": int(sessionIdle.Hours()),
			"session_days": int(sessionLifetime.Hours() / 24), "audit_days": int(store.AuditRetention.Hours() / 24),
			"pairing_minutes": int(auth.PairingTTL.Minutes()),
		},
	}
	if s.cfg.Upstream != nil {
		out["upstream"] = s.cfg.Upstream()
	}
	sp := map[string]any{"configured": s.cfg.Spotify != nil, "connected": false}
	if s.cfg.Spotify != nil {
		ok, err := s.cfg.Spotify.Connected(q.r.Context())
		if err != nil {
			s.internal(q, err)
			return
		}
		sp["connected"] = ok
	}
	out["spotify"] = sp
	if !s.cfg.CertEnd.IsZero() { // browsers refuse the hub after this; renew with `cert init`
		out["cert"] = map[string]any{"expires_at": s.cfg.CertEnd}
	}
	if b, ok := health.SoloistBuild(s.cfg.HashesLog); ok {
		out["soloist"] = b
	}
	q.json(http.StatusOK, out)
}

// overview: totals, minutes per day and the weekday × hour heatmap for the last days days,
// in the hub's time zone (the dashboard runs on the same machine or the same home).
func (s *Server) overview(q *req) {
	days, ok := intParam(q, "days", 30, 1, 366)
	if !ok {
		return
	}
	o, err := s.db.Overview(q.r.Context(), days, q.now, time.Local)
	if err != nil {
		s.internal(q, err)
		return
	}
	q.json(http.StatusOK, o)
}

// cover passes the stored cover list through; the dashboard picks a size and only loads
// Spotify CDN URLs (the CSP allows no other image host either).
func cover(raw string) json.RawMessage {
	if !json.Valid([]byte(raw)) {
		return json.RawMessage("[]")
	}
	return json.RawMessage(raw)
}

func (s *Server) getState(q *req) { q.json(http.StatusOK, s.state.Snapshot()) }

// intParam reads an optional integer query parameter within [lo, hi].
func intParam(q *req, name string, def, lo, hi int) (int, bool) {
	v := q.r.URL.Query().Get(name)
	if v == "" {
		return def, true
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < lo || n > hi {
		q.fail(http.StatusBadRequest, name+" must be an integer from "+strconv.Itoa(lo)+" to "+strconv.Itoa(hi))
		return 0, false
	}
	return n, true
}

func (s *Server) queue(q *req) {
	limit, ok := intParam(q, "limit", 80, 1, 80)
	if !ok {
		return
	}
	qc := s.state.Snapshot().Queue
	qc.Upcoming = qc.Upcoming[:min(limit, len(qc.Upcoming))]
	q.json(http.StatusOK, qc)
}

// history: newest plays first. shortcut: limit only, no cursor; add `before=` when the
// dashboard pages further back than 500 plays.
func (s *Server) history(q *req) {
	limit, ok := intParam(q, "limit", 50, 1, 500)
	if !ok {
		return
	}
	rows, err := s.db.History(q.r.Context(), limit)
	if err != nil {
		s.internal(q, err)
		return
	}
	type play struct {
		StartedAt  time.Time       `json:"started_at"`
		EndedAt    time.Time       `json:"ended_at"`
		URI        string          `json:"uri"`
		Name       string          `json:"name"`
		Artists    string          `json:"artists"`
		Album      string          `json:"album"`
		Source     string          `json:"source"`
		ContextURI string          `json:"context_uri"`
		ListenedMs int64           `json:"listened_ms"`
		Completed  bool            `json:"completed"`
		Skipped    bool            `json:"skipped"`
		Seeks      int             `json:"seeks"`
		Cover      json.RawMessage `json:"cover"`
	}
	out := make([]play, 0, len(rows))
	for _, r := range rows {
		out = append(out, play{r.StartedAt, r.EndedAt, r.URI, r.Name, r.Artists, r.Album, r.Source, r.ContextURI, r.ListenedMs, r.Completed, r.Skipped, r.Seeks, cover(r.CoverJSON)})
	}
	q.json(http.StatusOK, out)
}

func (s *Server) topTracks(q *req)  { s.top(q, s.db.TopTracks) }
func (s *Server) topArtists(q *req) { s.top(q, s.db.TopArtists) }

func (s *Server) top(q *req, fn func(context.Context, time.Time, int) ([]store.Top, error)) {
	days, ok := intParam(q, "days", 30, 1, 3650)
	if !ok {
		return
	}
	limit, ok := intParam(q, "limit", 10, 1, 100)
	if !ok {
		return
	}
	tops, err := fn(q.r.Context(), store.FirstDay(q.now, days, time.Local), limit)
	if err != nil {
		s.internal(q, err)
		return
	}
	type top struct {
		URI        string          `json:"uri"`
		Name       string          `json:"name"`
		Artists    string          `json:"artists,omitempty"`
		Plays      int             `json:"plays"`
		ListenedMs int64           `json:"listened_ms"`
		Cover      json.RawMessage `json:"cover"`
	}
	out := make([]top, 0, len(tops))
	for _, t := range tops {
		out = append(out, top{t.URI, t.Name, t.Artists, t.Plays, t.ListenedMs, cover(t.CoverJSON)})
	}
	q.json(http.StatusOK, out)
}

func (s *Server) internal(q *req, err error) {
	s.log.Error("request failed", "err", err, "request_id", q.rid)
	q.fail(http.StatusInternalServerError, "internal error")
}

// createSession exchanges a token or pairing code for a session cookie and CSRF token.
func (s *Server) createSession(q *req) {
	var body struct {
		Token string `json:"token"`
		Code  string `json:"code"`
		Name  string `json:"name"`
	}
	if s.lockedOut(q) {
		return
	}
	if !q.decode(&body) {
		return
	}
	if (body.Token == "") == (body.Code == "") {
		q.fail(http.StatusBadRequest, "send exactly one of token or code")
		return
	}
	if body.Name != "" && !auth.ValidName(body.Name) {
		q.fail(http.StatusBadRequest, "invalid name")
		return
	}
	ctx := q.r.Context()
	sess := store.Session{Name: body.Name, ExpiresAt: q.now.Add(sessionLifetime)}
	var err error
	if body.Token != "" {
		q.target = "token"
		var t store.Token
		t, err = s.db.ValidToken(ctx, auth.Hash(body.Token), q.now)
		sess.TokenID, sess.Scopes = t.ID, t.Scopes
		if sess.Name == "" {
			sess.Name = t.Name
		}
		if !t.ExpiresAt.IsZero() && t.ExpiresAt.Before(sess.ExpiresAt) {
			sess.ExpiresAt = t.ExpiresAt
		}
	} else {
		q.target = "pairing code"
		sess.Scopes, err = s.db.UsePairingCode(ctx, auth.Hash(auth.NormalizeCode(body.Code)), q.now)
		if sess.Name == "" {
			sess.Name = "paired device"
		}
		if err == nil { // a token whose secret is never shown, so `token revoke` can end this session
			_, hash := auth.NewSecret(auth.TokenPrefix)
			sess.TokenID, err = s.db.CreateToken(ctx, sess.Name+" (paired)", hash, sess.Scopes, sess.ExpiresAt, q.now)
		}
	}
	if errors.Is(err, store.ErrNotFound) {
		s.lockout.Fail(q.ip)
		q.fail(http.StatusUnauthorized, "invalid or expired credentials")
		return
	}
	if err != nil {
		s.internal(q, err)
		return
	}
	secret, hash := auth.NewSecret(sessionPrefix)
	csrf, csrfHash := auth.NewSecret("")
	sess.CSRFHash = csrfHash
	ua := q.r.UserAgent()
	if len(ua) > 256 {
		ua = strings.ToValidUTF8(ua[:256], "") // drops a character cut in half
	}
	if _, err := s.db.CreateSession(ctx, hash, sess, ua, q.ip, q.now); err != nil {
		s.internal(q, err)
		return
	}
	s.lockout.Success(q.ip)
	http.SetCookie(q.w, &http.Cookie{
		Name: sessionCookie, Value: secret, Path: "/",
		Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode,
		MaxAge: int(sess.ExpiresAt.Sub(q.now).Seconds()),
	})
	q.args = map[string]any{"name": sess.Name, "scopes": strings.Join(sess.Scopes, ",")}
	q.json(http.StatusCreated, map[string]any{"csrf_token": csrf, "scopes": sess.Scopes, "expires_at": sess.ExpiresAt})
}

func (s *Server) deleteSession(q *req) {
	if q.id.kind != "session" {
		q.fail(http.StatusBadRequest, "not a session")
		return
	}
	if err := s.db.DeleteSession(q.r.Context(), q.id.sessionID); err != nil {
		s.internal(q, err)
		return
	}
	http.SetCookie(q.w, &http.Cookie{Name: sessionCookie, Path: "/", Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: -1})
	q.status = http.StatusNoContent
	q.w.WriteHeader(http.StatusNoContent)
}

func (s *Server) listTokens(q *req) {
	toks, err := s.db.Tokens(q.r.Context())
	if err != nil {
		s.internal(q, err)
		return
	}
	type token struct {
		ID         int64      `json:"id"`
		Name       string     `json:"name"`
		Scopes     []string   `json:"scopes"`
		CreatedAt  time.Time  `json:"created_at"`
		LastUsedAt *time.Time `json:"last_used_at"`
		ExpiresAt  *time.Time `json:"expires_at"`
		RevokedAt  *time.Time `json:"revoked_at"`
	}
	opt := func(t time.Time) *time.Time {
		if t.IsZero() {
			return nil
		}
		return &t
	}
	out := make([]token, 0, len(toks))
	for _, t := range toks {
		out = append(out, token{t.ID, t.Name, t.Scopes, t.CreatedAt, opt(t.LastUsedAt), opt(t.ExpiresAt), opt(t.RevokedAt)})
	}
	q.json(http.StatusOK, out)
}

func (s *Server) createToken(q *req) {
	var body struct {
		Name        string `json:"name"`
		Scopes      string `json:"scopes"`
		ExpiresDays int    `json:"expires_days"`
	}
	if !q.decode(&body) {
		return
	}
	if body.Scopes == "" {
		body.Scopes = auth.Read
	}
	scopes, err := auth.ParseScopes(body.Scopes)
	if err != nil || !auth.ValidName(body.Name) || body.ExpiresDays < 0 || body.ExpiresDays > 3650 {
		q.fail(http.StatusBadRequest, "need a name (1-64 printable chars), valid scopes and expires_days 0-3650")
		return
	}
	var expires time.Time
	if body.ExpiresDays > 0 {
		expires = q.now.AddDate(0, 0, body.ExpiresDays)
	}
	secret, hash := auth.NewSecret(auth.TokenPrefix)
	id, err := s.db.CreateToken(q.r.Context(), body.Name, hash, scopes, expires, q.now)
	if err != nil {
		s.internal(q, err)
		return
	}
	q.target = strconv.FormatInt(id, 10)
	q.args = map[string]any{"name": body.Name, "scopes": strings.Join(scopes, ",")}
	q.json(http.StatusCreated, map[string]any{"id": id, "token": secret, "scopes": scopes})
}

func (s *Server) revokeToken(q *req) {
	q.target = q.r.PathValue("id")
	id, err := strconv.ParseInt(q.target, 10, 64)
	if err != nil {
		q.fail(http.StatusBadRequest, "invalid id")
		return
	}
	switch err := s.db.RevokeToken(q.r.Context(), id, q.now); {
	case errors.Is(err, store.ErrNotFound):
		q.fail(http.StatusNotFound, "no such active token")
	case err != nil:
		s.internal(q, err)
	default:
		q.status = http.StatusNoContent
		q.w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Server) auditLog(q *req) {
	limit, ok := intParam(q, "limit", 100, 1, 1000)
	if !ok {
		return
	}
	entries, err := s.db.AuditLog(q.r.Context(), limit, q.r.URL.Query().Get("changes") == "1")
	if err != nil {
		s.internal(q, err)
		return
	}
	type entry struct {
		At        time.Time      `json:"at"`
		Actor     string         `json:"actor"`
		ActorKind string         `json:"actor_kind"`
		Action    string         `json:"action"`
		Target    string         `json:"target"`
		Args      map[string]any `json:"args"`
		Result    string         `json:"result"`
		IP        string         `json:"ip"`
	}
	out := make([]entry, 0, len(entries))
	for _, e := range entries {
		out = append(out, entry{e.At, e.Actor, e.ActorKind, e.Action, e.Target, e.Args, e.Result, e.IP})
	}
	q.json(http.StatusOK, out)
}

// createPairingCode makes a single-use code, like `soloist-hub pair`. The code goes only to
// the caller (never into the audit log); urls are the hub's LAN addresses with the code in
// the fragment, which browsers don't send to servers, for a QR code a phone can open.
func (s *Server) createPairingCode(q *req) {
	var body struct {
		Scopes string `json:"scopes"`
	}
	if !q.decode(&body) {
		return
	}
	if body.Scopes == "" {
		body.Scopes = auth.Read
	}
	scopes, err := auth.ParseScopes(body.Scopes)
	if err != nil {
		q.fail(http.StatusBadRequest, "invalid scopes")
		return
	}
	code, hash := auth.NewPairingCode()
	expires := q.now.Add(auth.PairingTTL)
	if err := s.db.CreatePairingCode(q.r.Context(), hash, scopes, expires, q.now); err != nil {
		s.internal(q, err)
		return
	}
	urls := []string{}
	for i, h := range s.cfg.Hosts {
		if ip := net.ParseIP(h); h != "localhost" && (ip == nil || !ip.IsLoopback()) {
			urls = append(urls, s.origins[i]+"/#/pair/"+code)
		}
	}
	q.args = map[string]any{"scopes": strings.Join(scopes, ",")}
	q.json(http.StatusCreated, map[string]any{"code": code, "scopes": scopes, "expires_at": expires, "urls": urls})
}

func (s *Server) listSessions(q *req) {
	list, err := s.db.Sessions(q.r.Context(), sessionIdle, q.now)
	if err != nil {
		s.internal(q, err)
		return
	}
	type session struct {
		ID         int64     `json:"id"`
		TokenID    int64     `json:"token_id"`
		Name       string    `json:"name"`
		UA         string    `json:"ua"`
		IP         string    `json:"ip"`
		CreatedAt  time.Time `json:"created_at"`
		LastSeenAt time.Time `json:"last_seen_at"`
		ExpiresAt  time.Time `json:"expires_at"`
		Current    bool      `json:"current"`
	}
	out := make([]session, 0, len(list))
	for _, o := range list {
		out = append(out, session{o.ID, o.TokenID, o.Name, o.UA, o.IP, o.CreatedAt, o.LastSeenAt, o.ExpiresAt, q.id.kind == "session" && o.ID == q.id.sessionID})
	}
	q.json(http.StatusOK, out)
}

// spotifyLogin starts signing in a Spotify account and returns the Spotify page to open.
func (s *Server) spotifyLogin(q *req) {
	if !q.id.loopback { // Spotify sends the browser back to 127.0.0.1; admin from a phone can't finish it
		q.fail(http.StatusForbidden, "Spotify sign-in only works on the hub's own computer")
		return
	}
	if s.cfg.Spotify == nil {
		q.fail(http.StatusServiceUnavailable, "spotify is not set up on this hub")
		return
	}
	q.target = "spotify"
	q.json(http.StatusOK, map[string]string{"url": s.cfg.Spotify.Begin(q.now)})
}

func (s *Server) spotifyDisconnect(q *req) {
	if s.cfg.Spotify == nil {
		q.fail(http.StatusServiceUnavailable, "spotify is not set up on this hub")
		return
	}
	q.target = "spotify"
	if err := s.cfg.Spotify.Disconnect(q.r.Context()); err != nil {
		s.internal(q, err)
		return
	}
	q.status = http.StatusNoContent
	q.w.WriteHeader(http.StatusNoContent)
}

var oauthError = regexp.MustCompile(`^[a-z_]{1,40}$`)

// spotifyCallback finishes the sign-in. The code and state are secrets: they never go into
// the audit log, the logs or the response. Answers are plain text for the person's browser.
func (s *Server) spotifyCallback(q *req) {
	q.target = "spotify"
	text := func(status int, msg string) {
		q.status = status
		q.w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		q.w.WriteHeader(status)
		_, _ = io.WriteString(q.w, msg+"\n")
	}
	if !net.ParseIP(q.ip).IsLoopback() {
		text(http.StatusForbidden, "Spotify sign-in only works on the hub's own computer.")
		return
	}
	if s.cfg.Spotify == nil {
		text(http.StatusNotFound, "Spotify is not set up on this hub.")
		return
	}
	v := q.r.URL.Query()
	if e := v.Get("error"); e != "" { // e.g. access_denied: the person clicked Cancel
		if !oauthError.MatchString(e) {
			e = "unknown_error"
		}
		text(http.StatusBadRequest, "Spotify sign-in didn't finish ("+e+"). Start again from Settings.")
		return
	}
	switch err := s.cfg.Spotify.Finish(q.r.Context(), v.Get("state"), v.Get("code"), q.now); {
	case errors.Is(err, webapi.ErrBadState):
		text(http.StatusUnauthorized, "This sign-in link is unknown, used or expired. Start again from Settings.")
	case err != nil:
		s.log.Error("spotify sign-in failed", "err", err, "request_id", q.rid)
		text(http.StatusBadGateway, "Spotify refused the sign-in. Start again from Settings.")
	default:
		q.status = http.StatusSeeOther
		http.Redirect(q.w, q.r, "/#/settings", http.StatusSeeOther)
	}
}

// search looks q up in the Spotify catalogue with the connected account (docs/architecture.md
// §3.7). The text is audited: it isn't a secret, and it says what a key was used for.
func (s *Server) search(q *req) {
	text, ok := userText(q, q.r.URL.Query().Get("q"), "q")
	if !ok {
		return
	}
	q.target, q.args = "spotify", map[string]any{"q": text}
	if r, ok := s.spotifySearch(q, text); ok {
		q.json(http.StatusOK, r)
	}
}

// userText trims s and checks it is 1–250 characters of text (Spotify's query limit).
func userText(q *req, s, field string) (string, bool) {
	s = strings.TrimSpace(s)
	if s == "" || !utf8.ValidString(s) || utf8.RuneCountInString(s) > 250 || strings.ContainsFunc(s, unicode.IsControl) {
		q.fail(http.StatusBadRequest, field+": 1 to 250 characters of text")
		return "", false
	}
	return s, true
}

// spotifySearch runs a search; when ok is false it has written the error response.
func (s *Server) spotifySearch(q *req, text string) (webapi.Results, bool) {
	if !s.spotifyOn(q) {
		return webapi.Results{}, false
	}
	r, err := s.cfg.Spotify.Search(q.r.Context(), text, q.now)
	return r, s.spotifyOK(q, err)
}

func (s *Server) spotifyOn(q *req) bool {
	if s.cfg.Spotify == nil {
		q.fail(http.StatusServiceUnavailable, "spotify is not set up on this hub")
	}
	return s.cfg.Spotify != nil
}

// spotifyOK reports whether a Spotify call succeeded; if not, it has written the response.
// Spotify being unready is 503 with words for a person; other failures are 502.
func (s *Server) spotifyOK(q *req, err error) bool {
	var slow *webapi.SlowDown
	switch {
	case err == nil:
		return true
	case errors.Is(err, webapi.ErrNotConnected):
		q.fail(http.StatusServiceUnavailable, "no Spotify account is connected; an admin connects one in Settings")
	case errors.Is(err, webapi.ErrNotAllowed):
		q.fail(http.StatusServiceUnavailable, "Spotify hasn't allowed this yet; an admin connects Spotify again in Settings")
	case errors.As(err, &slow):
		q.w.Header().Set("Retry-After", strconv.Itoa(int(slow.Wait.Seconds()+0.999)))
		q.fail(http.StatusServiceUnavailable, "Spotify asked the hub to slow down; try again later")
	default:
		s.log.Error("spotify call failed", "err", err, "request_id", q.rid)
		q.fail(http.StatusBadGateway, "the Spotify request failed")
	}
	return false
}

func (s *Server) libraryPlaylists(q *req) { s.library(q, (*webapi.Client).Playlists) }
func (s *Server) libraryAlbums(q *req)    { s.library(q, (*webapi.Client).Albums) }

// library serves one page (50) of the connected account's playlists or saved albums.
func (s *Server) library(q *req, page func(*webapi.Client, context.Context, int, time.Time) (webapi.Page, error)) {
	offset, ok := intParam(q, "offset", 0, 0, 100_000)
	if !ok {
		return
	}
	q.target, q.args = "spotify", map[string]any{"offset": offset}
	if !s.spotifyOn(q) {
		return
	}
	p, err := page(s.cfg.Spotify, q.r.Context(), offset, q.now)
	if s.spotifyOK(q, err) {
		q.json(http.StatusOK, p)
	}
}
