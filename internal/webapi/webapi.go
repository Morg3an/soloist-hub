// Package webapi is the hub's Spotify Web API client: sign-in with PKCE (no client secret),
// the refresh token encrypted at rest, access tokens kept in memory. docs/architecture.md §3.7.
package webapi

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"soloist-hub/internal/store"
)

const (
	refreshKey = "spotify_refresh_token" // kv key, also the AES-GCM additional data
	loginTTL   = 10 * time.Minute        // a started sign-in must finish within this
	maxBody    = 64 << 10                // token responses are a few hundred bytes
	maxResults = 1 << 20                 // a search answer is ~50 KiB
	searchTTL  = time.Minute             // repeating a search within this doesn't ask Spotify
	slowWait   = 30 * time.Second        // after a 429 without a usable Retry-After
)

var (
	// ErrNotConnected means no Spotify account is signed in (or Spotify revoked the hub).
	ErrNotConnected = errors.New("spotify is not connected")
	// ErrBadState means the callback doesn't belong to the sign-in this hub started.
	ErrBadState = errors.New("unknown, used or expired spotify sign-in")
	// ErrNotAllowed means Spotify refused a call (403): typically a permission the account
	// granted before the hub asked for it; connecting again asks for it.
	ErrNotAllowed = errors.New("spotify refused: connect spotify again to allow it")
)

// scopes are the Spotify permissions the hub asks for: read-only, for the Library view.
// Search needs none.
const scopes = "playlist-read-private user-library-read"

// SlowDown means Spotify rate-limited the hub; no request goes out until Wait has passed.
type SlowDown struct{ Wait time.Duration }

func (e *SlowDown) Error() string { return "spotify asked the hub to slow down" }

// KV stores the encrypted refresh token (store.Store in production); a missing key is
// store.ErrNotFound.
type KV interface {
	GetKV(ctx context.Context, key string) ([]byte, error)
	PutKV(ctx context.Context, key string, value []byte) error
	DeleteKV(ctx context.Context, key string) error
}

// Client signs in one Spotify account and hands out access tokens. Create it with New.
type Client struct {
	AuthURL, TokenURL, APIURL string // Spotify's; tests point them at a fake

	clientID, redirect string
	aead               cipher.AEAD
	kv                 KV
	http               *http.Client

	// One mutex for all of it: a refresh holds it, so two requests never refresh at once
	// (Spotify may rotate the refresh token, which would invalidate the other one's).
	mu          sync.Mutex
	pending     pending // the one sign-in in progress; a new one replaces it
	access      string
	accessUntil time.Time
	slowUntil   time.Time         // Spotify's Retry-After
	cache       map[string]cached // by lower-case query
}

type cached struct {
	r     Results
	until time.Time
}

type pending struct {
	state, verifier string
	until           time.Time
}

var clientIDFormat = regexp.MustCompile(`^[0-9A-Za-z]{16,64}$`)

