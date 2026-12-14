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
| M3 Gateway | planned | HTTPS API with tokens, scopes, rate limits, audit log |
| M4 Dashboard | planned | Embedded web dashboard (phone + desktop) |
| M5 Search & text control | planned | "play <album>", "queue <track>" via the Spotify Web API |
| M6 Hardening & release | planned | mTLS, `doctor`, signed releases |

Details: [`docs/milestones.md`](docs/milestones.md).

## How it fits together

```
Spotify apps ──Connect──► soloist (daemon) ◄──ws://127.0.0.1:9090── soloist-hub ──► hub.db
                              │                                        │
                              └─► PipeWire ─► speakers                  └─► CLI today, HTTPS API + dashboard later
```

- Soloist's WebSocket is bound to **loopback only**; the hub refuses any non-loopback address.
- The hub never forwards raw frames: clients will send allowlisted commands, the hub builds the frame.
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
ln -s "$PWD/deploy/systemd/soloist.service" ~/.config/systemd/user/
systemctl --user daemon-reload && systemctl --user enable --now soloist
soloist ctl -w 127.0.0.1:9090 now --json      # sanity check
```

The Spotify Connect device is named after your hostname.

### 2. soloist-hub

```bash
make build                                     # → bin/soloist-hub
install -m 755 bin/soloist-hub ~/.local/bin/
ln -s "$PWD/deploy/systemd/soloist-hub.service" ~/.config/systemd/user/
systemctl --user daemon-reload && systemctl --user enable --now soloist-hub
journalctl --user -u soloist-hub -f            # JSON logs
```

## Usage

```bash
soloist-hub watch                      # live one-line view (Ctrl-C to quit)
soloist-hub history -limit 20          # recent plays and skips
soloist-hub stats top -days 30         # top tracks and artists
soloist-hub data export -format csv > history.csv   # or -format json
soloist-hub data purge -yes            # delete all listening history
```

`watch` and `serve` find Soloist via `-ws 127.0.0.1:9090`, or, without `-ws`, from the
`ws.addr`/`ws.port` files in Soloist's data dir (works with `--ws 127.0.0.1:0`). Read commands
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
| `deploy/systemd/` | sandboxed user units |
| `docs/` | architecture, security, UI, milestones, dependencies |
