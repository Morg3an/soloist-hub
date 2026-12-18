# soloist-hub — Security

Security is the reason this project exists: Soloist's WebSocket API ships with **no client
authentication, authorization, TLS, Origin validation or CSRF protection**. soloist-hub is the
layer that adds them. This document is the threat model and the control catalogue; every PR that
touches `auth/`, `api/`, `upstream/`, `webapi/` or deployment files must be checked against it.

## 1. Assets

| Asset | Why it matters |
|---|---|
| Soloist API key (`spak_…`) | Tied to the owner's Premium account; leak = someone else runs Soloist as you |
| Spotify Web API refresh token | Read/modify access to the account within granted scopes |
| Hub tokens, session cookies, client certs | Control of playback; admin tokens can mint more tokens |
| Listening history (hub.db) | Personal behavioural data |
| Playback control | Volume abuse (hearing/equipment damage), annoyance, DoS |
| Host integrity | Soloist is a closed-source binary from the internet |

## 2. Actors

- **Owner** (Morgan) — admin.
- **Household guests** (≤ 4 others, Personal Access cap is 5 users) — scoped tokens.
- **Malicious web page** in any browser on the host or LAN (CSRF / DNS-rebinding / port scanning).
- **LAN attacker** (shared Wi-Fi, compromised IoT device).
- **Local unprivileged process / other local user**.
- **Supply-chain attacker** (malicious npm/Go package, compromised CI action, tampered Soloist download).

## 3. Trust boundaries & STRIDE

