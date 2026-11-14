# Host hardening: who builds production, and the first install's signature

Status: **proposal, for the owner's approval.** Covers two of STATUS's
Known risks: "`ubuntu` builds production" (review F-01) and "First install
is checksum-only". The third, production Postgres in its own container, is
already planned in `infra/deploy/containers.md` and waits only for a time
the owner chooses.

## 1. Production is built by a user without sudo

### What is wrong today

`infra/deploy/install.sh update` runs on every green commit of `main`
(D-040). It builds as `ubuntu`:

- `go build` and `pnpm install && pnpm --filter web build` run as `ubuntu`.
- `ubuntu` has **passwordless sudo** and is in `docker`.
- Any install script in the npm tree runs as `ubuntu`, which amounts to
  root.
- The outputs (`/opt/remote-orchestrator/bin`, `src/apps/web/.next`) are
  owned by `ubuntu`, and `migrate` runs `bin/control-plane` **as root**.

The services already run as their own users (D-061). The build is the
remaining path from a poisoned dependency to root.

### Proposal

1. **A build user, `ro-build`.**
   - It is a system user with no login.
   - It is in none of `sudo`, `docker` or `adm`.
   - Its home is `/var/lib/ro-build`, which holds its Go module cache, Go
     build cache and pnpm store.
2. **The source reaches it as files, not as a checkout.**
   - `ubuntu` still fetches, because the checkout uses its GitHub sign-in.
     A fetch runs none of the repository's code.
   - Root then exports the ref with `git archive <commit>` into
     `/var/lib/ro-build/work/<commit>`, owned by `ro-build`.
3. **`ro-build` builds there, with network.**
   - `go build -o work/<commit>/out/bin ./cmd/...`
   - `pnpm install --frozen-lockfile`
   - `next build` with `output: "standalone"` and
     `outputFileTracingRoot` set to the repository root. Next then writes
     a self-contained server, with only the `node_modules` it uses.
4. **Root installs the results, root-owned.** Nothing `ro-build` can write
   is run by a service.
   - Binaries are installed with `install -o root -g root -m 0755` into
     `/opt/remote-orchestrator/bin`, which becomes root-owned 0755.
   - The dashboard is copied to `/opt/remote-orchestrator/web/<commit>`:
     the standalone server, `.next/static` and `public`. `web/current`
     then points to it.
   - `ro-web.service` runs `node web/current/apps/web/server.js`
     instead of `next start` in the checkout.
   - The last three dashboard builds are kept, so a rollback is a
     symlink.
5. **`migrate` runs as `ro-control-plane`, not root.** It reads the same
   env file the service does. A bad binary then holds the database role
   it already has, and nothing more.
6. **Turned on once, by the owner.**
   - A new stage, `install.sh build-user`, creates `ro-build`. It moves
     the build caches and writes `/etc/remote-orchestrator/build-user`.
   - `update` takes the new path only when that file exists. Until then
     it builds exactly as today, so merging this changes no deploy.
   - It follows the same pattern as `install.sh users` (D-061).
   - To roll back, delete the file and run `update`.

### What it does not fix

- **A poisoned dependency still poisons the output.** `ro-build` can
  write the binaries root then installs, and they run as the service
  users. This closes the path to **root**, not the path into the app.
  Pinned lockfiles (already the case) and CI on the same commit are the
  defence there.
- **`ubuntu` keeps sudo.** It is the owner's admin account. Building off
  it is the point; removing its sudo is not proposed.

### Ruled out

- **Building as root.** Worse than today.
- **Building in a container.** It is stronger, but it means a Docker
  image to maintain, Docker socket access from the deploy, and slower
  builds. Revisit if the dependency tree grows.
- **Keeping `next start` in the checkout, chowned to root after the
  build.** pnpm's symlinked `node_modules` makes that copy fragile, and
  the service would still run from a tree `ro-build` wrote.

### Verification before merge

- `install.sh update` is run on the VPS without the marker. The deploy
  must be byte-for-byte as before.
- Then `build-user` and `update` are run with the marker, and checked:
  - every service answers;
  - the browser suites pass against the standalone server;
  - `stat` shows root owning `bin/` and `web/`;
  - `ps` shows no build process as `ubuntu`.
- These two runs are the owner's steps (root).

## 2. The first install checks the release signature

### What is wrong today

`scripts/install.sh` (the `curl … | sh` installer):

- checks the tarball against `SHA256SUMS`, but does not check the
  signature on `SHA256SUMS`;
- as root, runs the downloaded `ro-worker` (`setup-run-user`).

Self-update does check the signature (D-033).

### What a signature in the script can and cannot do

The script and the tarballs are served from the same folder,
`/var/www/ro-downloads`, written by `ro-release` (checked 13 Nov). Whoever
can alter a tarball there can alter `install.sh` too, and a script that
skips the check checks nothing. So a check inside the script:

- **does protect a script fetched from somewhere else.** A careful user
  takes `install.sh` from GitHub at the release tag, then downloads from
  the server. The signature then binds the binaries to the release key,
  not to the server.
- **does protect against a copy of the downloads served elsewhere** (a
  mirror or CDN, none today).
- **does not protect the default `curl … | sh`** from a compromised
  download folder. That remains trust in the server and its TLS, and the
  README should say so plainly.

It is still worth doing. The cost is small, it makes the verified-install
path real, and it closes the gap between the first install and
self-update, which already checks.

### Proposal

1. **Bake the release public keys into `install.sh` at publish time.**
   - They go in as PEM, from the same list as
     `go/internal/worker/update/keys.go`.
   - A Go test fails if the two differ.
2. **Verify before extracting.** The script:
   - downloads `SHA256SUMS.sig`;
   - rebuilds the signed message (`ro-release-v1\n<version>\n` followed by
     the exact bytes of `SHA256SUMS`, as `release.Verify` does);
   - checks it with `openssl pkeyutl -verify -pubin -rawin` against each
     key.
3. **When the signature can't be checked** (no OpenSSL 3; macOS's
   LibreSSL has no `-rawin`):
   - **Without root**, the script warns and goes on with the checksum, as
     today.
   - **As root**, it stops unless `RO_SKIP_SIGNATURE=1`. Root is where a
     bad binary costs the most, and Linux servers have OpenSSL 3.
   - **A bad signature** stops it in every case.
4. **Document a "verified install".** Fetch `install.sh` from GitHub at
   the tag, compare its sha256 with the signed `SHA256SUMS`, then run it.

### Ruled out

- **Checking with the downloaded `ro-worker`.** That is circular: the
  binary being checked would do the checking.
- **minisign or cosign on the user's machine.** Neither is commonly
  installed, and OpenSSL 3 is.

## 3. Production Postgres in its own container

No new design: `infra/deploy/containers.md` "Production's own Postgres"
is the plan. It stops the control plane for a dump and restore (minutes
at today's 40 MB), so it needs the owner present and a time.

## Order

1. §2 first: script only, no host change, testable in CI with a
   signed fixture.
2. §1 next: a PR that changes nothing until the owner runs `build-user`.
3. §3 when the owner picks a time.

## Decisions to record if approved

- **D-083:** production is built by `ro-build`, installed root-owned,
  dashboard standalone, migrate as `ro-control-plane`.
- **D-084:** the first install verifies the release signature, and stops
  as root when it can't.
