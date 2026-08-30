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

## Phase 2 — browser access

- Namecheap nameservers moved to Cloudflare
- Named tunnel, `cloudflared` profile enabled in the hub compose file
- Cloudflare Access policy with MFA on the hub and the sandbox
- Proves the "device behind NAT reaches the hub" path end to end

## Phase 3 — supervision

- Task leases: `claimed_by`, `lease_expires_at`, heartbeat, reclaim on expiry
- Agent runs with budgets: max runtime, max cost, max tokens
- Next.js dashboard: devices, runs, audit trail, pause and cancel
- Idempotency middleware using the table that already exists

## Phase 4 — plugins, one at a time

Each is optional and off by default: coder, portainer, prometheus, openhands,
meshcentral. A plugin that becomes mandatory has moved into the core, and that
should be a deliberate decision, not a drift.

## Deferred, deliberately

- Go agent — after the protocol stops changing
- Multi-tenancy — schema is ready (`org_id`), logic is not
- Hosted offering — self-host has to be good first
