# Host hardening: task plan

Design: `docs/superpowers/specs/2026-11-13-host-hardening-design.md`,
approved by the owner on 15 Nov (D-083, D-084). Two PRs, in this order.
The Postgres container move (§3) keeps its own plan in
`infra/deploy/containers.md` and waits for a time the owner picks.

## PR 1: the first install checks the signature (D-084)

- [ ] **H1.** `scripts/install.sh`: release keys in the script; download
  `SHA256SUMS.sig`; verify with `openssl pkeyutl -verify -pubin -rawin`
  before the checksum; bad or missing signature stops; can't check warns
  without root and stops as root; `RO_SKIP_SIGNATURE=1`.
- [ ] **H2.** Go test: the keys in `install.sh` equal `keys.go`'s.
- [ ] **H3.** Tests (`scripts/tests`, in `task test:infra`): a release
  signed with a test key from `file://`: good, wrong key, altered sums,
  missing signature, skip, no OpenSSL 3 as user and as root.
- [ ] **H4.** `scripts/release/smoke.sh` checks the signature when the
  release is signed; `ro-release-build` signs before the smoke test so it
  runs against the real key (takes effect when the owner re-runs
  `infra/ci/install.sh`).
- [ ] **H5.** Docs: `docs/install.md` (verified install, the new errors),
  the script's header.

## PR 2: `ro-build` builds production (D-083)

- [x] **H6.** `install.sh build-user` creates `ro-build` (system user, no
  login, not in sudo/docker/adm, home `/var/lib/ro-build`) and writes the
  marker `/etc/remote-orchestrator/build-user`.
- [x] **H7.** With the marker, `fetch_and_build` exports the commit with
  `git archive` into `/var/lib/ro-build/work/<commit>`, builds as
  `ro-build`, and root installs the binaries root-owned into `bin/`.
- [x] **H8.** The dashboard builds standalone (`output: "standalone"`,
  `outputFileTracingRoot`) and is copied to `web/<commit>` with `static`
  and `public`; `web/current` points at it; the last three are kept;
  `ro-web.service` runs `node web/current/apps/web/server.js`.
- [x] **H9.** `migrate` runs as `ro-control-plane` with its env file.
- [x] **H10.** Without the marker, `update` deploys exactly as today
  (tests in `infra/deploy/tests`).
- [ ] **H11.** Owner, on the VPS: `install.sh update` without the marker,
  then `build-user` and `update`; check services, browser suites against
  the standalone server, `stat` of `bin/` and `web/`, no build as `ubuntu`.
