#!/usr/bin/env bash
# Installs the dev tools that aren't `go install`-able, at the versions in tools/versions.env:
# golangci-lint and trivy from their GitHub release archives (sha256-checked against the
# release's checksum file), semgrep via pipx. With `signing`: syft, grype and cosign instead.
# Binaries go to $BIN (default ~/.local/bin).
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

# `signing`: only the release tools (SBOM, SBOM scan, keyless signing), for the release workflow.
if [ "${1:-}" = signing ]; then
	v=${SYFT_VERSION#v}
	install_release "https://github.com/anchore/syft/releases/download/v$v" \
		"syft_${v}_linux_amd64.tar.gz" "syft_${v}_checksums.txt" syft syft
	v=${GRYPE_VERSION#v}
	install_release "https://github.com/anchore/grype/releases/download/v$v" \
		"grype_${v}_linux_amd64.tar.gz" "grype_${v}_checksums.txt" grype grype
	base="https://github.com/sigstore/cosign/releases/download/$COSIGN_VERSION" # a bare binary, not an archive
	curl -fsSL --retry 3 -o "$tmp/cosign-linux-amd64" "$base/cosign-linux-amd64"
	curl -fsSL --retry 3 -o "$tmp/cosign_checksums.txt" "$base/cosign_checksums.txt"
	(cd "$tmp" && grep " cosign-linux-amd64\$" cosign_checksums.txt | sha256sum -c --status -) || { echo "checksum mismatch: cosign" >&2; exit 1; }
	install -m 755 "$tmp/cosign-linux-amd64" "$BIN/cosign"
	echo "installed syft $SYFT_VERSION, grype $GRYPE_VERSION, cosign $COSIGN_VERSION"
	exit 0
fi

v=${GOLANGCI_LINT_VERSION#v}
install_release "https://github.com/golangci/golangci-lint/releases/download/v$v" \
	"golangci-lint-$v-linux-amd64.tar.gz" "golangci-lint-$v-checksums.txt" \
	"golangci-lint-$v-linux-amd64/golangci-lint" golangci-lint
v=${TRIVY_VERSION#v}
install_release "https://github.com/aquasecurity/trivy/releases/download/v$v" \
	"trivy_${v}_Linux-64bit.tar.gz" "trivy_${v}_checksums.txt" trivy trivy
pipx install --force --quiet "semgrep==$SEMGREP_VERSION" >/dev/null
echo "installed golangci-lint $GOLANGCI_LINT_VERSION, trivy $TRIVY_VERSION, semgrep $SEMGREP_VERSION"
