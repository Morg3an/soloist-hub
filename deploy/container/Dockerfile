# One image, two roles (deploy/container/compose.yaml): the hub, and a runtime for the Soloist
# binary you download yourself and mount at /opt/soloist/soloist. Soloist itself is never in
# the image (AGENTS.md rule 6). The hub binary comes from the release tarball, unchanged.
# Build: make release VERSION=vX.Y.Z && make image VERSION=vX.Y.Z
# Hardening rationale: docs/security.md §6, "Containers".
FROM scratch AS tarball
ARG VERSION
ARG TARGETARCH
# ADD unpacks a local .tar.gz.
ADD dist/soloist-hub-${VERSION}-linux-${TARGETARCH}.tar.gz /

FROM debian:trixie-slim@sha256:8aa5a7bf5a1955bddbe7d74fcdd0b91ab30e74362a8b73af672b0481b35b44a0
ARG VERSION
ARG TARGETARCH
# Links the GHCR package to the repo.
LABEL org.opencontainers.image.source=https://github.com/Morg3an/soloist-hub \
	org.opencontainers.image.licenses=MIT \
	org.opencontainers.image.version=${VERSION}
# Soloist needs glibc 2.38+ and libatomic, and loads libpulse (output) and libpipewire at run
# time; ca-certificates is for the hub's calls to Spotify's Web API. upgrade: Debian's
# security fixes released since the pinned base image (the release scan fails on fixable highs).
RUN apt-get update \
	&& apt-get upgrade -y \
	&& apt-get install -y --no-install-recommends ca-certificates libatomic1 libpipewire-0.3-0t64 libpulse0 \
	&& rm -rf /var/lib/apt/lists/* \
	&& install -d -m 755 /home/app /data /cache /opt/soloist
COPY --from=tarball /soloist-hub-${VERSION}-linux-${TARGETARCH}/soloist-hub /usr/local/bin/soloist-hub
# Same paths as the units, under /data and /cache: hub data /data/soloist-hub, Soloist data
# /data/soloist, cache /cache/soloist. Sound: your Pulse socket mounted at /run/pulse/native.
# No XDG_RUNTIME_DIR: libpulse refuses one that isn't owned by the (run-time) uid.
ENV HOME=/home/app XDG_DATA_HOME=/data XDG_CACHE_HOME=/cache PULSE_SERVER=unix:/run/pulse/native SOLOIST_HUB_CONTAINER=1
# Overridden with your own uid (compose: user, Podman: UserNS=keep-id) so the mounted files
# and the sound server accept it.
USER 1000:1000
CMD ["soloist-hub", "serve", "-ws", "127.0.0.1:9090"]
