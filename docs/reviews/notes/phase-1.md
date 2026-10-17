# Phase 1 notes — inventory (what is on `main`)

Date: 2026-10-17. `main` = `bc54f91`. Everything below is checked against the
tree, not taken from the docs.

## Branches off `main`

`for b in $(git branch --format='%(refname:short)'); do echo "$b
$(git rev-list --count main..$b)"; done` (checked 17 Oct):

- Fully on `main` (0 commits): `deploy/infra-files`, `design/supervised-runs`,
  `dev`, `fix/announce-gap-offline`, `spike/acp-compatibility`, `main`.
- Off `main`: `runs/land-a2-a5` (19), `runs/a6-stop-hardening` (19),
  `runs/a8-service` (10), `runs/a4-protocol` (4), `runs/a6-with-a5-fix` (4),
  `runs/a3-store` (2), `runs/a5-executor` (2), `runs/a2-domain` (1),
  `runs/a6-stopping` (2), `ci/harden-workflow` (1), `ci/release-packages` (1),
  `fix/real-test-inconclusive` (1), `ui/radix-primitives` (2).

`origin/design/supervised-runs` still carries the #43–#46 merges and is not
an ancestor of `main` — the stacked-PR trap, still present (Phase 6, F-6-13).

## Components

| Component | Where | Binary / entry | State |
|---|---|---|---|
| Control plane | `go/internal/controlplane/` | `go/cmd/control-plane` | Real. API + auth + stores + gateway + terminal bridge. ~9k Go LOC + ~9k test LOC. |
| Worker | `go/internal/worker/` | `go/cmd/ro-worker` | Real. connection, daemon, tmux/pty, identity, heartbeat. |
| CLI | `go/cmd/ro/` | `ro` | Real (login/logout/status/identity). |
| Shared Go | `go/internal/platform/`, `transport/workerws` | | Real (ids, logging, config, ratelimit, worker ws). |
| Domain | `go/internal/domain/` | | Split: `worker` real; `approval/execution` exist only on the runs branches; `artifact/knowledge/objective/project` are empty packages. |
| Control-plane placeholders | `approvals`, `checkpoints`, `contextengine`, `events`, `leases`, `objectives`, `realtime`, `scheduler` | | `doc.go` only (`[no test files]` in the baseline). |
| Protocol | `protocol/proto/`, `protocol/openapi/`, `go/gen/` | | Real. One proto (`worker/v1`); OpenAPI public/v1. |
| Dashboard | `apps/web/` (Next.js), `packages/ts/` | | Real for setup/login/Add-worker/status/terminal. 58 TS tests. |
| Context engine | `python/services/context_engine`, `python/packages/*` | | **Placeholder.** `ro_protocol` is real; `belief_engine`, `retrieval`, `evals`, `context_core` are import/health tests only. 12 tests. |
| ACP spike | `experiments/acp-compatibility/` | | Research code (#40). |
| Deploy | `infra/deploy/` | `install.sh`, nginx, systemd, `ro-backup.sh`, `check.sh` | Real, merged (#39). |
| CI | `.github/workflows/ci.yml` | | Real; gaps in Phase 6. |

## One keystroke, end to end

browser `apps/web/app/session-terminal.tsx` → `ws://…/api/v1/sessions/{id}/stream`
→ nginx `location /api/` → control plane `api/api.go` mux →
`terminals/stream.go` `ServeStream` (upgrade, `GetOwned`, per-viewer reader) →
`terminals/bridge.go` `Bridge.Input` (32 KiB chunking, `RecordInput` byte count)
→ `terminals/hub.go` (viewer registry) → gateway `workers/gateway/gateway.go`
(`RouteFromBrowser` → worker `out` queue) → worker `connection/connection.go`
(inbound handler) → `worker/session/session.go` `WriteInput` →
`worker/pty/pty.go` `Write` → tmux PTY. Output travels the reverse path:
PTY → `session.pump` (clone + `seq`) → worker `SendEvent` →
gateway `routeFromWorker` → `hub.Broadcast` → browser. `bridge.Unavailable`
sends the "worker offline" frame.

## Doc-vs-code differences (beyond Phase 0)

- `docs/architecture/state-model.md` "Implemented and persisted" matches
  migrations `00001`–`00003` exactly (tables, columns, partial unique indexes,
  `agent_type` values). No unapproved table on `main`. Good.
- OpenAPI omits the WebSocket stream path (`api.go:102`) — see F-3.6-01.
- `api/middleware.go` comment says "Caddy", the deploy is nginx — see F-3.1-04.
