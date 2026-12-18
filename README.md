# soloist-hub

A secure companion for [Spotify Soloist](https://developer.spotify.com/documentation/soloist),
Spotify's headless Spotify Connect receiver. Soloist exposes a local WebSocket API with **no
authentication, TLS, Origin or CSRF protection**; soloist-hub is the one program that talks to
it, and everything else talks to soloist-hub.

> Not affiliated with or endorsed by Spotify.

## Status

| Milestone | | What you get |
|---|---|---|
| M0 Foundations | done | Sandboxed `soloist` user unit, CI, secret scanning, pinned tooling |
| M1 Upstream core | done | Robust Soloist client (reconnect, resync), live `watch` view |
| M2 Listening logger | done | Local listening history in SQLite: `history`, `stats`, `data export/purge` |
| M3 Gateway | done | HTTPS API with tokens, scopes, pairing codes, rate limits, audit log |
| M4 Dashboard | done | Embedded web dashboard (desktop, phone-width ready) |
| M5 Search & text control | done | "play <album>", "queue <track>" via the Spotify Web API |
| M6 Hardening & release | in progress | `doctor`, expiry alerts, install script, signed v1.0.0 release |

Details: [`docs/milestones.md`](docs/milestones.md).

## How it fits together

```
Spotify apps ──Connect──► soloist (daemon) ◄──ws://127.0.0.1:9090── soloist-hub ──► hub.db
                              │                                        │
                              └─► PipeWire ─► speakers                  └─► CLI, HTTPS API :8443 (dashboard in M4)
```

- Soloist's WebSocket is bound to **loopback only**; the hub refuses any non-loopback address.
- The hub never forwards raw frames: clients send allowlisted commands, the hub builds the frame.
- The API is HTTPS only (TLS 1.3, private CA), on loopback unless you opt in to LAN/VPN.
- Listening history stays on your machine (`~/.local/share/soloist-hub/hub.db`, mode `0600`).

Read [`docs/architecture.md`](docs/architecture.md) and [`docs/security.md`](docs/security.md) for the full design and threat model.

## Requirements

- Linux x86_64 (developed on Fedora), PipeWire, systemd user session
- Spotify Premium and a Soloist build + API key from developer.spotify.com (builds expire after 90 days)
- Go 1.27 (any Go ≥ 1.21 fetches the pinned toolchain from `go.mod`; on Fedora `sudo dnf install golang`)
- gcc, only for `make test` (the race detector needs cgo)

## Setup

### 1. Soloist

Download Soloist from developer.spotify.com **only**, then verify and install it as in
[`docs/security.md` §6](docs/security.md) (hash log, archive contents, ClamAV, `~/.local/bin/soloist`).

Create the private folders both services write to. The units can only write there, and
systemd refuses to start a unit (exit 226) while one of them is missing:

```bash
install -d -m 700 ~/.local/share/soloist ~/.cache/soloist ~/.local/share/soloist-hub
```

Store the API key once. It is read from stdin and never passed on the command line (where `ps` and `systemctl status` would show it):

```bash
soloist setup-api-key            # paste the key, press Enter
chmod 600 ~/.local/share/soloist/credentials/api_key
```

Run it as a sandboxed user service with the WebSocket on `127.0.0.1:9090`:

```bash
mkdir -p ~/.config/systemd/user
# from the repo root; `link` refuses a path that doesn't exist
systemctl --user link "$PWD/deploy/systemd/soloist.service"
systemctl --user daemon-reload && systemctl --user enable --now soloist
soloist ctl -w 127.0.0.1:9090 now --json      # sanity check
```

The Spotify Connect device is named after your hostname.

### 2. soloist-hub

```bash
make build                                     # → bin/soloist-hub
install -m 755 bin/soloist-hub ~/.local/bin/
soloist-hub cert init                          # private CA + server cert in ~/.local/share/soloist-hub/tls
                                               # (serve makes a loopback-only one if you skip this)
systemctl --user link "$PWD/deploy/systemd/soloist-hub.service"   # from the repo root
systemctl --user daemon-reload && systemctl --user enable --now soloist-hub
journalctl --user -u soloist-hub -f            # JSON logs
```

### 3. Reaching the API from a phone (optional)

The API listens on `127.0.0.1:8443`. To use it from another device on your LAN or VPN:

```bash
soloist-hub cert init -host 192.168.1.10       # your machine's LAN/VPN IP (and/or a .lan/.local name)
# Keep your IP out of the repo: a drop-in in ~/.config/systemd/user/soloist-hub.service.d/
mkdir -p ~/.config/systemd/user/soloist-hub.service.d
printf '[Service]\nExecStart=\nExecStart=%%h/.local/bin/soloist-hub serve -ws 127.0.0.1:9090 -max-volume 80 -listen 127.0.0.1:8443,192.168.1.10:8443\n' \
  > ~/.config/systemd/user/soloist-hub.service.d/lan.conf
systemctl --user daemon-reload && systemctl --user restart soloist-hub
```

Keep `127.0.0.1:8443` first in the list: it is the one address the hub can't start without, and
admin calls only count from loopback. A later address that isn't up yet (Wi-Fi still
connecting, another network) starts answering when it comes back; one that isn't in the
certificate is skipped with an error in the log. Reserve the IP for this machine in your router.

Firewall: Fedora Workstation's default zone allows ports 1025-65535 on *every* network. Pin your
home Wi-Fi to that zone and make all other networks strict, so the hub (and Soloist's Connect
port) are only reachable at home:

