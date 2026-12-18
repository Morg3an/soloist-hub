// Package upstream is the hub's single connection to Soloist's loopback WebSocket.
package upstream

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"net"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

const (
	readLimit   = 1 << 20 // bytes per frame; Soloist documents none, its snapshots are a few KiB
	queueLimit  = 80      // get_queue limit used for resync
	dialTimeout = 5 * time.Second
)

// Client keeps one connection to Soloist alive, publishes every decoded event and sends
// control commands one at a time.
type Client struct {
	resolve func() (string, error)
	publish func(Event)
	log     *slog.Logger
	cmds    chan outbound
	up      atomic.Bool

	minBackoff, maxBackoff time.Duration
	ackTimeout             time.Duration
	unknown, invalid       atomic.Uint64
	connects, events       atomic.Uint64
}

// Command is a control command. Only the fields its Name uses are sent; the frame is always
// built here from these typed fields, never passed through from a client (AGENTS.md rule 1).
type Command struct {
	Name       string
	URI        string
	PositionMs *int64
	Volume     *int
	Enabled    *bool
}

// Soloist's control commands (WebSocket API reference). The hub's own allowlist with scopes
// and argument checks is internal/api/commands.go; this is the last line of defence.
var controlCommands = map[string]bool{
	"play": true, "pause": true, "skip_next": true, "skip_prev": true, "seek": true,
	"set_volume": true, "set_shuffle": true, "set_repeat_context": true, "set_repeat_track": true,
	"add_to_queue": true, "activate": true, "deactivate": true,
}

var (
	// ErrNotConnected means there is no live connection to Soloist.
	ErrNotConnected = errors.New("soloist is not connected")
	// ErrNoAck means Soloist didn't answer with command_result or error in time.
	ErrNoAck = errors.New("soloist did not acknowledge the command")
)

// SoloistError is Soloist rejecting a command (its "error" event).
type SoloistError struct{ Message string }

func (e *SoloistError) Error() string { return "soloist: " + e.Message }

type outbound struct {
	frame command
	done  chan error // buffered: the session never blocks on it
}

type frame struct {
	typ  websocket.MessageType
	data []byte
	err  error
}

