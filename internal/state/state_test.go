package state

import (
	"context"
	"testing"
	"time"

	"soloist-hub/internal/upstream"
)

type fixedClock struct{ t time.Time }

func (c fixedClock) Now() time.Time { return c.t }

var t0 = time.UnixMilli(1_797_240_000_000)

func track(uri string, durMs int64) upstream.Entity {
	e := upstream.Entity{URI: uri, EntityType: "track"}
	e.Decorations.Playback.DurationMs = durMs
	return e
}

func TestPositionAt(t *testing.T) {
	tests := []struct {
		name  string
		pos   upstream.Position
		dur   int64
		after time.Duration
		want  int64
	}{
		{"playing advances", upstream.Position{PositionMs: 1000, TimestampMs: t0.UnixMilli(), Speed: 1}, 0, 2500 * time.Millisecond, 3500},
		{"speed 0 stays", upstream.Position{PositionMs: 1000, TimestampMs: t0.UnixMilli(), Speed: 0}, 0, time.Hour, 1000},
		{"speed 2 doubles", upstream.Position{PositionMs: 0, TimestampMs: t0.UnixMilli(), Speed: 2}, 0, time.Second, 2000},
		{"clamped to duration", upstream.Position{PositionMs: 9000, TimestampMs: t0.UnixMilli(), Speed: 1}, 10_000, 5 * time.Second, 10_000},
		{"exactly at duration", upstream.Position{PositionMs: 9000, TimestampMs: t0.UnixMilli(), Speed: 1}, 10_000, time.Second, 10_000},
		{"1ms before duration", upstream.Position{PositionMs: 9000, TimestampMs: t0.UnixMilli(), Speed: 1}, 10_000, 999 * time.Millisecond, 9999},
		{"clock behind anchor", upstream.Position{PositionMs: 1000, TimestampMs: t0.UnixMilli(), Speed: 1}, 0, -time.Second, 1000},
		{"no anchor yet", upstream.Position{}, 0, time.Second, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sn := Snapshot{Position: tt.pos, Item: track("spotify:track:a", tt.dur)}
			if got := sn.PositionAt(t0.Add(tt.after)); got != tt.want {
				t.Fatalf("PositionAt = %d, want %d", got, tt.want)
			}
		})
	}
}

func TestApply(t *testing.T) {
	playing := upstream.PlaybackState{
		Status: "playing", Item: track("spotify:track:a", 200_000), Volume: 40, IsActive: true,
		Position: upstream.Position{PositionMs: 1000, TimestampMs: t0.UnixMilli(), Speed: 1},
	}
	tests := []struct {
		name  string
		evs   []upstream.Event
		check func(t *testing.T, sn Snapshot)
	}{
		{"connect + login + snapshot", []upstream.Event{
			upstream.Connected{}, upstream.AuthState{LoggedIn: true, DeviceName: "Test Speaker"}, playing,
		}, func(t *testing.T, sn Snapshot) {
			if !sn.Connected || !sn.LoggedIn || sn.DeviceName != "Test Speaker" || sn.Status != "playing" || sn.Volume != 40 {
				t.Fatalf("unexpected snapshot %+v", sn)
			}
		}},
		{"disconnect clears everything", []upstream.Event{
			upstream.Connected{}, playing, upstream.Disconnected{},
		}, func(t *testing.T, sn Snapshot) {
			if sn.Connected || sn.Status != "" || sn.Item.URI != "" {
				t.Fatalf("stale state after disconnect: %+v", sn)
			}
		}},
		{"reconnect starts empty", []upstream.Event{
			upstream.Connected{}, playing, upstream.Connected{},
		}, func(t *testing.T, sn Snapshot) {
			if !sn.Connected || sn.Status != "" {
				t.Fatalf("state survived reconnect: %+v", sn)
			}
		}},
		{"logout clears playback, keeps connection", []upstream.Event{
			upstream.Connected{}, playing, upstream.AuthState{LoggedIn: false},
		}, func(t *testing.T, sn Snapshot) {
			if !sn.Connected || sn.LoggedIn || sn.Status != "" {
				t.Fatalf("unexpected snapshot %+v", sn)
			}
		}},
		{"pause freezes interpolated position", []upstream.Event{
			playing, upstream.PlaybackChanged{Status: "paused"},
		}, func(t *testing.T, sn Snapshot) {
			// apply() runs at t0+2s in this test, so 1000 + 2000.
			if sn.Status != "paused" || sn.Position.Speed != 0 || sn.PositionAt(t0.Add(time.Hour)) != 3000 {
				t.Fatalf("pause: status %q pos %+v", sn.Status, sn.Position)
			}
		}},
		{"incremental updates", []upstream.Event{
			playing,
			upstream.TrackChanged{Item: track("spotify:track:b", 1)},
			upstream.VolumeChanged{Volume: 0},
			upstream.DeviceChanged{IsActive: false, DeviceName: "Other"},
			upstream.ContextChanged{Context: upstream.Entity{URI: "spotify:playlist:p"}},
			upstream.OptionsChanged{Options: upstream.Options{Shuffle: true, Repeat: "track"}},
			upstream.PositionSync{Position: upstream.Position{PositionMs: 5}},
			upstream.QueueChanged{Upcoming: []upstream.QueueEntry{{UID: "u1"}}},
			upstream.CommandResult{Command: "pause"},
			upstream.ErrorEvent{Message: "x"},
		}, func(t *testing.T, sn Snapshot) {
			if sn.Item.URI != "spotify:track:b" || sn.Volume != 0 || sn.IsActive || sn.DeviceName != "Other" ||
				sn.Context.URI != "spotify:playlist:p" || !sn.Options.Shuffle || sn.Options.Repeat != "track" ||
				sn.Position.PositionMs != 5 || len(sn.Queue.Upcoming) != 1 || sn.Status != "playing" {
				t.Fatalf("unexpected snapshot %+v", sn)
			}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var sn Snapshot
			for _, ev := range tt.evs {
				sn = apply(sn, ev, t0.Add(2*time.Second))
			}
			tt.check(t, sn)
		})
	}
}

func TestRun(t *testing.T) {
	s := New(fixedClock{t0.Add(time.Second)})
	ch := make(chan upstream.Event, 2)
	ch <- upstream.Connected{}
	ch <- upstream.PositionSync{Position: upstream.Position{PositionMs: 100, TimestampMs: t0.UnixMilli(), Speed: 1}}
	close(ch)
	s.Run(context.Background(), ch)
	if !s.Snapshot().Connected || s.PositionMs() != 1100 {
		t.Fatalf("snapshot %+v, position %d", s.Snapshot(), s.PositionMs())
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s.Run(ctx, make(chan upstream.Event)) // returns on ctx
}