| Boundary | Threat | Control |
|---|---|---|
| Browser page → Soloist WS (`127.0.0.1:9090`) | **Spoofing/Tampering** – any page can `new WebSocket('ws://127.0.0.1:…')` | Soloist cannot be fixed; mitigate: fixed port is *not* a secret, so rely on (a) hub being the only documented client, (b) recommend running Soloist under a **separate user / network namespace** when on a shared machine (see §6), (c) note as residual risk R1 |
| LAN → hub | Spoofing | TLS always; bearer tokens or session cookies; **mTLS** client certificates (v1.1; required for `admin` scope over LAN) |
| LAN → hub | Tampering / info disclosure | TLS 1.3 only, HSTS, no plaintext listener |
| Browser → hub | CSRF | `SameSite=Strict` `HttpOnly` `Secure` cookies + double-submit CSRF token on unsafe methods + Origin/`Sec-Fetch-Site` check |
| Browser → hub | DNS rebinding | `Host` header allowlist (`127.0.0.1`, `localhost`, configured LAN names/IPs) |
| Browser → hub | XSS | Strict CSP on every response (`default-src 'self'; img-src 'self' https://*.scdn.co https://*.spotifycdn.com; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'`; the image hosts are Spotify's CDNs: covers on `i.scdn.co`, playlist covers on other subdomains such as `mosaic.scdn.co` and `image-cdn-ak.spotifycdn.com`, widened from `i.scdn.co` in M5. Images can't run code; the cost is that Spotify-controlled hosts see the browser's IP when a cover loads, as `i.scdn.co` already did. The dashboard and `webapi` also drop any other image URL before it is requested); with the dashboard (M4): Svelte auto-escaping, no inline scripts, Trusted Types where supported |
| Client → hub | Elevation | Scoped tokens; command allowlist; admin endpoints need `admin` scope (loopback, or over LAN with a client certificate from v1.1) |
| Client → hub | DoS / repudiation | Token-bucket rate limits per identity & command class; request size limits; audit log of every command, auth failure and admin action |
| hub → Web API (M5) | Token theft | PKCE, `state` param, exact redirect URI, refresh token AES-GCM-encrypted at rest |
| hub → disk | Info disclosure | Files `0600`, dirs `0700`; hub.db stores hub secrets only as SHA-256 hashes (the Web API refresh token, M5, encrypted) |
| Internet → Soloist binary | Tampering (no signatures, upstream issue #31) | Download only from developer.spotify.com, record SHA-256 per version (TOFU log), malware scan, sandboxed unit |

## 4. Authentication & authorization design

### Tokens
- Format: `shub_` + 32 random bytes, base64url. Shown **once** at creation (`soloist-hub token create --name phone --scopes read,control`).
- Stored as SHA-256 hash (high-entropy secret → fast hash is fine). Looked up by that hash (an indexed equality match): timing can at most leak bits of a hash, which give nothing without a preimage. CSRF tokens are compared with `crypto/subtle`.
- CLI: `soloist-hub token create -name phone -scopes read,control [-expires-days N]`, `token list` (never shows secrets), `token revoke -id N` (also ends the token's sessions, including open SSE streams at their next 25 s keepalive).
- Fields: scopes, optional expiry, `last_used_at`, revocation.

### Scopes
`read` · `control` · `volume` · `search` · `admin`. Default for new tokens: `read`. The Access page ticks `read`, `control`, `volume` and `search` for a new pairing code or key. `search` uses the hub's connected Spotify account; scopes never grow on existing keys, so a device paired before M5 is paired again to get it.

### Sessions (dashboard)
- `POST /api/v1/session` with a token or a short-lived **pairing code** (8 chars `XXXX-XXXX`, Crockford base32 = 40 bits, 5-minute TTL, single use and consumed atomically, printed by `soloist-hub pair [-scopes …]` or made on the dashboard's Access page by an admin on loopback). The Access page also shows it as a QR code of `https://<LAN address>:<port>/#/pair/<code>`: the code sits after `#`, so it never reaches a server, but it stays in that phone's browser history; it works once and for 5 minutes, and the pairing screen removes it from the address bar. Failed attempts feed the per-IP lockout, so guessing is hopeless within the TTL. A used code creates a token named `<name> (paired)` whose secret is never shown and which expires with the session, so `token list` shows every paired device and `token revoke` ends its session.
- Session cookie: `__Host-shub_session` = `shs_` + 32 random bytes, `Secure; HttpOnly; SameSite=Strict; Path=/`, 12 h idle / 7 d absolute (never past the token's own expiry). Stored hashed. `DELETE /api/v1/session` logs out. Expired sessions and pairing codes are deleted daily, and tokens 30 days after they expire (with their sessions).
- CSRF: separate random token returned in JSON, sent as `X-CSRF-Token` on every unsafe method of a cookie session, stored hashed. Bearer requests need none (a foreign page can't attach the header). The dashboard keeps it in `localStorage` (so reloads and other tabs can send commands); it is useless without the `HttpOnly` cookie, and script that could read it could already send same-origin requests.
- Dashboard files (`GET /`, `/assets/*`): public so the pairing screen loads first, Host-checked and rate-limited, but **not audited** (decided 2026-12-15): a page load is several files, and the files hold no data. Every value on screen comes from the authenticated, audited API.
- `make dev` (development only): Vite on `http://localhost:5173` proxies `/api` to the hub, verifying it with the hub's CA, and swaps the `Origin` header to the hub's own only for requests whose Origin is exactly `http://localhost:5173`. The hub is unchanged: cookies, CSRF and `Sec-Fetch-Site` still apply, and a page on any other origin is refused.
- Origin: unsafe methods and SSE refuse an `Origin` that isn't `https://<allowed host>:<port>` and any `Sec-Fetch-Site` other than `same-origin`/`none`. Requests with neither header (curl, apps) pass this check; they still need a bearer token, or a session cookie plus its CSRF token for unsafe methods.

### mTLS
- `soloist-hub cert init` creates a private CA (ECDSA P-256, 0600 key), **name-constrained** (critical extension) to private IPs (127/8, 10/8, 172.16/12, 192.168/16, 100.64/10, ::1, fc00::/7) and `localhost`/`.local`/`.lan`/`.home.arpa`/`.internal`. A phone that trusts it can't be fooled about any public site, even if `ca-key.pem` leaks. `cert init -host` refuses other names; a CA from before the constraints is replaced on the next `cert init` (re-install `ca.pem`).
- The server certificate lasts 397 days. `/status` reports its end date (`cert.expires_at`, shown on the Device page, which warns in the last 30 days) and `serve` logs a warning at start in that window. Renew with `soloist-hub cert init -host <LAN IP>` (the same hosts as before; without `-host` it is loopback-only), then restart the hub: the CA is kept, so phones don't need `ca.pem` again.
- Client certificates (v1.1): `soloist-hub cert issue -name pixel` signs one (ECDSA P-256, client-auth only, 397 days) and writes it with its key as a PKCS#12 file (`0600`, never overwrites; key PBES2 with PBKDF2-HMAC-SHA256 and AES-256-CBC, HMAC-SHA256 over the file, the OpenSSL 3 format, written with the standard library). Its password is random (128 bits), printed once. Only the CLI can issue: `serve` never reads `ca-key.pem`. The serial is recorded in `client_certs`; `cert revoke -id N` takes effect on the next request. `cert init` keeps the CA, so certificates survive a server-certificate renewal; a new CA invalidates them.
- **Policy: `admin` counts only from loopback, or with a valid client certificate.** A certificate is an extra factor, never a credential: it adds no scopes and needs an admin token or session. Without one, from the LAN an admin token still has every other scope, but admin endpoints, `activate`/`deactivate` and the volume-step exemption answer 403/422. Spotify sign-in stays loopback-only (its redirect goes to `127.0.0.1`).
- TLS: the server asks for a client certificate (`RequestClientCert`, naming the hub's CA so browsers only offer its certificates) but doesn't require one, and doesn't verify it in the handshake. `authn` verifies it on every request (chain to the CA, client-auth usage, expiry by the hub's clock, serial recorded and not revoked), so a bad or expired certificate only loses admin instead of breaking the connection. Audit entries made with one carry `client_cert`.

### Rate limits (defaults)
| Class | Limit |
|---|---|
| Auth attempts per IP | `POST /session` 5 / min; any bad credential counts toward a lockout: after 5 / min the IP is locked 1 min, doubling per repeat up to 1 h |
| `control` commands per identity | 30 / min, burst 5 (admin writes use the same class; admin reads use the read class) |
| `set_volume` | 60 / min (sliders), burst 10, raise by at most 20 per call unless `admin` |
| `search` / `intent` / `library` (M5) per identity | 20 / min, burst 10 (opening Library is 2, a typed search is several), one bucket for all three (each request may be a Spotify call); the commands an intent sends also count against `control` / `set_volume` |
| `GET /oauth/callback` per IP | the auth-attempt class: 5 / min, burst 5 |
| Reads (`state`, `queue`, `history`, `stats`, `status`, SSE connect) per identity | 120 / min, burst 20 |
| `health` per IP | 60 / min |
| SSE connections per identity | 4 |
| Audit entries for failed requests per IP | 60 / min, burst 30; overflow is logged, not stored (bounds DB growth under a flood) |

An identity is a token; sessions opened with a token share its buckets. Limits are per process (one hub). Every 429 carries `Retry-After`.

### Safety rails
- Volume ceiling `serve -max-volume 80` (default 80) enforced in the hub for every caller, admin included: raising it above the ceiling → 422, nothing sent. Raising it by more than 20 in one call → 422 unless admin from loopback. Turning it down is always allowed, also from above the ceiling (e.g. after a Spotify app set 100), so any `volume` token can quiet a speaker at once.
- Commands are built from typed, validated fields (`internal/api/commands.go`): unknown commands and unexpected arguments → 400; URIs must match `spotify:(track|album|playlist|episode):<22 base62>` (`add_to_queue`: tracks only); `seek` within the track. Request bodies: JSON only, ≤ 4 KiB, unknown fields rejected.
- Host allowlist = the names and IPs in the server certificate (`cert init -host …`); anything else → 421, audited.
- TLS 1.3 only (`MinVersion`), HTTP/2; header/read/idle timeouts bound slow clients.
- Planned, not built: quiet hours, a window where `volume` is capped lower and only `admin` tokens can raise it.

## 5. Network exposure

Default: **loopback only**. LAN/VPN access below is opt-in. To use from a phone:

1. Preferred: reach the host over **Tailscale/WireGuard**; bind the hub to the VPN interface.
2. LAN: `soloist-hub cert init -host <LAN IP>` and `serve -listen 127.0.0.1:8443,<LAN IP>:8443` (a drop-in, so the IP stays out of the repo). The first address (loopback) is required; any other that isn't in the certificate, or can't be opened, is skipped with an error in the log instead of stopping the hub. `0.0.0.0`/`:8443` (all interfaces) is never a certificate name, so it is never served. IPv4 addresses are bound with `IP_FREEBIND`: if the address isn't up (boot before Wi-Fi, lost lease, another network), the hub still starts and the listener works once the address returns, instead of the hub crash-looping and the logger stopping with it. Firewall: Fedora Workstation's default zone allows 1025-65535 on every network, so on a café Wi-Fi that hands out the same address the hub would be reachable too. Pin the home connection to that zone and make everything else `public` (ssh, mdns, dhcpv6-client only):
   ```bash
   nmcli con mod "<home Wi-Fi connection>" connection.zone FedoraWorkstation
   sudo firewall-cmd --set-default-zone=public
   ```
   (On a non-Fedora-Workstation setup: open 8443 only in the zone of the home connection.)
3. Never port-forward to the internet. Never bind Soloist's WS to anything but `127.0.0.1`.

Soloist's own Spotify Connect mDNS port is random per start (upstream issue #4); allow `mdns` in the zone you trust, nothing else.

## 6. Running Soloist safely (closed-source binary)

### Download & verify (until Spotify ships signatures)
```bash
mkdir -p ~/soloist-dl/$(date +%F) && cd ~/soloist-dl/$(date +%F)
# download soloist_release_x86_64.tar.gz from developer.spotify.com in the browser, then:
sha256sum soloist_release_x86_64.tar.gz        # append "<date> <version>+<build> <sha256> <file>" to ~/.local/share/soloist-hub/soloist-hashes.log (0600)
tar -tzf soloist_release_x86_64.tar.gz          # expect exactly: soloist, CHANGELOG.md, THIRD_PARTY_LICENSES.txt (v2.0.0)
clamscan --infected soloist_release_x86_64.tar.gz
tar -xzf soloist_release_x86_64.tar.gz && file soloist   # ELF 64-bit x86-64
./soloist --version                                       # note build timestamp; log the binary's sha256 too
```
`soloist-hub doctor` re-checks the binary's hash against the log and the days to expiry; `soloist-hub-expiry.timer` notifies (notify-send) 14 days ahead, then daily from 3 days.

### Sandboxed user units (`deploy/systemd/`)
Both units run with (see the files for the exact lines):
- **Filesystem:** `ProtectSystem=strict`, `ProtectHome=tmpfs` (home and `/run/user` are empty except the binary, bound read-only, the service's own data dirs and, for Soloist, the PipeWire and Pulse sockets), `PrivateTmp`, `PrivateDevices` (Soloist plays through the PipeWire socket, never `/dev/snd`), `UMask=0077`.
- **Kernel and system:** `ProtectKernelTunables/Modules/Logs`, `ProtectControlGroups`, `ProtectClock`, `ProtectHostname`, `ProtectProc=invisible`, `PrivateUsers`, `CapabilityBoundingSet=` (empty), `NoNewPrivileges`, `RestrictSUIDSGID`, `RestrictNamespaces`, `KeyringMode=private`, `LockPersonality`.
- **Syscalls and sockets:** `SystemCallFilter=@system-service` (EPERM, not kill), `SystemCallArchitectures=native`, `RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6` (+ `AF_NETLINK` for Soloist's zeroconf interface list).
- **Soloist only:** `RestartPreventExitStatus=1 10` (10 expired build, 1 bad args/locked: stop, don't loop); no `-k`, the key is stored via `setup-api-key`. Not set, so audio keeps working: `RestrictRealtime` (audio threads may use realtime priority), `ProcSubset=pid` (audio libraries read `/proc/cpuinfo`), `MemoryDenyWriteExecute` (closed binary, untested).
- **Hub only:** `InaccessiblePaths=` on `tls/ca-key.pem` (serve never needs the CA key, so a compromised hub can't mint certificates a phone trusts; `cert init` runs outside the unit), plus `RestrictRealtime`, `ProcSubset=pid`, `MemoryDenyWriteExecute=yes` (a static Go binary needs no W+X memory) and `SystemCallFilter=~@privileged @resources`.

- **Expiry check** (`soloist-hub-expiry.service`, a oneshot run by its timer): `NoNewPrivileges`, `ProtectSystem=strict` with one writable path (the hub's data dir, for its state file), `RestrictAddressFamilies=AF_UNIX` (only the session bus, for `notify-send`), the `@system-service` syscall filter. It needs the session bus in `/run/user`, so no `ProtectHome`, and it has no capability-dropping settings, so it runs on Ubuntu unchanged.

`systemd-analyze --user security` (lower is better): soloist 1.5, soloist-hub 1.1 (both were ~8 before 2026-12-15). Re-check after editing a unit; a release must not score worse.

**Ubuntu (reduced sandbox).** Ubuntu 23.10+ and distros based on it set `kernel.apparmor_restrict_unprivileged_userns=1`: a user service gets its user namespace but no capabilities inside it. Checked on stock Ubuntu 24.04.5 (2026-12-18): both units as shipped fail with `218/CAPABILITIES`, and even with that fixed systemd silently skips every mount-namespace setting. There `install.sh` adds the drop-in `deploy/systemd/apparmor-userns.conf` to both units, which switches off `CapabilityBoundingSet=`, `PrivateDevices`, `ProtectKernelModules`, `ProtectKernelLogs` and `ProtectClock` so they start, and `soloist-hub doctor` warns about it.
- Still applied on Ubuntu: `NoNewPrivileges`, `SystemCallFilter` (hub also `~@privileged @resources`), `SystemCallArchitectures`, `RestrictAddressFamilies`, `RestrictNamespaces`, `RestrictSUIDSGID`, `RestrictRealtime`, `MemoryDenyWriteExecute` (hub), `LockPersonality`, `UMask`. The services run unprivileged, and `NoNewPrivileges` blocks setuid binaries, so losing the capability settings costs little.
- Lost on Ubuntu: the filesystem sandbox (`ProtectHome`, `ProtectSystem`, `BindPaths`, `PrivateTmp`, `ProtectProc`, and `InaccessiblePaths` on `ca-key.pem`). A compromised hub or Soloist can read everything the user can, including the CA key (still name-constrained to private names, see §4 mTLS).
- Debian 13 (checked the same day), Fedora and Arch have no such restriction and keep the full sandbox. Turning the sysctl off restores it but weakens every program on the machine; this project doesn't recommend it.

### Containers (`deploy/container/`)

The same split as the units: two containers from one image (`deploy/container/Dockerfile`), each seeing only its own files. Rule 6 holds: the image never contains Soloist, you mount your own verified download.
- Both containers run as your uid (compose `user:`, Podman `UserNS=keep-id`) with a read-only root filesystem, `cap_drop: ALL`, `no-new-privileges`, the runtime's default seccomp profile, a tmpfs `/tmp` and at most 256 processes. On SELinux hosts, `z`/`Z` relabels the mounted paths so the hub and `setup` containers stay confined (`container_t`). Compose's long volume syntax silently drops the relabel, so the mounts use the short form. The Soloist container runs with `label=disable`: a confined container can't connect to the desktop's sound server socket, even relabeled (checked on Fedora 2026-12-18). That matches the systemd unit, because user services run as `unconfined_t`. Soloist reaches the socket through `PULSE_SERVER`, without `XDG_RUNTIME_DIR`, because libpulse refuses a runtime dir that isn't owned by the run-time uid.
- Soloist sees its binary (read-only), its data and cache dirs and the Pulse socket. The hub sees its data dir with `ca-key.pem` replaced by `/dev/null` (the units' `InaccessiblePaths`), plus the Soloist binary read-only, so `doctor` can hash it. A one-shot `setup` container, the only one that sees the CA key, creates the certificate.
- Host network, because Spotify Connect finds Soloist over mDNS. The WebSocket binds the host's `127.0.0.1`, the same exposure as the units (R1). The hub's health check is `soloist-hub doctor`, which fails if port 9090 listens anywhere else or the build has expired.
- Weaker than the units: no `RestrictAddressFamilies`, `SystemCallFilter=@system-service` (the default seccomp profile allows more), `ProtectProc` or `MemoryDenyWriteExecute`. Stronger than Ubuntu's reduced sandbox: the filesystem isolation applies there too. Docker's daemon runs as root, and anyone in the `docker` group is effectively root. Rootless Podman with the Quadlet units avoids both.
- Image: Debian 13 slim pinned by digest (Renovate), with Debian security updates applied at build time. The hub binary is copied unchanged from the signed tarball. The release workflow scans the image with Grype (a fixable high fails it), signs it keyless and attaches an SBOM and build provenance.

Store the API key once (Soloist ≥ 1.4; it reads stdin without echo and needs the data dir unlocked):
```bash
install -d -m 700 ~/.local/share/soloist ~/.cache/soloist ~/.local/share/soloist-hub   # also needed before first start: BindPaths must exist
systemctl --user stop soloist && soloist setup-api-key && systemctl --user start soloist
```
Never pass the key with `-k`: argv is shown by `ps` and by `systemctl status` (process list).

**Stronger option for shared machines:** run Soloist as a dedicated system user (`soloist`) via a system unit, so other local users' browsers/processes can still reach loopback but not its data dir; combine with `IPAddressDeny=any` + `IPAddressAllow=` only if you can enumerate Spotify endpoints (usually impractical) — otherwise accept R1.

## 7. Secrets handling
- Soloist API key: stored by `soloist setup-api-key` at `~/.local/share/soloist/credentials/api_key` (Soloist writes it `0644`; `chmod 600` it — the `0700` data dir is what keeps other users out). Never as `-k` (visible in `ps`/`systemctl status`), never in shell history, never in git (`.env` is gitignored), never in logs/issue reports.
- Spotify sign-in callback: the one public route that changes state. It is a cross-site navigation from Spotify, so the `SameSite=Strict` session cookie isn't sent; the credential is the 128-bit `state` that an admin's `POST /admin/spotify/login` created (in memory, single use, 10 min, compared in constant time), and the route answers only to loopback clients. The code alone is useless without the PKCE verifier, which never leaves the hub's memory. Code and state are not audited or logged (the audit entry is the route pattern, target `spotify`).
- Web API (M5): client secret not needed (PKCE), never viewed or stored. The hub asks Spotify only for read permissions (`playlist-read-private`, `user-library-read`); it never changes the account's library or playlists. Library uses the `search` scope: it reads the connected account like search does, so a read-only key (e.g. a wall display) can't list private playlists. Client ID in the gitignored `.env` (developer copy) and a unit drop-in (service), not in the repo. Refresh token AES-GCM-encrypted in `kv` with a key from a user-scoped systemd credential (`LoadCredentialEncrypted=`, sealed with the host key: no usable TPM here), so a copy of the data directory alone can't decrypt it; see `architecture.md` §3.7.
- Hub signing/CA keys: `~/.local/share/soloist-hub/tls/` `0700`/`0600`.
- `gitleaks` runs pre-commit and in CI.

## 8. Logging & privacy
- Redact: `Authorization`, `Cookie`, `Set-Cookie`, `X-CSRF-Token`, `code`/`state` on `/oauth/*`, anything matching `spak_`/`shub_`/`shs_`/`Bearer …`. The hub never logs headers or bodies; `internal/logx.ReplaceAttr` redacts every slog message and attribute as a safety net.
- Audit log: every API request except successful health checks (who, IP, route, command, args without secrets, status, request id) plus CLI token/pair actions. Append-only: SQLite triggers refuse updates and deletes of rows younger than 90 days; `serve` prunes rows older than 90 days daily. Read it at `GET /api/v1/admin/audit`.
- Listening history stays local in `hub.db` (`0600`); export/delete via `soloist-hub data export|purge`. Purge requires `-yes` and vacuums the file.
- CSV export prefixes cells starting with `= + - @`, tab or CR with `'` (spreadsheet formula injection via track titles).
- The terminal views (`watch`, `history`, `stats`) strip control characters from metadata (terminal escape injection).

## 9. Supply chain
See `dependencies_and_plugins.md`. Summary: minimal deps, lockfiles committed, `govulncheck` + `osv-scanner` + `gosec` + `semgrep` + `trivy fs` + `gitleaks` in CI, GitHub Actions pinned by commit SHA with `permissions: {}`. Planned: `zizmor` for the workflows (not wired into CI yet), Bun installs with install scripts blocked and a frozen lockfile (M4), SBOM + signed releases (M6).

## 10. Residual risks (accepted, documented)

| ID | Risk | Why accepted / mitigation |
|---|---|---|
| R1 | Any local process or browser page can drive Soloist's WS directly, bypassing the hub | Upstream design; single-user laptop assumption; separate-user deployment for shared hosts; watch upstream for an auth option |
| R2 | ~~Soloist API key visible in process args (`ps`)~~ | **Mitigated** (2026-12-14): key stored with `setup-api-key` (Soloist ≥ 1.4), unit passes no `-k`. Remaining: key readable by the owner's own processes in the data dir |
| R3 | No cryptographic verification of Soloist downloads | Upstream issue #31; TOFU hash log + scanning + sandbox |
| R4 | Soloist crash reporter sends data to Spotify, cannot be disabled | Upstream issue #34; documented |
| R5 | Spotify can change/withdraw the API or expire builds | Health checks, exit-code-10 handling, pin docs to version |

## 11. Security checklist per release
- [ ] All CI security jobs green (no HIGH/CRITICAL without a written waiver in `SECURITY-WAIVERS.md`)
- [ ] `systemd-analyze --user security` score not worse than previous release
- [ ] CSP / cookie flags / Host allowlist verified with an automated test
- [ ] New endpoints have scope + rate limit + audit + tests for 401/403/429
- [ ] Threat model updated if a new boundary, asset or dependency was added
- [ ] Release workflow green: identical tarballs from two builds, Grype clean on the SBOM, every file cosign-signed with build provenance
- [ ] `soloist-hub doctor` clean on a fresh install from the tarball (Fedora; Ubuntu shows the reduced-sandbox warning)
- [ ] Container job green (`tools/container-smoke.sh`); the release's image Grype-clean, signed, with SBOM and provenance
- [ ] GHCR package `soloist-hub` public (first release only: GitHub creates it private), so `docker pull` works without logging in

## 12. Reporting
Private repo: issues labelled `security`. If public later: `SECURITY.md` with a private contact and 90-day disclosure window.
