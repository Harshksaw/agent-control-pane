# Milestones

Reordered from the original brief because the goal changed from "a control
plane for me" to "an open-source product other people install". That moves the
device protocol from last to first.

## Phase 1 — hub, protocol, first device  (this milestone)

Delivered:

- PostgreSQL with `principals`, `devices`, `enrollment_tokens`, `events`,
  `audit_events`, `idempotency_keys`
- Hub API: health, enrollment tokens, device enrollment, device listing,
  revocation, audit chain verification
- WebSocket device channel: hello, heartbeat, observed state, reconnect
- Reference agent in Python: enroll, connect, reconnect with backoff
- Jailed sandbox: code-server + Claude Code, resource limited, no docker socket
- Backup, restore, health-check scripts; Makefile; test suite

Acceptance:

- [x] `make up` brings up postgres + hub, migrations applied
- [x] `make token` mints a single-use enrollment token
- [x] Agent enrolls and appears in `make devices` as `online`
- [x] Killing the agent flips it to `offline`; restarting it reconnects
- [x] `make audit-verify` reports a valid chain
- [x] The app role cannot delete audit rows
- [ ] Restore onto a **fresh** machine from `backups/` alone

The last box is unticked on purpose. It is the only acceptance test that proves
the foundation is real, and it has not been exercised yet.

Known gaps carried into Phase 2:

- `make test` runs against the live development database and leaves test rows
  behind. It needs its own database before anyone else runs it.
- `make sandbox-isolate` is manual and does not survive a reboot.
- No disk quota on the sandbox workspace volume.
- No rate limiting on `/devices/enroll` or the WebSocket endpoint.

## Phase 2 — browser access and foundation repair

- Namecheap nameservers moved to Cloudflare
- Named tunnel, `cloudflared` profile enabled in the hub compose file
- Cloudflare Access policy with MFA on the hub and the sandbox
- Proves the "device behind NAT reaches the hub" path end to end

Foundation repair, all of it blocking Phase 3:

- Test database isolation. Leases are concurrency code.
- Restore onto a fresh machine from `backups/` alone (the unticked box above)
- Rate limiting on `/devices/enroll` and the WebSocket endpoint
- `make sandbox-isolate` persists across reboot

## Phase 3a — first supervised run

The first milestone that kills a fear from `docs/product.md`.

- `runs` and `projects` tables; leases with `claimed_by`, `lease_expires_at`
- One runner adapter, running on the device
- Budget enforcement in tokens and wall clock; dollars derived from an editable
  price map, never hardcoded
- `git worktree` and branch per run
- `run.cancel`, including budget breach as an internally triggered cancel
- SSE log stream
- Idempotency middleware using the table that already exists

CLI only, no UI. Ends with: you start a run, watch it stream, and it stops
itself at the ceiling.

## Phase 3b — human in the loop

- `action.propose` / `action.approved` wired to a policy evaluator
- Declarative ops verbs per project; no arbitrary root shell
- Secret brokering: per run, scoped, short lived, never written to device disk
- Ed25519 device keypairs replacing the long-lived `device_secret`

Ends with: the agent asks before it pushes, and you say no.

## Phase 3c — dashboard

Vite + React SPA, static, served by the hub. Devices, runs, live logs, diff
review, approve and deny, audit trail.

The run detail view is where the craft budget goes. See `docs/product.md`.

## Phase 3d — reconcile

- `desired_state` on projects, drift detection, automatic converge runs
- Tighter policy for autonomous runs than human triggered ones
- Loop protection: three failures on one drift signature stops and pages

## Phase 4 — plugins, one at a time

Each optional and off by default: coder, portainer, prometheus, meshcentral. A
plugin that becomes mandatory has moved into the core, and that should be a
deliberate decision, not a drift.

## Before open sourcing

- gVisor as the default sandbox runtime, with the toolchain verified under
  `runsc` first
- A *What this does not protect you from* section in the README
- Quickstart that ends in a supervised run on localhost, not a green dot
- Protocol conformance suite, so a second SDK is possible
- A real name

## Deferred, deliberately

- Go agent — after the protocol stops changing
- `run.pause`, `run.resume`, `run.steer` — names reserved, not implemented
- Multi-tenancy — schema is ready (`org_id`), logic is not
- Hosted offering — self-host has to be good first
- RBAC beyond a single owner
