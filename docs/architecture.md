# soloist-hub — Architecture

> One process that owns the connection to Spotify Soloist and turns its unauthenticated,
> loopback-only WebSocket into a secure, observable, multi-client service.

## 1. Goals

| # | Goal | Delivered by |
|---|------|--------------|
| G1 | Control Soloist from a phone / another room **safely** | Gateway API (auth, scopes, allowlist, rate limits, audit) |
| G2 | Keep a personal listening history and stats | Listening logger (SQLite) |
| G3 | Search the catalog and play by text (later voice) | Web API adapter + intent parser |
| G4 | See everything Soloist exposes in one place | Embedded dashboard (Svelte) |

### Non-goals
- Redistributing the Soloist binary (forbidden by Spotify — the hub only *points at* an installed `soloist`).
- Multi-tenant / public hosting. Personal Access allows sharing with up to 5 users; design for 1–5.
- Audio processing. Soloist exposes no audio data; the hub never touches PCM.

## 2. System context

```
                 ┌───────────────────────── Fedora host ─────────────────────────┐
  Phone / laptop │                                                               │
  browser / CLI ─┼─HTTPS──► soloist-hub ──ws://127.0.0.1:9090──► soloist daemon ─┼──► Spotify cloud
  (LAN or VPN)   │            │   ▲                                  │            │
                 │            │   └── SQLite (hub.db)                └─► PipeWire ─► speakers/DAC
                 │            └──HTTPS──► api.spotify.com (Web API, OAuth PKCE)  │
                 └───────────────────────────────────────────────────────────────┘
  Spotify mobile/desktop apps ──Spotify Connect──► soloist daemon (unchanged, still works)
```

Trust boundaries (detailed in `security.md`):
1. **Network → hub** (untrusted clients; everything authenticated)
2. **hub → Soloist WS** (loopback; Soloist itself has no auth — the hub is the only *intended* client)
3. **hub → Spotify Web API** (OAuth tokens, outbound TLS)
4. **hub → disk** (SQLite, secrets, TLS keys)

## 3. Components

```
cmd/soloist-hub/            main, CLI subcommands (serve, token, cert, doctor, migrate)
internal/
  upstream/                 Soloist WS client: connect, reconnect, send, decode events
  bus/                      in-process pub/sub (typed events, bounded per-subscriber buffers)
  state/                    materialised "now" model: playback, queue, device, auth, position
  logger/                   play sessioniser → store
  store/                    SQLite access, embedded SQL migrations
  auth/                     tokens (hashed), sessions (cookies), scopes, mTLS identity
  ratelimit/                token-bucket per identity + per command class
  logx/                     log redaction (slog ReplaceAttr)
  api/                      HTTP router, handlers, SSE stream, middleware chain
  webapi/                   Spotify Web API client (PKCE, refresh, search, metadata)
  intent/                   text → command parser ("play X", "queue Y", "volume 40")
  health/                   Soloist health: pid, ws reachability, build expiry
web/                        Svelte 5 + Vite dashboard → built into web/dist, embedded via go:embed
deploy/systemd/             soloist.service, soloist-hub.service (user units)
docs/                       these documents
```

