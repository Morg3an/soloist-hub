package upstream

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Event is anything the upstream client publishes: decoded Soloist events plus
// Connected/Disconnected. Consumers type-switch on the concrete value.
type Event interface{ isEvent() }

// Entity is Soloist's envelope for tracks, episodes, albums, artists, playlists, …
type Entity struct {
	URI         string      `json:"uri"`
	EntityType  string      `json:"entity_type"`
	Decorations Decorations `json:"decorations"`
}

type Decorations struct {
	Identity       Identity       `json:"identity"`
	VisualIdentity VisualIdentity `json:"visual_identity"`
	Parent         *Ref           `json:"parent,omitempty"`
	Creators       []Ref          `json:"creators,omitempty"`
	Playback       Playback       `json:"playback"`
}

type Identity struct {
	Name string `json:"name"`
}

type VisualIdentity struct {
	Cover []Image `json:"cover"`
}

type Image struct {
	URL  string `json:"url"`
	Size string `json:"size"`
}

// Ref wraps a related entity (a track's album in Parent, its artists in Creators).
type Ref struct {
	Entity Entity `json:"entity"`
}

type Playback struct {
	DurationMs     int64    `json:"duration_ms"`
	ContentRatings []string `json:"content_ratings"` // e.g. "explicit"
}

// Position is valid at TimestampMs (Soloist's wall clock, Unix ms). Speed 0 = not advancing.
type Position struct {
	PositionMs  int64   `json:"position_ms"`
	TimestampMs int64   `json:"timestamp_ms"`
	Speed       float64 `json:"speed"`
}

// At is the position at now: position_ms + (now − timestamp_ms) × speed. Without a timestamp
// or while not advancing it is position_ms.
func (p Position) At(now time.Time) int64 {
	if p.Speed <= 0 || p.TimestampMs <= 0 {
		return p.PositionMs
	}
	return p.PositionMs + int64(float64(max(now.UnixMilli()-p.TimestampMs, 0))*p.Speed)
}

type Options struct {
	Shuffle       bool                       `json:"shuffle"`
	Repeat        string                     `json:"repeat"` // off | context | track
	PlaybackSpeed float64                    `json:"playback_speed"`
	Modes         map[string]json.RawMessage `json:"modes,omitempty"`
}

type QueueEntry struct {
	UID    string `json:"uid"`
	Source string `json:"source"` // context | queue | autoplay
	Item   Entity `json:"item"`
}

type AuthState struct {
	LoggedIn   bool   `json:"logged_in"`
	IsActive   bool   `json:"is_active"`
	DeviceName string `json:"device_name"`
}

type PlaybackState struct {
	Status           string                     `json:"status"`
	Item             Entity                     `json:"item"`
	Context          Entity                     `json:"context"`
	Position         Position                   `json:"position"`
	Volume           int                        `json:"volume"`
	IsActive         bool                       `json:"is_active"`
	Options          Options                    `json:"options"`
	AvailableActions map[string]json.RawMessage `json:"available_actions,omitempty"`
}

type TrackChanged struct {
	Item Entity `json:"item"`
}

type PlaybackChanged struct {
	Status string `json:"status"`
}

type VolumeChanged struct {
	Volume int `json:"volume"`
}

type DeviceChanged struct {
	IsActive   bool   `json:"is_active"`
	DeviceName string `json:"device_name"`
}

type ContextChanged struct {
	Context Entity `json:"context"`
}

type OptionsChanged struct {
	Options Options `json:"options"`
}

type PositionSync struct {
	Position Position `json:"position"`
}

// QueueChanged is both the broadcast (≤ 10 entries) and the reply to get_queue.
type QueueChanged struct {
	Previous []QueueEntry `json:"previous"` // most recent first
	Upcoming []QueueEntry `json:"upcoming"` // next first
}

// CommandResult means the command was dispatched, not applied: confirm via state events.
type CommandResult struct {
	Command string `json:"command"`
}

// ErrorEvent is Soloist's "error" event; it never closes the connection.
type ErrorEvent struct {
	Message string `json:"message"`
}

// Connected is published once a connection has received its first auth_state.
type Connected struct{}

// Disconnected is published when an established connection ends. Cached state is invalid.
type Disconnected struct{ Err error }

