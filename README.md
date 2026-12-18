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
| M6 Hardening & release | done | `doctor`, expiry alerts, install script, signed v1.0.0 release |

Details: [`docs/milestones.md`](docs/milestones.md).

## How it fits together

```
Spotify apps ──Connect──► soloist (daemon) ◄──ws://127.0.0.1:9090── soloist-hub ──► hub.db
                              │                                        │
                              └─► PipeWire ─► speakers                  └─► CLI, HTTPS API + dashboard :8443
```

- Soloist's WebSocket is bound to **loopback only**; the hub refuses any non-loopback address.
- The hub never forwards raw frames: clients send allowlisted commands, the hub builds the frame.
- The API is HTTPS only (TLS 1.3, private CA), on loopback unless you opt in to LAN/VPN.
- Listening history stays on your machine (`~/.local/share/soloist-hub/hub.db`, mode `0600`).

Read [`docs/architecture.md`](docs/architecture.md) and [`docs/security.md`](docs/security.md) for the full design and threat model.

## Supported systems

Linux on x86_64 or arm64 with systemd user services. Soloist itself needs **glibc 2.38 or
newer**; the hub is one static binary and runs anywhere.

| Distro | Sandbox |
|---|---|
| Fedora 39+ | full |
| Debian 13 (trixie)+, Raspberry Pi OS based on it | full |
| Arch, Manjaro, EndeavourOS, CachyOS | full |
| openSUSE Tumbleweed, Leap 16 | full |
| RHEL 10, AlmaLinux 10, Rocky 10, CentOS Stream 10 | full (servers: set up PipeWire for audio) |
| Ubuntu 24.04+, Linux Mint 22+, Pop!_OS 24.04+, elementary OS 8+, Zorin OS 18+ | reduced: Ubuntu's AppArmor blocks the filesystem sandbox of user services; `install.sh` adds a drop-in so the units start, the syscall filter and `NoNewPrivileges` still apply ([`docs/security.md` §6](docs/security.md)) |

Not supported natively: Ubuntu 22.04 and Debian 12 (glibc too old for Soloist), Alpine (musl),
systems without systemd, NixOS (Soloist needs `nix-ld`). On those, use the
[container image](#run-with-docker-or-podman): it brings its own glibc.

You also need Spotify Premium and a Soloist build + API key from developer.spotify.com (builds
expire after 90 days; the hub warns you 14 days ahead).

## Install a release

Download `soloist-hub-<version>-linux-<amd64|arm64>.tar.gz` and `SHA256SUMS` from the
[latest release](https://github.com/Morg3an/soloist-hub/releases/latest), verify them (below),
then:

```bash
tar -xzf soloist-hub-v1.0.0-linux-amd64.tar.gz && cd soloist-hub-v1.0.0-linux-amd64
./install.sh                 # no root: ~/.local/bin, ~/.config/systemd/user; also upgrades in place
soloist-hub doctor           # checks everything, says what to fix
```

`install.sh` installs the binary and the user units (hub, Soloist, a daily expiry check),
creates the hub's certificate and starts the hub. It never downloads Soloist: install it as
in step 1 below, store the API key, log its hashes, then `systemctl --user enable --now soloist`.
Remove it with `./install.sh --uninstall` (keeps your history, keys and certificates in
`~/.local/share/soloist-hub`).

### Verify a download

Every file is signed with [cosign](https://docs.sigstore.dev/cosign/system_config/installation/)
by this repo's release workflow (keyless: no key to steal, the signature names the workflow
and tag) and has GitHub build provenance:

```bash
V=v1.0.0; F=soloist-hub-$V-linux-amd64.tar.gz
sha256sum -c --ignore-missing SHA256SUMS
cosign verify-blob "$F" --bundle "$F.sigstore.json" \
  --certificate-identity "https://github.com/Morg3an/soloist-hub/.github/workflows/release.yml@refs/tags/$V" \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
gh attestation verify "$F" --repo Morg3an/soloist-hub     # optional, with the GitHub CLI
```

The release also has an SBOM (`soloist-hub-<version>.spdx.json`, scanned with Grype before
publishing), and the build is reproducible: `make release VERSION=v1.0.0` on the tagged commit
gives the same `SHA256SUMS`.

## Run with Docker or Podman

The image `ghcr.io/morg3an/soloist-hub:<version>` (amd64, arm64) runs as two containers on
the host's network, like the units: Soloist (your own download, mounted read-only, never in
the image) with its WebSocket on `127.0.0.1:9090`, and the hub on `https://127.0.0.1:8443`.
It brings its own glibc, so Soloist runs on any recent Linux, including Ubuntu 22.04 and
Debian 12. You need Docker with compose, or rootless Podman, and a desktop session with
PipeWire or PulseAudio. Use either this or `install.sh`, not both: they use the same ports.

1. Install Soloist as in [step 1](#1-soloist) (developer.spotify.com only, verified, at
   `~/.local/bin/soloist`, hashes logged) and create the folders. **Do this first**: Docker
   turns a missing mount source into an empty folder owned by root.
   ```bash
   install -d -m 700 ~/.local/share/soloist ~/.cache/soloist ~/.local/share/soloist-hub
   ```
2. In the `container/` folder of the release tarball:
   ```bash
   cp .env.example .env    # set UID and GID (id -u, id -g) and DEVICE_NAME
   docker compose run --rm soloist /opt/soloist/soloist setup-api-key   # paste the key
   docker compose up -d    # first start also creates the hub's CA and certificate
   docker compose run --rm setup soloist-hub pair -scopes read,control,volume
   docker compose ps       # the hub shows (healthy) once `soloist-hub doctor` passes
   ```
   Rootless Podman instead, with the Quadlet units that start at login:
   ```bash
   I=ghcr.io/morg3an/soloist-hub:1.1.0
   podman run --rm -it --userns keep-id -v ~/.local/bin/soloist:/opt/soloist/soloist:ro,z \
     -v ~/.local/share/soloist:/data/soloist:Z "$I" /opt/soloist/soloist setup-api-key
   podman run --rm --userns keep-id -v ~/.local/share/soloist-hub:/data/soloist-hub:z "$I" soloist-hub cert init
   install -D -m 644 -t ~/.config/containers/systemd quadlet/*.container
   systemctl --user daemon-reload && systemctl --user start soloist-hub-container
   ```
3. Trust `~/.local/share/soloist-hub/tls/ca.pem` and open the dashboard, as with `install.sh`.

The hub turns unhealthy when the Soloist build has expired (the dashboard warns 14 days
ahead). After installing a new build at the same path, recreate both containers:
`docker compose up -d --force-recreate` (or restart the Quadlet units). A file mount keeps
the old file otherwise. For LAN access run `cert init -host <LAN IP>` the same way and add
`-listen 127.0.0.1:8443,<LAN IP>:8443` to the hub's command (a `compose.override.yaml`, or a
drop-in for the Quadlet unit). Then restart the hub, which reads its certificate only at start:
`docker compose up -d --force-recreate hub`, or `systemctl --user restart soloist-hub-container`. Spotify search isn't wired up in the containers yet.