// New returns a client for the app clientID, redirecting to redirect, encrypting the refresh
// token with key (32 bytes, AES-256).
func New(clientID, redirect string, key []byte, kv KV) (*Client, error) {
	if !clientIDFormat.MatchString(clientID) {
		return nil, errors.New("spotify client ID: want the 32 characters from the app's settings")
	}
	if len(key) != 32 {
		return nil, fmt.Errorf("spotify token key: want 32 bytes, got %d", len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Client{ // #nosec G101 -- Spotify's public endpoint URLs, not credentials
		AuthURL: "https://accounts.spotify.com/authorize", TokenURL: "https://accounts.spotify.com/api/token",
		APIURL:   "https://api.spotify.com/v1",
		clientID: clientID, redirect: redirect, aead: aead, kv: kv,
		http: &http.Client{Timeout: 10 * time.Second},
	}, nil
}

func random(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b) // crypto/rand.Read never fails (Go ≥ 1.24)
	return base64.RawURLEncoding.EncodeToString(b)
}

// Begin starts a sign-in and returns the Spotify page to open. PKCE: Spotify gets the
// SHA-256 of a random verifier now and the verifier itself in Finish, so a stolen code is
// useless without this process's memory.
func (c *Client) Begin(now time.Time) string {
	verifier, state := random(32), random(16) // 43 and 22 characters
	sum := sha256.Sum256([]byte(verifier))
	c.mu.Lock()
	c.pending = pending{state, verifier, now.Add(loginTTL)}
	c.mu.Unlock()
	return c.AuthURL + "?" + url.Values{
		"client_id": {c.clientID}, "response_type": {"code"}, "redirect_uri": {c.redirect},
		"code_challenge_method": {"S256"}, "code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])},
		"state": {state}, "scope": {scopes},
	}.Encode()
}

// Finish completes the sign-in Begin started: state must match it (once, within loginTTL).
// It trades code for tokens and stores the refresh token encrypted.
func (c *Client) Finish(ctx context.Context, state, code string, now time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.pending
	if p.state == "" || !now.Before(p.until) || subtle.ConstantTimeCompare([]byte(state), []byte(p.state)) != 1 {
		return ErrBadState
	}
	c.pending = pending{}
	t, err := c.token(ctx, url.Values{
		"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {c.redirect}, "code_verifier": {p.verifier},
	})
	if err != nil {
		return err
	}
	if t.Refresh == "" {
		return errors.New("spotify sent no refresh token")
	}
	return c.keep(ctx, t, now)
}

// AccessToken returns a valid access token, refreshing it when it is about to expire.
func (c *Client) AccessToken(ctx context.Context, now time.Time) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.access != "" && now.Before(c.accessUntil) {
		return c.access, nil
	}
	sealed, err := c.kv.GetKV(ctx, refreshKey)
	if errors.Is(err, store.ErrNotFound) {
		return "", ErrNotConnected
	}
	if err != nil {
		return "", err
	}
	ns := c.aead.NonceSize()
	if len(sealed) < ns {
		return "", errors.New("stored spotify token is damaged; connect again")
	}
	refresh, err := c.aead.Open(nil, sealed[:ns], sealed[ns:], []byte(refreshKey))
	if err != nil {
		return "", errors.New("can't decrypt the stored spotify token (did the key change?); connect again")
	}
	t, err := c.token(ctx, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {string(refresh)}})
	var se *spotifyError
	if errors.As(err, &se) && se.Code == "invalid_grant" { // access removed in the Spotify account
		c.access = ""
		if err := c.kv.DeleteKV(ctx, refreshKey); err != nil {
			return "", err
		}
		return "", ErrNotConnected
	}
	if err != nil {
		return "", err
	}
	if t.Refresh == "" {
		t.Refresh = string(refresh) // not rotated: keep the old one
	}
	if err := c.keep(ctx, t, now); err != nil {
		return "", err
	}
	return c.access, nil
}

