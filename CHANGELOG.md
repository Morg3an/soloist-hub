# Changelog

## v1.1.0
- Container image `ghcr.io/morg3an/soloist-hub` (amd64, arm64): one Debian 13 image runs as two containers on the host's network, Soloist from your own mounted download and the hub. `deploy/container/compose.yaml` for Docker and Quadlet units for rootless Podman, both in the release tarball. Brings its own glibc, so Soloist also runs on Ubuntu 22.04 and Debian 12. The release workflow builds it natively per CPU from the published tarball, scans it with Grype, signs it with cosign, and attaches the SBOM and build provenance. The hub's health check is `doctor`.
- `doctor` has a container mode (set by the image) that skips the host checks (units, glibc, AppArmor, sandbox score).
- CI runs the compose file with the fake Soloist (`tools/container-smoke.sh`).
- Releases are drafted first and published only after the image is built, scanned and signed, so a release never points at a missing image.
- Fix: a Soloist reply that arrives after its command timed out no longer counts as the next command's answer (the next command waits one more timeout instead).
- Admin from another device: `soloist-hub cert issue -name pixel` writes a client certificate as a password-protected PKCS#12 file for a phone or browser; `cert list`, `cert revoke -id N`. An admin key or session now also counts from the LAN when the browser presents a valid, unrevoked certificate (an extra factor; it adds no scopes). The server asks for one but never requires it. Spotify sign-in stays on the hub's computer. New table `client_certs` (migration 0003).
- Fix: two processes opening a database that needs migrating (a CLI command and a restarted hub) no longer both run the migration; the second one failed.
- The Podman hub unit doesn't start before `cert init` has run (Podman would otherwise create `tls/` as a container user, which `cert init` can't write to).

## M6 — Hardening & release (v1.0.0)
- Release: `make release VERSION=vX.Y.Z` builds reproducible tarballs for x86_64 and arm64 (binary, `install.sh`, systemd units, README, CHANGELOG, LICENSE) and `SHA256SUMS`. A `vX.Y.Z` tag runs `.github/workflows/release.yml`: build twice and compare, tests, SPDX SBOM (Syft) scanned by Grype, cosign keyless signatures on every file, GitHub build provenance, then the GitHub release.
- `install.sh`: no root; installs or upgrades the binary and user units, creates the certificate, starts the hub, adds the Ubuntu AppArmor drop-in only where needed; `--uninstall` keeps your data.
- `soloist-hub doctor`: glibc, units, sandbox and exposure scores, Soloist build expiry, binary hash vs `soloist-hashes.log`, API key, file permissions, certificate, and that Soloist's WebSocket listens on loopback only. Report only; exit 1 on a failure.
- Expiry alerts: `soloist-hub-expiry.timer` runs `soloist-hub expiry-alert` daily and after login: a desktop notification 14 days before the build expires, then daily from 3 days, never twice a day.
- MIT license.
- `soloist-hub version`; release builds report their tag (`make build VERSION=v1.0.0`), others the git revision.
- `data purge` now writes an audit entry (`plays` deleted), like the other CLI writes.
- Checked in VMs: Debian 13 runs both units with the full sandbox. Ubuntu 24.04's AppArmor stops them (`218/CAPABILITIES`), so `deploy/systemd/apparmor-userns.conf` lets them start there with a reduced sandbox (docs/security.md §6).
- mTLS client certificates moved to v1.1; until then `admin` keeps working only on the hub's own computer.

