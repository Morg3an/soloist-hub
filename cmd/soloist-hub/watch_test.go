package main

import (
	"strings"
	"testing"

	"soloist-hub/internal/state"
	"soloist-hub/internal/upstream"
)

func TestRender(t *testing.T) {
	item := upstream.Entity{URI: "spotify:track:a"}
	item.Decorations.Identity.Name = "Song\x1b[2J\x07"
	item.Decorations.Creators = []upstream.Ref{{Entity: upstream.Entity{Decorations: upstream.Decorations{Identity: upstream.Identity{Name: "A"}}}}}
	item.Decorations.Playback.DurationMs = 155_914

	tests := []struct {
		name     string
		sn       state.Snapshot
		wantHead string
		wantPos  string
	}{
		{"disconnected", state.Snapshot{}, "○ soloist: disconnected, reconnecting…", ""},
		{"logged out", state.Snapshot{Connected: true, DeviceName: "Test Speaker"}, "○ Test Speaker: not logged in (select it in a Spotify app)", ""},
		{"nothing playing", state.Snapshot{Connected: true, LoggedIn: true, DeviceName: "Test Speaker"}, "■ Test Speaker: nothing playing", ""},
		{"playing, escapes stripped", state.Snapshot{
			Connected: true, LoggedIn: true, Status: "playing", Item: item, Volume: 40,
			Options: upstream.Options{Shuffle: true, Repeat: "context"},
		}, "▶ Song[2J — A  │ vol 40 │ shuffle on │ repeat context │ not active", "  │ 2:15 / 2:35"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			head, pos := render(tt.sn, 135_223)
			if head != tt.wantHead || pos != tt.wantPos {
				t.Fatalf("got %q %q\nwant %q %q", head, pos, tt.wantHead, tt.wantPos)
			}
			if strings.ContainsRune(head, '\x1b') {
				t.Fatal("escape character leaked")
			}
		})
	}
}
