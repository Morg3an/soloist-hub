# Changelog

## M0 — Foundations (in progress)
- Repo scaffold (`cmd/`, `internal/`, `web/`, `docs/`), empty `main.go`, Makefile, CI skeleton, Renovate, pre-commit, gitleaks rules.
- `deploy/systemd/soloist.service`: Soloist pinned to `127.0.0.1:9090`, exits 1/10 not restarted, sandboxed, device name = hostname, API key via `setup-api-key` (no `-k`, closes R2).
- CI runs `make test`.
- Soloist hash log started: 2.0.0.26 (build 2026-12-14, expires 2027-03-14).
- Demo: _pending — `systemctl --user status soloist` across a reboot + `soloist ctl -w 127.0.0.1:9090 now --json`._