## M5 — Web API search + text control
- Spotify sign-in (`internal/webapi`): PKCE with the standard library, no client secret; the refresh token AES-GCM-sealed in `kv` with a key from a user-scoped systemd credential; access tokens refreshed and rotated in memory. Settings → Spotify account → Connect/Disconnect (admin, on the hub's computer). API: `POST /api/v1/admin/spotify/login`, `DELETE /api/v1/admin/spotify`, `GET /oauth/callback`, `/status` `spotify`. Setup: README step 4.
- Search: `GET /api/v1/search?q=` (`search` scope, 20/min per identity): tracks, albums, playlists and episodes, 5 each, explicit flagged; cached 60 s; Spotify's `Retry-After` honoured. The Access page offers `search` and ticks it by default.
- Text commands: `POST /api/v1/intent` with `internal/intent`, a fixed English grammar (play [album|playlist|song] <name>, queue <name>, pause, resume, next, previous, volume N|up|down, shuffle on|off, repeat off|all|one). Plays the best match and offers alternatives; every command goes through the same allowlist, scopes and volume rails as the buttons.
- Command bar on the dashboard: `/` or Ctrl+K (or the search button on phones) opens it; live search with Play, Queue and Open in Spotify, explicit items badged; Enter runs a text command or plays the best match, with alternatives to fix a wrong guess.
- Library: a sixth view with the connected account's playlists and saved albums (50 at a time, Show more, a filter), Play and Open in Spotify on each. `GET /api/v1/library/playlists|albums` with the `search` scope. Sign-in now asks for `playlist-read-private` and `user-library-read`: connect Spotify again once.
- Exit check passed 2026-12-16 on the real hub (command bar and `curl`).
- CSP `img-src` widened from `i.scdn.co` to `*.scdn.co` and `*.spotifycdn.com` (Spotify's CDNs) so playlist covers show; the hub and dashboard drop any other image URL.

## M4 — Dashboard
Exit check passed 2026-12-15: every view on desktop and on a phone over LAN, pairing a phone by QR code, revoking a key from the Access page.

- `web/`: Svelte 5 + Vite + TypeScript, Bun with a 7-day release cool-down and no install scripts. Pairing screen (code or `shub_` token) and Stage: cover, title, artists, live progress, play/pause/previous/next, Soloist up/down and wake-up banners, spotlight that dims on pause.
- Live data: one `EventSource` on `/api/v1/events`; on events the dashboard re-reads `/api/v1/state` (≤ 2/s).
- Served from the binary (`go:embed`) under `/`: public, Host-checked and rate-limited, not audited (`security.md` §4). No inline scripts or styles; the CSP is unchanged.
- `make build` builds the dashboard first; `make test/lint/sec` add vitest, svelte-check, prettier, semgrep `p/typescript` and `bun audit`; CI installs Bun from `web/.bun-version`.
- `make fake-soloist` (`cmd/fake-soloist`) replays a scrubbed recording for dashboard work without Spotify.
- Stage controls: seek, volume (ceiling tick from `/status` `max_volume`, rises ≤ 20 per step), shuffle, repeat (two commands in Soloist's order), keyboard shortcuts; buttons follow Soloist's `available_actions`.
- "Open in Spotify": opens the track on `open.spotify.com`, built only from a validated URI, in a new tab without opener or referrer.
- App shell: sidebar on desktop, bottom tabs on phones, hash routes, floating player bar on every view but the Stage, cover-colour tint (when the image CDN allows reading pixels), live dot, expiry banner.
- Queue (played before / now / up next, source tags), History (filter, skipped only), Stats (Week/Month/Year, tiles, listening per day with a table view, weekday × hour heatmap, top tracks with covers, top artists), Device (connection, counters, "Stop playing here", Soloist build ring with days left, hub version and uptime, raw state). "Open in Spotify" on every row.
- API: `GET /api/v1/stats/overview`; `/status` adds hub version and start time, upstream counters and the Soloist build from `soloist-hashes.log` (`internal/health`); history and top lists carry `uri` and `cover`. The hub re-reads the full queue (up to 80) after each Soloist queue update, which holds only 10; top lists use the same calendar-day window as the overview.
- Access (admin, on the hub's computer only): pairing codes and access keys with scope checkboxes and a QR code, keys with revoke, signed-in browsers, audit log with a filter. Settings shows the fixed rules read-only. API: `POST /api/v1/admin/pairing-codes`, `GET /api/v1/admin/sessions`, `/status` `you` and `settings`; admin reads moved to the read rate class.
- "Stop playing here" only appears where it works (admin on the hub's computer).
- `make e2e`: the built dashboard against the fake Soloist in headless Firefox (pairing, controls, every view, axe-core accessibility with zero violations at 1280 and 360 px, no sideways scrolling, no console or CSP errors). `make dev`: Vite with hot reload, proxying to the running hub. ESLint in `make lint`. Figtree font, self-hosted.
- Fix: SSE streams were reset 10 s after the last event over HTTP/2 (every browser), so the dashboard kept reconnecting; the write deadline is now cleared after each event.

## M3 — Authenticated gateway
Exit check passed 2026-12-15: loopback token and paired-session control, volume ceiling, admin refused, CSRF/cross-site attempts refused in Firefox, plus the optional phone check over LAN.

- `internal/api`: HTTPS API (TLS 1.3 only, HTTP/2) with the middleware chain from `docs/architecture.md` §3.6: request id, Host allowlist (= cert names, 421), bearer token or session cookie, CSRF on cookie sessions, Origin/`Sec-Fetch-Site` checks, per-identity rate limits, scope check, audit entry for every request. Security headers (CSP, HSTS, nosniff, no-referrer, no-store) on every response.
- Endpoints: `health`, `status`, `state`, `queue`, `events` (SSE, ≤ 4 per identity, credentials re-checked every 25 s), `commands`, `history`, `stats/top-tracks|top-artists`, `session` (login/logout), `admin/tokens`, `admin/audit`.
- Command allowlist with typed arguments, URI checks, volume ceiling (`-max-volume`, default 80) and step limit; commands are confirmed by state events (`confirmed_by`). `admin` only counts from loopback until mTLS (M6).
- `internal/upstream`: `Client.Send`: commands go one at a time through the session goroutine and wait for `command_result`/`error` (3 s).
- `internal/auth` (tokens `shub_`, sessions `shs_`, pairing codes, private CA + server cert), `internal/ratelimit` (`golang.org/x/time/rate` buckets + exponential login lockout), `internal/logx` (log redaction on every slog handler).
- Migration `0002_auth`: `tokens`, `sessions`, `pairing_codes`, `audit_log` (append-only triggers, 90-day retention).
- CLI: `cert init`, `token create|list|revoke`, `pair`; `serve -listen -tls-dir -max-volume`.
- Pairing codes create a hidden token (`<name> (paired)`), so `token revoke` can end a paired device's session; expired sessions and codes are pruned daily, expired tokens 30 days later. Lowering the volume is never limited. `serve` creates a loopback-only certificate when none exists and stops cleanly when the HTTPS server fails. `/status` reports `events_blocked`. One name rule (`auth.ValidName`) for CLI and API. `command_result` confirmed against a real Soloist recording.
- The private CA is name-constrained to private IPs and local names (`cert init -host` refuses others; an older CA is replaced). `serve -listen` takes several addresses on one port, each must be in the certificate, and an absent LAN address (`IP_FREEBIND`) no longer stops the hub.
- `serve` only requires the first `-listen` address; a LAN/VPN address that isn't in the certificate or can't be opened is skipped with an error, so the logger keeps running. The hub unit hides `ca-key.pem` from serve. Docs: pin the home Wi-Fi to Fedora's open zone and make other networks `public`.
- Both systemd units hardened (`ProtectHome=tmpfs`, `PrivateDevices`, kernel protections, empty capability set, `SystemCallFilter=@system-service`, …): `systemd-analyze --user security` soloist 8.0 → 1.5, soloist-hub 7.9 → 1.1. Soloist sees only the PipeWire/Pulse sockets in `/run/user`; the hub unit must keep `-ws`.
- Unit install uses `systemctl --user link` (refuses a missing path; `ln -s "$PWD/…"` from the wrong folder left a dangling link).
- Tests: every route is checked for 401/403/429 and audit entries automatically; CSRF, Origin, bad Host, cookie flags, lockout, volume rails, TLS 1.2 refusal, SSE cap and revocation.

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
