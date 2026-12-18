package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ErrNotFound is returned when a token, session or pairing code doesn't exist or isn't valid.
var ErrNotFound = errors.New("not found")

// Token is an API token. Zero times mean NULL.
type Token struct {
	ID                    int64
	Name                  string
	Scopes                []string
	CreatedAt, LastUsedAt time.Time
	ExpiresAt, RevokedAt  time.Time
}

func ms(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t.UnixMilli()
}

func fromMs(v sql.NullInt64) time.Time {
	if !v.Valid {
		return time.Time{}
	}
	return time.UnixMilli(v.Int64)
}

// CreateToken stores a token by its hash and returns its id.
func (s *Store) CreateToken(ctx context.Context, name string, hash []byte, scopes []string, expires, now time.Time) (int64, error) {
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO tokens (name, hash, scopes, created_at, expires_at) VALUES (?, ?, ?, ?, ?)`,
		name, hash, strings.Join(scopes, ","), now.UnixMilli(), ms(expires))
	if err != nil {
		return 0, fmt.Errorf("create token: %w", err)
	}
	return res.LastInsertId()
}

const tokCols = `id, name, scopes, created_at, last_used_at, expires_at, revoked_at`

func scanToken(sc interface{ Scan(...any) error }) (Token, error) {
	var t Token
	var scopes string
	var created int64
	var used, exp, rev sql.NullInt64
	if err := sc.Scan(&t.ID, &t.Name, &scopes, &created, &used, &exp, &rev); err != nil {
		return Token{}, err
	}
	t.Scopes = strings.Split(scopes, ",")
	t.CreatedAt, t.LastUsedAt, t.ExpiresAt, t.RevokedAt = time.UnixMilli(created), fromMs(used), fromMs(exp), fromMs(rev)
	return t, nil
}

// ValidToken returns the token with this hash if it is neither revoked nor expired at now,
// and records it as used (at most once a minute, to keep reads cheap).
func (s *Store) ValidToken(ctx context.Context, hash []byte, now time.Time) (Token, error) {
	t, err := scanToken(s.db.QueryRowContext(ctx, `SELECT `+tokCols+` FROM tokens
		WHERE hash = ? AND revoked_at IS NULL AND (expires_at IS NULL OR expires_at > ?)`, hash, now.UnixMilli()))
	if errors.Is(err, sql.ErrNoRows) {
		return Token{}, ErrNotFound
	}
	if err != nil {
		return Token{}, fmt.Errorf("look up token: %w", err)
	}
	if t.LastUsedAt.IsZero() || now.Sub(t.LastUsedAt) > time.Minute {
		if _, err := s.db.ExecContext(ctx, `UPDATE tokens SET last_used_at = ? WHERE id = ?`, now.UnixMilli(), t.ID); err != nil {
			return Token{}, fmt.Errorf("touch token: %w", err)
		}
		t.LastUsedAt = now
	}
	return t, nil
}

// Tokens lists all tokens, newest first.
func (s *Store) Tokens(ctx context.Context) ([]Token, error) {
	rs, err := s.db.QueryContext(ctx, `SELECT `+tokCols+` FROM tokens ORDER BY id DESC`)
	if err != nil {
		return nil, fmt.Errorf("list tokens: %w", err)
	}
	defer func() { _ = rs.Close() }()
	var out []Token
	for rs.Next() {
		t, err := scanToken(rs)
		if err != nil {
			return nil, fmt.Errorf("scan token: %w", err)
		}
		out = append(out, t)
	}
	return out, rs.Err()
}

// RevokeToken revokes a token and ends its sessions. It returns ErrNotFound for an unknown
// or already revoked id.
func (s *Store) RevokeToken(ctx context.Context, id int64, now time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `UPDATE tokens SET revoked_at = ? WHERE id = ? AND revoked_at IS NULL`, now.UnixMilli(), id)
	if err != nil {
		return fmt.Errorf("revoke token: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE token_id = ?`, id); err != nil {
		return fmt.Errorf("end sessions: %w", err)
	}
	return tx.Commit()
}

