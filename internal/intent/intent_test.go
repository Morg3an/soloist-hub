package intent

import (
	"errors"
	"fmt"
	"testing"

	"soloist-hub/internal/webapi"
)

func TestParse(t *testing.T) {
	for _, c := range []struct {
		text string
		want Intent
	}{
		{"play", Intent{Action: Resume}},
		{"  PLAY  ", Intent{Action: Resume}},
		{"resume", Intent{Action: Resume}},
		{"pause", Intent{Action: Pause}},
		{"Next", Intent{Action: Next}},
		{"previous", Intent{Action: Previous}},
		{"play Lofi  Beats", Intent{Action: Play, Query: "Lofi Beats"}},
		{"play album Kind of Blue", Intent{Action: Play, Kind: "album", Query: "Kind of Blue"}},
		{"Play Playlist chill", Intent{Action: Play, Kind: "playlist", Query: "chill"}},
		{"play song Yesterday", Intent{Action: Play, Kind: "song", Query: "Yesterday"}},
		{"play album", Intent{Action: Play, Query: "album"}}, // a keyword alone is the name
		{"queue Yesterday", Intent{Action: Queue, Query: "Yesterday"}},
		{"volume 30", Intent{Action: Volume, Level: 30}},
		{"volume 0", Intent{Action: Volume, Level: 0}},
		{"volume 100", Intent{Action: Volume, Level: 100}},
		{"Volume UP", Intent{Action: VolumeUp}},
		{"volume down", Intent{Action: VolumeDown}},
		{"shuffle on", Intent{Action: Shuffle, On: true}},
		{"shuffle OFF", Intent{Action: Shuffle}},
		{"repeat off", Intent{Action: Repeat, Mode: "off"}},
		{"repeat all", Intent{Action: Repeat, Mode: "all"}},
		{"repeat one", Intent{Action: Repeat, Mode: "one"}},
	} {
		got, err := Parse(c.text)
		if err != nil || got != c.want {
			t.Errorf("Parse(%q) = %+v, %v; want %+v", c.text, got, err, c.want)
		}
	}
	for _, bad := range []string{
		"", "   ", "queue", "pause now", "next song", "volume", "volume 101",
		"volume -1", "volume loud", "volume 3 0", "shuffle", "shuffle maybe", "repeat", "repeat track", "seek 1:30", "stop",
	} {
		if got, err := Parse(bad); !errors.Is(err, ErrUnknown) {
			t.Errorf("Parse(%q) = %+v, %v; want ErrUnknown", bad, got, err)
		}
	}
}

func item(kind, name string) webapi.Item {
	return webapi.Item{URI: "spotify:" + kind + ":" + name, Name: name}
}

func TestPick(t *testing.T) {
	r := webapi.Results{
		Tracks:    []webapi.Item{item("track", "t1"), item("track", "t2"), item("track", "t3"), item("track", "t4")},
		Albums:    []webapi.Item{item("album", "a1"), item("album", "Blue")},
		Playlists: []webapi.Item{item("playlist", "p1")},
	}
	uris := func(items []webapi.Item) (out []string) {
		for _, it := range items {
			out = append(out, it.URI)
		}
		return out
	}
	for _, c := range []struct {
		in         Intent
		best, alts string
	}{
		{Intent{Action: Play, Query: "something"}, "spotify:track:t1", "[spotify:album:a1 spotify:playlist:p1 spotify:track:t2]"},
		{Intent{Action: Play, Query: " blue "}, "spotify:album:Blue", "[spotify:track:t1 spotify:album:a1 spotify:playlist:p1]"}, // exact name, any case
		{Intent{Action: Play, Query: "p1"}, "spotify:playlist:p1", "[spotify:track:t1 spotify:album:a1 spotify:track:t2]"},
		{Intent{Action: Play, Kind: "album", Query: "x"}, "spotify:album:a1", "[spotify:album:Blue]"},
		{Intent{Action: Play, Kind: "playlist", Query: "x"}, "spotify:playlist:p1", "[]"},
		{Intent{Action: Play, Kind: "song", Query: "Blue"}, "spotify:track:t1", "[spotify:track:t2 spotify:track:t3 spotify:track:t4]"},
		{Intent{Action: Queue, Query: "Blue"}, "spotify:track:t1", "[spotify:track:t2 spotify:track:t3 spotify:track:t4]"}, // songs only
	} {
		best, alts, ok := Pick(c.in, r)
		if got := fmt.Sprint(uris(alts)); !ok || best.URI != c.best || got != c.alts {
			t.Errorf("Pick(%+v) = %s %s %v; want %s %s", c.in, best.URI, got, ok, c.best, c.alts)
		}
	}
	// No songs: play falls back to an album; queue finds nothing.
	noSongs := webapi.Results{Albums: []webapi.Item{item("album", "a1")}}
	if best, _, ok := Pick(Intent{Action: Play, Query: "x"}, noSongs); !ok || best.URI != "spotify:album:a1" {
		t.Errorf("play without songs: %s %v", best.URI, ok)
	}
	if _, _, ok := Pick(Intent{Action: Queue, Query: "x"}, noSongs); ok {
		t.Error("queue without songs must find nothing")
	}
}
