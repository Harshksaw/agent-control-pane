# Remove a worker — Design

Date: 2026-11-02. Decision: D-060. Status: **approved 2 Nov**; the owner
answered §8: soft delete, refuse for now when a run has not ended, offline
only. R1–R3 and R5 built (backend, API, e2e, docs); R4 (the UI) built by
Claude Code at the owner's word (8 Nov, D-037).

## 1. Why

The owner wants to delete a workspace (a worker) that is no longer
connected. Today there is no way to. The worker page has one destructive
action, **Revoke** (`POST /api/v1/workers/{id}/revoke`, U5): it revokes the
credential and closes the connection, but the worker stays on the fleet page
for good, offline, with its sessions. A machine that was reinstalled, sold or
joined by mistake clutters the fleet forever.

## 2. What exists

- `workers` has no lifecycle column. `ListWorkers` and `GetWorker` return
  every worker the account owns (`ownedBy` in `store/postgres/postgres.go`).
- Six tables reference `workers (id)`: `worker_sessions`,
  `terminal_sessions`, `worker_credentials`, `join_codes.used_by_worker_id`,
  `agent_runs` and `executions` (`00004_runs.sql`). Events name the worker
  as `subject_id` without a foreign key.
- `Revoke` (`workers/join.go`) revokes every live credential in one
  transaction with a `worker.credential_revoked` event; the handler then
  disconnects the live connection and forgets the worker's usage report.
- Re-joining (`Join`, also reached through `ro-worker connect` and
  `ApproveConnect`) upserts the row by the worker's own id, claims it for the
  account, and rotates the credential. Name, icon, tags and notes survive a
  re-join, since the store writes them only on insert.
- "Online" is derived: the worker's latest `worker_sessions` row has no
  `ended_at`. The partial unique index allows only one open session.

## 3. Proposal: Remove hides an offline worker and keeps its history

**Remove** is a soft delete. It is offered only for an offline worker:

1. In one transaction, with the worker's row locked (`SELECT … FOR UPDATE`):
   - the worker must be the caller's and not removed already, else
     `store.ErrNotFound`;
   - it must have no open `worker_sessions` row, else `ErrWorkerOnline`;
   - it must have no unended `executions` row, else
     `ErrExecutionsUnended` (§8, question 2);
   - every live credential is revoked, as Revoke does;
   - `workers.removed_at` is set to now;
   - a `worker.removed` event is appended (payload: `account_id`).
2. After the commit, as for Revoke: `Connections.Disconnect(id)` (in case a
   connection raced in, see §5) and `Usage.Forget(id)`. The terminal and
   update state kept in memory per worker is already dropped when its
   connection goes.

A removed worker:

