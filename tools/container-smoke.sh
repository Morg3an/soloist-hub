#!/usr/bin/env bash
# Runs deploy/container/compose.yaml as shipped (host network) with the fake Soloist in the
# soloist role, then checks the hub: health, a token, 401 without one, the WebSocket only on
# loopback, doctor healthy. Needs ports 9090 and 8443 free (stop your own soloist and hub).
# Usage: make release VERSION=v0.0.0 && make image VERSION=v0.0.0 && tools/container-smoke.sh soloist-hub:v0.0.0
set -euo pipefail
cd "$(dirname "$0")/.."
image=${1:?usage: tools/container-smoke.sh IMAGE}
tmp=$(mktemp -d)
CGO_ENABLED=0 GOTOOLCHAIN=auto go build -o "$tmp/bin/soloist" ./cmd/fake-soloist
cp internal/upstream/fixtures/playback.jsonl "$tmp/bin/"
install -d -m 700 "$tmp/hub" "$tmp/soloist" "$tmp/cache" "$tmp/run/pulse"
touch "$tmp/run/pulse/native" # stand-in for the sound socket
cat >"$tmp/.env" <<EOF
UID=$(id -u)
GID=$(id -g)
DEVICE_NAME=smoke
SOLOIST_BIN=$tmp/bin/soloist
HUB_DATA=$tmp/hub
SOLOIST_DATA=$tmp/soloist
SOLOIST_CACHE=$tmp/cache
IMAGE=$image
EOF
cat >"$tmp/fake.yaml" <<EOF
services:
  soloist:
    command: ["/opt/soloist/soloist", "-fixture", "/opt/soloist/playback.jsonl", "-httptest.serve=127.0.0.1:9090"]
    volumes: ["$tmp/bin/playback.jsonl:/opt/soloist/playback.jsonl:ro,z"]
EOF
compose() { XDG_RUNTIME_DIR=$tmp/run docker compose --env-file "$tmp/.env" -f deploy/container/compose.yaml -f "$tmp/fake.yaml" -p soloist-hub-smoke "$@"; }
cleanup() {
	local rc=$?
	[ "$rc" -eq 0 ] || compose logs --no-color || true
	compose down >/dev/null 2>&1 || true
	rm -rf "$tmp"
}
trap cleanup EXIT

compose up -d --wait --wait-timeout 90
ca=(--cacert "$tmp/hub/tls/ca.pem")
code() { curl -sS "${ca[@]}" -o /dev/null -w '%{http_code}' "$@"; }
fail() { echo "FAIL $*" >&2; exit 1; }

[ "$(code https://127.0.0.1:8443/api/v1/health)" = 200 ] || fail "health"
[ "$(code https://127.0.0.1:8443/api/v1/state)" = 401 ] || fail "state without a token is not 401"
tok=$(compose run --rm -T setup soloist-hub token create -name smoke -scopes read | grep -o 'shub_[A-Za-z0-9_-]*' | head -1)
[ -n "$tok" ] || fail "token create"
[ "$(code -H "Authorization: Bearer $tok" https://127.0.0.1:8443/api/v1/state)" = 200 ] || fail "state with a token"
# The WebSocket must listen on loopback only (AGENTS.md rule 1).
ws=$(ss -Hltn 'sport = :9090' | awk '{print $4}')
[ "$ws" = 127.0.0.1:9090 ] || fail "port 9090 should listen on 127.0.0.1 only, listens on: $ws"
compose exec -T hub soloist-hub doctor || fail "doctor"
[ "$(docker inspect -f '{{.State.Health.Status}}' soloist-hub-smoke-hub-1)" = healthy ] || fail "hub not healthy"
echo "container smoke test passed"
