# AGENTS.md — instructions for AI coding agents working on soloist-hub

> Save this at the repo root as `AGENTS.md` (the name agent tools look for).
> Humans: this is also the shortest accurate description of how to work in this repo.

## Project in one paragraph
soloist-hub is a single Go binary that is the **only intended client** of a local Spotify
Soloist daemon's WebSocket (`ws://127.0.0.1:9090`). It mirrors Soloist's state, logs listening
history to SQLite, exposes an authenticated HTTPS API (tokens, scopes, command allowlist, rate
limits, audit), proxies Spotify Web API search, and serves an embedded Svelte dashboard.
Read `docs/architecture.md` and `docs/security.md` before changing anything non-trivial.

## Stack
- Go **1.27.x** (latest patch), cgo disabled (`CGO_ENABLED=0`)
- SQLite via `modernc.org/sqlite`; WebSockets via `github.com/coder/websocket`
- Frontend: Svelte 5 + Vite + TypeScript in `web/`, built to `web/dist`, embedded with `go:embed`
- Bun for the frontend only (package manager + scripts; `bun.lock` committed). No Node needed: e2e drives the system Firefox over WebDriver BiDi.
- Never add a package to `trustedDependencies` (allows install scripts) without a reviewed PR.

## Commands
```bash
make dev          # vite dev server on http://localhost:5173, /api proxied to the running hub (HUB_URL/HUB_CA)
make build        # web build + go build → ./bin/soloist-hub
make test         # go test -race ./... && (cd web && bun run test)
make e2e          # built dashboard vs a fake Soloist in headless Firefox: flows, axe a11y, 360 px, CSP
make lint         # gofumpt check, go vet, staticcheck, golangci-lint, eslint, svelte-check, prettier
make sec          # govulncheck, gosec, osv-scanner, semgrep, trivy fs, gitleaks, bun audit
make deps-update  # see docs/dependencies_and_plugins.md
make tools        # install pinned dev tools from tools/versions.env (also used by CI)
make fake-soloist # start the fake Soloist WS for local work without Spotify
make release VERSION=v1.2.3  # reproducible tarballs + SHA256SUMS in dist/ (a vX.Y.Z tag runs .github/workflows/release.yml)
make image VERSION=v1.2.3    # container image from that tarball; tools/container-smoke.sh IMAGE tests compose with the fake Soloist
```
`make test` needs gcc (`-race` requires cgo); `make e2e` needs Firefox.
A change is **not done** until `make lint test sec` passes.

## Repository map
```
cmd/soloist-hub/      CLI entry (serve, token, pair, cert, doctor, stats, history, data, watch, version)
internal/upstream/    Soloist WS client (+ fakesoloist/ test server, fixtures/)
internal/bus/         typed pub/sub
internal/state/       snapshot + position interpolation
internal/logger/      play sessioniser
internal/store/       SQLite + migrations/NNNN_name.sql (PRAGMA user_version)
internal/auth/        secrets, scopes, pairing codes, private CA + server cert
internal/ratelimit/   token buckets + login lockout
internal/logx/        log redaction (every slog handler uses logx.ReplaceAttr)
internal/api/         router, middleware chain, handlers, SSE, command allowlist, audit
internal/webapi/      Spotify Web API (PKCE)
internal/intent/      text → command grammar
internal/health/      Soloist health & build expiry
web/                  Svelte dashboard
deploy/systemd/       user units (installed by symlink into ~/.config/systemd/user/)
deploy/container/     Dockerfile (one image, hub + Soloist runtime), compose.yaml, Quadlet units
docs/                 architecture, security, ui, milestones, dependencies
tools/versions.env    pinned dev-tool versions (Renovate regex manager)
.github/workflows/    CI (actions pinned by SHA, permissions: {} at top)
```