func (AuthState) isEvent()       {}
func (PlaybackState) isEvent()   {}
func (TrackChanged) isEvent()    {}
func (PlaybackChanged) isEvent() {}
func (VolumeChanged) isEvent()   {}
func (DeviceChanged) isEvent()   {}
func (ContextChanged) isEvent()  {}
func (OptionsChanged) isEvent()  {}
func (PositionSync) isEvent()    {}
func (QueueChanged) isEvent()    {}
func (CommandResult) isEvent()   {}
func (ErrorEvent) isEvent()      {}
func (Connected) isEvent()       {}
func (Disconnected) isEvent()    {}

// ErrUnknownEvent is returned by Decode for event types this hub doesn't know yet.
var ErrUnknownEvent = errors.New("unknown soloist event type")

var decoders = map[string]func([]byte) (Event, error){
	"auth_state":       as[AuthState]("logged_in", "is_active", "device_name"),
	"playback_state":   as[PlaybackState]("status"),
	"track_changed":    as[TrackChanged]("item"),
	"playback_changed": as[PlaybackChanged]("status"),
	"volume_changed":   as[VolumeChanged]("volume"),
	"device_changed":   as[DeviceChanged]("is_active", "device_name"),
	"context_changed":  as[ContextChanged]("context"),
	"options_changed":  as[OptionsChanged]("options"),
	"position_sync":    as[PositionSync]("position"),
	"queue_changed":    as[QueueChanged](),
	"command_result":   as[CommandResult]("command"),
	"error":            as[ErrorEvent]("message"),
}

// Decode parses one Soloist text frame. Unknown fields are ignored (Spotify may add some);
// required fields must be present and values in range.
func Decode(data []byte) (Event, error) {
	var head struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(data, &head); err != nil {
		return nil, fmt.Errorf("decode soloist frame: %w", err)
	}
	dec, ok := decoders[head.Type]
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrUnknownEvent, head.Type)
	}
	ev, err := dec(data)
	if err != nil {
		return nil, fmt.Errorf("decode %s: %w", head.Type, err)
	}
	return ev, nil
}

func as[T Event](required ...string) func([]byte) (Event, error) {
	return func(data []byte) (Event, error) {
		var raw map[string]json.RawMessage
		if err := json.Unmarshal(data, &raw); err != nil {
			return nil, err
		}
		for _, k := range required {
			if v, ok := raw[k]; !ok || string(v) == "null" {
				return nil, fmt.Errorf("missing field %q", k)
			}
		}
		var ev T
		if err := json.Unmarshal(data, &ev); err != nil {
			return nil, err
		}
		if v, ok := any(ev).(interface{ validate() error }); ok {
			if err := v.validate(); err != nil {
				return nil, err
			}
		}
		return ev, nil
	}
}

func validStatus(s string) error {
	switch s {
	case "idle", "playing", "paused", "buffering":
		return nil
	}
	return fmt.Errorf("invalid status %q", s)
}

func validVolume(v int) error {
	if v < 0 || v > 100 {
		return fmt.Errorf("volume %d out of range 0-100", v)
	}
	return nil
}

func (p Position) validate() error {
	if p.Speed < 0 || p.PositionMs < 0 {
		return fmt.Errorf("invalid position (position_ms %d, speed %v)", p.PositionMs, p.Speed)
	}
	return nil
}

func (e PlaybackState) validate() error {
	return errors.Join(validStatus(e.Status), validVolume(e.Volume), e.Position.validate())
}
func (e PlaybackChanged) validate() error { return validStatus(e.Status) }
func (e VolumeChanged) validate() error   { return validVolume(e.Volume) }
func (e PositionSync) validate() error    { return e.Position.validate() }

// command is a client→Soloist frame. Only the hub builds these (AGENTS.md hard rule 1).
type command struct {
	Type       string `json:"type"` // always "command"
	Command    string `json:"command"`
	Limit      int    `json:"limit,omitempty"`
	URI        string `json:"uri,omitempty"`
	PositionMs *int64 `json:"position_ms,omitempty"`
	Volume     *int   `json:"volume,omitempty"`
	Enabled    *bool  `json:"enabled,omitempty"`
}