- **disappears from every owner-scoped read.** `ListWorkers` and `GetWorker`
  with an account id treat it as not found. Every worker-scoped route already
  goes through one of them (`workers.Service.Get`, `store.GetWorker` in
  `terminals`, and `app.go`'s ownership hooks for files and updates), so its
  sessions, files and controls answer 404 too. The system status counts skip
  it. Unscoped internal reads (`accountID == ""`) still see it.
- **cannot connect.** Its credential is revoked, so the gateway refuses it
  as it refuses any revoked worker.
- **keeps its rows.** Worker sessions, terminal sessions, credentials, join
  codes, runs and events stay, for audit. Nothing is deleted.
- **comes back if the machine joins again.** `Join` (and so `ro-worker
  connect`) clears `removed_at` in the same transaction that claims the
  worker, and records `worker.joined` with `"was_removed": true`. The worker
  returns with its old name, icon, tags, notes and history. Joining is the
  owner's own act (a join code or an approval), so this is deliberate.

Removing an online worker is refused (`409 worker_online`); the dialog says
to stop `ro-worker` on the machine, or Revoke it first, which disconnects
it. Revoke and Remove stay separate: Revoke is "cut it off now", Remove is
"I am done with this machine".

## 4. API

`DELETE /api/v1/workers/{id}`, with a login session and the origin check,
like every state-changing route.

| Answer | When |
|---|---|
| `204` | Removed |
| `404 Not Found` | Not the caller's worker, no such worker, or already removed |
| `409` problem, `code: worker_online` | The worker is connected |
| `409` problem, `code: executions_unended` | One of its executions has not ended |

OpenAPI (`protocol/openapi/public/v1/openapi.yaml`) gains the route and the
two problem codes; `@ro/api-client` gains `removeWorker(id)`. A second
DELETE answers 404, which the UI treats as done.

## 5. Races

- **A worker connecting while it is removed.** The gateway checks the
  credential once, before the upgrade, then `workers.Service.Open` upserts the
  row, which takes the same row lock. Either Open commits first, and Remove
  sees the open session and answers `worker_online`; or Remove commits
  first, and Open, under the lock, finds `removed_at` set and refuses with
  a new `worker.ErrRemoved`. The gateway then closes the connection, as for
  a revoked credential. The `Disconnect` after Remove's commit is a second
  net.
- **A re-join while it is removed.** `Join` runs under the same row lock,
  so it either sees the worker removed and restores it, or Remove sees a
  live credential, revokes it and removes the worker afterwards. In that
  case the machine joins again with a fresh code. Both orders end in a
  consistent row.

## 6. State model amendment (needs approval)

Under **Worker**, after the owner columns:

> `removed_at`, nullable, set when the owner removes the worker and cleared
> when it joins again (approved 2 Nov, D-060). A removed worker is hidden
> from every owner-scoped read and cannot connect; its rows and events are
> kept. No row is ever deleted.

Migration `00009_worker_removed_at.sql`: `ALTER TABLE workers ADD COLUMN
removed_at timestamptz;`. No new table.

## 7. UI (built by Claude Code under D-037)

- The Details tab's danger zone gains **Remove this worker** below Revoke,
  `data-testid="remove-worker-button"`. It is enabled only while the worker
  is offline. Online, it is disabled with the hint "Stop ro-worker on the
  machine, or revoke it, to remove it."
- A confirmation dialog, `remove-confirm-dialog`: "Remove <name>? It
  disappears from your fleet and can no longer connect. Its history is kept.
  If the machine joins again, it comes back with its history." Buttons
  Cancel and **Remove**, `confirm-remove-button`.
- On 204 or 404: go to the fleet page. On `worker_online`: say it
  reconnected, and refresh. On `executions_unended`: say a run is still
  open on it.
- Playwright: an offline worker is removed and leaves the fleet; the button
  is disabled for an online one.

## 8. Questions the owner answered (2 Nov)

1. **Soft delete (this proposal) or hard delete?** A hard delete would also
   erase the worker's sessions, terminal sessions, runs and events, losing
   the audit trail, and every foreign key above would have to cascade.
   Recommended: soft delete.
2. **Unended executions.** Nothing creates executions yet (A8), so today the
   check never fires. Once runs exist, a worker gone for good with an
   unended execution could never be removed. Recommended: refuse for now,
   and decide in A8 whether Remove ends such executions with a new stop
   reason.
3. **Offline only?** Recommended: yes, as above. The alternative is for
   Remove to revoke and disconnect an online worker itself, leaving its tmux
   sessions running on a machine nobody can see.

Answers: soft delete; refuse for now; offline only. All three as
recommended.

## 9. Tasks

| # | Task | Who | Done |
|---|---|---|---|
| R1 | `state-model.md` amendment, D-060, migration 00009, `removed_at` in the memory and Postgres stores, owner-scoped reads skip removed workers, storetest contracts | Claude Code | [x] |
| R2 | `workers.Service.Remove` with the three checks, `worker.removed`, `Open` refusing a removed worker, `Join` restoring one; tests for every row of §4 and both races in §5 | Claude Code | [x] |
| R3 | `DELETE /api/v1/workers/{id}`, OpenAPI, `@ro/api-client` `removeWorker`; e2e: remove an offline worker, it cannot connect, join it again and it returns with its name | Claude Code | [x] |
| R4 | Details tab button, dialog, states of §7; Playwright (`apps/web/tests/test_remove_worker_ui.py`) | Claude Code (D-037; handed to Kimi under D-065, never built) | [x] |
| R5 | `docs/install.md`: "Removing a worker", beside revoking | Claude Code | [x] |

R1 to R3 in one PR, R5 with them. R4 builds against the contract once R3
merges.

As built (R1–R3, R5), beyond the text above:

- The store gained three transaction methods: `GetWorkerForUpdate`
  (unscoped, removed workers included, row lock), `SetWorkerRemoved`
  (sets or clears, and says whether it was removed) and
  `HasUnendedExecutions`. `store.WorkerRecord.RemovedAt` carries the column.
- "Offline" is the dashboard's: a worker whose open session has not
  heartbeated within the session timeout can be removed, and that session
  is ended first with `heartbeat_timeout`, as expiry would end it.
- `Open` checks `removed_at` only for a worker that already existed, after
  the upsert has taken the row lock; the gateway answers `worker.ErrRemoved`
  with `REASON_UNAUTHORIZED`, as a revoked credential.
- Tests: the store contract (memory and PostgreSQL) for hidden reads,
  restore and unended executions; the service for every row of §4, a stale
  session, a hello after removal and a re-join; the API's 204, 404, 409 and
  401; and an e2e test with the real worker (refused while connected,
  removed once stopped, its old secret refused, back with its name after
  `ro-worker join`).

As built (R4), beyond §7:

- A refusal stays in the open dialog (`remove-worker-error`, `role=alert`)
  and is cleared when the dialog opens again. `worker_online` reads "This
  worker reconnected, so it can't be removed. Stop ro-worker on the machine,
  or revoke it, first." and asks for the worker again at once; the message
  hides once a poll sees the worker offline again. `executions_unended`
  reads "A run is still open on this worker. It can be removed once every
  run on it has ended." Any other failure: "The worker could not be
  removed. Try again."
- If the worker comes online while the dialog is open (the page polls every
  5 s), Remove is disabled and the dialog says so
  (`remove-worker-online-hint`).
- Tests are Playwright only (`test_remove_worker_ui.py`, 1280×800 and
  375×812): the Details tab has no vitest tests, and every behaviour here is
  the page's, against the mocked API.

## 10. Out of scope

- Purging removed workers' rows after a retention period.
- Removing a worker from the CLI (`ro`); it can be added on the same route.
- Uninstalling `ro-worker` from the machine. Remove acts on the control
  plane only; the install guide says how to uninstall.
