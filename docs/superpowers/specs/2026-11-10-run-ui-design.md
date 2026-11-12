# The Run UI: start a run, answer it, understand it in five seconds

Date: 2026-11-10. Plan tasks B2–B4 (`2026-10-15-supervised-runs.md`). Asked
for by the owner on 10 Nov ("complete next steps"). The owner chose Claude
Code to build it (D-081) and supervised runs on per worker first (D-080).
The backend is done (A0–A10, D-066); the web app calls none of it yet.
**Approved by the owner on 10 Nov** ("approved #190 build it").

The bar is the product's (`docs/product.md`, "Where the craft budget goes"):
coming back to a finished run and understanding it in five seconds: what it
was asked, what it changed, what it cost, what it asked permission for, and
where it stopped.

## 1. Where it lives

- **"Runs" in the header**, beside the fleet, with a count badge of approvals
  waiting for an answer (§5). `/runs` is the list, `/runs/new` the form,
  `/runs/{id}` the review page.
- **On a worker's page**, the Details panel gains "Supervised runs": off
  (with how to turn it on, §6), on without a run user (mock only, with the
  fix), or on. A "New run" button opens `/runs/new?worker=…`.

## 2. Runs list (`/runs`, B2)

One row per run, newest first, 50 a page ("Show more" uses `next_cursor`):

| Outcome | Task | Where | Took | Changed | Asked |
|---|---|---|---|---|---|
| ● Succeeded | Fix the failing date test… | web · laptop | 4m 12s | 3 files +41 −7 | 2 |
| ◐ Running | Upgrade eslint… | api · vps | 1m 03s… | — | 1 waiting |

- **Outcome** is a word and an icon, never colour alone: Queued, Running,
  Stopping, Succeeded, Failed, Cancelled, Limit reached, Lost.
- **Task** is its first line, cut at one line; the full text is the tooltip.
- **Where** is the repository's folder name and the worker's name.
- **Asked** counts approvals; "1 waiting" is a link to the run.
- Filters: state (All, Active, Ended) and worker. Both live in the URL.
- **While any run on the page is active, the page refreshes every 3 s;**
  otherwise it doesn't.
- Empty state: one sentence about what a supervised run is, and "New run".
  If no worker has supervised runs on, it says so and links to §6's steps.

## 3. New run (`/runs/new`, B2)

One short form. Everything except the task has a default.

- **Worker:** the owner's workers that are online with supervised runs on.
  Others are listed, disabled, with the reason (offline; runs off; no run
  user for a real agent).
- **Agent:** Claude Code or Codex (the worker's ACP adapters). Mock appears
  only on a worker without a run user.
- **Repository:** the worker's recent folders (its terminal sessions'
  folders, most recent first) or a typed absolute path.
- **Start from:** `main` by default; any branch, tag or commit.
- **Task:** a textarea, the only required field.
- **Permission:** "Ask me" (default), "Read only", "Trust it"; each has one
  line saying what it means, and on a worker without a run user, that it is
  advisory (design §6).
- **Limits** (folded): wall clock 30 min (1–1440), token limit (none).
- The run's isolation label (from the worker) is shown above "Start run",
  as written by the API (`RunIsolation.label`).
- "Start run" sends `POST /api/v1/runs` once (the API has no idempotency
  key: the button stays disabled until the answer) and opens the review
  page. A 409 or 422 shows its `detail` under the field it names.

## 4. The review page (`/runs/{id}`, B3)

Top to bottom, in the order of the five questions:

1. **The verdict line:** outcome icon and word, then the stop reason in
   plain words ("Finished on its own", "Stopped: the 30-minute limit",
   "Cancelled by you", "Lost: the worker went silent; not verified
   stopped"). Then the agent, worker, `repo@base → branch`, and the time it
   took.
2. **What it was asked:** the task, in full.
3. **What it changed:** files changed, +lines, −lines, and "Show diff". The
   diff is fetched only on that click (it is pulled from the worker, never
   stored). Files are folded past 20; a file the worker left out, or a
   binary one, is listed with its size. If the worker is offline: "The diff
   lives on the worker, which is offline", and the summary stays. If the
   bytes no longer match the recorded hash: "Changed since the run", shown
   above the diff.
4. **What it cost:** wall clock used out of the limit; input and output
   tokens when the adapter reported them, else "not reported".
5. **What it asked permission for:** each approval with its title, kind,
   paths, the answer (Allowed once, Denied, Expired, Cancelled, Too late) and
   who gave it (you, or the policy). **A waiting one has Allow once and Deny
   buttons, and a countdown to its expiry.**
6. **Where it stopped:** the timeline, newest last: tool calls (title,
   kind, how long), approvals, limits, usage, the end. Gaps show their seq
   range ("events 14–19 were dropped by the worker"). Unknown kinds show
   their type. Folded past 50 events, with "Show all".

- **While the run is active**, the page polls `GET /runs/{id}` and the
  events from the last cursor every 2 s, and has "Cancel run" (with a
  confirm). Polling stops at the end.
- Integrity: `received_late`, `integrity_errors > 0` and `leftover_pids`
  each get a one-line notice under the verdict, never hidden.
- **What a person won't see:** tool output and the agent's messages. They
  aren't stored (D-068), and the page says so once, under the timeline.

## 5. Approvals inbox (B4)

- The header's badge counts approvals waiting across the owner's runs. A
  click opens a panel listing them: run task, tool call, paths, expiry
  countdown, Allow once and Deny. Answering one removes it.
- Polls every 5 s while the tab is visible.
- **Needs one backend route** (A9's "not done"):
  `GET /api/v1/approvals?state=pending` returns the caller's pending
  approvals across runs, oldest first, each with its run's id and task. It
  is a read over `approval_requests` joined to the account's runs, and
  takes no new column. OpenAPI and `@ro/api-client` gain it.

## 6. Supervised runs per worker (D-080)

The owner chose "on per worker first". D-062 stands: the worker decides
what it offers, and there is no control-plane switch.

- **`ro-worker runs on|off|status`** on the worker. `on` writes
  `RO_MANAGED_RUNS=on` to the worker's env file
  (`~/.config/remote-orchestrator/worker.env`) and restarts its service.
  `status` prints what the worker offers and what is missing: the run user,
  a provider sign-in (D-077).
- **The worker's Details panel** shows the state from
  `Worker.supervised_runs` and, when off, the one command to run, copyable.
- The default stays off. Making it the default later is a new decision.

## 7. Building it

- In `apps/web`, against `@ro/api-client`, with the existing components and
  tokens (`packages/ui`). There are no new dependencies except
  `react-diff-view`, after a React 19 smoke test (plan B3). If the smoke test
  fails, a plain unified-diff view ships instead.
- Order: the approvals route and `ro-worker runs`, then the list and form
  (B2), then the review page (B3), then the inbox (B4). Each is its own PR.
- **Tests:** Playwright at 1280 and 390 px against the mock control plane.
  They cover every outcome's verdict line, an approval answered from the
  page and from the inbox, a lost run, an offline diff, a changed diff and
  a gap. They also cover the form's disabled workers and its errors. Go
  tests cover the new route's ownership and order.

## 8. Ruled out

- **Server push** (SSE or WebSocket) for runs. Polling at 2–5 s is enough
  for one owner, and the terminal stream stays the only push channel.
- **A dashboard toggle for supervised runs.** D-062 keeps the worker in
  charge of what it offers. A toggle can come later as a worker command,
  like self-update.
- **Showing tool output or messages.** They are never stored (D-068).
- **Retrying a run from the page.** That's a later feature: v1 has one
  execution per run.

## 9. Decisions to record if approved

| Proposed | Decision |
|---|---|
| D-080 | Supervised runs stay off by default and are turned on per worker with `ro-worker runs on`; the dashboard shows each worker's state and the command. A default of on is a later decision. |
| D-081 | Claude Code builds UI, the Run UI included, until the owner says otherwise. This settles D-017, D-037 and D-065. |