### 3.1 Upstream client (`internal/upstream`)
- Connects to `ws://127.0.0.1:<port>`. Port comes from config (fixed, recommended `9090`), falling back to reading `ws.port` / `ws.addr` from Soloist's data dir (`~/.local/share/soloist` or `$STATE_DIRECTORY`).
- **Single connection**, reconnect with exponential backoff + jitter (250 ms → 30 s cap).
- After every (re)connect: the first frame must be `auth_state` (anything else drops the connection). On every `auth_state` with `logged_in: true` send `get_state` and `get_queue` (limit 80) to resync, and send `get_queue` again after every `queue_changed` broadcast (it holds ≤ 10 entries; the reply, also `queue_changed`, is not answered again); while logged out these would only return an `error` event, so the hub waits for login. Never trust cached state across a reconnect: `state` resets on `Connected`/`Disconnected`.
- Discovery: a configured `addr:port`, or `ws.addr`/`ws.port` re-read from the data dir before every dial (port 0 changes on restart). Only loopback IP literals are accepted, from either source.
- Read limit 1 MiB per frame (oversized → reconnect). Typed decoding with required-field and range checks (status enum, volume 0–100, speed ≥ 0); unknown fields ignored. Unknown event types and invalid frames are counted (`Stats()`, shown in `/status`) and skipped, not fatal.
- Wire format (official WebSocket API reference): client frames are `{"type":"command","command":…, <args>}`; failures come back as `{"type":"error","message":…}` to the sender only and never close the connection. `get_queue` `limit` 0 = all entries.
- **Command correlation caveat:** Soloist's `command_result` carries only the command name (no request id) and means "dispatched", not "applied". The hub therefore:
  - serialises outbound control commands through one goroutine,
  - treats `command_result` as an ack, and
  - confirms effects by watching the resulting state events (`playback_changed`, `volume_changed`, …) with a timeout.

### 3.2 Event bus (`internal/bus`)
- Typed events (`TrackChanged`, `PlaybackChanged`, `PositionSync`, `QueueChanged`, `VolumeChanged`, `DeviceChanged`, `ContextChanged`, `OptionsChanged`, `AuthState`, `UpstreamUp/Down`).
- Generic `bus.Bus[T]`; each subscriber has a bounded channel and a policy. `Drop`: a full subscriber is closed and removed (SSE clients reconnect and get a fresh snapshot; counted in `Dropped()`). `Block`: Publish waits (state, logger; counted in `Blocked()`).

### 3.3 State model (`internal/state`)
- Holds the latest `playback_state` snapshot, patched by incremental events.
- Position interpolation: `pos = position_ms + (now − timestamp_ms) × speed` (speed 0 when paused).
- Exposes `Snapshot()` for API reads and SSE initial frames.

### 3.4 Listening logger (`internal/logger`)
Sessioniser turns the event stream into *plays*:

| Rule | Value (configurable) |
|------|------|
| A play starts | on `track_changed`, or a `playback_state` with an item when none is open |
| Listened time | wall-clock × `speed` between position anchors (`position_sync`, `playback_state`); the jump of a seek never counts, re-listening after a seek back does |
| Counts as **play** (`completed`) | listened ≥ 30 s **or** ≥ 50 % of `duration_ms` |
| Counts as **skip** | another track started before the play threshold, and the session was seen from its start (≤ 5 s); a track joined mid-way is never a skip |
| Seek | reported position > 2 s off the expected one; counted in `plays.seeks` |
| Repeat-one | a jump to < 5 s from ≥ 90 % of the track ends the play and starts a new one |
| Upstream drop | the session is suspended; if the same track is playing on resync it continues (position gained while disconnected counts as listened), otherwise it ends at the disconnect time |
| Phantom | a session with < 1 s listened that isn't a skip is dropped (e.g. Soloist restoring a paused session after a restart) |
| Shutdown | the open session is saved |
| Source | `context` / `queue` / `autoplay`, from the matching entry in the last `queue_changed` seen *before* the track changed (Soloist sends the new queue after `track_changed`); `''` if unknown |

Also persists track metadata (name, creators, album, cover URLs, duration, explicit) once per URI.

### 3.5 Store (`internal/store`)
SQLite (pure Go, `modernc.org/sqlite`), WAL mode, `foreign_keys=ON`, `STRICT` tables, times as Unix ms. Migrations are embedded `migrations/NNNN_name.sql` files applied in order in one transaction each, tracked in `PRAGMA user_version`; a database newer than the binary is refused. The file is created `0600` in a `0700` dir. `data purge` deletes plays and tracks, then `VACUUM`s so the rows don't linger in free pages.

