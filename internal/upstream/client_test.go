package upstream

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"soloist-hub/internal/upstream/fakesoloist"
)

const (
	authIn  = `{"type":"auth_state","logged_in":true,"is_active":true,"device_name":"Test Speaker"}`
	authOut = `{"type":"auth_state","logged_in":false,"is_active":false,"device_name":"Test Speaker"}`
	stateF  = `{"type":"playback_state","status":"playing","volume":40,"position":{"position_ms":1,"timestamp_ms":1,"speed":1}}`
	queueF  = `{"type":"queue_changed","upcoming":[{"uid":"u","source":"queue","item":{"uri":"spotify:track:x","entity_type":"track"}}]}`
)

func TestCheckLoopback(t *testing.T) {
	ok := map[string]string{"127.0.0.1:9090": "127.0.0.1:9090", "[::1]:9090": "[::1]:9090", "127.0.0.2:1": "127.0.0.2:1", "127.0.0.1:65535": "127.0.0.1:65535"}
	for in, want := range ok {
		if got, err := checkLoopback(in); err != nil || got != want {
			t.Errorf("checkLoopback(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"0.0.0.0:9090", "192.168.1.5:9090", "localhost:9090", "[::]:9090", "127.0.0.1", "127.0.0.1:0", "127.0.0.1:65536", "127.0.0.1:x", ""} {
		if _, err := checkLoopback(in); err == nil {
			t.Errorf("checkLoopback(%q) accepted", in)
		}
	}
}

func TestResolver(t *testing.T) {
	if _, err := Resolver("0.0.0.0:9090", ""); err == nil {
		t.Fatal("non-loopback static address accepted")
	}
	r, err := Resolver("127.0.0.1:9090", "")
	if err != nil {
		t.Fatal(err)
	}
	if a, _ := r(); a != "127.0.0.1:9090" {
		t.Fatalf("got %q", a)
	}

	dir := t.TempDir()
	r, _ = Resolver("", dir)
	if _, err := r(); err == nil {
		t.Fatal("expected error while ws.addr is missing")
	}
	write := func(name, v string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(v), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("ws.addr", "127.0.0.1\n")
	if _, err := r(); err == nil {
		t.Fatal("expected error while ws.port is missing")
	}
	write("ws.port", "46877\n")
	if a, err := r(); err != nil || a != "127.0.0.1:46877" {
		t.Fatalf("got %q, %v", a, err)
	}
	write("ws.addr", "0.0.0.0")
	if _, err := r(); err == nil {
		t.Fatal("non-loopback ws.addr accepted")
	}
}

func TestBackoff(t *testing.T) {
	lo, hi := 250*time.Millisecond, 30*time.Second
	for attempt := range 100 {
		base := min(hi, lo<<min(attempt, 20))
		for range 20 {
			if d := backoff(attempt, lo, hi); d < base/2 || d > base {
				t.Fatalf("attempt %d: %v not in [%v, %v]", attempt, d, base/2, base)
			}
		}
	}
}

type harness struct {
	t      *testing.T
	events chan Event
	client *Client
}

func start(t *testing.T, resolve func() (string, error)) *harness {
	t.Helper()
	h := &harness{t: t, events: make(chan Event, 4096)}
	h.client = New(resolve, func(e Event) { h.events <- e }, slog.New(slog.DiscardHandler))
	h.client.minBackoff, h.client.maxBackoff = time.Millisecond, 20*time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- h.client.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != context.Canceled {
			t.Errorf("Run returned %v, want context.Canceled", err)
		}
	})
	return h
}

func static(addr string) func() (string, error) {
	return func() (string, error) { return addr, nil }
}

// next returns the next event of type T, skipping others.
func next[T Event](h *harness) T {
	h.t.Helper()
	timeout := time.After(5 * time.Second)
	for {
		select {
		case ev := <-h.events:
			if v, ok := ev.(T); ok {
				return v
			}
		case <-timeout:
			var zero T
			h.t.Fatalf("timed out waiting for %T", zero)
			return zero
		}
	}
}

// expectCommand waits until the fake receives a command named name and returns its frame.
func expectCommand(t *testing.T, s *fakesoloist.Server, name string) map[string]any {
	t.Helper()
	timeout := time.After(5 * time.Second)
	for {
		select {
		case data := <-s.Received:
			var m map[string]any
			if err := json.Unmarshal(data, &m); err != nil {
				t.Fatal(err)
			}
			if m["type"] != "command" {
				t.Fatalf("frame without type command: %s", data)
			}
			if m["command"] == name {
				return m
			}
		case <-timeout:
			t.Fatalf("timed out waiting for command %s", name)
			return nil
		}
	}
}

func TestConnectAndResync(t *testing.T) {
	s := fakesoloist.New([]byte(authIn), []byte(stateF), []byte(queueF))
	defer s.Close()
	h := start(t, static(s.Addr))

	next[Connected](h)
	if a := next[AuthState](h); !a.LoggedIn || a.DeviceName != "Test Speaker" {
		t.Fatalf("auth %+v", a)
	}
	next[PlaybackState](h)
	expectCommand(t, s, "get_state")
	if q := expectCommand(t, s, "get_queue"); q["limit"] != float64(queueLimit) {
		t.Fatalf("get_queue limit = %v, want %d", q["limit"], queueLimit)
	}
	if q := next[QueueChanged](h); len(q.Upcoming) != 1 {
		t.Fatalf("queue %+v", q)
	}
}

// Exit criterion M1: Soloist killed/restarted 10× → hub recovers and resyncs every time.
func TestRecoversFromTenRestarts(t *testing.T) {
	s := fakesoloist.New([]byte(authIn), []byte(stateF), []byte(queueF))
	defer s.Close()
	h := start(t, static(s.Addr))
	next[Connected](h)
	expectCommand(t, s, "get_state")

	for i := range 10 {
		s.DropAll()
		if d := next[Disconnected](h); d.Err == nil {
			t.Fatalf("restart %d: Disconnected without error", i)
		}
		next[Connected](h)
		next[PlaybackState](h)
		expectCommand(t, s, "get_state")
		expectCommand(t, s, "get_queue")
	}
	if s.Accepted() != 11 {
		t.Fatalf("accepted %d connections, want 11", s.Accepted())
	}
}

// Soloist run with port 0 comes back on a new port; ws.addr/ws.port vanish while it's down.
func TestRediscoversNewPortAfterRestart(t *testing.T) {
	dir := t.TempDir()
	publish := func(addr string) {
		host, port, _ := strings.Cut(addr, ":")
		_ = os.WriteFile(filepath.Join(dir, "ws.addr"), []byte(host), 0o600)
		_ = os.WriteFile(filepath.Join(dir, "ws.port"), []byte(port), 0o600)
	}
	s1 := fakesoloist.New([]byte(authIn), []byte(stateF), nil)
	publish(s1.Addr)
	r, _ := Resolver("", dir)
	h := start(t, r)
	next[Connected](h)

	s1.Close()
	_ = os.Remove(filepath.Join(dir, "ws.addr"))
	_ = os.Remove(filepath.Join(dir, "ws.port"))
	next[Disconnected](h)
	time.Sleep(50 * time.Millisecond) // a few failed discovery attempts

	s2 := fakesoloist.New([]byte(authIn), []byte(stateF), nil)
	defer s2.Close()
	publish(s2.Addr)
	next[Connected](h)
	expectCommand(t, s2, "get_state")
}

// queue_changed broadcasts hold ≤ 10 entries, so each one is followed by get_queue; the
// reply (also queue_changed) must not ask again.
func TestRefetchesQueueAfterBroadcast(t *testing.T) {
	s := fakesoloist.New([]byte(authIn), []byte(stateF), []byte(queueF))
	defer s.Close()
	h := start(t, static(s.Addr))
	next[Connected](h)
	expectCommand(t, s, "get_queue")
	next[QueueChanged](h) // reply to the resync

	s.Broadcast([]byte(`{"type":"queue_changed","previous":[],"upcoming":[]}`))
	if q := next[QueueChanged](h); len(q.Upcoming) != 0 {
		t.Fatalf("want the broadcast first, got %+v", q)
	}
	if q := expectCommand(t, s, "get_queue"); q["limit"] != float64(queueLimit) {
		t.Fatalf("get_queue limit = %v", q["limit"])
	}
	if q := next[QueueChanged](h); len(q.Upcoming) != 1 {
		t.Fatalf("want the long list, got %+v", q)
	}
	select {
	case f := <-s.Received:
		t.Fatalf("asked again after the reply: %s", f)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestResyncOnLaterLogin(t *testing.T) {
	s := fakesoloist.New([]byte(authOut), []byte(stateF), nil)
	defer s.Close()
	h := start(t, static(s.Addr))
	next[Connected](h)
	if a := next[AuthState](h); a.LoggedIn {
		t.Fatal("want logged out")
	}
	select {
	case f := <-s.Received:
		t.Fatalf("sent %s while logged out", f)
	case <-time.After(50 * time.Millisecond):
	}
	s.Broadcast([]byte(authIn))
	expectCommand(t, s, "get_state")
	next[PlaybackState](h)
}

func TestSkipsBadFramesAndStaysConnected(t *testing.T) {
	s := fakesoloist.New([]byte(authIn), nil, nil)
	defer s.Close()
	h := start(t, static(s.Addr))
	next[Connected](h)
	next[AuthState](h)

	s.Broadcast([]byte(`{"type":"future_event"}`))
	s.Broadcast([]byte(`{"type":"volume_changed","volume":500}`))
	s.Broadcast([]byte(`not json`))
	s.Broadcast([]byte(`{"type":"volume_changed","volume":7}`))
	if v := next[VolumeChanged](h); v.Volume != 7 {
		t.Fatalf("volume %d", v.Volume)
	}
	if st := h.client.Stats(); st != (Stats{Connects: 1, Events: 2, Unknown: 1, Invalid: 2}) {
		t.Fatalf("stats %+v, want 1 connect, 2 events (auth_state, volume 7), 1 unknown, 2 invalid", st)
	}
	if s.Accepted() != 1 {
		t.Fatalf("reconnected on a bad frame")
	}
}

func TestOversizedFrameReconnects(t *testing.T) {
	s := fakesoloist.New([]byte(authIn), nil, nil)
	defer s.Close()
	h := start(t, static(s.Addr))
	next[Connected](h)
	big := `{"type":"error","message":"` + strings.Repeat("x", readLimit) + `"}`
	s.Broadcast([]byte(big))
	next[Disconnected](h)
	next[Connected](h)
}

func TestFirstEventMustBeAuthState(t *testing.T) {
	s := fakesoloist.New([]byte(stateF), nil, nil)
	defer s.Close()
	h := start(t, static(s.Addr))
	deadline := time.Now().Add(5 * time.Second)
	for s.Accepted() < 3 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if s.Accepted() < 3 {
		t.Fatal("client did not keep retrying")
	}
	select {
	case ev := <-h.events:
		t.Fatalf("published %T before a valid auth_state", ev)
	default:
	}
}

func ptr[T any](v T) *T { return &v }

func TestSend(t *testing.T) {
	s := fakesoloist.New([]byte(authIn), []byte(stateF), nil)
	defer s.Close()
	h := start(t, static(s.Addr))
	ctx := context.Background()

	if err := h.client.Send(ctx, Command{Name: "pause"}); err != ErrNotConnected && err != nil {
		t.Fatalf("Send before connect = %v", err)
	}
	next[Connected](h)
	for _, bad := range []string{"get_state", "login", "set_repeat", ""} {
		if err := h.client.Send(ctx, Command{Name: bad}); err == nil || strings.Contains(err.Error(), "connected") {
			t.Errorf("Send(%q) = %v, want rejected", bad, err)
		}
	}

	if err := h.client.Send(ctx, Command{Name: "set_volume", Volume: ptr(0)}); err != nil {
		t.Fatalf("set_volume: %v", err)
	}
	f := expectCommand(t, s, "set_volume")
	if f["volume"] != float64(0) || len(f) != 3 {
		t.Fatalf("frame %v: want exactly type, command, volume 0", f)
	}
	if err := h.client.Send(ctx, Command{Name: "set_shuffle", Enabled: ptr(false)}); err != nil {
		t.Fatal(err)
	}
	if f := expectCommand(t, s, "set_shuffle"); f["enabled"] != false {
		t.Fatalf("frame %v: enabled=false missing", f)
	}

	var se *SoloistError
	if err := h.client.Send(ctx, Command{Name: "add_to_queue", URI: "spotify:album:x"}); !errors.As(err, &se) {
		t.Fatalf("add_to_queue album = %v, want SoloistError", err)
	}

	h.client.ackTimeout = 50 * time.Millisecond // read by the session loop only after this send
	s.Silent.Store(true)
	if err := h.client.Send(ctx, Command{Name: "play"}); err != ErrNoAck {
		t.Fatalf("silent soloist: %v, want ErrNoAck", err)
	}

	// Concurrent senders are serialised: every one gets its own answer.
	s.Silent.Store(false)
	errs := make(chan error, 10)
	for range 10 {
		go func() { errs <- h.client.Send(ctx, Command{Name: "skip_next"}) }()
	}
	for range 10 {
		if err := <-errs; err != nil {
			t.Fatalf("concurrent send: %v", err)
		}
	}

	s.DropAll()
	next[Disconnected](h)
	if err := h.client.Send(ctx, Command{Name: "pause"}); err != ErrNotConnected {
		t.Fatalf("after disconnect: %v", err)
	}
}

// A reply that arrives after its command timed out must not settle the next command.
func TestLateReplyIsNotTheNextCommands(t *testing.T) {
	s := fakesoloist.New([]byte(authIn), []byte(stateF), nil)
	defer s.Close()
	h := start(t, static(s.Addr))
	ctx := context.Background()
	next[Connected](h)

	h.client.ackTimeout = 200 * time.Millisecond // read by the session loop only after the next send
	s.Silent.Store(true)
	if err := h.client.Send(ctx, Command{Name: "set_volume", Volume: ptr(50)}); err != ErrNoAck {
		t.Fatalf("silent soloist: %v, want ErrNoAck", err)
	}
	expectCommand(t, s, "set_volume")
	res := make(chan error, 1)
	go func() { res <- h.client.Send(ctx, Command{Name: "skip_next"}) }()
	// skip_next must wait while set_volume's reply may still come.
	select {
	case data := <-s.Received:
		t.Fatalf("sent while the timed-out command's reply was still due: %s", data)
	case <-time.After(50 * time.Millisecond):
	}
	s.Silent.Store(false)
	s.Broadcast([]byte(`{"type":"error","message":"volume: late"}`)) // set_volume's late answer
	if err := <-res; err != nil {
		t.Fatalf("skip_next got %v, want its own (successful) reply", err)
	}
	expectCommand(t, s, "skip_next")
}
