#!/usr/bin/env bash
# Builds the release tarballs and SHA256SUMS into dist/, one tarball per CPU. Reproducible:
# the same commit gives the same bytes (fixed times, owners, order and Go build flags), which
# the release workflow checks by building twice. Usage: tools/release.sh v1.0.0 (make release).
set -euo pipefail
cd "$(dirname "$0")/.."
ver=${1:-}
[[ $ver =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo "usage: tools/release.sh vX.Y.Z" >&2; exit 1; }
SOURCE_DATE_EPOCH=$(git log -1 --format=%ct)
export SOURCE_DATE_EPOCH CGO_ENABLED=0 GOTOOLCHAIN=auto

make --no-print-directory web # the dashboard, embedded by the Go build
rm -rf dist
mkdir -p dist
for arch in amd64 arm64; do
	name=soloist-hub-$ver-linux-$arch
	d=dist/$name
	mkdir -p "$d/systemd" "$d/container/quadlet"
	GOOS=linux GOARCH=$arch go build -trimpath -ldflags "-s -w -buildid= -X main.release=$ver" -o "$d/soloist-hub" ./cmd/soloist-hub
	cp deploy/install.sh README.md CHANGELOG.md LICENSE "$d/"
	cp deploy/systemd/* "$d/systemd/"
	cp deploy/container/compose.yaml deploy/container/.env.example "$d/container/"
	cp deploy/container/quadlet/*.container "$d/container/quadlet/"
	chmod 755 "$d" "$d/systemd" "$d/container" "$d/container/quadlet" "$d/soloist-hub" "$d/install.sh"
	chmod 644 "$d"/*.md "$d/LICENSE" "$d"/systemd/* "$d"/container/compose.yaml "$d"/container/.env.example "$d"/container/quadlet/*
	tar --sort=name --mtime="@$SOURCE_DATE_EPOCH" --owner=0 --group=0 --numeric-owner --format=gnu \
		-C dist -cf - "$name" | gzip -9n >"dist/$name.tar.gz"
	rm -rf "$d"
done
(cd dist && sha256sum -- *.tar.gz >SHA256SUMS)
cat dist/SHA256SUMS
