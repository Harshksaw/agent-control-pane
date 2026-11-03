# Brief: R4, the "Remove this worker" button (dashboard)

For **Kimi K3 Pro**, at the owner's word (2 Nov). Your job is **R4** of the
Remove-a-worker design: the dashboard's Remove button, its confirmation
dialog, and what it says when Remove is refused. The backend is already on
`main` (#151); nothing else has been started. Build UI only — do not touch
Go files, `protocol/`, migrations or the OpenAPI.

## Setup

- Repo: `github.com/Harshksaw/agent-control-pane`. On the VPS the clone is
  `/home/ubuntu/agentic-control-plane`. Branch off `origin/main` at or after
  `c210fb9` (where #151 merged):
  `git fetch origin && git switch -c ui/remove-worker origin/main`.
  A worktree is fine. Do not commit to `main`; one PR at the end.
- Read `AGENTS.md` first for the repo's hard rules (agent-neutral names,
  nothing parses terminal output, doc updates go to `main` not the PR).
- Then read the whole design,
  `docs/superpowers/specs/2026-11-02-remove-worker-design.md` — its §3 (what
  Remove does), §4 (the API), §7 (your task) and §9 "As built", which
  changed details against the earlier text.

## What is already on `main`

- `DELETE /api/v1/workers/{id}` (D-060): `204` when the worker is removed;
  `404` when it is not the caller's, unknown, or already removed (a second
  click answers 404 — the UI treats that as done); `409` with problem code
  `worker_online` when the worker is connected, or `executions_unended`
  when one of its runs has not ended.
- OpenAPI: `protocol/openapi/public/v1/openapi.yaml` (route already
  declared). The client method is `removeWorker(id)` in `@ro/api-client`.
- Revoke is your template. The danger zone is
  `apps/web/app/components/workspace/details-tab.tsx`
  (`data-testid="revoke-worker-button"`); the dialog and its handler live in
  `apps/web/app/workers/[id]/page.tsx` (`revoke-confirm-dialog`,
  `confirm-revoke-button`, `handleRevoke`). Remove sits below Revoke.

## Build (spec §7)

- Details tab: **Remove this worker**, `data-testid="remove-worker-button"`,
  enabled **only while the worker is offline** (the page's existing
  online/offline state). While online it is disabled with the hint
  "Stop ro-worker on the machine, or revoke it, to remove it."
- A confirmation dialog, `data-testid="remove-confirm-dialog"`:
  "Remove &lt;name&gt;? It disappears from your fleet and can no longer
  connect. Its history is kept. If the machine joins again, it comes back
  with its history." Buttons: Cancel, and **Remove**
  (`data-testid="confirm-remove-button"`).
- On `204` or `404`: navigate back to the fleet page (`/`).
- On `worker_online`: say the worker reconnected, and refresh its state.
- On `executions_unended`: say a run is still open on it (nothing can be
  seen yet — runs have no routes until A9 — so the message just explains
  the refusal).
- Note on D-017: the dashboard's UI is normally Gemini's or Codex's; the
  owner handed this task to you (D-065). Keep the change to `apps/web`
  (and `packages/ui` only if a component genuinely belongs there).

## Tests

- Playwright in `apps/web/tests/`, following the existing suites' style
  (`test_worker_controls_ui.py` is the closest template). Run at desktop
  (1280×800) and phone (~375×812) widths, as `test_full_width_ui.py` does.
- The suites run against a mock control plane:
  `MockControlPlaneHandler` in `tests/test_workspace_ui.py` (it already
  fakes `/revoke`). Extend it (or the file you model on) to answer
  `DELETE /api/v1/workers/{id}` with 204, 404, and both 409s.
- Cover at least, per spec §7:
  - an offline worker is removed and the browser ends on the fleet page,
    with the worker gone from it (on success it returns to the fleet page);
  - the button is disabled for an online worker, with its hint;
  - Cancel in the dialog changes nothing;
  - `worker_online` shows its message and refreshes; `executions_unended`
    shows its message.
- The suites need a prior `pnpm build` in `apps/web`, then e.g.
  `python3 tests/test_remove_worker_ui.py`.

## Checks before the PR

- In `apps/web`: lint, typecheck, vitest, `pnpm build`, and every Playwright
  suite you ran or touched (at least `test_workspace_ui.py`) still passes.
- One PR against `main`. Its description says why, what changed and how it
  was verified. Do not merge; the owner merges.

## Report

Open the PR (title around "Remove this worker (R4)"), list the files
changed and the exact commands you ran, and say what you needed to add to
the mock.