```sql
tracks      (uri PK, entity_type, name, album_uri, album_name, creators_json, cover_json,
             duration_ms, explicit, first_seen_at, last_seen_at)
plays       (id PK, track_uri FK, started_at, ended_at, listened_ms, completed BOOL,
             skipped BOOL, seeks, source, context_uri, device_name)
tokens      (id PK, name, hash UNIQUE, scopes, created_at, last_used_at, expires_at, revoked_at)
sessions    (id PK, hash UNIQUE, csrf_hash, token_id FK NULL, name, scopes, created_at,
             last_seen_at, expires_at, ua, ip)          -- pairing creates a hidden token, so token_id is set
pairing_codes (hash PK, scopes, created_at, expires_at, used_at)
audit_log   (id PK, at, actor, actor_kind, action, target, args_json, result, ip)  -- append-only triggers
client_certs(serial PK, name, fingerprint, not_after, revoked_at)
kv          (key PK, value)   -- e.g. web_api refresh token (encrypted), last build expiry
```

### 3.6 Gateway API (`internal/api`)
Default bind `127.0.0.1:8443` (TLS 1.3, cert from `soloist-hub cert init`). LAN exposure is opt-in (`serve -listen 127.0.0.1:8443,<ip>:8443`), see `security.md` §5. Errors are `{"error": "…"}`; every response has `X-Request-Id`.

| Method | Path | Scope | Purpose |
|---|---|---|---|
| GET | `/api/v1/health` | none | liveness only (no details) |
| GET | `/api/v1/status` | `read` | `max_volume` (the ceiling); `hub` version and start time; `upstream` counters (connects, events, unknown, invalid); `soloist` version, build and expiry, read from `soloist-hashes.log` (omitted when unknown); `you` (the caller's name, scopes and whether admin counts here, i.e. on loopback); `settings` (fixed rules shown read-only: volume step, play threshold, sign-in and audit retention, pairing code lifetime); `cert.expires_at` (the HTTPS certificate's end date); `spotify` (`configured`: client ID and key present; `connected`: an account is signed in) |
| GET | `/api/v1/state` | `read` | current snapshot |
| GET | `/api/v1/queue?limit=` | `read` | queue (≤ 80) |
| GET | `/api/v1/events` | `read` | **SSE** stream (snapshot first, then deltas) |
| POST | `/api/v1/commands` | per command | `{ "command": "skip_next", "args": {…} }` |
| GET | `/api/v1/history` | `read` | paged plays |
| GET | `/api/v1/stats/top-tracks`, `/stats/top-artists` `?days=&limit=` | `read` | top lists with `uri` and `cover` (tracks); `days` are calendar days in the hub's time zone, today included, like `stats/overview` |
| GET | `/api/v1/stats/overview?days=` (1–366) | `read` | listened ms, counted plays, skips, plays by source, minutes per day and a weekday × hour heatmap, in the hub's time zone |
| GET | `/api/v1/search?q=` | `search` | Spotify catalogue search with the connected account: `{tracks, albums, playlists, episodes}`, up to 5 each, each `{uri, name, artists?, album?, owner?, explicit?, duration_ms?, image?}`. 400 bad `q` (1–250 characters, no control characters); 503 Spotify not set up, not connected, or rate-limiting the hub (with `Retry-After`); 502 other Spotify errors. `q` is audited |
| GET | `/api/v1/library/playlists?offset=`, `/api/v1/library/albums?offset=` | `search` | the connected account's playlists (owned or followed) and saved albums, 50 per page: `{items, next?}` (items as in search; `next` is the following page's offset). 503 also when the account hasn't granted the Library permissions yet ("connect again"). Search/intent rate class |
| POST | `/api/v1/intent` | the scopes of what the text does (§3.8) | `{ "text": "play lofi beats" }` → 202 `{reply, confirmed, item?, alternatives?}` (`item`/`alternatives`: search items, for play/queue). 400 not understood (the message lists the commands); 404 nothing found; 403/422/503 as `/commands` and `/search`. Search/intent rate class, and each command it sends also counts against control/volume. `text` is audited |
| POST | `/api/v1/session` | — | `{"token"}` or `{"code", "name"?}` → session cookie + `csrf_token` |
| DELETE | `/api/v1/session` | any | log out |
| GET/POST | `/api/v1/admin/tokens` | `admin` (loopback until v1.1) | list / create (`{"name","scopes","expires_days"}`, secret shown once) |
| DELETE | `/api/v1/admin/tokens/{id}` | `admin` | revoke (ends its sessions) |
| GET | `/api/v1/admin/audit?limit=&changes=1` | `admin` | newest audit entries; `changes=1` leaves out successful reads (`GET` with a 2xx result), which are most of the log |
| POST | `/api/v1/admin/pairing-codes` | `admin` | `{"scopes"}` → a single-use code (5 min) and `urls`: the hub's non-loopback addresses with the code after `#/pair/`, for a QR code. The code is never audited, only its scopes |
| GET | `/api/v1/admin/sessions` | `admin` | signed-in browsers that still work (name, browser, IP, last seen, `current`), by the same rule as sign-in |

