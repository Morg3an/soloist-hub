#!/usr/bin/env bash
# Installs the dev tools that aren't `go install`-able, at the versions in tools/versions.env:
# golangci-lint and trivy from their GitHub release archives (sha256-checked against the
# release's checksum file), semgrep via pipx. Binaries go to $BIN (default ~/.local/bin).
set -euo pipefail
cd "$(dirname "$0")/.."
# shellcheck source=versions.env
. tools/versions.env
BIN=${BIN:-$HOME/.local/bin}
mkdir -p "$BIN"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

# install_release <base-url> <archive> <checksums-file> <path-in-archive> <name>
install_release() {
	curl -fsSL --retry 3 -o "$tmp/$2" "$1/$2"
	curl -fsSL --retry 3 -o "$tmp/$3" "$1/$3"
	(cd "$tmp" && grep " $2\$" "$3" | sha256sum -c --status -) || { echo "checksum mismatch: $2" >&2; exit 1; }
	tar -xzf "$tmp/$2" -C "$tmp" "$4"
	install -m 755 "$tmp/$4" "$BIN/$5"
}

v=${GOLANGCI_LINT_VERSION#v}
install_release "https://github.com/golangci/golangci-lint/releases/download/v$v" \
	"golangci-lint-$v-linux-amd64.tar.gz" "golangci-lint-$v-checksums.txt" \
	"golangci-lint-$v-linux-amd64/golangci-lint" golangci-lint
v=${TRIVY_VERSION#v}
install_release "https://github.com/aquasecurity/trivy/releases/download/v$v" \
	"trivy_${v}_Linux-64bit.tar.gz" "trivy_${v}_checksums.txt" trivy trivy
pipx install --force --quiet "semgrep==$SEMGREP_VERSION" >/dev/null
echo "installed golangci-lint $GOLANGCI_LINT_VERSION, trivy $TRIVY_VERSION, semgrep $SEMGREP_VERSION"
