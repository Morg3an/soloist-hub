# soloist-hub — Milestones

Each milestone ends with something that **runs** and a short demo note in `CHANGELOG.md`.
Effort estimates assume evenings/weekends alongside a full-time job.

```
M0 ─► M1 ─► M2 ─► M3 ─► M4 ─► M5 ─► M6
svc   core  logger gateway UI  search hardening
                         (M4 can start mock-driven during M3)
```

---

## M0 — Foundations (≈ 2–3 days)

**Goal:** Soloist runs as a reliable service; repo is set up the secure way from commit 1.

Deliverables
- `deploy/systemd/soloist.service` (fixed `--ws 127.0.0.1:9090`, `RestartPreventExitStatus=1 10`, API key via `setup-api-key`, sandboxing from `security.md` §6)
- Soloist download/verify routine documented and hash log started
- Repo scaffold: `cmd/`, `internal/`, `web/`, `docs/`, `Makefile`, `.editorconfig`, `AGENTS.md` (from `agents.md`)
- CI skeleton: build, `go vet`, `staticcheck`, `govulncheck`, `gitleaks`, `osv-scanner`; Renovate config
- Pre-commit hooks (gitleaks, gofumpt, prettier)

Exit criteria
- `systemctl --user status soloist` healthy across reboot; device visible in Spotify app
- `soloist ctl -w 127.0.0.1:9090 now --json` works
- CI green on an empty `main.go`

---

## M1 — Upstream core & state (≈ 1 week)

**Goal:** the hub reliably mirrors Soloist's state.

Deliverables
- `internal/upstream`: connect, typed decode of all documented events, reconnect w/ backoff+jitter, resync (`get_state`, `get_queue`) on reconnect, frame size limits
- `internal/bus` with bounded subscribers + drop metrics
- `internal/state` snapshot + position interpolation
- `soloist-hub watch` CLI: pretty live view in the terminal (a fancier `soloist ctl trace`)
- Fake Soloist server for tests (`internal/upstream/fakesoloist`) replaying recorded event fixtures

Exit criteria
- Kill/restart Soloist 10× during playback → hub recovers every time, state correct after resync
- ≥ 80 % coverage on `upstream` and `state`; `go test -race` clean

---

## M2 — Listening logger (≈ 1 week)

**Goal:** accurate personal listening history.

Deliverables
- `internal/store` with embedded migrations (`tracks`, `plays`, `kv`)
- `internal/logger` sessioniser (play/skip/seek rules from `architecture.md` §3.4)
- CLI: `soloist-hub stats top --days 30`, `soloist-hub history --limit 20`, `soloist-hub data export --format csv|json`, `data purge`
- Table-driven tests for edge cases: pause across midnight, seek back/forward, skip at 29 s vs 31 s, autoplay source, upstream drop mid-track, podcast episodes