// CreatePairingCode stores a single-use pairing code by its hash.
func (s *Store) CreatePairingCode(ctx context.Context, hash []byte, scopes []string, expires, now time.Time) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO pairing_codes (hash, scopes, created_at, expires_at) VALUES (?, ?, ?, ?)`,
		hash, strings.Join(scopes, ","), now.UnixMilli(), expires.UnixMilli())
	if err != nil {
		return fmt.Errorf("create pairing code: %w", err)
	}
	return nil
}

// UsePairingCode consumes a pairing code atomically and returns its scopes. A used, expired
// or unknown code gives ErrNotFound, so two concurrent uses can't both succeed.
func (s *Store) UsePairingCode(ctx context.Context, hash []byte, now time.Time) ([]string, error) {
	var scopes string
	err := s.db.QueryRowContext(ctx, `UPDATE pairing_codes SET used_at = ?
		WHERE hash = ? AND used_at IS NULL AND expires_at > ? RETURNING scopes`,
		now.UnixMilli(), hash, now.UnixMilli()).Scan(&scopes)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("use pairing code: %w", err)
	}
	return strings.Split(scopes, ","), nil
}

// Session is a dashboard login, tied to the token it was opened with (pairing creates a
// hidden token, so revoking it ends the session). TokenID 0 means no token.
type Session struct {
	ID, TokenID int64
	Name        string
	Scopes      []string
	CSRFHash    []byte
	ExpiresAt   time.Time
	LastSeenAt  time.Time
}

// CreateSession stores a session by the hashes of its cookie and CSRF token.
func (s *Store) CreateSession(ctx context.Context, hash []byte, sess Session, ua, ip string, now time.Time) (int64, error) {
	var tokenID any
	if sess.TokenID != 0 {
		tokenID = sess.TokenID
	}
	res, err := s.db.ExecContext(ctx, `INSERT INTO sessions
		(hash, csrf_hash, token_id, name, scopes, created_at, last_seen_at, expires_at, ua, ip)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		hash, sess.CSRFHash, tokenID, sess.Name, strings.Join(sess.Scopes, ","), now.UnixMilli(), now.UnixMilli(),
		sess.ExpiresAt.UnixMilli(), ua, ip)
	if err != nil {
		return 0, fmt.Errorf("create session: %w", err)
	}
	return res.LastInsertId()
}

// sessionUsable is the one rule for a session that still works: within its absolute
// lifetime, seen within the idle limit, and its token (if any) neither revoked nor expired.
// Arguments: now, now − idle, now (Unix ms).
const sessionUsable = `FROM sessions s LEFT JOIN tokens t ON t.id = s.token_id
	WHERE s.expires_at > ? AND s.last_seen_at > ?
	  AND (s.token_id IS NULL OR (t.revoked_at IS NULL AND (t.expires_at IS NULL OR t.expires_at > ?)))`

// ValidSession returns the session with this cookie hash if it is within its absolute
// lifetime, was seen within idle, and its token (if any) is still valid. It records use
// at most once a minute.
func (s *Store) ValidSession(ctx context.Context, hash []byte, idle time.Duration, now time.Time) (Session, error) {
	var sess Session
	var tokenID sql.NullInt64
	var scopes string
	var exp, seen int64
	n := now.UnixMilli()
	err := s.db.QueryRowContext(ctx, `SELECT s.id, s.token_id, s.name, s.scopes, s.csrf_hash, s.expires_at, s.last_seen_at `+
		sessionUsable+` AND s.hash = ?`, n, n-idle.Milliseconds(), n, hash).Scan(&sess.ID, &tokenID, &sess.Name, &scopes, &sess.CSRFHash, &exp, &seen)
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, ErrNotFound
	}
	if err != nil {
		return Session{}, fmt.Errorf("look up session: %w", err)
	}
	sess.TokenID, sess.Scopes = tokenID.Int64, strings.Split(scopes, ",")
	sess.ExpiresAt, sess.LastSeenAt = time.UnixMilli(exp), time.UnixMilli(seen)
	if now.Sub(sess.LastSeenAt) > time.Minute {
		if _, err := s.db.ExecContext(ctx, `UPDATE sessions SET last_seen_at = ? WHERE id = ?`, n, sess.ID); err != nil {
			return Session{}, fmt.Errorf("touch session: %w", err)
		}
	}
	return sess, nil
}

// OpenSession is a session as the admin page lists it.
type OpenSession struct {
	ID, TokenID                      int64
	Name, UA, IP                     string
	CreatedAt, LastSeenAt, ExpiresAt time.Time
}