## Hard rules (never break these)
1. **Never** make Soloist's WebSocket reachable beyond `127.0.0.1`, and never add a code path that proxies raw frames from clients to Soloist. Clients send *allowlisted commands*; the hub constructs the frame.
2. **Never** log, print, return in errors, or commit: Soloist API keys (`spak_…`), hub tokens (`shub_…`), cookies, CSRF tokens, OAuth codes/refresh tokens. Every slog handler must use `logx.ReplaceAttr` (`internal/logx`); it is a safety net, not permission to log secrets.
3. Every new endpoint needs: scope check, rate-limit class, audit entry, and tests for 401/403/429.
4. Every new Soloist command mapping must be added to the allowlist table in `internal/api/commands.go` **and** `docs/architecture.md` §3.6.
5. **No new dependency** without: justification in the PR, entry in `docs/dependencies_and_plugins.md`, and a clean `make sec`. Prefer the standard library.
6. Don't redistribute or vendor the Soloist binary, and don't script downloading it from anywhere but developer.spotify.com.
7. Don't weaken CSP, cookie flags, Host allowlist, TLS settings or systemd sandboxing without updating `docs/security.md` and saying so in the PR description.
8. Don't use Spotify logos/wordmarks as project branding; cover art is displayed unaltered.
9. Migrations are append-only; never edit an applied migration.
10. **Never stage, commit or push.** Hand the user the `git add` / `git commit` commands instead (see "Git: the user commits, never the agent").

## Simplicity vs. security (ponytail and similar "minimal change" modes)
Keep code as small as it can be, but these hard rules and `docs/security.md` count as part of the requirement, not as extras. Scope checks, rate limits, audit entries, input limits, redaction, CSRF/Origin/Host checks, TLS settings, systemd sandboxing and their tests are never "unrequested abstraction" and never get cut to make a change smaller. The smallest correct change is the smallest one that satisfies these rules. Be minimal everywhere else: no extra layers, frameworks, config options or dependencies beyond what a task and these rules need. If simplifying would weaken a control, ask the user instead.

## Coding conventions
- Go: `gofumpt`, small packages, accept interfaces/return structs, `context.Context` first arg, errors wrapped with `%w`, no panics outside `main`. `log/slog` only.
- Concurrency: one owner goroutine per mutable resource; communicate via channels; run tests with `-race`.
- JSON from Soloist: decode into typed structs with `DisallowUnknownFields` **off** (Spotify may add fields) but validate required ones.
- Time: inject a clock (`internal/clock`) — never call `time.Now()` directly in logger/state/ratelimit; use `testing/synctest` where helpful.
- Frontend: Svelte 5 runes, TypeScript strict, no `{@html}` with untrusted data, no inline scripts/styles that would need CSP relaxations, design tokens from `web/src/lib/tokens.css`.
- Tests: table-driven; fixtures for Soloist events live in `internal/upstream/fixtures/*.jsonl` (recorded with `soloist ctl trace`, then **scrubbed** of device names/user data with `go run internal/upstream/fixtures/scrub.go < trace > fixtures/NAME.jsonl`; review before committing). `TestDecodeFixtures` fails if a known event type has no fixture. Fake server for tests: `internal/upstream/fakesoloist`.

