Soloist event fixtures, one JSON frame per line.

- `playback.jsonl`: recorded with `soloist ctl trace` from Soloist 2.0.0.26 (2026-12-14), scrubbed with `scrub.go`.
  The last line, a `command_result`, was recorded on 2026-12-15 by sending `set_shuffle` with its current value.
- `documented.jsonl`: event types not yet seen in a recording, copied from the WebSocket API reference
  (developer.spotify.com/documentation/soloist/reference/websocket-api). Replace with recorded frames when available.
