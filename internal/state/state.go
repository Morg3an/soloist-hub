// Package state keeps the materialised "now" view of Soloist, built from upstream events.
package state

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"time"

	"soloist-hub/internal/clock"
	"soloist-hub/internal/upstream"
)

// Snapshot is an immutable copy of the current state. Slices and maps inside it are
// shared between snapshots and must not be modified.
type Snapshot struct {
	Connected  bool   `json:"connected"` // upstream WS up
	LoggedIn   bool   `json:"logged_in"`
	DeviceName string `json:"device_name"`
	IsActive   bool   `json:"is_active"`

	Status           string                     `json:"status"` // idle | playing | paused | buffering ("" = unknown)
	Item             upstream.Entity            `json:"item"`
	Context          upstream.Entity            `json:"context"`
	Position         upstream.Position          `json:"position"`
	Volume           int                        `json:"volume"`
	Options          upstream.Options           `json:"options"`
	AvailableActions map[string]json.RawMessage `json:"available_actions"`
	Queue            upstream.QueueChanged      `json:"queue"`
}

// State owns the snapshot. Run is its only writer; Snapshot may be called from anywhere.
type State struct {
	clock clock.Clock
	cur   atomic.Pointer[Snapshot]
}

// New returns a State with an empty, disconnected snapshot.
func New(c clock.Clock) *State {
	s := &State{clock: c}
	s.cur.Store(&Snapshot{})
	return s
}

// Snapshot returns the latest snapshot.
func (s *State) Snapshot() Snapshot { return *s.cur.Load() }

// Run applies events until events is closed or ctx is done.
func (s *State) Run(ctx context.Context, events <-chan upstream.Event) {
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-events:
			if !ok {
				return
			}
			next := apply(s.Snapshot(), ev, s.clock.Now())
			s.cur.Store(&next)
		}
	}
}

func apply(sn Snapshot, ev upstream.Event, now time.Time) Snapshot {
	switch e := ev.(type) {
	case upstream.Connected:
		return Snapshot{Connected: true} // nothing cached survives a reconnect; resync follows
	case upstream.Disconnected:
		return Snapshot{}
	case upstream.AuthState:
		if !e.LoggedIn {
			sn = Snapshot{Connected: sn.Connected}
		}
		sn.LoggedIn, sn.IsActive, sn.DeviceName = e.LoggedIn, e.IsActive, e.DeviceName
	case upstream.PlaybackState:
		sn.Status, sn.Item, sn.Context, sn.Position = e.Status, e.Item, e.Context, e.Position
		sn.Volume, sn.IsActive, sn.Options, sn.AvailableActions = e.Volume, e.IsActive, e.Options, e.AvailableActions
	case upstream.TrackChanged:
		sn.Item = e.Item
	case upstream.PlaybackChanged:
		if e.Status != "playing" {
			// Freeze where we are; Soloist's position_sync will correct it.
			sn.Position = upstream.Position{PositionMs: sn.PositionAt(now), TimestampMs: now.UnixMilli()}
		}
		sn.Status = e.Status
	case upstream.VolumeChanged:
		sn.Volume = e.Volume
	case upstream.DeviceChanged:
		sn.IsActive, sn.DeviceName = e.IsActive, e.DeviceName
	case upstream.ContextChanged:
		sn.Context = e.Context
	case upstream.OptionsChanged:
		sn.Options = e.Options
	case upstream.PositionSync:
		sn.Position = e.Position
	case upstream.QueueChanged:
		sn.Queue = e
	}
	return sn
}

// PositionAt interpolates: position_ms + (now − timestamp_ms) × speed, clamped to
// [0, duration] when the duration is known.
func (sn Snapshot) PositionAt(now time.Time) int64 {
	pos := sn.Position.At(now)
	if d := sn.Item.Decorations.Playback.DurationMs; d > 0 && pos > d {
		pos = d
	}
	return max(pos, 0)
}
