// Package intent turns a typed command ("play album Blue", "volume 30") into what the hub
// should do. A fixed English grammar, no LLM (docs/architecture.md §3.8).
package intent

import (
	"errors"
	"strconv"
	"strings"

	"soloist-hub/internal/webapi"
)

// Actions.
const (
	Play       = "play" // Query (and Kind) set; a bare "play" is Resume
	Queue      = "queue"
	Pause      = "pause"
	Resume     = "resume"
	Next       = "next"
	Previous   = "previous"
	Volume     = "volume" // Level set
	VolumeUp   = "volume_up"
	VolumeDown = "volume_down"
	Shuffle    = "shuffle" // On set
	Repeat     = "repeat"  // Mode set
)

// ErrUnknown is text that isn't one of the commands; its message lists them.
var ErrUnknown = errors.New("didn't understand; try: play [album|playlist|song] <name>, queue <song>, " +
	"pause, resume, next, previous, volume <0-100>|up|down, shuffle on|off, repeat off|all|one")

// Intent is one parsed command.
type Intent struct {
	Action string
	Kind   string // play: album, playlist, song, or "" (let Pick decide)
	Query  string // play, queue
	Level  int    // volume
	On     bool   // shuffle
	Mode   string // repeat: off, all, one
}

// Parse reads one command. Keywords ignore case; the query keeps the user's words.
func Parse(text string) (Intent, error) {
	w := strings.Fields(text)
	if len(w) == 0 {
		return Intent{}, ErrUnknown
	}
	verb, rest := strings.ToLower(w[0]), w[1:]
	arg := strings.ToLower(strings.Join(rest, " "))
	switch {
	case len(rest) == 0 && (verb == "pause" || verb == "resume" || verb == "next" || verb == "previous"):
		return Intent{Action: verb}, nil
	case verb == "play" && len(rest) == 0:
		return Intent{Action: Resume}, nil
	case verb == "play":
		if k := strings.ToLower(rest[0]); len(rest) > 1 && (k == "album" || k == "playlist" || k == "song") {
			return Intent{Action: Play, Kind: k, Query: strings.Join(rest[1:], " ")}, nil
		}
		return Intent{Action: Play, Query: strings.Join(rest, " ")}, nil
	case verb == "queue" && len(rest) > 0:
		return Intent{Action: Queue, Query: strings.Join(rest, " ")}, nil
	case verb == "volume" && arg == "up":
		return Intent{Action: VolumeUp}, nil
	case verb == "volume" && arg == "down":
		return Intent{Action: VolumeDown}, nil
	case verb == "volume" && len(rest) == 1:
		if n, err := strconv.Atoi(rest[0]); err == nil && n >= 0 && n <= 100 {
			return Intent{Action: Volume, Level: n}, nil
		}
	case verb == "shuffle" && (arg == "on" || arg == "off"):
		return Intent{Action: Shuffle, On: arg == "on"}, nil
	case verb == "repeat" && (arg == "off" || arg == "all" || arg == "one"):
		return Intent{Action: Repeat, Mode: arg}, nil
	}
	return Intent{}, ErrUnknown
}

// Pick chooses what a Play or Queue intent plays from search results, plus up to 3
// alternatives. Queue and "song" take songs; "album"/"playlist" that kind. Without a
// keyword, an album or playlist named exactly like the query wins, else the top song.
// ok is false when nothing fits.
func Pick(in Intent, r webapi.Results) (best webapi.Item, alts []webapi.Item, ok bool) {
	pools := [][]webapi.Item{r.Tracks, r.Albums, r.Playlists}
	switch {
	case in.Action == Queue || in.Kind == "song":
		pools = pools[:1]
	case in.Kind == "album":
		pools = pools[1:2]
	case in.Kind == "playlist":
		pools = pools[2:]
	}
	found := false
	if in.Kind == "" && in.Action == Play {
		for _, it := range append(append([]webapi.Item{}, r.Albums...), r.Playlists...) {
			if strings.EqualFold(strings.TrimSpace(it.Name), strings.TrimSpace(in.Query)) {
				best, found = it, true
				break
			}
		}
	}
	for _, p := range pools {
		if !found && len(p) > 0 {
			best, found = p[0], true
		}
	}
	if !found {
		return webapi.Item{}, nil, false
	}
	// One of each kind first, so a wrong guess can be fixed with one click; then the rest.
	seen := map[string]bool{best.URI: true}
	add := func(it webapi.Item) {
		if len(alts) < 3 && !seen[it.URI] {
			seen[it.URI] = true
			alts = append(alts, it)
		}
	}
	for _, p := range pools {
		if len(p) > 0 {
			add(p[0])
		}
	}
	for _, p := range pools {
		for _, it := range p {
			add(it)
		}
	}
	return best, alts, true
}
