# soloist-hub — Dependencies & Plugins

**Policy in one line:** always on the latest *stable* versions — reached through a pinned,
verified, scanned update pipeline, never by floating ranges.

"Latest always installed" and "secure" pull in opposite directions: floating versions
(`latest`, `^x`) let a hijacked package land on your machine minutes after it's published.
So this project does both:

1. **Latest:** Renovate opens update PRs automatically for every dependency, toolchain and CI action; `make deps-update` bumps everything locally on demand.
2. **Safe:** every version is pinned (go.sum, bun.lock, action SHAs), verified (Go checksum DB, lockfile integrity hashes), scanned (vuln + malware + secrets + SAST) and held for a short **cool-down** (7 days for everything; semgrep's renovate rule requires ≥ 7) before auto-merge. Security fixes bypass the cool-down.

Versions below were checked on **2026-12-14**; the lockfiles are the source of truth after that.

---

## 1. Toolchains

| Tool | Version | Install (Fedora) |
|---|---|---|
| Go | **1.27.5** (latest stable; 1.26.x still supported) | `go.mod`: `go 1.27` + `toolchain go1.27.5` (auto-downloads, checksum-verified) — or `sudo dnf install golang` if Fedora's is current |
| Node.js | current **LTS** | `sudo dnf install nodejs` or `fnm install --lts` |
| Bun | latest stable | download the release zip + `SHASUMS256.txt` from github.com/oven-sh/bun/releases, verify with `sha256sum -c`, put `bun` in `~/.local/bin` (avoids piping an install script into bash); later updates via `bun upgrade` |

Bun is the package manager and script runner for `web/`. Node LTS stays installed only because the Playwright test runner officially targets Node; everything else (`bun run dev`, `bun run build`, `bunx vitest`) runs under Bun.

`go.mod` pins the toolchain so every machine and CI builds with the same patched compiler.

## 2. Go runtime dependencies (keep this list short)

| Module | Purpose | Why this one |
|---|---|---|
| `github.com/coder/websocket` | Soloist upstream client (and nothing else) | Maintained successor of nhooyr/websocket, minimal idiomatic API, context-aware |
| `modernc.org/sqlite` | listening history DB | cgo-free → static binary, easy Pi cross-compile |
| `golang.org/x/time/rate` | token-bucket rate limiting (added M3, v0.16.0) | Go team maintained, no transitive deps; a hand-rolled bucket would need its own tests for refill maths |
| `golang.org/x/oauth2` | Web API PKCE flow | Go team maintained, PKCE helpers built in |
| `github.com/BurntSushi/toml` | config file (not added: `serve` flags suffice so far) | stable, tiny |

**Standard library covers the rest on purpose:** `net/http` (method+path routing), `crypto/tls` (TLS 1.3, mTLS), `crypto/x509` (private CA), `crypto/aes`+`cipher` (GCM for secrets at rest), `crypto/subtle`, `log/slog`, `embed`, `encoding/json`, `testing/synctest`.

Rejected: web frameworks (gin/echo/fiber — unnecessary surface), ORMs, gorilla/websocket (fine, but one WS lib is enough), JWT libraries (opaque tokens are simpler and revocable).

Install:
```bash
go get github.com/coder/websocket@latest modernc.org/sqlite@latest \
       golang.org/x/time@latest golang.org/x/oauth2@latest github.com/BurntSushi/toml@latest
go mod tidy && go mod verify
```

## 3. Frontend dependencies (`web/`)

| Package | Type | Purpose |
|---|---|---|
| `svelte` (5.x) | dep | UI |
| `vite`, `@sveltejs/vite-plugin-svelte` | dev | build |
| `typescript`, `svelte-check` | dev | types (TypeScript stays on 6.x: 7.x is the Go-native compiler without the JS API `svelte-check` uses) |
| `@lucide/svelte` | dep | icons |
| `@fontsource/figtree`, `@fontsource/jetbrains-mono` | dep | self-hosted fonts (no CDN) |
| `uplot` | dep | charts (≈ 50 kB, canvas) |
| `bits-ui` | dep | headless accessible primitives |
| `qrcode` | dep | token QR on Access page |
| `vitest`, `@testing-library/svelte`, `jsdom` | dev | unit tests |
| `@playwright/test` | dev | e2e |
| `eslint`, `eslint-plugin-svelte`, `typescript-eslint`, `prettier`, `prettier-plugin-svelte` | dev | lint/format |

Added so far (M4 slice 1): `svelte`, `@lucide/svelte`, `vite`, `@sveltejs/vite-plugin-svelte`, `typescript`, `svelte-check`, `vitest`, `prettier`, `prettier-plugin-svelte`. The rest come with the slice that needs them.

Install (latest at time of adding, then locked):
```bash
cd web
bun add --exact svelte@latest @lucide/svelte@latest @fontsource/figtree@latest \
         @fontsource/jetbrains-mono@latest uplot@latest bits-ui@latest qrcode@latest
bun add --dev --exact vite@latest @sveltejs/vite-plugin-svelte@latest typescript@latest svelte-check@latest \
            vitest@latest @testing-library/svelte@latest jsdom@latest @playwright/test@latest \
            eslint@latest eslint-plugin-svelte@latest typescript-eslint@latest \
            prettier@latest prettier-plugin-svelte@latest
```
Commit `web/bun.lock` (Bun's text lockfile) and install in CI with `bun install --frozen-lockfile`.

`web/bunfig.toml` (supply-chain hardening):
```toml
[install]
exact = true                    # exact versions in package.json, no ^ ranges
saveTextLockfile = true         # reviewable bun.lock diffs
minimumReleaseAge = 604800      # seconds = 7 days cool-down against fresh malicious publishes
                                # (check the key against your Bun version's docs; needs a recent Bun)
```
Bun **does not run dependency lifecycle scripts** (`postinstall` etc.) unless the package is listed in `trustedDependencies` in `package.json`. Keep that list empty by default and add entries only after review (e.g. nothing for Playwright — install its browsers explicitly with `bunx playwright install chromium`).

## 4. Security & malware tooling (required)

| Tool | Catches | Where |
|---|---|---|
| **govulncheck** | known vulns in Go deps *actually reachable* from our code | pre-push, CI, nightly |
| **osv-scanner** | known vulns across go.mod + bun.lock (OSV database; if your osv-scanner version can't parse bun.lock yet, scan an SBOM from Syft instead) | CI, nightly |
| **gosec** | Go SAST (weak crypto, injection, file perms…) | CI |
| **staticcheck** / **golangci-lint** | bugs, misuse (incl. `errcheck`, `bodyclose`, `noctx`) | pre-commit, CI |
| **Semgrep** (`p/golang`, `p/typescript`, `p/secrets`, `p/owasp-top-ten`) | SAST, custom rules (e.g. "no raw frame proxy to Soloist") | CI |
| **Trivy** (`trivy fs --scanners vuln,secret,misconfig,license`) | vulns, secrets, systemd/Dockerfile misconfig, licences | CI |
| **gitleaks** | committed secrets (`spak_`, `shub_` custom rules) | pre-commit, CI |
| **Socket** (GitHub app + `socket scan create` in CI) | **malware & suspicious behaviour** in npm packages: install scripts, obfuscation, network/shell access, typosquats | on every lockfile change |
| **bun audit --audit-level=high** | npm registry advisories for everything in bun.lock | CI |
| **ClamAV** (`clamscan`) | malware in downloaded artefacts (Soloist archives, release tarballs) | Soloist update routine, release job |
| **zizmor** | insecure GitHub Actions workflows (injection, over-broad permissions, unpinned actions) | CI (planned, not wired in yet) |
| **OpenSSF Scorecard** | repo security posture | weekly |
| **Syft** → **Grype** | SBOM (SPDX/CycloneDX) + vuln scan of the shipped binary | release |
| **cosign** (keyless) + SLSA provenance | signed release artefacts users can verify | release |

Fedora install:
```bash
sudo dnf install clamav clamav-update golang-github-gitleaks trivy   # if packaged; else use release binaries below
sudo freshclam
go install golang.org/x/vuln/cmd/govulncheck@latest
go install github.com/securego/gosec/v2/cmd/gosec@latest
go install honnef.co/go/tools/cmd/staticcheck@latest
go install github.com/google/osv-scanner/v2/cmd/osv-scanner@latest
go install mvdan.cc/gofumpt@latest
pipx install semgrep zizmor
bun add -g @socketsecurity/cli
# golangci-lint, trivy, semgrep: ./tools/install-release-tools.sh (run by `make tools` and CI;
# checksum-verified release archives, versions from tools/versions.env).
# syft, grype, cosign (M6): install from their official GitHub releases and verify
# checksums/signatures (cosign verify-blob) before putting them on PATH.
```
Dev-tool versions are pinned in `tools/versions.env` and bumped by Renovate like everything else.

## 5. Update pipeline

`renovate.json` (essentials):
```json
{
  "extends": ["config:best-practices", ":semanticCommits", "helpers:pinGitHubActionDigests"],
  "rangeStrategy": "pin",
  "minimumReleaseAge": "7 days",
  "lockFileMaintenance": { "enabled": true, "schedule": ["before 6am on monday"] },
  "vulnerabilityAlerts": { "enabled": true, "minimumReleaseAge": null, "labels": ["security"] },
  "packageRules": [
    { "matchManagers": ["npm"], "minimumReleaseAge": "7 days" },
    { "matchManagers": ["gomod"], "minimumReleaseAge": "7 days", "postUpdateOptions": ["gomodTidy"] },
    { "matchUpdateTypes": ["patch", "minor"], "matchCurrentVersion": "!/^0/", "automerge": true },
    { "matchUpdateTypes": ["major"], "automerge": false, "labels": ["major"] },
    { "matchManagers": ["github-actions"], "automerge": true }
  ]
}
```
Auto-merge only happens when **all** CI security jobs pass.

`make deps-update` (manual "give me latest now"):
```bash
go get -u ./... && go get toolchain@latest && go mod tidy && go mod verify
(cd web && bun update --latest)
make lint test sec
```

## 6. CI plugins (GitHub Actions)
- `actions/checkout`, `actions/setup-go`, `oven-sh/setup-bun`, `actions/setup-node` (Playwright job only) — **pinned by full commit SHA**, Renovate keeps them current.
- `github/codeql-action` (Go + JS/TS) for extra SAST.
- Workflow `permissions: {}` at top, grant per job (`contents: read` default; `id-token: write` only on release for cosign).
- `step-security/harden-runner` in audit mode to log egress from CI jobs.

## 7. Editor / local plugins (recommended)
- VS Code / Zed: `golang.go` (gopls), `svelte.svelte-vscode`, ESLint, Prettier, `semgrep`, `gitleaks` pre-commit, EditorConfig.
- `pre-commit` hooks: gofumpt, golangci-lint (fast linters), prettier, gitleaks, `go mod verify`.

## 8. Adding a dependency — checklist
- [ ] Standard library can't reasonably do it
- [ ] Actively maintained (release in last 12 months), ≥ 2 maintainers or org-owned
- [ ] Licence compatible (MIT/BSD/Apache/ISC/OFL)
- [ ] Socket/OSV/Scorecard reviewed; no install scripts (or explicitly allow-listed)
- [ ] Added at `@latest`, exact-pinned, lockfile committed
- [ ] Listed in this file with purpose and "why this one"
- [ ] `make sec` clean