// Sessions lists the sessions ValidSession would still accept, most recently seen first.
func (s *Store) Sessions(ctx context.Context, idle time.Duration, now time.Time) ([]OpenSession, error) {
	n := now.UnixMilli()
	rs, err := s.db.QueryContext(ctx, `SELECT s.id, coalesce(s.token_id, 0), s.name, s.ua, s.ip, s.created_at, s.last_seen_at, s.expires_at `+
		sessionUsable+` ORDER BY s.last_seen_at DESC`, n, n-idle.Milliseconds(), n)
	if err != nil {
		return nil, fmt.Errorf("list sessions: %w", err)
	}
	defer func() { _ = rs.Close() }()
	var out []OpenSession
	for rs.Next() {
		var o OpenSession
		var created, seen, exp int64
		if err := rs.Scan(&o.ID, &o.TokenID, &o.Name, &o.UA, &o.IP, &created, &seen, &exp); err != nil {
			return nil, fmt.Errorf("scan session: %w", err)
		}
		o.CreatedAt, o.LastSeenAt, o.ExpiresAt = time.UnixMilli(created), time.UnixMilli(seen), time.UnixMilli(exp)
		out = append(out, o)
	}
	return out, rs.Err()
}

// DeleteSession ends a session (logout).
func (s *Store) DeleteSession(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE id = ?`, id)
	return err
}

// AuditEntry is one audit log row. Args must never contain secrets.
type AuditEntry struct {
	At                       time.Time
	Actor, ActorKind, Action string
	Target                   string
	Args                     map[string]any
	Result, IP               string
}

// Audit appends an entry to the audit log.
func (s *Store) Audit(ctx context.Context, e AuditEntry) error {
	args := []byte("{}")
	if len(e.Args) > 0 {
		var err error
		if args, err = json.Marshal(e.Args); err != nil {
			return fmt.Errorf("audit args: %w", err)
		}
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO audit_log (at, actor, actor_kind, action, target, args_json, result, ip)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, e.At.UnixMilli(), e.Actor, e.ActorKind, e.Action, e.Target, string(args), e.Result, e.IP)
	if err != nil {
		return fmt.Errorf("write audit log: %w", err)
	}
	return nil
}

// AuditLog returns the newest entries first. changesOnly leaves out successful reads (most
// of the log: every dashboard page load is audited); failed reads stay, they may be probes.
func (s *Store) AuditLog(ctx context.Context, limit int, changesOnly bool) ([]AuditEntry, error) {
	rs, err := s.db.QueryContext(ctx, `SELECT at, actor, actor_kind, action, target, args_json, result, ip
		FROM audit_log WHERE NOT (? AND action LIKE 'GET %' AND result LIKE '2%') ORDER BY id DESC LIMIT ?`, changesOnly, limit)
	if err != nil {
		return nil, fmt.Errorf("read audit log: %w", err)
	}
	defer func() { _ = rs.Close() }()
	var out []AuditEntry
	for rs.Next() {
		var e AuditEntry
		var at int64
		var args string
		if err := rs.Scan(&at, &e.Actor, &e.ActorKind, &e.Action, &e.Target, &args, &e.Result, &e.IP); err != nil {
			return nil, fmt.Errorf("scan audit entry: %w", err)
		}
		e.At = time.UnixMilli(at)
		if err := json.Unmarshal([]byte(args), &e.Args); err != nil {
			return nil, fmt.Errorf("decode audit args: %w", err)
		}
		out = append(out, e)
	}
	return out, rs.Err()
}

// AuditRetention is how long audit entries are kept; migration 0002's trigger refuses to
// delete younger ones.
const AuditRetention = 90 * 24 * time.Hour

// PruneAudit deletes audit entries older than before (retention). The database refuses to
// delete anything younger than 90 days.
func (s *Store) PruneAudit(ctx context.Context, before time.Time) (int64, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM audit_log WHERE at < ?`, before.UnixMilli())
	if err != nil {
		return 0, fmt.Errorf("prune audit log: %w", err)
	}
	return res.RowsAffected()
}

// expiredTokenRetention keeps expired tokens listed for a while, so `token list` still
// explains recent audit entries.
const expiredTokenRetention = 30 * 24 * time.Hour