| POST | `/api/v1/admin/spotify/login` | `admin` | starts a Spotify sign-in: `{"url"}` of Spotify's consent page (PKCE challenge and a single-use `state`, 10 min) |
| DELETE | `/api/v1/admin/spotify` | `admin` | forgets the Spotify account (deletes the encrypted refresh token) |
| GET | `/oauth/callback?code=&state=` | public, loopback only, `state` | Spotify sends the browser here; the code is traded for tokens and the browser goes to `/#/settings`. Code and state are never logged or audited |

Admin reads use the `read` rate class (an Access page load is three of them); admin writes use `control`.
| GET | `/`, `/assets/*`, other built files | — | the embedded dashboard (`web/dist`): public, Host-checked, `public` rate limit, **not audited**; `/assets/*` cached immutable, everything else `no-store`; no directory listings |

**Command allowlist & scopes**

| Command | Scope |
|---|---|
| `play`, `pause`, `skip_next`, `skip_prev`, `seek`, `set_shuffle`, `set_repeat_context`, `set_repeat_track`, `add_to_queue` | `control` |
| `set_volume` | `volume` (separate so a kid's/guest token can skip but not blast) |
| `activate`, `deactivate` | `admin` |
| anything else | rejected 400, audited |

Arguments (`args`): `play` optional `uri` (track/album/playlist/episode), `seek` `position_ms`, `set_volume` `volume` (0–100; raising: ≤ ceiling and by ≤ 20 unless admin; lowering always allowed), `set_shuffle`/`set_repeat_*` `enabled`, `add_to_queue` `uri` (track only); the rest none. The response is `202 {"dispatched", "confirmed", "confirmed_by"}`: `command_result` only means dispatched, so the hub waits up to 2 s for the state event that shows the effect (e.g. `pause` → `playback_changed`). Upstream not connected → 503, no `command_result` → 504, Soloist `error` → 502. Outbound commands go through the upstream client's single session goroutine, one at a time.

**SSE** (`/events`): `event: snapshot` first, then `auth_state`, `playback_state`, `track_changed`, … (`command_result`/`error` are not forwarded), `ping` every 25 s. A client that falls behind is dropped and reconnects for a fresh snapshot.

**Middleware chain (order matters):** request id → client IP (the TCP peer: no trusted proxies, forwarding headers ignored) → Host allowlist → authn (bearer or session cookie; then the client certificate, if any, which only makes `admin` count from the LAN) → CSRF (cookie sessions, unsafe methods) → Origin check (SSE + unsafe methods) → rate limit → scope check → handler → audit.

Why **SSE** for the dashboard instead of WebSocket: one-way fits the event stream, works over plain HTTP/2, reconnects automatically, and is authenticated by the same `HttpOnly` session cookie. Commands go over normal `POST` with CSRF tokens.

### 3.7 Web API adapter (`internal/webapi`)
- OAuth 2.0 Authorization Code **with PKCE** (`code_challenge_method=S256`, no client secret), redirect to `https://127.0.0.1:8443/oauth/callback`, registered exactly in the Spotify app (Spotify refuses `localhost`; loopback needs an IP and a port). Written with the standard library (decided 2026-12-15): verifier, challenge, authorize URL, code exchange and refresh are a few `net/http` calls, tested against a fake token server.
- Spotify app on the **Personal** tier (formerly development mode): the owner plus up to 5 allowlisted users, and the owner needs Premium. The hub signs in as the one account Soloist plays on.
- Client ID: not a secret, but kept out of the repo. Developer copy in the gitignored `.env` at the repo root (`SPOTIFY_APP_CLIENT_ID`); the service, which can't see the repo (`ProtectHome=tmpfs`), gets it from a drop-in like the LAN one.
- Refresh token encrypted at rest with AES-GCM in `kv`. Key: a user-scoped **systemd credential** (decided 2026-12-15), `systemd-creds encrypt --user`, handed to the hub with `LoadCredentialEncrypted=` and read from `$CREDENTIALS_DIRECTORY`. This machine has no usable TPM, so the credential is sealed with systemd's root-only host key: a copy of the hub's data directory (backup, old disk) can't decrypt the token. A program running as the user can still ask systemd to decrypt it, as it could read a key file. Reinstalling the OS loses the host key; then sign in to Spotify again.
- Sign-in: an admin on loopback clicks Connect (Settings) → `POST /admin/spotify/login` makes a verifier and state, kept in memory only (one sign-in at a time, 10 min) → Spotify's consent page → `GET /oauth/callback` checks state (constant time, single use), POSTs the code with the verifier to the token endpoint, stores the refresh token sealed (AES-256-GCM, random nonce, kv key as additional data) and keeps the access token in memory. Refreshes are serialised (Spotify may rotate the refresh token; a rotated one replaces the old). `invalid_grant` on refresh (access removed in the Spotify account) deletes the stored token: Settings shows Connect again.
- Without `SPOTIFY_APP_CLIENT_ID` and the `webapi-key` credential, or with bad ones (logged), Spotify is off and the rest of the hub runs.
- Permissions asked for at sign-in: `playlist-read-private` and `user-library-read` (read-only, for Library; search needs none). An account connected before they were asked for gets 403 from Spotify on the Library calls (`ErrNotAllowed`, shown as "connect Spotify again"); connecting again shows Spotify's consent page with the new permissions.
- Uses: search (tracks, albums, playlists, episodes), the Library (`GET /me/playlists`, `GET /me/albums`, 50 per request). Every call goes through one helper (`get`): 401 refreshes once, 429 pauses all calls for `Retry-After`, 403 is `ErrNotAllowed`. Result URIs feed `play` / `add_to_queue` on Soloist.
- Search (`webapi.Search`): `type=track,album,playlist,episode`, `limit=5` (Spotify's maximum is 10 since February 2026), no `market`: with a user token Spotify uses the account's country anyway. Results are cut down to playable URIs (`spotify:<kind>:<22 base62>`; null and taken-down entries dropped) and images from Spotify's CDNs only (`https://*.scdn.co`, `https://*.spotifycdn.com`), the image hosts the CSP allows. Answers are cached 60 s by lower-case query; a 429 stops all searches for `Retry-After` seconds (30 s if missing, at most 24 h); a 401 refreshes the access token and retries once.

### 3.8 Intent parser (`internal/intent`)
A fixed English grammar (no LLM), keywords in any case (decided 2026-12-15):
`play`, `play [album|playlist|song] <name>`, `queue <name>`, `pause`, `resume`, `next`, `previous`, `volume <0-100>|up|down`, `shuffle on|off`, `repeat off|all|one`. No seek.
- `play <name>` searches Spotify (`webapi.Search`) and plays the best match at once; the reply lists up to 3 alternatives, one of each kind first. A keyword picks the kind; without one, an album or playlist named exactly `<name>` (ignoring case) wins, else the top song (else the top album or playlist). Episodes are only reachable through search. `queue <name>` takes songs only (Soloist queues tracks only).
- Mapping onto the allowlist (§3.6), nothing new: `play` → `play` (with the picked URI), `queue` → `add_to_queue`, `pause`, `resume` → `play`, `next` → `skip_next`, `previous` → `skip_prev`, `shuffle` → `set_shuffle`, `repeat` → the two repeat commands in Soloist's order, `volume` → `set_volume`. `volume up`/`down` move it by 10, `up` stopping at the ceiling.
- Each command runs through the same code as `/commands` (`exec`): the caller's scopes (`control`, `volume`; `play`/`queue <name>` also `search`, checked before Spotify is asked), the volume ceiling and 20-per-call step, the control/volume rate limits and the confirming state event. A voice or LLM front-end can later call `/api/v1/intent` as just another scoped client — it never gets more power than the token it holds.

### 3.9 Health (`internal/health`)
- Soloist reachable (upstream connected), pid file present.
- Build expiry = build timestamp from `soloist --version` + 90 days → warning at 14 days, critical at 3, `expired` when the service exits with code 10.
- Optionally read `systemctl --user show soloist -p ExecMainStatus`.

### 3.10 Dashboard (`web/`)
Svelte 5 + Vite + TypeScript, built to static assets and embedded with `go:embed`, served under `/` with a strict CSP. See `ui.md`.

## 4. Key flows

**Skip from phone**
```
phone ─POST /commands {skip_next} (Bearer)─► authn ─► scope control ─► ratelimit ─► audit(pending)
      ─► upstream.Send ─► soloist ─► command_result ─► track_changed ─► bus ─► SSE + logger
      ─► audit(ok, confirmed_by=track_changed) ─► 202 to phone
```

**"play lofi beats"**
```
POST /intent ─► Parse(play, "lofi beats") ─► webapi.Search ─► Pick (exact album/playlist, else top song)
            ─► upstream.Send(play{uri}) ─► confirm via context_changed/track_changed
```

## 5. Deployment
- Two **systemd user units** (`deploy/systemd/`): `soloist.service` (runs Soloist with `--ws 127.0.0.1:9090`) and `soloist-hub.service` (`After=`/`Wants=` soloist).
- Paths: configuration is `serve` flags in the unit (no config file yet), data `~/.local/share/soloist-hub/` (hub.db, tls/), secrets via `systemd-creds` where available.
- Targets: Fedora x86_64 now; aarch64 (Pi 4/5, Debian trixie+, glibc ≥ 2.38 for Soloist) later — the hub is a static, cgo-free Go binary so cross-compiling is trivial.

## 6. Observability
- `log/slog` JSON logs; **never** log tokens, cookies, API keys, refresh tokens, or full query strings for `/oauth/*`.
- `/api/v1/status` for humans; optional Prometheus `/metrics` on loopback only (upstream reconnects, bus drops, command latency, auth failures).

## 7. Known Soloist constraints that shape this design
- WS API has no auth/TLS/Origin checks → hub must be the security boundary, Soloist stays on loopback.
- No search, no playlist editing, `add_to_queue` tracks only → Web API fills the gap.
- `command_result` ≠ state applied → confirm via events.
- Builds expire after 90 days (exit 10) → health + alerting.
- API key: stored with `soloist setup-api-key` (Soloist ≥ 1.4); never pass `-k` (visible in `ps` and `systemctl status`).
