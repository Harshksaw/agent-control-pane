# Architecture

## What is core and what is a plugin

The single most important boundary in this project. The core is what makes the
product installable by someone who has never heard of Coder or Portainer.

```
CORE                                    PLUGINS (optional, off by default)
  hub       central brain                 coder        browser workspaces
  agent     runs on any machine           portainer    docker management
  protocol  the contract between them     prometheus   metrics
  runner    claude-code / openhands       meshcentral  break-glass access
  policy    budgets and approvals         cloudflare   zero-trust ingress
  dashboard supervision UI
```

`runner` and `policy` were moved into the core deliberately once the product
wedge was settled as agent supervision rather than fleet management (see
`docs/product.md`). Portainer and MeshCentral remain plugins because they are
fleet-management features. This is exactly the kind of decision the rule below
says must be deliberate rather than drift.

Rule: a new user must get a working hub and one connected device with **zero
plugins installed**. If a plugin becomes required, it has moved into the core
and that decision needs to be deliberate.

## Topology

```
                    Browser
                       │ HTTPS 443
                       ▼
             Cloudflare Access (MFA)
                       │
                  cloudflared
                       │
              ┌────────▼────────┐
              │      hub        │  FastAPI
              │  devices/tokens │
              │  events/audit   │
              └────────┬────────┘
                       │
                  PostgreSQL
                       │
        ┌──────────────┴───────────────┐
        │      WSS, dialed outbound     │
        ▼              ▼                ▼
   sandbox        personal Mac    someone else's VPS
   (device #1)    (device #2)     (after open source)
```

Every device speaks the same protocol. The local sandbox is not special; it is
device #1 so the protocol gets exercised against a machine we fully control
before anyone else's machine depends on it.

## Deliberate departures from the original brief

| Brief | Here | Reason |
|-------|------|--------|
| Fleet agent is Milestone 7 | Milestone 1 | For an open-source product the connection protocol *is* the product. Everything else is integration. |
| Go agent from the start | Python reference agent first | The protocol will change ten times in the first month. Rewriting a 400-line agent is a weekend; a wrong protocol is a year. Go follows once messages stabilise. |
| Windmill as workflow engine | not included | Section 26 of the brief specifies leases, claims, heartbeats and a nine-state machine. That is a durable execution engine. Running two is how the source of truth splits. Revisit only if the scheduling UI is worth the overlap. |
| Coder/OpenHands on the controller | control planes on hub, runtimes on devices | The brief also says a controller failure must not stop work, and that lab nodes are the default execution environment. Those cannot all be true with runtimes on the controller. |
| `users` table | `principals` table with nullable `org_id` | The brief already treats agents as actors (`actor_type: agent`). Modelling principals costs nothing now and avoids a migration once other people's data exists. |
| Audit log "immutable" | INSERT-only grant plus hash chain | A plain table is deletable by anything holding the app credentials. See below. |

## Audit integrity

Two independent mechanisms, because either alone is weak:

1. **Privilege separation.** Migrations run as the owner role
   (`ACP_MIGRATION_DATABASE_URL`); the application connects as `acp_app`, which
   is granted `SELECT, INSERT` on `audit_events` and has `UPDATE, DELETE,
   TRUNCATE` revoked. Stolen application credentials cannot erase history.
2. **Hash chain.** Each row stores `prev_hash` and a SHA-256 `hash` over the
   previous hash plus the canonical JSON of the row's fields. Anyone with owner
   access can still delete rows, but the break is detectable:
   `GET /api/v1/audit/verify` returns the sequence number where the chain fails.

3. **Serialised appends.** `services/audit.acquire_chain_lock` takes
   `pg_advisory_xact_lock` before reading the chain tip. Without it, two
   concurrent transactions read the same `prev_hash` and fork the chain —
   measured at 8 concurrent appends producing 4 distinct `prev_hash` values.
   That matters more here than for ordinary data: a fork caused by a race and a
   fork caused by tampering are indistinguishable, so a chain that breaks under
   normal load makes `verify` meaningless. The lock is transaction scoped, so a
   crash releases it rather than wedging every future write.

## State model: reconcile, do not just listen

Webhooks drop, arrive out of order, and lie after a restart. Devices therefore
report `observed_state` on every heartbeat, and the hub stores `desired_state`
separately. Convergence is level-triggered: compare, then act. Events are an
optimisation that makes reconciliation run sooner, never the only signal.

## Where execution happens

The hub sends a goal and a budget. The device runs the agent. The hub never
touches the code. Full reasoning, the `project` noun, the reconcile loop, ops
verbs and intervention semantics are in `docs/execution-model.md`.

## Settled decisions

| Question | Decision | Reason |
|----------|----------|--------|
| Product wedge | Agent supervision, not fleet management | Enrollment and heartbeat are commodity; budgets, approvals and provenance are not. `docs/product.md` |
| Dashboard | Vite + React SPA, static, served by the hub | Removes a Node container from every self-hosted install; worth more than SSR here |
| Sandbox isolation | gVisor (`runsc`) as the default, Firecracker documented | `cap_drop: ALL` is not a claim worth standing behind when inviting strangers to run autonomous agents |
| Durable execution | PostgreSQL `SKIP LOCKED` + lease table + `LISTEN/NOTIFY` | One source of truth, one backup. No Redis |
| Live run views | SSE for logs, WSS stays for device control | Unidirectional, free reconnect, far simpler through Cloudflare |
| Device credentials | Ed25519 keypair + signed challenge, short-lived session token | Once devices receive work, a stolen `device_secret` means executing tasks, not just faking metrics |

## Known gaps in this milestone

- No task execution yet. The protocol reserves the message names; the lease
  table is not built.
- No `project` model, so the hub knows machines exist but not what is supposed
  to be true on them.
- No dashboard. The API is the interface for now.
- Sandbox host isolation depends on an iptables rule that must be applied
  manually (`make sandbox-isolate`), because it modifies firewall state on a
  machine that runs production workloads.
- `make test` runs against the live development database. This blocks lease
  work: concurrency code that cannot be tested in isolation is concurrency code
  we do not have.
