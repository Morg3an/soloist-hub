package logger

import (
	"context"
	"log/slog"
	"sync"
	"testing"
	"time"

	"soloist-hub/internal/store"
	"soloist-hub/internal/upstream"
)

// 23:59:00 local time, so the midnight case really crosses a date boundary.
var t0 = time.Date(2026, 12, 14, 23, 59, 0, 0, time.Local)

func item(uri, kind string, durMs int64) upstream.Entity {
	e := upstream.Entity{URI: uri, EntityType: kind}
	e.Decorations.Playback.DurationMs = durMs
	return e
}

var (
	a     = item("spotify:track:a", "track", 200_000)
	b     = item("spotify:track:b", "track", 200_000)
	short = item("spotify:track:short", "track", 40_000)
	loop  = item("spotify:track:loop", "track", 100_000)
	ep    = item("spotify:episode:e", "episode", 3_600_000)
)

type step struct {
	at time.Duration
	ev upstream.Event
}

func psync(pos int64, speed float64) upstream.PositionSync {
	return upstream.PositionSync{Position: upstream.Position{PositionMs: pos, Speed: speed}} // no timestamp: taken as "now"
}

func snapshot(e upstream.Entity, status string, pos int64) upstream.PlaybackState {
	return upstream.PlaybackState{Status: status, Item: e, Position: upstream.Position{PositionMs: pos, Speed: 1}}
}

// anchored is a snapshot whose position anchor was set at time at (Soloist's position_ms/timestamp_ms).
func anchored(e upstream.Entity, pos int64, at time.Duration) upstream.PlaybackState {
	return upstream.PlaybackState{Status: "playing", Item: e, Position: upstream.Position{PositionMs: pos, TimestampMs: t0.Add(at).UnixMilli(), Speed: 1}}
}

// starts e playing from 0 at time at.
func starts(at time.Duration, e upstream.Entity) []step {
	return []step{{at, upstream.TrackChanged{Item: e}}, {at, psync(0, 1)}}
}

type want struct {
	uri                string
	listened           int64
	completed, skipped bool
	seeks              int
	source             string
	ended              time.Duration
}

