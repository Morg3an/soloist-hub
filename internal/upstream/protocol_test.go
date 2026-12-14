package upstream

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func fixtureLines(t *testing.T, name string) [][]byte {
	t.Helper()
	f, err := os.Open(filepath.Join("fixtures", name))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var lines [][]byte
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		lines = append(lines, append([]byte(nil), sc.Bytes()...))
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return lines
}

func TestDecodeFixtures(t *testing.T) {
	seen := map[string]bool{}
	for _, name := range []string{"playback.jsonl", "documented.jsonl"} {
		for i, line := range fixtureLines(t, name) {
			ev, err := Decode(line)
			if err != nil {
				t.Fatalf("%s:%d: %v", name, i+1, err)
			}
			seen[fmt.Sprintf("%T", ev)] = true
		}
	}
	// Every documented Soloist event type must be covered by a fixture.
	if len(seen) != len(decoders) {
		t.Fatalf("fixtures cover %d event types, decoders know %d: %v", len(seen), len(decoders), seen)
	}
}

func TestDecodeRejects(t *testing.T) {
	tests := []struct {
		name, frame string
		unknown     bool
	}{
		{"malformed json", `{"type":`, false},
		{"unknown type", `{"type":"new_thing"}`, true},
		{"no type", `{}`, true},
		{"missing required", `{"type":"auth_state","logged_in":true}`, false},
		{"null required", `{"type":"volume_changed","volume":null}`, false},
		{"volume above 100", `{"type":"volume_changed","volume":101}`, false},
		{"volume below 0", `{"type":"volume_changed","volume":-1}`, false},
		{"bad status", `{"type":"playback_changed","status":"dancing"}`, false},
		{"negative speed", `{"type":"position_sync","position":{"position_ms":1,"timestamp_ms":1,"speed":-1}}`, false},
		{"negative position", `{"type":"position_sync","position":{"position_ms":-1,"timestamp_ms":1,"speed":1}}`, false},
		{"snapshot bad volume", `{"type":"playback_state","status":"idle","volume":500}`, false},
		{"wrong field type", `{"type":"volume_changed","volume":"loud"}`, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Decode([]byte(tt.frame))
			if err == nil {
				t.Fatal("expected error")
			}
			if errors.Is(err, ErrUnknownEvent) != tt.unknown {
				t.Fatalf("errors.Is(ErrUnknownEvent) = %v, want %v (%v)", !tt.unknown, tt.unknown, err)
			}
		})
	}
}

func TestDecodeEdgeValuesAccepted(t *testing.T) {
	for _, f := range []string{
		`{"type":"volume_changed","volume":0}`,
		`{"type":"volume_changed","volume":100}`,
		`{"type":"playback_changed","status":"buffering","extra_field_from_spotify":1}`,
		`{"type":"queue_changed"}`,
	} {
		if _, err := Decode([]byte(f)); err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}
}
