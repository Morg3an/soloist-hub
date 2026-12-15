package api

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"time"

	"soloist-hub/internal/auth"
	"soloist-hub/internal/bus"
	"soloist-hub/internal/upstream"
)

// commandSpec is one row of the command allowlist (keep in sync with docs/architecture.md
// §3.6, AGENTS.md rule 4). arg is the single argument the command takes ("" = none).
type commandSpec struct {
	scope    string
	arg      string
	optional bool
	confirm  []string // state events that show the command took effect
}

var commands = map[string]commandSpec{
	"play":               {auth.Control, "uri", true, []string{"playback_changed", "track_changed", "context_changed"}},
	"pause":              {auth.Control, "", false, []string{"playback_changed"}},
	"skip_next":          {auth.Control, "", false, []string{"track_changed"}},
	"skip_prev":          {auth.Control, "", false, []string{"track_changed", "position_sync"}},
	"seek":               {auth.Control, "position_ms", false, []string{"position_sync"}},
	"set_shuffle":        {auth.Control, "enabled", false, []string{"options_changed"}},
	"set_repeat_context": {auth.Control, "enabled", false, []string{"options_changed"}},
	"set_repeat_track":   {auth.Control, "enabled", false, []string{"options_changed"}},
	"add_to_queue":       {auth.Control, "uri", false, []string{"queue_changed"}},
	"set_volume":         {auth.Volume, "volume", false, []string{"volume_changed"}},
	"activate":           {auth.Admin, "", false, []string{"device_changed"}},
	"deactivate":         {auth.Admin, "", false, []string{"device_changed"}},
}

const maxVolumeStep = 20 // per call when turning it up, unless admin

var (
	playURI  = regexp.MustCompile(`^spotify:(track|album|playlist|episode):[0-9A-Za-z]{22}$`)
	trackURI = regexp.MustCompile(`^spotify:track:[0-9A-Za-z]{22}$`)
)

type commandArgs struct {
	URI        *string `json:"uri"`
	PositionMs *int64  `json:"position_ms"`
	Volume     *int    `json:"volume"`
	Enabled    *bool   `json:"enabled"`
}

// set lists the arguments present, by wire name.
func (a commandArgs) set() []string {
	var out []string
	for name, present := range map[string]bool{"uri": a.URI != nil, "position_ms": a.PositionMs != nil, "volume": a.Volume != nil, "enabled": a.Enabled != nil} {
		if present {
			out = append(out, name)
		}
	}
	return out
}

func (s *Server) command(q *req) {
	var body struct {
		Command string      `json:"command"`
		Args    commandArgs `json:"args"`
	}
	if !q.decode(&body) {
		return
	}
	spec, ok := commands[body.Command]
	if len(body.Command) <= 64 {
		q.target = body.Command
	}
	if !ok {
		q.fail(http.StatusBadRequest, "command not allowed")
		return
	}
	q.args = map[string]any{}
	if by, ok := s.exec(q, body.Command, spec, body.Args); ok {
		q.json(http.StatusAccepted, map[string]any{"dispatched": true, "confirmed": by != "", "confirmed_by": by})
	}
}