func TestSessioniser(t *testing.T) {
	tests := []struct {
		name  string
		steps []step
		flush time.Duration // 0 = no flush
		want  []want
	}{
		{
			"full play", append(starts(0, a), starts(200*time.Second, b)...), 0,
			[]want{{uri: a.URI, listened: 200_000, completed: true, ended: 200 * time.Second}},
		},
		{
			"skip at 29s", append(starts(0, a), starts(29*time.Second, b)...), 0,
			[]want{{uri: a.URI, listened: 29_000, skipped: true, ended: 29 * time.Second}},
		},
		{
			"play at 31s", append(starts(0, a), starts(31*time.Second, b)...), 0,
			[]want{{uri: a.URI, listened: 31_000, completed: true, ended: 31 * time.Second}},
		},
		{
			"short track: 50% counts", append(starts(0, short), starts(20*time.Second, b)...), 0,
			[]want{{uri: short.URI, listened: 20_000, completed: true, ended: 20 * time.Second}},
		},
		{
			"short track: just under 50% is a skip", append(starts(0, short), starts(19*time.Second, b)...), 0,
			[]want{{uri: short.URI, listened: 19_000, skipped: true, ended: 19 * time.Second}},
		},
		{"pause across midnight", append(starts(0, a),
			step{30 * time.Second, upstream.PlaybackChanged{Status: "paused"}},
			step{30 * time.Second, psync(30_000, 0)},
			step{11 * time.Minute, upstream.PlaybackChanged{Status: "playing"}},
			step{11 * time.Minute, psync(30_000, 1)},
			step{12 * time.Minute, upstream.TrackChanged{Item: b}},
		), 0, []want{{uri: a.URI, listened: 90_000, completed: true, ended: 12 * time.Minute}}},
		{"seek forward: the jump isn't listening", append(starts(0, a),
			step{10 * time.Second, psync(120_000, 1)},
			step{20 * time.Second, upstream.TrackChanged{Item: b}},
		), 0, []want{{uri: a.URI, listened: 20_000, skipped: true, seeks: 1, ended: 20 * time.Second}}},
		{"seek back: replayed time counts once per listen", append(starts(0, a),
			step{60 * time.Second, psync(10_000, 1)},
			step{90 * time.Second, upstream.TrackChanged{Item: b}},
		), 0, []want{{uri: a.URI, listened: 90_000, completed: true, seeks: 1, ended: 90 * time.Second}}},
		{
			"source from queue entry (autoplay)", append(append(starts(0, a),
				step{10 * time.Second, upstream.QueueChanged{Upcoming: []upstream.QueueEntry{{Source: "autoplay", Item: b}}}}),
				append(starts(200*time.Second, b), starts(260*time.Second, a)...)...), 0,
			[]want{
				{uri: a.URI, listened: 200_000, completed: true, ended: 200 * time.Second},
				{uri: b.URI, listened: 60_000, completed: true, source: "autoplay", ended: 260 * time.Second},
			},
		},
		{"upstream drop, same track resumes: one play", append(starts(0, a),
			step{60 * time.Second, upstream.Disconnected{}},
			step{70 * time.Second, upstream.Connected{}},
			step{70 * time.Second, upstream.AuthState{LoggedIn: true}},
			step{70 * time.Second, snapshot(a, "playing", 70_000)},
			step{100 * time.Second, upstream.TrackChanged{Item: b}},
		), 0, []want{{uri: a.URI, listened: 100_000, completed: true, ended: 100 * time.Second}}},
		{"upstream drop, different track on return", append(starts(0, a),
			step{60 * time.Second, upstream.Disconnected{}},
			step{300 * time.Second, snapshot(b, "playing", 0)},
		), 400 * time.Second, []want{
			{uri: a.URI, listened: 60_000, completed: true, ended: 60 * time.Second},
			{uri: b.URI, listened: 100_000, completed: true, ended: 400 * time.Second},
		}},
		{"upstream drop, never returns", append(starts(0, a),
			step{20 * time.Second, upstream.Disconnected{}},
		), time.Hour, []want{{uri: a.URI, listened: 20_000, ended: 20 * time.Second}}},
		{
			"podcast episode", append(starts(0, ep), starts(20*time.Minute, a)...), 0,
			[]want{{uri: ep.URI, listened: 1_200_000, completed: true, ended: 20 * time.Minute}},
		},
		{"restored paused session is not a play", []step{
			{0, snapshot(b, "paused", 0)},
			{time.Second, snapshot(a, "playing", 0)},
		}, 61 * time.Second, []want{{uri: a.URI, listened: 60_000, completed: true, ended: 61 * time.Second}}},
		{"repeat-one loop starts a new play", append(starts(0, loop),
			step{99 * time.Second, psync(500, 1)},
		), 150 * time.Second, []want{
			{uri: loop.URI, listened: 99_000, completed: true, ended: 99 * time.Second},
			{uri: loop.URI, listened: 51_000, completed: true, ended: 150 * time.Second},
		}},
		{"joined mid-track is never a skip", []step{
			{0, snapshot(a, "playing", 180_000)},
			{15 * time.Second, upstream.TrackChanged{Item: b}},
		}, 0, []want{{uri: a.URI, listened: 15_000, ended: 15 * time.Second}}},
		{"logout ends the play", append(starts(0, a),
			step{40 * time.Second, upstream.AuthState{LoggedIn: false}},
		), 0, []want{{uri: a.URI, listened: 40_000, completed: true, ended: 40 * time.Second}}},
		{"idle ends the play", append(starts(0, a),
			step{40 * time.Second, upstream.PlaybackChanged{Status: "idle"}},
		), 0, []want{{uri: a.URI, listened: 40_000, completed: true, ended: 40 * time.Second}}},
		{"old anchor on start: joined mid-track, not a skip", []step{
			{180 * time.Second, anchored(a, 0, 0)}, // hub starts 3 min in; anchor is from the track start
			{195 * time.Second, upstream.TrackChanged{Item: b}},
		}, 0, []want{{uri: a.URI, listened: 15_000, ended: 195 * time.Second}}},
		{"old anchor on resync late in a track: no false repeat-one split", append(starts(0, a),
			step{185 * time.Second, upstream.Disconnected{}},
			step{186 * time.Second, anchored(a, 0, 0)},
			step{200 * time.Second, upstream.TrackChanged{Item: b}},
		), 0, []want{{uri: a.URI, listened: 200_000, completed: true, ended: 200 * time.Second}}},
		{"changed before it ever played: dropped", []step{
			{0, upstream.TrackChanged{Item: a}},
			{2 * time.Second, upstream.TrackChanged{Item: b}},
		}, 0, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var s Sessioniser
			var got []store.Play
			for _, st := range tt.steps {
				got = append(got, s.Handle(st.ev, t0.Add(st.at))...)
			}
			if tt.flush > 0 {
				got = append(got, s.Flush(t0.Add(tt.flush))...)
			}
			if len(got) != len(tt.want) {
				t.Fatalf("got %d plays %+v, want %d", len(got), got, len(tt.want))
			}
			for i, w := range tt.want {
				g := got[i]
				if g.Item.URI != w.uri || g.ListenedMs != w.listened || g.Completed != w.completed ||
					g.Skipped != w.skipped || g.Seeks != w.seeks || g.Source != w.source || !g.EndedAt.Equal(t0.Add(w.ended)) {
					t.Errorf("play %d:\n got %s listened=%d completed=%v skipped=%v seeks=%d source=%q ended=+%v\nwant %+v",
						i, g.Item.URI, g.ListenedMs, g.Completed, g.Skipped, g.Seeks, g.Source, g.EndedAt.Sub(t0), w)
				}
			}
		})
	}
}

