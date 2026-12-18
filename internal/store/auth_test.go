package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestTokens(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	id, err := s.CreateToken(ctx, "phone", []byte("h1"), []string{"read", "control"}, time.Time{}, t0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateToken(ctx, "dup", []byte("h1"), []string{"read"}, time.Time{}, t0); err == nil {
		t.Fatal("duplicate hash accepted")
	}
	expID, _ := s.CreateToken(ctx, "short", []byte("h2"), []string{"read"}, t0.Add(time.Hour), t0)

	tok, err := s.ValidToken(ctx, []byte("h1"), t0.Add(time.Minute+time.Second))
	if err != nil || tok.ID != id || tok.Name != "phone" || len(tok.Scopes) != 2 || tok.LastUsedAt.IsZero() {
		t.Fatalf("ValidToken = %+v, %v", tok, err)
	}
	if _, err := s.ValidToken(ctx, []byte("nope"), t0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown hash: %v", err)
	}
	if _, err := s.ValidToken(ctx, []byte("h2"), t0.Add(time.Hour)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expired token accepted: %v", err)
	}
	if _, err := s.ValidToken(ctx, []byte("h2"), t0.Add(time.Hour-time.Millisecond)); err != nil {
		t.Fatalf("token 1 ms before expiry rejected: %v", err)
	}

	// A session opened with the token dies with it.
	if _, err := s.CreateSession(ctx, []byte("s1"), Session{TokenID: id, Name: "phone", Scopes: tok.Scopes, CSRFHash: []byte("c"), ExpiresAt: t0.Add(24 * time.Hour)}, "ua", "10.0.0.2", t0); err != nil {
		t.Fatal(err)
	}
	if err := s.RevokeToken(ctx, id, t0); err != nil {
		t.Fatal(err)
	}
	if err := s.RevokeToken(ctx, id, t0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("double revoke: %v", err)
	}
	if _, err := s.ValidToken(ctx, []byte("h1"), t0); !errors.Is(err, ErrNotFound) {
		t.Fatal("revoked token still valid")
	}
	if _, err := s.ValidSession(ctx, []byte("s1"), time.Hour, t0); !errors.Is(err, ErrNotFound) {
		t.Fatal("session survived token revocation")
	}
	list, err := s.Tokens(ctx)
	if err != nil || len(list) != 2 || list[0].ID != expID || list[1].RevokedAt.IsZero() {
		t.Fatalf("Tokens = %+v, %v", list, err)
	}
}

// The admin list and sign-in share one rule: a session ValidSession refuses is not listed.
func TestSessionListFollowsValidity(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	short, _ := s.CreateToken(ctx, "short", []byte("h"), []string{"read"}, t0.Add(time.Hour), t0)
	if _, err := s.CreateSession(ctx, []byte("s"), Session{TokenID: short, Name: "laptop", Scopes: []string{"read"}, CSRFHash: []byte("c"), ExpiresAt: t0.Add(24 * time.Hour)}, "ua", "10.0.0.2", t0); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		at   time.Time
		idle time.Duration
		want int
	}{
		// ValidSession marks a usable session as seen, so the usable case goes last.
		{t0.Add(30 * time.Minute), 10 * time.Minute, 0}, // idle too long
		{t0.Add(time.Hour), 2 * time.Hour, 0},           // its token expired
		{t0.Add(30 * time.Minute), time.Hour, 1},
	} {
		list, err := s.Sessions(ctx, c.idle, c.at)
		_, valid := s.ValidSession(ctx, []byte("s"), c.idle, c.at)
		if err != nil || len(list) != c.want || (valid == nil) != (c.want == 1) {
			t.Errorf("at %v idle %v: listed %d (want %d), ValidSession err %v", c.at.Sub(t0), c.idle, len(list), c.want, valid)
		}
	}
}