// PruneAuth deletes sessions and pairing codes past their absolute expiry, and tokens
// (mostly from pairing, which expire with their session) 30 days after they expire.
// None of them can be used any more, so this only stops the tables from growing.
func (s *Store) PruneAuth(ctx context.Context, now time.Time) error {
	n := now.UnixMilli()
	if _, err := s.db.ExecContext(ctx, `DELETE FROM tokens WHERE expires_at <= ?`, now.Add(-expiredTokenRetention).UnixMilli()); err != nil {
		return fmt.Errorf("prune tokens: %w", err)
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at <= ?`, n); err != nil {
		return fmt.Errorf("prune sessions: %w", err)
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM pairing_codes WHERE expires_at <= ?`, n); err != nil {
		return fmt.Errorf("prune pairing codes: %w", err)
	}
	return nil
}

// GetKV returns the value stored under key, or ErrNotFound.
func (s *Store) GetKV(ctx context.Context, key string) ([]byte, error) {
	var v []byte
	err := s.db.QueryRowContext(ctx, `SELECT value FROM kv WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", key, err)
	}
	return v, nil
}

// PutKV stores value under key, replacing any older value.
func (s *Store) PutKV(ctx context.Context, key string, value []byte) error {
	if _, err := s.db.ExecContext(ctx, `INSERT INTO kv (key, value) VALUES (?, ?)
		ON CONFLICT (key) DO UPDATE SET value = excluded.value`, key, value); err != nil {
		return fmt.Errorf("write %s: %w", key, err)
	}
	return nil
}

// DeleteKV removes key; a missing key is not an error.
func (s *Store) DeleteKV(ctx context.Context, key string) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM kv WHERE key = ?`, key); err != nil {
		return fmt.Errorf("delete %s: %w", key, err)
	}
	return nil
}

// ClientCert is a client certificate issued by `cert issue` (docs/security.md "mTLS").
type ClientCert struct {
	ID                   int64
	Serial, Name         string
	CreatedAt, ExpiresAt time.Time
	RevokedAt            time.Time
}

// CreateClientCert records an issued certificate.
func (s *Store) CreateClientCert(ctx context.Context, serial, name string, expires, now time.Time) (int64, error) {
	res, err := s.db.ExecContext(ctx, `INSERT INTO client_certs (serial, name, created_at, expires_at) VALUES (?, ?, ?, ?)`,
		serial, name, now.UnixMilli(), expires.UnixMilli())
	if err != nil {
		return 0, fmt.Errorf("create client cert: %w", err)
	}
	return res.LastInsertId()
}

// ValidClientCert returns the name of the certificate with this serial if it was issued
// here, isn't revoked and hasn't expired at now; else ErrNotFound.
func (s *Store) ValidClientCert(ctx context.Context, serial string, now time.Time) (string, error) {
	var name string
	err := s.db.QueryRowContext(ctx, `SELECT name FROM client_certs WHERE serial = ? AND revoked_at IS NULL AND expires_at > ?`,
		serial, now.UnixMilli()).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("client cert: %w", err)
	}
	return name, nil
}

// ClientCerts lists every issued certificate, newest first.
func (s *Store) ClientCerts(ctx context.Context) ([]ClientCert, error) {
	rs, err := s.db.QueryContext(ctx, `SELECT id, serial, name, created_at, expires_at, revoked_at FROM client_certs ORDER BY id DESC`)
	if err != nil {
		return nil, fmt.Errorf("list client certs: %w", err)
	}
	defer func() { _ = rs.Close() }()
	var out []ClientCert
	for rs.Next() {
		var c ClientCert
		var created, expires int64
		var revoked sql.NullInt64
		if err := rs.Scan(&c.ID, &c.Serial, &c.Name, &created, &expires, &revoked); err != nil {
			return nil, fmt.Errorf("scan client cert: %w", err)
		}
		c.CreatedAt, c.ExpiresAt, c.RevokedAt = time.UnixMilli(created), time.UnixMilli(expires), fromMs(revoked)
		out = append(out, c)
	}
	return out, rs.Err()
}

// RevokeClientCert revokes a certificate; ErrNotFound for an unknown or already revoked id.
func (s *Store) RevokeClientCert(ctx context.Context, id int64, now time.Time) error {
	res, err := s.db.ExecContext(ctx, `UPDATE client_certs SET revoked_at = ? WHERE id = ? AND revoked_at IS NULL`, now.UnixMilli(), id)
	if err != nil {
		return fmt.Errorf("revoke client cert: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
