// Package fakesoloist is a fake Soloist WebSocket server for tests. It speaks just enough
// of the protocol: auth_state (+ playback_state when logged in) on connect, replies to
// get_state/get_queue, acknowledges control commands with command_result (or an error event
// for add_to_queue with a non-track URI, like Soloist), and lets tests push frames or drop
// connections.
package fakesoloist

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/coder/websocket"
)

// Server is a running fake. Addr is its loopback host:port.
type Server struct {
	Addr string
	// Received gets every frame clients send (buffered; extra frames are dropped).
	Received chan []byte
	// Silent makes the fake ignore control commands (no command_result, no error).
	Silent atomic.Bool

	auth, state, queue []byte
	srv                *httptest.Server
	accepted           atomic.Int32

	mu    sync.Mutex
	conns map[*websocket.Conn]struct{}
}

// New starts a fake that greets clients with auth and answers get_state with state and
// get_queue with queue (raw frames, e.g. fixture lines).
func New(auth, state, queue []byte) *Server {
	s := &Server{
		Received: make(chan []byte, 256),
		auth:     auth, state: state, queue: queue,
		conns: map[*websocket.Conn]struct{}{},
	}
	s.srv = httptest.NewServer(http.HandlerFunc(s.handle))
	s.Addr = strings.TrimPrefix(s.srv.URL, "http://")
	return s
}

// Accepted is the number of WebSocket connections accepted so far.
func (s *Server) Accepted() int { return int(s.accepted.Load()) }

// Broadcast sends frame as a text message to every connected client.
func (s *Server) Broadcast(frame []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for c := range s.conns {
		_ = c.Write(context.Background(), websocket.MessageText, frame)
	}
}

// DropAll closes every client connection without a close handshake, like a crash.
func (s *Server) DropAll() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for c := range s.conns {
		_ = c.CloseNow()
	}
}

// Close drops all clients and stops the server.
func (s *Server) Close() {
	s.DropAll()
	s.srv.Close()
}

func (s *Server) handle(w http.ResponseWriter, r *http.Request) {
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer c.CloseNow()
	s.accepted.Add(1)
	s.mu.Lock()
	s.conns[c] = struct{}{}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.conns, c)
		s.mu.Unlock()
	}()

	ctx := r.Context()
	_ = c.Write(ctx, websocket.MessageText, s.auth)
	var a struct {
		LoggedIn bool `json:"logged_in"`
	}
	if json.Unmarshal(s.auth, &a) == nil && a.LoggedIn && s.state != nil {
		_ = c.Write(ctx, websocket.MessageText, s.state)
	}
	for {
		_, data, err := c.Read(ctx)
		if err != nil {
			return
		}
		select {
		case s.Received <- data:
		default:
		}
		var cmd struct {
			Command string `json:"command"`
			URI     string `json:"uri"`
		}
		_ = json.Unmarshal(data, &cmd)
		var reply any
		switch {
		case strings.HasPrefix(cmd.Command, "get_") || s.Silent.Load():
		case cmd.Command == "add_to_queue" && !strings.HasPrefix(cmd.URI, "spotify:track:"):
			reply = map[string]string{"type": "error", "message": "add_to_queue: only track URIs are supported"}
		default:
			reply = map[string]any{"type": "command_result", "command": cmd.Command}
		}
		if reply != nil {
			b, _ := json.Marshal(reply)
			_ = c.Write(ctx, websocket.MessageText, b)
		}
		switch {
		case cmd.Command == "get_state" && s.state != nil:
			_ = c.Write(ctx, websocket.MessageText, s.state)
		case cmd.Command == "get_queue" && s.queue != nil:
			_ = c.Write(ctx, websocket.MessageText, s.queue)
		}
	}
}
