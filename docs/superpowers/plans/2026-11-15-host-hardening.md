# Host hardening: task plan

Design: `docs/superpowers/specs/2026-11-13-host-hardening-design.md`,
approved by the owner on 15 Nov (D-083, D-084). Two PRs, in this order.
The Postgres container move (§3) keeps its own plan in
`infra/deploy/containers.md` and waits for a time the owner picks.

## PR 1: the first install checks the signature (D-084)

- [x] **H1.** `scripts/install.sh`: release keys in the script; download
  `SHA256SUMS.sig`; verify with `openssl pkeyutl -verify -pubin -rawin`
  before the checksum; bad or missing signature stops; can't check warns
  without root and stops as root; `RO_SKIP_SIGNATURE=1`.
- [x] **H2.** Go test: the keys in `install.sh` equal `keys.go`'s.
- [x] **H3.** Tests (`scripts/tests`, in `task test:infra`): a release
  signed with a test key from `file://`: good, wrong key, altered sums,
  missing signature, skip, no OpenSSL 3 as user and as root.
- [x] **H4.** `scripts/release/smoke.sh` checks the signature when the
  release is signed; `ro-release-build` signs before the smoke test so it
  runs against the real key (takes effect when the owner re-runs
  `infra/ci/install.sh`).
- [x] **H5.** Docs: `docs/install.md` (verified install, the new errors),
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
- [x] **H11.** Owner, on the VPS: `install.sh update` without the marker,
  then `build-user` and `update`; check services, browser suites against
  the standalone server, `stat` of `bin/` and `web/`, no build as `ubuntu`.
  Done 21 Nov: the 11:22 automatic deploy of `6414ec2` without the marker,
  then the owner's `build-user` at 11:25, which built and deployed as
  `ro-build`. `bin/` and every file under `web/current` are root's;
  `ro-web` runs `server.js` from `web/current`; site and API answer. The
  browser suites were not re-run against production (CI runs them on the
  same commit). Left: `/opt/remote-orchestrator` itself is still
  `ubuntu`'s, so `ubuntu` could swap `bin/` (it has sudo anyway).
