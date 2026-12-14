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

// Client keeps one connection to Soloist alive and publishes every decoded event.
type Client struct {
	resolve func() (string, error)
	publish func(Event)
	log     *slog.Logger

	minBackoff, maxBackoff time.Duration
	unknown, invalid       atomic.Uint64
}

// New returns a client. resolve is called before every dial (see Resolver); publish is
// called from the client's goroutine for every event, in order.
func New(resolve func() (string, error), publish func(Event), log *slog.Logger) *Client {
	return &Client{
		resolve: resolve, publish: publish, log: log,
		minBackoff: 250 * time.Millisecond, maxBackoff: 30 * time.Second,
	}
}

// Unknown counts frames with an event type this hub doesn't know. Invalid counts frames
// that failed to decode or validate. Both are skipped, not fatal.
func (c *Client) Unknown() uint64 { return c.unknown.Load() }
func (c *Client) Invalid() uint64 { return c.invalid.Load() }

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

// session runs one connection. connected reports whether it got as far as auth_state.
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

	for {
		typ, data, err := conn.Read(ctx)
		if err != nil {
			return connected, fmt.Errorf("read soloist: %w", err)
		}
		if typ != websocket.MessageText {
			c.invalid.Add(1)
			continue
		}
		ev, err := Decode(data)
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
			c.log.Info("soloist upstream connected", "addr", addr)
			c.publish(Connected{})
		}
		c.publish(ev)
		// Never trust cached state across a (re)connect or login: ask for a full snapshot.
		if a, ok := ev.(AuthState); ok && a.LoggedIn {
			for _, cmd := range []command{
				{Type: "command", Command: "get_state"},
				{Type: "command", Command: "get_queue", Limit: queueLimit},
			} {
				if err := wsjson.Write(ctx, conn, cmd); err != nil {
					return true, fmt.Errorf("send %s: %w", cmd.Command, err)
				}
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