func TestPauseAcrossMidnightKeepsStartDay(t *testing.T) {
	var s Sessioniser
	for _, st := range starts(0, a) {
		s.Handle(st.ev, t0.Add(st.at))
	}
	p := s.Flush(t0.Add(2 * time.Minute))[0]
	if p.StartedAt.Day() == p.EndedAt.Day() {
		t.Fatalf("test setup: play should span midnight, %v → %v", p.StartedAt, p.EndedAt)
	}
	if !p.StartedAt.Equal(t0) {
		t.Fatalf("started %v, want %v", p.StartedAt, t0)
	}
}

type fakeDB struct {
	mu    sync.Mutex
	plays []store.Play
}

func (f *fakeDB) SavePlay(ctx context.Context, p store.Play) error {
	if err := ctx.Err(); err != nil {
		return err // like SQLite with a cancelled context
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.plays = append(f.plays, p)
	return nil
}

type tick struct {
	mu sync.Mutex
	t  time.Time
}

func (c *tick) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(10 * time.Second)
	return c.t
}

func TestRunSavesInProgressPlayOnShutdown(t *testing.T) {
	db := &fakeDB{}
	events := make(chan upstream.Event, 8)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		Run(ctx, events, db, &tick{t: t0}, slog.New(slog.DiscardHandler))
		close(done)
	}()
	events <- upstream.TrackChanged{Item: a}
	events <- psync(0, 1)
	events <- upstream.TrackChanged{Item: b} // a: 10 s listened → skip, saved immediately
	events <- psync(0, 1)
	for len(events) > 0 {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(10 * time.Millisecond)
	cancel()
	<-done
	db.mu.Lock()
	defer db.mu.Unlock()
	if len(db.plays) != 2 || !db.plays[0].Skipped || db.plays[1].Item.URI != b.URI {
		t.Fatalf("saved %+v", db.plays)
	}
}

func TestRunHandlesBufferedEventsOnShutdown(t *testing.T) {
	db := &fakeDB{}
	events := make(chan upstream.Event, 8)
	events <- upstream.TrackChanged{Item: a}
	events <- psync(0, 1)
	events <- upstream.TrackChanged{Item: b} // finishes a while we are already stopping
	events <- psync(0, 1)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	Run(ctx, events, db, &tick{t: t0}, slog.New(slog.DiscardHandler))
	if len(db.plays) != 2 || db.plays[0].Item.URI != a.URI || db.plays[1].Item.URI != b.URI {
		t.Fatalf("saved %+v, want a then b", db.plays)
	}
}

func TestRunStopsWhenEventsClose(t *testing.T) {
	events := make(chan upstream.Event)
	close(events)
	Run(context.Background(), events, &fakeDB{}, &tick{t: t0}, slog.New(slog.DiscardHandler))
}