```bash
nmcli con mod "<home Wi-Fi connection>" connection.zone FedoraWorkstation
sudo firewall-cmd --set-default-zone=public
```

Install `~/.local/share/soloist-hub/tls/ca.pem` as a trusted CA on the phone (never
`ca-key.pem`). The CA can only vouch for private IPs and `.local`/`.lan`/`.home.arpa`/`.internal`
names, so trusting it doesn't let anyone fake other sites. Never port-forward the hub to the
internet ([`docs/security.md` §5](docs/security.md)).

### 4. Spotify account for search (optional)

Search and text commands use the Spotify Web API with your account. Create a Spotify app at
<https://developer.spotify.com/dashboard> with the redirect URI
`https://127.0.0.1:8443/oauth/callback` and put its Client ID in `.env` at the repo root
(`SPOTIFY_APP_CLIENT_ID=…`, gitignored). No client secret is used. Then make the hub a key for
the refresh token, sealed by systemd, and hand both to the service in a drop-in:

```bash
install -d -m 700 ~/.config/soloist-hub
head -c 32 /dev/urandom | systemd-creds encrypt --user --name=webapi-key - ~/.config/soloist-hub/webapi-key.cred
printf '[Service]\nEnvironment=%s\nLoadCredentialEncrypted=webapi-key:%%h/.config/soloist-hub/webapi-key.cred\n' \
  "$(grep '^SPOTIFY_APP_CLIENT_ID=' .env)" > ~/.config/systemd/user/soloist-hub.service.d/spotify.conf
systemctl --user daemon-reload && systemctl --user restart soloist-hub
```

On this computer, open Settings in the dashboard and click **Connect Spotify**. To undo:
**Disconnect** there, and remove the app under "Manage apps" in your Spotify account.

## Usage

```bash
soloist-hub watch                      # live one-line view (Ctrl-C to quit)
soloist-hub history -limit 20          # recent plays and skips
soloist-hub stats top -days 30         # top tracks and artists
soloist-hub data export -format csv > history.csv   # or -format json
soloist-hub data purge -yes            # delete all listening history
soloist-hub version                    # release tag, or git revision for your own builds

soloist-hub token create -name phone -scopes read,control   # prints the token once
soloist-hub token list
soloist-hub token revoke -id 3         # also ends its sessions
soloist-hub pair -scopes read,control  # single-use code for a browser, valid 5 minutes;
                                       # the device then shows in `token list` as "<name> (paired)"
```

API examples (scopes: `read`, `control`, `volume`, `search`, `admin`; endpoint list in
[`docs/architecture.md` §3.6](docs/architecture.md)):

```bash
CA=~/.local/share/soloist-hub/tls/ca.pem; H="Authorization: Bearer $TOKEN"
curl --cacert $CA -H "$H" https://127.0.0.1:8443/api/v1/state
curl --cacert $CA -H "$H" -H 'Content-Type: application/json' \
     -d '{"command":"skip_next"}' https://127.0.0.1:8443/api/v1/commands
curl --cacert $CA -H "$H" -N https://127.0.0.1:8443/api/v1/events     # live events (SSE)
curl --cacert $CA -H "$H" -G --data-urlencode 'q=lofi beats' https://127.0.0.1:8443/api/v1/search  # needs step 4
curl --cacert $CA -H "$H" -H 'Content-Type: application/json' \
     -d '{"text":"play album kind of blue"}' https://127.0.0.1:8443/api/v1/intent   # control + search
```

Volume is capped at `-max-volume` (default 80) and goes up at most 20 per call; turning it
down is never limited. Every request is
in the audit log (`GET /api/v1/admin/audit`, admin token, from the host itself).

`watch` and `serve` find Soloist via `-ws 127.0.0.1:9090`, or, without `-ws`, from the
`ws.addr`/`ws.port` files in Soloist's data dir (works with `--ws 127.0.0.1:0`; the systemd unit
always needs `-ws`, because its sandbox hides Soloist's data dir). Read commands
take `-db` to point at another database.

How a play is counted (≥ 30 s or ≥ 50 % of the track), what counts as a skip, and how seeks,
repeat-one and upstream drops are handled: [`docs/architecture.md` §3.4](docs/architecture.md).

## Development

```bash
make tools        # all pinned dev tools (tools/versions.env); release archives are checksum-verified
make build
make test         # go test -race ./...
make lint         # gofumpt, go vet, staticcheck, golangci-lint
make sec          # govulncheck, gosec, osv-scanner, semgrep, trivy, gitleaks
```

A change is done when `make lint test sec` passes. Tests run against a fake Soloist
(`internal/upstream/fakesoloist`) and scrubbed recordings of real events
(`internal/upstream/fixtures/`). Contributors and coding agents: read [`AGENTS.md`](AGENTS.md)
first. It has the hard rules (loopback only, no secrets in logs, append-only migrations, …).

| Path | |
|---|---|
| `cmd/soloist-hub/` | CLI entry point |
| `internal/upstream/` | Soloist WebSocket client, protocol types, fake server, fixtures |
| `internal/bus/`, `internal/state/` | event fan-out, live state snapshot |
| `internal/logger/`, `internal/store/` | play sessioniser, SQLite + migrations |
| `internal/api/`, `internal/auth/`, `internal/ratelimit/`, `internal/logx/` | HTTPS API, credentials and certs, rate limits, log redaction |
| `deploy/systemd/` | sandboxed user units |
| `docs/` | architecture, security, UI, milestones, dependencies |