// Send dispatches cmd and waits for Soloist's command_result, which means dispatched, not
// applied: confirm the effect through state events.
func (c *Client) Send(ctx context.Context, cmd Command) error {
	if !controlCommands[cmd.Name] {
		return fmt.Errorf("upstream: %q is not a soloist control command", cmd.Name)
	}
	if !c.up.Load() {
		return ErrNotConnected
	}
	o := outbound{
		frame: command{Type: "command", Command: cmd.Name, URI: cmd.URI, PositionMs: cmd.PositionMs, Volume: cmd.Volume, Enabled: cmd.Enabled},
		done:  make(chan error, 1),
	}
	select {
	case c.cmds <- o:
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case err := <-o.done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// New returns a client. resolve is called before every dial (see Resolver); publish is
// called from the client's goroutine for every event, in order.
func New(resolve func() (string, error), publish func(Event), log *slog.Logger) *Client {
	return &Client{
		resolve: resolve, publish: publish, log: log, cmds: make(chan outbound),
		minBackoff: 250 * time.Millisecond, maxBackoff: 30 * time.Second, ackTimeout: 3 * time.Second,
	}
}

// Stats are the client's counters since the hub started. Unknown frames (an event type this
// hub doesn't know) and invalid ones (failed to decode or validate) are skipped, not fatal.
type Stats struct {
	Connects uint64 `json:"connects"` // sessions that got as far as auth_state
	Events   uint64 `json:"events"`   // events decoded and published
	Unknown  uint64 `json:"unknown"`
	Invalid  uint64 `json:"invalid"`
}

func (c *Client) Stats() Stats {
	return Stats{c.connects.Load(), c.events.Load(), c.unknown.Load(), c.invalid.Load()}
}

// Run connects and reconnects until ctx is done, then returns ctx.Err().
func (c *Client) Run(ctx context.Context) error {
	for attempt := 0; ; attempt++ {
		connected, err := c.session(ctx)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if connected {
			attempt = 0
			c.publish(Disconnected{Err: err})
		}
		d := backoff(attempt, c.minBackoff, c.maxBackoff)
		c.log.Warn("soloist upstream down", "err", err, "retry_in", d)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(d):
		}
	}
}

// backoff is exponential from min, capped at max, with "equal jitter" (half fixed, half random).
func backoff(attempt int, minD, maxD time.Duration) time.Duration {
	d := maxD
	if attempt < 30 && minD<<attempt < maxD {
		d = minD << attempt
	}
	j, _ := rand.Int(rand.Reader, big.NewInt(int64(d/2)+1)) // crypto/rand never fails (Go ≥ 1.24)
	return d/2 + time.Duration(j.Int64())
}

// session runs one connection: a reader goroutine feeds frames to this loop, which is the
// connection's only writer. connected reports whether it got as far as auth_state.
func (c *Client) session(ctx context.Context) (connected bool, err error) {
	addr, err := c.resolve()
	if err != nil {
		return false, err
	}
	dctx, cancel := context.WithTimeout(ctx, dialTimeout)
	conn, _, err := websocket.Dial(dctx, "ws://"+addr, nil)
	cancel()
	if err != nil {
		return false, fmt.Errorf("dial soloist: %w", err)
	}
	defer conn.CloseNow()
	conn.SetReadLimit(readLimit)

	sctx, stop := context.WithCancel(ctx)
	defer stop()
	frames := make(chan frame)
	go func() {
		for {
			typ, data, err := conn.Read(sctx)
			select {
			case frames <- frame{typ, data, err}:
			case <-sctx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()

	var pending *outbound // the one command awaiting command_result/error
	var ackTimer <-chan time.Time
	// stale: pending timed out and its caller already has ErrNoAck. It keeps the slot for one
	// more timeout, so a late reply settles nothing instead of the next command.
	stale := false
	queueAsked := false // a get_queue reply is due, so the next queue_changed is that reply
	settle := func(err error) {
		if !stale {
			pending.done <- err
		}
		pending, ackTimer, stale = nil, nil, false
	}
	defer func() {
		c.up.Store(false)
		if pending != nil {
			settle(ErrNotConnected)
		}
	}()

	for {
		var cmds chan outbound // nil (never ready) until connected and idle
		if connected && pending == nil {
			cmds = c.cmds
		}
		select {
		case <-ctx.Done():
			return connected, ctx.Err()
		case o := <-cmds:
			if err := wsjson.Write(ctx, conn, o.frame); err != nil {
				o.done <- ErrNotConnected
				return true, fmt.Errorf("send %s: %w", o.frame.Command, err)
			}
			pending, ackTimer = &o, time.After(c.ackTimeout)
		case <-ackTimer:
			if stale {
				settle(nil)
				break
			}
			pending.done <- ErrNoAck
			stale, ackTimer = true, time.After(c.ackTimeout)
		case f := <-frames:
			if f.err != nil {
				return connected, fmt.Errorf("read soloist: %w", f.err)
			}
			if f.typ != websocket.MessageText {
				c.invalid.Add(1)
				continue
			}
			ev, err := Decode(f.data)
			switch {
			case errors.Is(err, ErrUnknownEvent):
				c.unknown.Add(1)
				c.log.Debug("unknown soloist event", "err", err)
				continue
			case err != nil:
				c.invalid.Add(1)
				c.log.Warn("invalid soloist event", "err", err)
				continue
			}
			if !connected {
				if _, ok := ev.(AuthState); !ok {
					return false, fmt.Errorf("soloist protocol: first event %T, want auth_state", ev)
				}
				connected = true
				c.connects.Add(1)
				c.up.Store(true)
				c.log.Info("soloist upstream connected", "addr", addr)
				c.publish(Connected{})
			}
			switch e := ev.(type) {
			case CommandResult:
				if pending != nil && e.Command == pending.frame.Command {
					settle(nil)
				}
			case ErrorEvent: // sent only to us; with one command in flight it is that command's
				if pending != nil {
					settle(&SoloistError{Message: e.Message})
				}
			}
			c.events.Add(1)
			c.publish(ev)
			var ask []command
			switch e := ev.(type) {
			case AuthState: // never trust cached state across a (re)connect or login
				if e.LoggedIn {
					ask = []command{{Type: "command", Command: "get_state"}, {Type: "command", Command: "get_queue", Limit: queueLimit}}
				}
			case QueueChanged: // Soloist's own broadcast holds ≤ 10 entries: fetch the long list
				if queueAsked {
					queueAsked = false
				} else {
					ask = []command{{Type: "command", Command: "get_queue", Limit: queueLimit}}
				}
			}
			for _, cmd := range ask {
				if err := wsjson.Write(ctx, conn, cmd); err != nil {
					return true, fmt.Errorf("send %s: %w", cmd.Command, err)
				}
				queueAsked = queueAsked || cmd.Command == "get_queue"
			}
		}
	}
}

// Resolver returns the function the client calls before each dial. A non-empty addr is
// used as-is; otherwise ws.addr/ws.port are re-read from Soloist's dataDir on every call
// (they change when Soloist runs with port 0 and vanish while it is down).
// Only loopback IP literals are accepted (AGENTS.md hard rule 1).
func Resolver(addr, dataDir string) (func() (string, error), error) {
	if addr != "" {
		a, err := checkLoopback(addr)
		if err != nil {
			return nil, err
		}
		return func() (string, error) { return a, nil }, nil
	}
	return func() (string, error) {
		root, err := os.OpenRoot(dataDir)
		if err != nil {
			return "", fmt.Errorf("discover soloist ws: %w", err)
		}
		defer root.Close()
		host, err := root.ReadFile("ws.addr")
		if err != nil {
			return "", fmt.Errorf("discover soloist ws (is it running with --ws?): %w", err)
		}
		port, err := root.ReadFile("ws.port")
		if err != nil {
			return "", fmt.Errorf("discover soloist ws (is it running with --ws?): %w", err)
		}
		return checkLoopback(net.JoinHostPort(strings.TrimSpace(string(host)), strings.TrimSpace(string(port))))
	}, nil
}

func checkLoopback(hostport string) (string, error) {
	host, port, err := net.SplitHostPort(hostport)
	if err != nil {
		return "", fmt.Errorf("soloist ws address %q: %w", hostport, err)
	}
	ip, err := netip.ParseAddr(host)
	if err != nil || !ip.IsLoopback() {
		return "", fmt.Errorf("soloist ws address %q: must be a loopback IP (127.0.0.1 or ::1)", hostport)
	}
	if p, err := strconv.Atoi(port); err != nil || p < 1 || p > 65535 {
		return "", fmt.Errorf("soloist ws address %q: invalid port", hostport)
	}
	return net.JoinHostPort(ip.String(), port), nil
}