Exit criteria
- One week of real listening logged with no duplicate/phantom plays (spot-checked against Spotify's own recently-played)

---

## M3 — Authenticated gateway (≈ 2 weeks), core security milestone

**Goal:** safe control from this host, and optionally from a phone over LAN/VPN (opt-in,
`security.md` §5).

Deliverables
- HTTPS server (TLS 1.3, self-signed CA from `cert init`), Host allowlist, security headers
- Tokens + scopes + `token create|list|revoke`; pairing codes; session cookies + CSRF
- Command allowlist, scope mapping, volume ceiling, rate limits, audit log
- Endpoints: `health`, `status`, `state`, `queue`, `events` (SSE), `commands`, `history`, `stats/*`, `admin/*`
- `soloist-hub.service` user unit (already added in M2 for the logger; M3 adds the HTTPS listener to it)
- Security test suite: 401/403/429 per endpoint, CSRF rejection, Origin rejection, DNS-rebinding (bad Host), cookie flags, rate-limit behaviour, audit entries written
- `security.md` reviewed against the implementation

Exit criteria
- From this host over loopback (`https://127.0.0.1:8443`), a `control`-scoped token or paired session controls playback; the same credential cannot raise volume beyond the ceiling or call admin
- `semgrep`, `gosec`, `trivy fs` clean; manual check with `curl` + browser devtools CSRF attempt fails
- Optional, only if LAN/VPN access is switched on: the same control check from a phone

---

## M4 — Dashboard (≈ 2 weeks, can overlap M3 using a mock API) — done

**Goal:** a Spotify-feeling control room with a Soloist identity (see `ui.md`).

Deliverables
- Svelte 5 + Vite + TS app embedded via `go:embed`
- Views: Now Playing, Queue, Stats, History, Device & Health, Tokens/Security (admin), Settings
- SSE client with reconnect + snapshot reconciliation; smooth progress via interpolation
- Strict CSP verified, no third-party runtime requests except Spotify cover CDN
- e2e for login/pairing, controls, queue, stats (headless Firefox, `make e2e`); accessibility checked with axe-core, the engine behind Lighthouse's score, with zero violations instead of a ≥ 95 score

Slices (each one reviewable on its own; target look: sidebar, floating player bar, Stats and Device pages as in the 2026-12-15 reference photos, under `ui.md`'s rules)
1. Done: `web/` scaffold, embedded serving, pairing screen, Stage with play/pause/prev/next.
2. Done: Stage controls (seek, volume with the ceiling tick and +20 rule, shuffle, repeat, keyboard), "Open in Spotify", `max_volume` in `/status`; fix: SSE streams no longer reset after 10 s idle over HTTP/2.
3. Done: App shell + Queue: hash routes (`#/stage`, `#/queue`, …), sidebar on desktop and bottom tabs on phones, floating player bar on every view (cover, title, transport, progress, shuffle, repeat, volume), live dot in the sidebar, cover-colour gradient behind the app. Queue: "Played before" (collapsed), Now, Up next (≤ 80) with source tags, "Open in Spotify" per row.
4. Done: Stats + History: new `read` endpoint `stats/overview` (listened, plays, skipped %, sources, minutes per day, weekday × hour heatmap), rate-limited, audited and tested for 401/403/429; covers and URIs on history and top lists. Week / Month / Year switch, "Listening per day" bars with "Show as a table", "When you listen" heatmap, top tracks and artists shelves with covers. History: list with covers, badges and filters.
5. Done: Device & Health: `/status` gains hub version and uptime, upstream reconnects, events received and unreadable frames, Soloist version, build date and expiry (`internal/health`, read from `soloist-hashes.log`). Expiry ring gauge, warn/expired banners, "Stop playing here" (`deactivate`, admin, with a confirm step), raw state inspector.
6. Done: Access + Settings (admin, loopback only; hidden elsewhere): "Let something in" with a pairing code (new admin endpoint `POST /api/v1/admin/pairing-codes`, countdown, QR link for a phone) or an access key (shown once with a QR code, "I've copied it"), scope checkboxes with plain descriptions; keys table with revoke; signed-in browsers (`GET /api/v1/admin/sessions`); audit log viewer with a filter. Settings shows the ceiling and the fixed rules read-only (`/status` `settings`). Not done: audit export, ending one session without revoking its key, client certificates (v1.1).
7. Done: Finish: `make e2e` (headless Firefox over WebDriver BiDi against `make fake-soloist`: pairing, controls, every view, axe-core with zero violations at 1280 and 360 px, no sideways scrolling at 360 px, no console or CSP errors; no Playwright, no browser download), `make dev` (Vite proxy to the running hub), ESLint in `make lint`, Figtree font.

Not in M4: lyrics (no licensed source; never scraped), the Spotify app's own library sidebar and Connect device picker (need the Web API: see M5).

Exit criteria
- Dashboard usable on desktop and at phone width (360 px, ready for a phone if LAN access is ever switched on); all controls work through the gateway with proper scopes

---

## M5 — Web API search + text control (≈ 1–2 weeks) — done

**Goal:** "type what you want to hear".

Deliverables
- `internal/webapi`: PKCE login, encrypted refresh token, search, metadata. Decided 2026-12-15: standard library (no `golang.org/x/oauth2`), key from a user-scoped systemd credential, Spotify app on the Personal tier with redirect `https://127.0.0.1:8443/oauth/callback` (`architecture.md` §3.7)
- `internal/intent`: deterministic grammar + tests
- Endpoints `search`, `intent`; dashboard command bar (`/` or `Ctrl+K`)
- Rate limiting + caching for Web API calls
- Library view (`playlist-read-private`, `user-library-read`): your playlists and saved albums, "play" and "Open in Spotify" on each

Slices
1. Done: Spotify sign-in: `internal/webapi` (PKCE, sealed refresh token in `kv`, access token refresh with rotation), `POST /api/v1/admin/spotify/login`, `DELETE /api/v1/admin/spotify`, `GET /oauth/callback` (loopback, single-use state), `/status` `spotify`, Settings "Spotify account" with Connect/Disconnect, README setup (systemd credential + drop-in).
2. Done: Search: `GET /api/v1/search` (`search` scope, 20/min, 60 s cache, `Retry-After`), offered as a scope on the Access page. API and `curl` only; the UI comes with the command bar.
3. Done: Intent: `internal/intent` grammar and `POST /api/v1/intent`.
4. Done: Command bar on the dashboard (`/`, Ctrl+K, phone search button; live search, Enter runs `/intent`), playlist covers from Spotify's other image CDNs allowed by the CSP.
Exit check passed 2026-12-16: "play <album>", "queue <track>", "volume 30" and "next" from the command bar and from `curl` on the real hub.
5. Done: Library view: `GET /api/v1/library/playlists|albums` (`search` scope, search/intent rate class, 50 per page), a sixth tab with a filter and Show more; sign-in asks for `playlist-read-private` and `user-library-read` (Connect Spotify again once). Decided 2026-12-16: `search` scope, sixth phone tab, 50 at a time, playlists + saved albums + filter (no saved podcasts).

Decided 2026-12-15 (answers to the slice 2–5 questions):
- Search shows tracks, albums, playlists and episodes (no artists: Soloist can't play one), 5 per kind, no market filter (everything in the catalogue; a region-locked result fails at Play with Soloist's error). Explicit results are shown with an E badge. The search text is stored in the audit log.
- `search` is ticked by default on the Access page, with read, control and volume. Existing keys keep their scopes: devices are paired again to get `search` (scopes never grow silently).
- Text commands, English only: play [album|playlist|song] X, play (resume), queue X, pause, resume, next, previous, volume N, volume up/down (±10), shuffle on/off, repeat off/all/one. No seek.
- "play X": a keyword decides the kind; without one, an album or playlist whose name is exactly X wins, else the top song. It plays the best match at once and the reply lists 2–3 alternatives. "queue X" searches songs only (Soloist queues songs only).
- Each text command needs the scopes of what it does: `control` for playback, `volume` for volume, `control` + `search` for play X / queue X; the volume ceiling and step rule apply as for the buttons.
- Command bar: `/` and Ctrl+K on desktop, a search button in the phone top bar (tabs stay at five); live results after a pause in typing, Enter runs a command or plays the top result; no history kept; rows have Play, Queue (songs only) and Open in Spotify.

Exit criteria
- "play <album>", "queue <track>", "volume 30", "next" work end-to-end from the dashboard and via `curl`

---

## M6 — Hardening & release (≈ 1 week)

Status (2026-12-18): `v1.0.0` released and verified (cosign signatures, build provenance, a clean-clone rebuild with identical `SHA256SUMS`). Open: the fresh-install check. Audit: no finding scored 7+; fixed 3 smaller ones. Real-systemd VMs: Debian 13 full sandbox; Ubuntu 24.04 needs `apparmor-userns.conf` (reduced sandbox). `install.sh` + `doctor` + the hub passed in containers of Fedora 39/45, Ubuntu 24.04, Debian 13, Arch, openSUSE Tumbleweed/Leap 16, AlmaLinux/Rocky/CentOS Stream 10. Local release build reproducible (two builds, same SHA256SUMS); SBOM Grype-clean. arm64: built, not run on hardware.

Deliverables (v1.0.0)
- Audit of the whole repo; every finding scored 7+ (of 10) fixed before release
- `soloist-hub version`, set from the release tag
- `soloist-hub doctor`, report only, exit 0/1 (hash log, expiry countdown, glibc, user units, unit sandbox score, port exposure check)
- Expiry alerting: desktop notification via `notify-send`, 14 days before, then daily for the last 3 days; at most once a day
- `install.sh` in the release tarball (no root: `~/.local/bin` + linked user units; `--uninstall` keeps the data)
- Release pipeline on a `v*` tag: x86_64 + arm64 tarballs, checksums, reproducible build, SBOM (Syft), vuln scan of SBOM (Grype), signed artifacts (cosign keyless) + GitHub build provenance
- README: supported distros (glibc ≥ 2.38 for Soloist, systemd user services), install, verify

Decisions (2026-12-18)
- Distros: Fedora 39+, Ubuntu 24.04+ and Ubuntu-based, Debian 13+, Arch and Arch-based, openSUSE Tumbleweed / Leap 16, RHEL 10 family; each checked in a container, systemd units on Fedora and an Ubuntu VM. Not supported: Alpine (musl), no-systemd setups, NixOS, Debian 12, Ubuntu 22.04.
- Tarballs only: no .deb/.rpm/AUR in v1.0. Annotated, unsigned git tag; the artifacts carry the signatures.

Exit criteria
- `v1.0.0` tagged; artifacts verify with `cosign verify-blob`; fresh-machine install from README in < 15 min

Moved to v1.1: mTLS client certs (`cert issue|revoke`, required for admin over LAN), demo GIF and write-up, a Docker image.

---

## v1.1 — Container image, mTLS
Container image (decided 2026-12-18):
- One Debian 13 slim image, two containers on the host's network (Spotify Connect needs mDNS): Soloist from the user's own mounted binary, never in the image, and the hub. Pulse socket for sound. Compose for Docker, Quadlet units for rootless Podman. Linux only.
- GHCR, amd64 and arm64 built on native runners from the published tarball; cosign keyless, provenance, SBOM, Grype (fixable high fails).
- Expiry: the hub's health check is `doctor` (container mode); no desktop notifications from containers.
- Checks: Docker and rootless Podman on Fedora (fake Soloist; real Soloist starts), CI compose smoke test.

mTLS (2026-12-19): `cert issue|list|revoke`, PKCS#12 written with the standard library, a client certificate as an extra factor for admin over LAN, checked per request against `client_certs`; CLI only.

Still to do: demo GIF and write-up.

Exit criteria
- `v1.1.0` tagged; image verifies with `cosign verify`; compose and Quadlet installs work from the README

---

## Stretch / future
| Idea | Notes |
|---|---|
| Voice control | Local STT (whisper.cpp) → `/intent` with a dedicated scoped token |
| LLM chat control | Agent calls `/intent` only; never gets admin; tool schema = allowlist |
| Raspberry Pi deployment | aarch64 build, Debian trixie+, DAC HAT; hub binary unchanged |
| Hardware remote | ESP32 buttons/rotary encoder → mTLS client cert |
| E-ink / LED now-playing | SSE consumer with `read` token |
| Multi-room | Several Soloist instances, one hub per room + aggregator |
| Upstream contributions | Track/upvote Soloist issues #4, #6, #14, #24, #31, #36, #37 |
