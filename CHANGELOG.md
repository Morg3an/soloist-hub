# Changelog

## M2 — Listening logger
- `internal/store`: SQLite (`modernc.org/sqlite`) with embedded, versioned migrations (`tracks`, `plays`, `kv`), `0600` file, history/top/export/purge queries.
- `internal/logger`: sessioniser for plays, skips, seeks, repeat-one, upstream drops and phantom sessions (rules in `docs/architecture.md` §3.4), saving the open play on shutdown.
- CLI: `serve`, `history`, `stats top`, `data export -format csv|json` (formula-injection safe), `data purge -yes`.
- `deploy/systemd/soloist-hub.service` (brought forward from M3 so the logger can run for the exit criterion week).
- Audit fixes: fresh-install folders created before the units start (exit 226), logger interpolates position anchors (no false skips/splits on old anchors) and finishes saves and buffered events on shutdown, CI runs the full `make lint test sec` via `tools/install-release-tools.sh`.
- Renovate cool-down raised to 7 days for all managers (semgrep `renovate-missing-minimum-release-age`).
- Demo: `soloist-hub history` → `2026-12-14 23:51  play  1:03  <track> — <artist>`.

## M1 — Upstream core & state
- `internal/upstream`: Soloist WS client: typed, validated decoding of all 12 documented events, reconnect with backoff + jitter (250 ms → 30 s), resync (`get_state`, `get_queue` 80) on every connect/login, 1 MiB frame limit, loopback-only address checks, port discovery from the data dir.
- `internal/bus` (Drop/Block subscribers, drop/block counters), `internal/state` (snapshot + position interpolation), `internal/clock`.
- `internal/upstream/fakesoloist` + scrubbed fixtures recorded from Soloist 2.0.0.26; `scrub.go` for future recordings.
- `soloist-hub watch`: live one-line view in the terminal.
- Demo: `./bin/soloist-hub watch` shows one live line: status, track, artist, volume, shuffle, repeat, next track and position (`2:49 / 3:50`).

## M0 — Foundations (in progress)
- Repo scaffold (`cmd/`, `internal/`, `web/`, `docs/`), empty `main.go`, Makefile, CI skeleton, Renovate, pre-commit, gitleaks rules.
- `deploy/systemd/soloist.service`: Soloist pinned to `127.0.0.1:9090`, exits 1/10 not restarted, sandboxed, device name = hostname, API key via `setup-api-key` (no `-k`, closes R2).
- CI runs `make test`.
- Soloist hash log started: 2.0.0.26 (build 2026-12-14, expires 2027-03-14).
- Demo: _pending — `systemctl --user status soloist` across a reboot + `soloist ctl -w 127.0.0.1:9090 now --json`._