// Connected reports whether a Spotify account is signed in.
func (c *Client) Connected(ctx context.Context) (bool, error) {
	_, err := c.kv.GetKV(ctx, refreshKey)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

// Disconnect forgets the account. Spotify keeps listing the app under the account's
// "Manage apps" page until it is removed there.
func (c *Client) Disconnect(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.access, c.cache = "", nil
	return c.kv.DeleteKV(ctx, refreshKey)
}

// keep stores the refresh token encrypted and the access token in memory. Callers hold mu.
func (c *Client) keep(ctx context.Context, t tokens, now time.Time) error {
	nonce := make([]byte, c.aead.NonceSize())
	_, _ = rand.Read(nonce)
	if err := c.kv.PutKV(ctx, refreshKey, c.aead.Seal(nonce, nonce, []byte(t.Refresh), []byte(refreshKey))); err != nil {
		return err
	}
	// A minute early, so a token never expires between this check and Spotify's.
	c.access, c.accessUntil = t.Access, now.Add(time.Duration(t.ExpiresIn)*time.Second-time.Minute)
	return nil
}

type tokens struct {
	Access    string `json:"access_token"`
	Refresh   string `json:"refresh_token"`
	ExpiresIn int    `json:"expires_in"`
}

// spotifyError is the token endpoint refusing a request, e.g. invalid_grant.
type spotifyError struct {
	Status int
	Code   string
}

func (e *spotifyError) Error() string {
	return fmt.Sprintf("spotify request: %d %s", e.Status, e.Code)
}

var errorCode = regexp.MustCompile(`^[a-z_]{1,40}$`)

// token POSTs form to the token endpoint. PKCE: the client ID goes in the body, and there is
// no client secret and no Authorization header. Errors never contain the form's secrets.
func (c *Client) token(ctx context.Context, form url.Values) (tokens, error) {
	form.Set("client_id", c.clientID)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return tokens{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := c.http.Do(req)
	if err != nil {
		return tokens{}, fmt.Errorf("spotify token request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return tokens{}, fmt.Errorf("spotify token response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(body, &e)
		if !errorCode.MatchString(e.Error) {
			e.Error = "unknown_error"
		}
		return tokens{}, &spotifyError{resp.StatusCode, e.Error}
	}
	var t tokens
	if err := json.Unmarshal(body, &t); err != nil || t.Access == "" || t.ExpiresIn <= 0 {
		return tokens{}, errors.New("spotify token response: missing access_token or expires_in")
	}
	return t, nil
}

// Results is one search: up to 5 of each kind Soloist can play. No artists: Soloist can't
// play one. Spotify picks the account's country itself (a user token overrides market).
type Results struct {
	Tracks    []Item `json:"tracks"`
	Albums    []Item `json:"albums"`
	Playlists []Item `json:"playlists"`
	Episodes  []Item `json:"episodes"`
}

// Item is one result, cut down to what the dashboard shows and Soloist plays.
type Item struct {
	URI        string   `json:"uri"`
	Name       string   `json:"name"`
	Artists    []string `json:"artists,omitempty"`     // tracks, albums
	Album      string   `json:"album,omitempty"`       // tracks
	Owner      string   `json:"owner,omitempty"`       // playlists
	Explicit   bool     `json:"explicit,omitempty"`    // tracks, episodes
	DurationMS int      `json:"duration_ms,omitempty"` // tracks, episodes
	Image      string   `json:"image,omitempty"`       // smallest, and only from Spotify's CDNs (the dashboard's CSP)
}

// Search asks Spotify for q (1–250 characters, checked by the caller). Answers are kept for
// a minute.
func (c *Client) Search(ctx context.Context, q string, now time.Time) (Results, error) {
	key := strings.ToLower(q)
	c.mu.Lock()
	if hit, ok := c.cache[key]; ok && now.Before(hit.until) {
		c.mu.Unlock()
		return hit.r, nil
	}
	c.mu.Unlock()
	var raw struct {
		Tracks    page `json:"tracks"`
		Albums    page `json:"albums"`
		Playlists page `json:"playlists"`
		Episodes  page `json:"episodes"`
	}
	q2 := url.Values{"q": {q}, "type": {"track,album,playlist,episode"}, "limit": {"5"}}
	if err := c.get(ctx, "/search?"+q2.Encode(), now, &raw); err != nil {
		return Results{}, err
	}
	r := Results{
		Tracks: raw.Tracks.items("track"), Albums: raw.Albums.items("album"),
		Playlists: raw.Playlists.items("playlist"), Episodes: raw.Episodes.items("episode"),
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, v := range c.cache { // keeps the cache to the last minute's searches
		if !now.Before(v.until) {
			delete(c.cache, k)
		}
	}
	if c.cache == nil {
		c.cache = map[string]cached{}
	}
	c.cache[key] = cached{r, now.Add(searchTTL)}
	return r, nil
}

// Page is one page of the account's library. Next is the offset of the following page;
// 0 means there is none.
type Page struct {
	Items []Item `json:"items"`
	Next  int    `json:"next,omitempty"`
}

const pageSize = 50 // Spotify's maximum per request

// Playlists returns the playlists the account owns or follows, from offset.
func (c *Client) Playlists(ctx context.Context, offset int, now time.Time) (Page, error) {
	var raw page
	if err := c.get(ctx, libraryPath("/me/playlists", offset), now, &raw); err != nil {
		return Page{}, err
	}
	return Page{raw.items("playlist"), raw.next(offset)}, nil
}

// Albums returns the albums saved in the account's library, from offset.
func (c *Client) Albums(ctx context.Context, offset int, now time.Time) (Page, error) {
	var raw struct {
		Items []*struct {
			Album *rawItem `json:"album"`
		} `json:"items"`
		Next *string `json:"next"`
	}
	if err := c.get(ctx, libraryPath("/me/albums", offset), now, &raw); err != nil {
		return Page{}, err
	}
	p := page{Next: raw.Next}
	for _, it := range raw.Items {
		if it != nil {
			p.Items = append(p.Items, it.Album)
		}
	}
	return Page{p.items("album"), p.next(offset)}, nil
}

func libraryPath(path string, offset int) string {
	return path + "?" + url.Values{"limit": {strconv.Itoa(pageSize)}, "offset": {strconv.Itoa(offset)}}.Encode()
}

// get GETs path from the Web API into v. A 401 (token revoked before it expired) refreshes
// the token and tries once more; after a 429 no call goes out until Retry-After has passed
// (*SlowDown); a 403 is ErrNotAllowed.
func (c *Client) get(ctx context.Context, path string, now time.Time, v any) error {
	c.mu.Lock()
	if now.Before(c.slowUntil) {
		defer c.mu.Unlock()
		return &SlowDown{c.slowUntil.Sub(now)}
	}
	c.mu.Unlock()
	err := c.getOnce(ctx, path, now, v)
	var se *spotifyError
	if errors.As(err, &se) && se.Status == http.StatusUnauthorized {
		c.mu.Lock()
		c.access = ""
		c.mu.Unlock()
		err = c.getOnce(ctx, path, now, v)
	}
	return err
}

func (c *Client) getOnce(ctx context.Context, path string, now time.Time, v any) error {
	tok, err := c.AccessToken(ctx, now)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.APIURL+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("spotify api: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusTooManyRequests:
		wait := slowWait
		if n, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && n > 0 {
			wait = min(time.Duration(n)*time.Second, 24*time.Hour)
		}
		c.mu.Lock()
		c.slowUntil = now.Add(wait)
		c.mu.Unlock()
		return &SlowDown{wait}
	case http.StatusForbidden:
		return ErrNotAllowed
	default:
		return &spotifyError{resp.StatusCode, "api"}
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxResults)).Decode(v); err != nil {
		return fmt.Errorf("spotify api response: %w", err)
	}
	return nil
}

type image struct {
	URL string `json:"url"`
}

// page is Spotify's paging object; an entry can be null (e.g. a playlist that's gone).
type page struct {
	Items []*rawItem `json:"items"`
	Next  *string    `json:"next"` // URL of the next page, null on the last
}

func (p page) next(offset int) int {
	if p.Next == nil || *p.Next == "" {
		return 0
	}
	return offset + pageSize
}

type rawItem struct {
	URI        string `json:"uri"`
	Name       string `json:"name"`
	Explicit   bool   `json:"explicit"`
	DurationMS int    `json:"duration_ms"`
	Artists    []struct {
		Name string `json:"name"`
	} `json:"artists"`
	Album *struct {
		Name   string  `json:"name"`
		Images []image `json:"images"`
	} `json:"album"`
	Owner *struct {
		DisplayName string `json:"display_name"`
	} `json:"owner"`
	Images []image `json:"images"`
}

// PlayableURI is every URI Soloist can play; the command allowlist (internal/api) uses it too,
// so search never offers what play would reject.
var PlayableURI = regexp.MustCompile(`^spotify:(track|album|playlist|episode):[0-9A-Za-z]{22}$`)

// items keeps the entries Soloist can play: kind's URI format and a name.
func (p page) items(kind string) []Item {
	out := []Item{}
	for _, r := range p.Items {
		if r == nil || r.Name == "" || !strings.HasPrefix(r.URI, "spotify:"+kind+":") || !PlayableURI.MatchString(r.URI) {
			continue
		}
		it := Item{URI: r.URI, Name: r.Name, Explicit: r.Explicit, DurationMS: r.DurationMS}
		for _, a := range r.Artists {
			it.Artists = append(it.Artists, a.Name)
		}
		imgs := r.Images
		if r.Album != nil {
			it.Album, imgs = r.Album.Name, r.Album.Images
		}
		if r.Owner != nil {
			it.Owner = r.Owner.DisplayName
		}
		for _, im := range imgs { // Spotify lists them largest first
			if spotifyImage(im.URL) {
				it.Image = im.URL
			}
		}
		out = append(out, it)
	}
	return out
}

// spotifyImage reports whether s is on Spotify's image CDNs, the only image hosts the
// dashboard's CSP allows: https://*.scdn.co and https://*.spotifycdn.com.
func spotifyImage(s string) bool {
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" {
		return false
	}
	h := u.Hostname()
	return strings.HasSuffix(h, ".scdn.co") || strings.HasSuffix(h, ".spotifycdn.com")
}