// exec runs one allowlisted command for q's caller, as /commands and /intent both do: rate
// limit, scope, safety rails, send, then wait for the confirming event (by, "" if none came).
// When ok is false it has written the error response.
func (s *Server) exec(q *req, name string, spec commandSpec, a commandArgs) (by string, ok bool) {
	lim := s.control
	if name == "set_volume" {
		lim = s.volume
	}
	if q.rateLimited(lim, q.id.key) {
		return "", false
	}
	if !q.id.can(spec.scope) {
		q.fail(http.StatusForbidden, "token lacks scope "+spec.scope+adminHint(q, spec.scope))
		return "", false
	}
	cmd, status, msg := s.buildCommand(q, name, spec, a)
	if status != 0 {
		q.fail(status, msg)
		return "", false
	}

	sub := s.bus.Subscribe(64, bus.Drop) // before sending, so the confirming event can't slip by
	defer s.bus.Unsubscribe(sub)
	// Bounded: during a reconnect Send waits for the new session rather than failing at once.
	sctx, cancel := context.WithTimeout(q.r.Context(), 5*time.Second)
	defer cancel()
	if err := s.up.Send(sctx, cmd); err != nil {
		var se *upstream.SoloistError
		switch {
		case errors.Is(err, upstream.ErrNotConnected):
			q.fail(http.StatusServiceUnavailable, "soloist is not connected")
		case errors.Is(err, upstream.ErrNoAck), errors.Is(err, context.DeadlineExceeded):
			q.fail(http.StatusGatewayTimeout, "soloist did not acknowledge the command")
		case errors.As(err, &se):
			q.fail(http.StatusBadGateway, se.Error())
		case errors.Is(err, context.Canceled):
			q.status = 499 // client went away; audited, nothing to write
		default:
			s.log.Error("send command", "err", err, "request_id", q.rid)
			q.fail(http.StatusBadGateway, "sending the command failed")
		}
		return "", false
	}
	// command_result only means Soloist dispatched the command: wait briefly for the state
	// event that shows it took effect. shortcut: any event of the expected type counts, even
	// one caused by something else at the same moment; fine for a single household.
	by = s.awaitConfirm(q.r.Context(), sub, spec.confirm)
	q.args["confirmed_by"] = by
	return by, true
}

// buildCommand validates the arguments and safety rails; status 0 means ok. It also adds to
// q.args for the audit log (arguments are URIs and numbers, never secrets).
func (s *Server) buildCommand(q *req, name string, spec commandSpec, a commandArgs) (upstream.Command, int, string) {
	for _, got := range a.set() {
		if got != spec.arg {
			return upstream.Command{}, http.StatusBadRequest, name + " does not take " + got
		}
	}
	if spec.arg != "" && !spec.optional && len(a.set()) == 0 {
		return upstream.Command{}, http.StatusBadRequest, name + " needs args." + spec.arg
	}
	cmd := upstream.Command{Name: name, PositionMs: a.PositionMs, Volume: a.Volume, Enabled: a.Enabled}
	switch {
	case a.URI != nil:
		re := playURI
		if name == "add_to_queue" {
			re = trackURI // Soloist queues tracks only
		}
		if !re.MatchString(*a.URI) {
			return upstream.Command{}, http.StatusBadRequest, "invalid uri for " + name
		}
		cmd.URI = *a.URI
		q.args["uri"] = cmd.URI
	case a.PositionMs != nil:
		d := s.state.Snapshot().Item.Decorations.Playback.DurationMs
		if *a.PositionMs < 0 || (d > 0 && *a.PositionMs > d) || *a.PositionMs > int64(24*time.Hour/time.Millisecond) {
			return upstream.Command{}, http.StatusBadRequest, "position_ms out of range"
		}
		q.args["position_ms"] = *a.PositionMs
	case a.Enabled != nil:
		q.args["enabled"] = *a.Enabled
	case a.Volume != nil:
		v := *a.Volume
		q.args["volume"] = v
		if v < 0 || v > 100 {
			return upstream.Command{}, http.StatusBadRequest, "volume must be 0-100"
		}
		snap := s.state.Snapshot()
		if !snap.Connected || !snap.LoggedIn {
			return upstream.Command{}, http.StatusServiceUnavailable, "soloist is not connected"
		}
		if v <= snap.Volume {
			break // turning it down is always allowed
		}
		if v > s.cfg.MaxVolume {
			return upstream.Command{}, http.StatusUnprocessableEntity, "volume above the hub's ceiling"
		}
		if v-snap.Volume > maxVolumeStep && !q.id.can(auth.Admin) {
			return upstream.Command{}, http.StatusUnprocessableEntity, "volume step larger than " + strconv.Itoa(maxVolumeStep)
		}
	}
	return cmd, 0, ""
}

func (s *Server) awaitConfirm(ctx context.Context, sub *bus.Sub[upstream.Event], want []string) string {
	timeout := time.NewTimer(s.confirmTimeout)
	defer timeout.Stop()
	for {
		select {
		case ev, ok := <-sub.C:
			if !ok {
				return "" // subscriber dropped: too many events to tell
			}
			for _, w := range want {
				if eventName(ev) == w {
					return w
				}
			}
		case <-timeout.C:
			return ""
		case <-ctx.Done():
			return ""
		}
	}
}
