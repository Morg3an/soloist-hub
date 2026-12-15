package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"soloist-hub/internal/bus"
	"soloist-hub/internal/upstream"
)

// eventName is the SSE event name for a state event; "" for events clients don't get
// (command_result and error belong to the hub's own commands).
func eventName(ev upstream.Event) string {
	switch ev.(type) {
	case upstream.AuthState:
		return "auth_state"
	case upstream.PlaybackState:
		return "playback_state"
	case upstream.TrackChanged:
		return "track_changed"
	case upstream.PlaybackChanged:
		return "playback_changed"
	case upstream.VolumeChanged:
		return "volume_changed"
	case upstream.DeviceChanged:
		return "device_changed"
	case upstream.ContextChanged:
		return "context_changed"
	case upstream.OptionsChanged:
		return "options_changed"
	case upstream.PositionSync:
		return "position_sync"
	case upstream.QueueChanged:
		return "queue_changed"
	case upstream.Connected:
		return "connected"
	case upstream.Disconnected:
		return "disconnected"
	}
	return ""
}

// events streams "snapshot" first, then every state event. A client that falls behind is
// dropped and reconnects (EventSource does so on its own), getting a fresh snapshot.
// Credentials are re-checked at every keepalive, so a revoked token's streams end.
func (s *Server) events(q *req) {
	s.sseMu.Lock()
	if s.sse[q.id.key] >= maxSSE {
		s.sseMu.Unlock()
		q.fail(http.StatusTooManyRequests, "too many open event streams")
		return
	}
	s.sse[q.id.key]++
	s.sseMu.Unlock()
	defer func() {
		s.sseMu.Lock()
		if s.sse[q.id.key]--; s.sse[q.id.key] == 0 {
			delete(s.sse, q.id.key)
		}
		s.sseMu.Unlock()
	}()

	sub := s.bus.Subscribe(256, bus.Drop)
	defer s.bus.Unsubscribe(sub)
	rc := http.NewResponseController(q.w)
	q.w.Header().Set("Content-Type", "text/event-stream")
	q.status = http.StatusOK
	q.w.WriteHeader(http.StatusOK)
	send := func(name string, v any) bool {
		data, err := json.Marshal(v)
		if err != nil {
			return false
		}
		_ = rc.SetWriteDeadline(time.Now().Add(s.sseWrite))
		if _, err := fmt.Fprintf(q.w, "event: %s\ndata: %s\n\n", name, data); err != nil {
			return false
		}
		if rc.Flush() != nil {
			return false
		}
		// Clear it: over HTTP/2 a passed deadline resets the stream even while it is idle.
		_ = rc.SetWriteDeadline(time.Time{})
		return true
	}
	if !send("snapshot", s.state.Snapshot()) {
		return
	}
	tick := time.NewTicker(s.keepalive)
	defer tick.Stop()
	ctx := q.r.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if !s.stillValid(ctx, q.id) || !send("ping", struct{}{}) {
				return
			}
		case ev, ok := <-sub.C:
			if !ok {
				return
			}
			var data any = ev
			name := eventName(ev)
			if name == "disconnected" {
				data = struct{}{} // the error text is for the hub's log, not clients
			}
			if name != "" && !send(name, data) {
				return
			}
		}
	}
}