## Soloist facts agents get wrong
- `command_result` means *dispatched*, not *applied* — confirm via state events.
- `add_to_queue` accepts **track URIs only**; there is **no search** and no playlist editing in Soloist (use `internal/webapi`).
- `queue_changed` broadcasts ≤ 10 entries; use `get_queue` (limit up to 80) for more.
- Every client frame is `{"type":"command","command":"…", …args}`. Errors arrive as an `error` event (singular) to the sender only and don't close the connection.
- On connect the first frame is always `auth_state` (+ `playback_state` if logged in). `get_state`/`get_queue` need a logged-in session; `get_auth_state` doesn't.
- Repeat is two commands: off = `set_repeat_track false` then `set_repeat_context false`; context = track false then context true; track = context false then track true.
- Track album/artists are nested: `decorations.parent.entity`, `decorations.creators[].entity`. `content_ratings` is a string array (e.g. `"explicit"`).
- Fedora's Go has `GOTOOLCHAIN=local`; the Makefile exports `GOTOOLCHAIN=auto` so `go.mod`'s toolchain is used. Outside make: `GOTOOLCHAIN=auto go …`.
- Position: `position_ms + (now − timestamp_ms) × speed`.
- Exit code `10` = expired build (90-day lifetime). Exit `1` = bad args / data dir locked.
- Port `0` → read `ws.port` / `ws.addr` from the data dir; files vanish on shutdown.
- The API key is stored with `soloist setup-api-key` in `<data-dir>/credentials/api_key` (reads stdin, needs Soloist stopped: data dir lock). **Never** put `-k`/`--api-key` in a unit or script: argv shows in `ps` and `systemctl status`. When inspecting the process, redact argv or use `systemctl --user show soloist -p ActiveState,ExecMainStatus`.
- `soloist ctl -w` takes `<addr>:<port>`, not just an address (e.g. `soloist ctl -w 127.0.0.1:9090 now --json`).
- The release tarball contains `soloist`, `CHANGELOG.md`, `THIRD_PARTY_LICENSES.txt`; log hashes of the tarball and binary in `~/.local/share/soloist-hub/soloist-hashes.log` (`<date> <version>+<build> <sha256> <file>`).
- Soloist's Spotify Connect (zeroconf) port listens on `0.0.0.0` at a random port; that is expected (upstream #4), unlike the WS.

## Commit & PR
- Conventional Commits (`feat(api): …`, `fix(logger): …`, `sec(auth): …`, `docs: …`). The user runs the commits; see "Git: the user commits, never the agent".
- PR template (filled in by the user) must answer: what changed, which milestone, security impact (none / boundary / auth / deps), tests added.
- Keep PRs < ~400 lines of non-generated diff where possible.

## When unsure
Stop and ask the user. Don't guess on anything in `auth/`, `api/`, `upstream/` or deployment. Put a `TODO(agent):` comment with the question at the spot in the code, and list the open questions at the top of your handoff message.

## Git: the user commits, never the agent
You may read git state (`git status`, `git diff`, `git log`). You may **not** run any command that changes history or the remote: no `git add`, `git commit`, `git push`, `git tag`, `git rebase`, `git reset`, `git stash`, and no `gh pr create`. This holds even when tests pass and the change looks finished. Only an explicit "go ahead and commit" from the user in the current conversation lifts it, and only for that one commit.

When a change is ready, end with a handoff the user can copy:

1. **What changed:** 2–4 bullets, each naming a file or package and why.
2. **Checks run:** e.g. `make lint test sec`, and the result.
3. **Commands**, one commit per logical change, files staged by explicit path (never `git add .` or `-A`):

```bash
git add internal/ratelimit/bucket.go internal/ratelimit/bucket_test.go
git commit -m "feat(ratelimit): add per-token bucket for control commands" \
  -m "Limits control commands to 30/min with a burst of 5 per token.
Volume has its own bucket so slider drags don't eat the control budget.
Covered by table tests for refill, burst and 429 responses."
```

Commit message rules, so a reviewer can follow the history:
- **Subject:** Conventional Commit type and scope, imperative mood, lowercase, no full stop, ≤ 72 characters. It says *what* changed (`fix(logger): stop counting seeks as listened time`), not *"update files"*.
- **Body:** optional for trivial changes, otherwise 1–4 short lines on *why* and anything a reviewer should look at first. Wrap at 72 characters.
- Add a `Security:` line in the body whenever auth, the API, the upstream client, dependencies or deployment changed, e.g. `Security: new endpoint, scope control, rate-limited, audited`.
- Never put secrets, tokens, device names or personal data in commit messages.

If the change should be split, give the commands for each commit in the order to run them.
