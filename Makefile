include tools/versions.env

GO ?= go

.PHONY: build test lint sec tools deps-update

build:
	CGO_ENABLED=0 $(GO) build -trimpath -o bin/soloist-hub ./cmd/soloist-hub

# -race needs cgo (gcc), so it is the one place CGO_ENABLED isn't forced to 0.
test:
	$(GO) test -race ./...

lint:
	@out=$$(gofumpt -l .); if [ -n "$$out" ]; then echo "gofumpt needed:"; echo "$$out"; exit 1; fi
	$(GO) vet ./...
	staticcheck ./...
	golangci-lint run

sec:
	govulncheck ./...
	gosec ./...
	osv-scanner scan source -r .
	semgrep scan --error --config p/golang --config p/secrets --config p/owasp-top-ten
	trivy fs --exit-code 1 --severity HIGH,CRITICAL --scanners vuln,secret,misconfig --skip-files .env .
	gitleaks git --redact

# golangci-lint, semgrep and trivy: install from their releases with checksum verification
# (docs/dependencies_and_plugins.md §4), not via go install.
tools:
	$(GO) install mvdan.cc/gofumpt@$(GOFUMPT_VERSION)
	$(GO) install honnef.co/go/tools/cmd/staticcheck@$(STATICCHECK_VERSION)
	$(GO) install golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION)
	$(GO) install github.com/securego/gosec/v2/cmd/gosec@$(GOSEC_VERSION)
	$(GO) install github.com/google/osv-scanner/v2/cmd/osv-scanner@$(OSV_SCANNER_VERSION)
	$(GO) install github.com/zricethezav/gitleaks/v8@$(GITLEAKS_VERSION)

deps-update:
	$(GO) get -u ./... && $(GO) get toolchain@latest && $(GO) mod tidy && $(GO) mod verify
	$(MAKE) lint test sec
