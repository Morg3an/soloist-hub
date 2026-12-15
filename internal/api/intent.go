package api

import (
	"net/http"
	"strconv"
	"strings"

	"soloist-hub/internal/auth"
	"soloist-hub/internal/intent"
	"soloist-hub/internal/webapi"
)

// volumeStep is how far "volume up" and "volume down" move it.
const volumeStep = 10

type step struct {
	name string
	args commandArgs
}

// intent runs a typed command (docs/architecture.md §3.8). It only ever runs commands from
// the allowlist through exec, with the caller's own scopes and the volume rails, so a key
// can't do more by text than with the buttons. play/queue <name> also need search.
func (s *Server) intent(q *req) {
	var body struct {
		Text string `json:"text"`
	}
	if !q.decode(&body) {
		return
	}
	q.target = "intent"
	text, ok := userText(q, body.Text, "text")
	if !ok {
		return
	}
	q.args = map[string]any{"text": text}
	in, err := intent.Parse(text)
	if err != nil {
		q.fail(http.StatusBadRequest, err.Error())
		return
	}
	yes, no := true, false
	var steps []step
	var reply string
	out := map[string]any{}
	switch in.Action {
	case intent.Pause:
		steps, reply = []step{{name: "pause"}}, "Paused"
	case intent.Resume:
		steps, reply = []step{{name: "play"}}, "Playing"
	case intent.Next:
		steps, reply = []step{{name: "skip_next"}}, "Next"
	case intent.Previous:
		steps, reply = []step{{name: "skip_prev"}}, "Previous"
	case intent.Shuffle:
		steps, reply = []step{{"set_shuffle", commandArgs{Enabled: &in.On}}}, "Shuffle off"
		if in.On {
			reply = "Shuffle on"
		}
	case intent.Repeat: // two commands, in the order Soloist needs (AGENTS.md)
		track, ctx := step{"set_repeat_track", commandArgs{Enabled: &no}}, step{"set_repeat_context", commandArgs{Enabled: &no}}
		switch in.Mode {
		case "off":
			steps = []step{track, ctx}
		case "all":
			ctx.args.Enabled = &yes
			steps = []step{track, ctx}
		case "one":
			track.args.Enabled = &yes
			steps = []step{ctx, track}
		}
		reply = "Repeat " + in.Mode
	case intent.Volume, intent.VolumeUp, intent.VolumeDown:
		v, now := in.Level, s.state.Snapshot().Volume
		if in.Action == intent.VolumeUp {
			if v = min(now+volumeStep, s.cfg.MaxVolume); v <= now {
				q.fail(http.StatusUnprocessableEntity, "volume is already at the hub's ceiling")
				return
			}
		}
		if in.Action == intent.VolumeDown {
			v = max(now-volumeStep, 0)
		}
		steps, reply = []step{{"set_volume", commandArgs{Volume: &v}}}, "Volume "+strconv.Itoa(v)
	case intent.Play, intent.Queue:
		for _, sc := range []string{auth.Control, auth.Search} { // before asking Spotify
			if !q.id.can(sc) {
				q.fail(http.StatusForbidden, "token lacks scope "+sc)
				return
			}
		}
		r, ok := s.spotifySearch(q, in.Query)
		if !ok {
			return
		}
		best, alts, ok := intent.Pick(in, r)
		if !ok {
			q.fail(http.StatusNotFound, "nothing on Spotify matches \""+in.Query+"\"")
			return
		}
		name, verb := "play", "Playing "
		if in.Action == intent.Queue {
			name, verb = "add_to_queue", "Queued "
		}
		steps, reply = []step{{name, commandArgs{URI: &best.URI}}}, verb+describe(best)
		out["item"], out["alternatives"] = best, alts
	}
	var by string
	for _, st := range steps {
		q.target = st.name
		if by, ok = s.exec(q, st.name, commands[st.name], st.args); !ok {
			return
		}
	}
	out["reply"], out["confirmed"] = reply, by != ""
	q.json(http.StatusAccepted, out)
}

// describe is "Name – Artist, Artist" (or the playlist's owner).
func describe(it webapi.Item) string {
	by := strings.Join(it.Artists, ", ")
	if by == "" {
		by = it.Owner
	}
	if by == "" {
		return it.Name
	}
	return it.Name + " – " + by
}
