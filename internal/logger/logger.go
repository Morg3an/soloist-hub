// Package logger turns Soloist's event stream into listening sessions ("plays").
// Rules: docs/architecture.md §3.4.
package logger

import (
	"context"
	"log/slog"
	"time"

	"soloist-hub/internal/clock"
	"soloist-hub/internal/store"
	"soloist-hub/internal/upstream"
)

const (
	playThreshold  = 30_000 // ms listened that always counts as a play (else ≥ 50 % of duration)
	seekTolerance  = 2_000  // ms between expected and reported position before it's a seek
	fromStartLimit = 5_000  // a session that began past this position was joined mid-track
	minListened    = 1_000  // below this a non-skip session is a phantom and dropped
)

type endReason int

const (
	endChanged endReason = iota // another track started
	endStopped                  // idle / logout / shutdown
	endLooped                   // same track restarted from the top (repeat-one)
)

type session struct {
	item       upstream.Entity
	started    time.Time
	startPos   int64
	listened   float64 // ms
	speed      float64
	anchorAt   time.Time // last time listened was brought up to date
	anchorPos  float64   // position (ms) at anchorAt, interpolated
	seeks      int
	source     string
	contextURI string
	device     string
	suspended  time.Time // when upstream dropped; zero while connected
}

// advance accounts for listening between the last anchor and now.
func (c *session) advance(now time.Time) {
	if d := now.Sub(c.anchorAt); d > 0 && c.speed > 0 {
		ms := float64(d.Milliseconds()) * c.speed
		c.listened += ms
		c.anchorPos += ms
	}
	c.anchorAt = now
}

// Sessioniser is the play state machine. It is not safe for concurrent use; Run owns one.
type Sessioniser struct {
	cur        *session
	upcoming   []upstream.QueueEntry
	contextURI string
	device     string
}

// Handle applies one event at time now and returns the plays it finished.
func (s *Sessioniser) Handle(ev upstream.Event, now time.Time) []store.Play {
	switch e := ev.(type) {
	case upstream.AuthState:
		s.device = e.DeviceName
		if !e.LoggedIn {
			return s.end(now, endStopped)
		}
	case upstream.DeviceChanged:
		s.device = e.DeviceName
	case upstream.ContextChanged:
		s.contextURI = e.Context.URI
	case upstream.QueueChanged:
		s.upcoming = e.Upcoming
	case upstream.Disconnected:
		if c := s.cur; c != nil && c.suspended.IsZero() {
			c.advance(now)
			c.speed, c.suspended = 0, now
		}
	case upstream.TrackChanged:
		out := s.end(now, endChanged)
		if e.Item.URI != "" {
			s.start(e.Item, now, 0)
		}
		return out
	case upstream.PlaybackChanged:
		if s.cur == nil {
			return nil
		}
		if e.Status == "idle" {
			return s.end(now, endStopped)
		}
		if e.Status != "playing" {
			s.cur.advance(now)
			s.cur.speed = 0 // paused/buffering; position_sync brings the speed back
		}
	case upstream.PositionSync:
		return s.sync(now, e.Position, false)
	case upstream.PlaybackState:
		s.contextURI = e.Context.URI
		var out []store.Play
		if s.cur != nil && s.cur.item.URI != e.Item.URI {
			out = s.end(now, endChanged)
		}
		if e.Item.URI == "" || e.Status == "idle" {
			return append(out, s.end(now, endStopped)...)
		}
		resuming := false
		pos := e.Position
		if e.Status != "playing" {
			pos.Speed = 0
		}
		if s.cur == nil {
			s.start(e.Item, now, pos.At(now))
		} else if !s.cur.suspended.IsZero() {
			resuming = true
		}
		return append(out, s.sync(now, pos, resuming)...)
	}
	return nil
}

func (s *Sessioniser) start(item upstream.Entity, now time.Time, pos int64) {
	src := ""
	for _, q := range s.upcoming { // the entry that just became current, from the queue seen before
		if q.Item.URI == item.URI {
			src = q.Source
			break
		}
	}
	s.cur = &session{
		item: item, started: now, startPos: pos, anchorAt: now, anchorPos: float64(pos),
		source: src, contextURI: s.contextURI, device: s.device,
	}
}

// sync re-anchors on a reported position, detecting seeks and repeat-one loops.
func (s *Sessioniser) sync(now time.Time, p upstream.Position, resuming bool) []store.Play {
	c := s.cur
	if c == nil {
		return nil
	}
	c.advance(now)
	var out []store.Play
	got, want := float64(p.At(now)), c.anchorPos // the anchor may be older than now
	switch {
	case resuming && got >= want && got-want <= float64(now.Sub(c.suspended).Milliseconds())*1.1+seekTolerance:
		// Soloist kept playing while we were disconnected: that was listening too.
		c.listened += got - want
	case got-want > seekTolerance || want-got > seekTolerance:
		dur := float64(c.item.Decorations.Playback.DurationMs)
		if got < fromStartLimit && dur > 0 && want >= 0.9*dur {
			out = s.end(now, endLooped)
			s.start(c.item, now, int64(got))
			c = s.cur
		} else {
			c.seeks++
		}
	}
	c.suspended = time.Time{}
	c.anchorAt, c.anchorPos, c.speed = now, got, p.Speed
	return out
}

func (s *Sessioniser) end(now time.Time, why endReason) []store.Play {
	c := s.cur
	if c == nil {
		return nil
	}
	s.cur = nil
	ended := now
	if !c.suspended.IsZero() {
		ended, why = c.suspended, endStopped // never came back: we don't know how it ended
	} else {
		c.advance(now)
	}
	listened := int64(c.listened)
	dur := c.item.Decorations.Playback.DurationMs
	completed := listened >= playThreshold || (dur > 0 && 2*listened >= dur)
	skipped := why == endChanged && !completed && c.startPos <= fromStartLimit && listened > 0
	if !completed && !skipped && listened < minListened {
		return nil // never really played (e.g. Soloist restoring a paused session)
	}
	return []store.Play{{
		Item: c.item, StartedAt: c.started, EndedAt: ended, ListenedMs: listened,
		Completed: completed, Skipped: skipped, Seeks: c.seeks,
		Source: c.source, ContextURI: c.contextURI, DeviceName: c.device,
	}}
}

// Flush ends the current session (shutdown) and returns it if it counts.
func (s *Sessioniser) Flush(now time.Time) []store.Play { return s.end(now, endStopped) }

// Saver persists plays.
type Saver interface {
	SavePlay(ctx context.Context, p store.Play) error
}

// Run feeds events to a Sessioniser and saves finished plays until events closes or ctx is
// done. On shutdown it first handles events already buffered, then saves the open session.
func Run(ctx context.Context, events <-chan upstream.Event, db Saver, c clock.Clock, log *slog.Logger) {
	var s Sessioniser
	sctx := context.WithoutCancel(ctx) // finish local writes even while stopping; busy_timeout bounds them
	save := func(plays []store.Play) {
		for _, p := range plays {
			if err := db.SavePlay(sctx, p); err != nil {
				log.Error("save play", "err", err, "track", p.Item.URI)
			}
		}
	}
	for {
		select {
		case <-ctx.Done():
			for drained := false; !drained; {
				select {
				case ev, ok := <-events:
					if ok {
						save(s.Handle(ev, c.Now()))
					} else {
						drained = true
					}
				default:
					drained = true
				}
			}
			save(s.Flush(c.Now()))
			return
		case ev, ok := <-events:
			if !ok {
				save(s.Flush(c.Now()))
				return
			}
			save(s.Handle(ev, c.Now()))
		}
	}
}
