include tools/versions.env

GO ?= go
# Fedora's Go defaults to GOTOOLCHAIN=local; let go.mod's toolchain line fetch the pinned,
# checksum-verified compiler (docs/dependencies_and_plugins.md §1), and put that go first on
# PATH: analysers (govulncheck) call `go` themselves and fail on an older one. Also
# GOPATH/bin, where `make tools` installs.
export GOTOOLCHAIN ?= auto
export PATH := $(shell GOTOOLCHAIN=auto $(GO) env GOROOT)/bin:$(shell $(GO) env GOPATH)/bin:$(PATH)

.PHONY: build web fake-soloist dev e2e test lint sec tools deps-update release image

# VERSION: the release tag (set by the release workflow); empty shows the git revision.
VERSION ?=
build: web
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags "-X main.release=$(VERSION)" -o bin/soloist-hub ./cmd/soloist-hub

# Release tarballs + SHA256SUMS in dist/, reproducible; the release workflow runs this on a v* tag.
release:
	./tools/release.sh $(VERSION)

# image: the container image from the tarball of the same VERSION (run make release first).
image:
	@test -n "$(VERSION)" || { echo "usage: make image VERSION=vX.Y.Z (after make release VERSION=vX.Y.Z)" >&2; exit 1; }
	docker build -f deploy/container/Dockerfile --build-arg VERSION=$(VERSION) -t soloist-hub:$(VERSION) .

# The dashboard, embedded by the Go build (web/embed.go). Bun version: web/.bun-version.
web:
	cd web && bun install --frozen-lockfile && bun run build
	@# Some npm packages ship Go code (flatted, via eslint). A go.mod makes node_modules its own
	@# module, so ./... in go test, vet, gosec and the linters never builds or scans it.
	printf 'module ignore\n' > web/node_modules/go.mod

# A recorded Soloist session for dashboard work without Spotify (cmd/fake-soloist).
fake-soloist:
	$(GO) run ./cmd/fake-soloist

# Vite with hot reload on http://localhost:5173, proxying /api to a running hub (the systemd
# service by default; HUB_URL / HUB_CA for another). Pair the page with `soloist-hub pair`.
dev:
	cd web && bun install --frozen-lockfile && bun run dev

# The built dashboard against the fake Soloist in headless Firefox (web/e2e/e2e.ts).
e2e: build
	CGO_ENABLED=0 $(GO) build -o bin/fake-soloist ./cmd/fake-soloist
	cd web && bun run e2e

# -race needs cgo (gcc), so it is the one place CGO_ENABLED isn't forced to 0.
test:
	$(GO) test -race ./...
	cd web && bun run test

lint:
	@out=$$(gofumpt -l .); if [ -n "$$out" ]; then echo "gofumpt needed:"; echo "$$out"; exit 1; fi
	$(GO) vet ./...
	staticcheck ./...
	golangci-lint run
	cd web && bun run check && bun run lint && bun run format

sec:
	govulncheck ./...
	gosec -exclude-dir=node_modules ./...
	osv-scanner scan source -r .
	semgrep scan --error --config p/golang --config p/secrets --config p/owasp-top-ten --config p/typescript
	trivy fs --exit-code 1 --severity HIGH,CRITICAL --scanners vuln,secret,misconfig --skip-files .env .
	gitleaks git --redact
	cd web && bun audit --audit-level=high

# Go tools via go install; golangci-lint, trivy and semgrep via the release script
# (checksum-verified archives, docs/dependencies_and_plugins.md §4).
tools:
	./tools/install-release-tools.sh
	$(GO) install mvdan.cc/gofumpt@$(GOFUMPT_VERSION)
	$(GO) install honnef.co/go/tools/cmd/staticcheck@$(STATICCHECK_VERSION)
	$(GO) install golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION)
	$(GO) install github.com/securego/gosec/v2/cmd/gosec@$(GOSEC_VERSION)
	$(GO) install github.com/google/osv-scanner/v2/cmd/osv-scanner@$(OSV_SCANNER_VERSION)
	$(GO) install github.com/zricethezav/gitleaks/v8@$(GITLEAKS_VERSION)

deps-update:
	$(GO) get -u ./... && $(GO) get toolchain@latest && $(GO) mod tidy && $(GO) mod verify
	$(MAKE) lint test sec