Verify the image (keyless signature, SBOM and build provenance are attached to it):

```bash
cosign verify ghcr.io/morg3an/soloist-hub:1.1.0 \
  --certificate-identity "https://github.com/Morg3an/soloist-hub/.github/workflows/release.yml@refs/tags/v1.1.0" \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
gh attestation verify oci://ghcr.io/morg3an/soloist-hub:1.1.0 --repo Morg3an/soloist-hub
```

## Build from source

- Go 1.27 (any Go ≥ 1.21 fetches the pinned toolchain from `go.mod`; on Fedora `sudo dnf install golang`), Bun (`web/.bun-version`)
- gcc, only for `make test` (the race detector needs cgo)

Steps 1, 3 and 4 also apply to a release install; step 2 is what `install.sh` does for you.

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

Run it as a sandboxed user service with the WebSocket on `127.0.0.1:9090` (after `install.sh`
the unit is already there: just `systemctl --user enable --now soloist`):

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
admin calls only count from loopback (or with a client certificate, below). A later address that isn't up yet (Wi-Fi still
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

#### Admin from another device (optional)

Admin (the Access and Settings pages, managing keys) only counts on the hub's own computer,
unless the device also presents a client certificate from the hub's CA:

```bash
soloist-hub cert issue -name pixel   # writes pixel.p12 (0600) and prints its password once
soloist-hub cert list                # cert revoke -id N: stops working on the next request
```

Copy `pixel.p12` to the device, import it, then delete the file everywhere (names vary by phone
and version):
- Android: Settings → Security → Encryption & credentials → Install a certificate → VPN & app
  user certificate. Chrome asks which certificate to use the first time.
- Firefox: Settings → Privacy & Security → Certificates → View Certificates → Your Certificates →
  Import.
- Chrome or Edge on a desktop: Settings → Privacy and security → Security → Manage certificates →
  Import.

Then pair that browser with admin: `soloist-hub pair -scopes read,control,volume,admin`. The
certificate is an extra lock, never a key on its own: it does nothing without an admin key or
session, and an admin key does nothing from the LAN without it. It lasts 397 days. Spotify
sign-in still only works on the hub's computer. With Docker:
`docker compose run --rm setup soloist-hub cert issue -name pixel -out /data/soloist-hub/pixel.p12`.

### 4. Spotify account for search (optional)

Search and text commands use the Spotify Web API with your account. Create a Spotify app at
<https://developer.spotify.com/dashboard> with the redirect URI
`https://127.0.0.1:8443/oauth/callback` and put its Client ID in `.env` at the repo root
(`SPOTIFY_APP_CLIENT_ID=…`, gitignored), or for a release install in the shell:
`echo 'SPOTIFY_APP_CLIENT_ID=<your Client ID>' > .env`. No client secret is used. Then make the
hub a key for the refresh token, sealed by systemd, and hand both to the service in a drop-in:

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
soloist-hub doctor                     # check the install: ok / warn / FAIL with the fix, exit 1 on FAIL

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
in the audit log (`GET /api/v1/admin/audit`, admin token, from the host or a device with a client certificate).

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