func TestSessionsAndPairing(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	if err := s.CreatePairingCode(ctx, []byte("p"), []string{"read", "control"}, t0.Add(5*time.Minute), t0); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UsePairingCode(ctx, []byte("p"), t0.Add(5*time.Minute)); !errors.Is(err, ErrNotFound) {
		t.Fatal("expired pairing code accepted")
	}
	scopes, err := s.UsePairingCode(ctx, []byte("p"), t0.Add(time.Minute))
	if err != nil || len(scopes) != 2 {
		t.Fatalf("UsePairingCode = %v, %v", scopes, err)
	}
	if _, err := s.UsePairingCode(ctx, []byte("p"), t0.Add(time.Minute)); !errors.Is(err, ErrNotFound) {
		t.Fatal("pairing code used twice")
	}

	id, err := s.CreateSession(ctx, []byte("s"), Session{Name: "paired", Scopes: scopes, CSRFHash: []byte("c"), ExpiresAt: t0.Add(7 * 24 * time.Hour)}, "", "", t0)
	if err != nil {
		t.Fatal(err)
	}
	idle := 12 * time.Hour
	if sess, err := s.ValidSession(ctx, []byte("s"), idle, t0.Add(idle-time.Millisecond)); err != nil || sess.ID != id || sess.TokenID != 0 || string(sess.CSRFHash) != "c" {
		t.Fatalf("ValidSession = %+v, %v", sess, err)
	}
	// That use refreshed last_seen_at, so the session lives another idle period…
	if _, err := s.ValidSession(ctx, []byte("s"), idle, t0.Add(2*idle-time.Second)); err != nil {
		t.Fatalf("session idle timer not refreshed: %v", err)
	}
	// …but never past its absolute expiry.
	if _, err := s.ValidSession(ctx, []byte("s"), 30*24*time.Hour, t0.Add(7*24*time.Hour)); !errors.Is(err, ErrNotFound) {
		t.Fatal("session outlived absolute expiry")
	}
	if _, err := s.ValidSession(ctx, []byte("s"), idle, t0.Add(4*idle)); !errors.Is(err, ErrNotFound) {
		t.Fatal("idle session accepted")
	}
	if err := s.DeleteSession(ctx, id); err != nil {
		t.Fatal(err)
	}

	// PruneAuth removes only what is past its absolute expiry (tokens: 30 days after).
	if _, err := s.CreateSession(ctx, []byte("s2"), Session{Name: "old", Scopes: scopes, CSRFHash: []byte("c"), ExpiresAt: t0.Add(time.Hour)}, "", "", t0); err != nil {
		t.Fatal(err)
	}
	// A token that expires (like a paired device's) and one that never does.
	for _, exp := range []time.Time{t0.Add(time.Hour), {}} {
		if _, err := s.CreateToken(ctx, "tok", []byte(exp.String()), scopes, exp, t0); err != nil {
			t.Fatal(err)
		}
	}
	rows := func() (n int) {
		if err := s.db.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM sessions) + (SELECT count(*) FROM pairing_codes) + (SELECT count(*) FROM tokens)`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	month := 30 * 24 * time.Hour
	for _, tc := range []struct {
		at   time.Duration
		want int
	}{{time.Minute, 4}, {5 * time.Minute, 3}, {time.Hour, 2}, {time.Hour + month - time.Millisecond, 2}, {time.Hour + month, 1}} {
		if err := s.PruneAuth(ctx, t0.Add(tc.at)); err != nil {
			t.Fatal(err)
		}
		if got := rows(); got != tc.want {
			t.Errorf("after PruneAuth at +%v: %d rows, want %d", tc.at, got, tc.want)
		}
	}
}

func TestAuditAppendOnly(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	now := time.Now()
	for _, e := range []AuditEntry{
		{At: now.Add(-100 * 24 * time.Hour), Actor: "old", ActorKind: "cli", Action: "token create", Result: "ok"},
		{At: now, Actor: "phone", ActorKind: "token", Action: "POST /api/v1/commands", Target: "pause", Args: map[string]any{"volume": 3}, Result: "confirmed", IP: "10.0.0.2"},
	} {
		if err := s.Audit(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	log, err := s.AuditLog(ctx, 10, false)
	if err != nil || len(log) != 2 || log[0].Target != "pause" || log[0].Args["volume"] != float64(3) {
		t.Fatalf("AuditLog = %+v, %v", log, err)
	}
	if _, err := s.db.Exec(`UPDATE audit_log SET result = 'ok'`); err == nil {
		t.Fatal("audit_log row was updated")
	}
	if _, err := s.db.Exec(`DELETE FROM audit_log`); err == nil {
		t.Fatal("recent audit_log rows were deleted")
	}
	if n, err := s.PruneAudit(ctx, now.Add(-90*24*time.Hour)); err != nil || n != 1 {
		t.Fatalf("PruneAudit = %d, %v", n, err)
	}
}

func TestAuditLogChangesOnly(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	for i, e := range []struct{ action, result string }{
		{"POST /api/v1/commands", "202"}, // a change: kept
		{"GET /api/v1/state", "200"},     // a successful read: left out
		{"GET /api/v1/state", "401"},     // a failed read: kept
		{"token create", "ok"},           // CLI: kept
		{"GET /api/v1/admin/tokens", "204"},
	} {
		if err := s.Audit(ctx, AuditEntry{At: time.UnixMilli(int64(i)), Action: e.action, Result: e.result}); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		changes bool
		want    int
	}{{false, 5}, {true, 3}} {
		log, err := s.AuditLog(ctx, 10, tc.changes)
		if err != nil || len(log) != tc.want {
			t.Errorf("AuditLog(changes=%v) = %d entries, %v; want %d", tc.changes, len(log), err, tc.want)
		}
	}
}

func TestKV(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	if _, err := s.GetKV(ctx, "k"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing key: %v", err)
	}
	for _, v := range []string{"one", "two"} { // the second write replaces the first
		if err := s.PutKV(ctx, "k", []byte(v)); err != nil {
			t.Fatal(err)
		}
	}
	if v, err := s.GetKV(ctx, "k"); err != nil || string(v) != "two" {
		t.Fatalf("GetKV = %q, %v", v, err)
	}
	if err := s.DeleteKV(ctx, "k"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetKV(ctx, "k"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("after delete: %v", err)
	}
}

func TestClientCerts(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	id, err := s.CreateClientCert(ctx, "ab12", "pixel", t0.Add(time.Hour), t0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateClientCert(ctx, "ab12", "dup", t0.Add(time.Hour), t0); err == nil {
		t.Fatal("duplicate serial accepted")
	}
	if name, err := s.ValidClientCert(ctx, "ab12", t0); err != nil || name != "pixel" {
		t.Fatalf("valid cert: %q, %v", name, err)
	}
	for _, c := range []struct {
		serial string
		at     time.Time
	}{{"ffff", t0}, {"ab12", t0.Add(time.Hour)}} { // unknown; expired
		if _, err := s.ValidClientCert(ctx, c.serial, c.at); !errors.Is(err, ErrNotFound) {
			t.Fatalf("%s at %v: %v", c.serial, c.at, err)
		}
	}
	if err := s.RevokeClientCert(ctx, id, t0); err != nil {
		t.Fatal(err)
	}
	if err := s.RevokeClientCert(ctx, id, t0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second revoke: %v", err)
	}
	if _, err := s.ValidClientCert(ctx, "ab12", t0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("revoked cert accepted: %v", err)
	}
	if list, err := s.ClientCerts(ctx); err != nil || len(list) != 1 || list[0].RevokedAt.IsZero() || list[0].Name != "pixel" {
		t.Fatalf("list = %+v, %v", list, err)
	}
}
