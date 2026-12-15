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
	"strings"
	"sync"
	"time"

	"soloist-hub/internal/store"
)

const (
	refreshKey = "spotify_refresh_token" // kv key, also the AES-GCM additional data
	loginTTL   = 10 * time.Minute        // a started sign-in must finish within this
	maxBody    = 64 << 10                // token responses are a few hundred bytes
)

var (
	// ErrNotConnected means no Spotify account is signed in (or Spotify revoked the hub).
	ErrNotConnected = errors.New("spotify is not connected")
	// ErrBadState means the callback doesn't belong to the sign-in this hub started.
	ErrBadState = errors.New("unknown, used or expired spotify sign-in")
)

// KV stores the encrypted refresh token (store.Store in production); a missing key is
// store.ErrNotFound.
type KV interface {
	GetKV(ctx context.Context, key string) ([]byte, error)
	PutKV(ctx context.Context, key string, value []byte) error
	DeleteKV(ctx context.Context, key string) error
}

// Client signs in one Spotify account and hands out access tokens. Create it with New.
type Client struct {
	AuthURL, TokenURL string // Spotify's; tests point them at a fake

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
		"state": {state},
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
	c.access = ""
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
	return fmt.Sprintf("spotify token request: %d %s", e.Status, e.Code)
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
