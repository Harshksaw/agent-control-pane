# Brief: fix the broken terminal browser test (`test_terminal_ui.py`)

For **Kimi K3 Pro**, at the owner's word (2 Nov). Since 1 Nov,
`apps/web/tests/test_terminal_ui.py` fails on `main`: it times out at its
first wait,

```
page.wait_for_selector("[data-testid=terminal-copy-button]")   # line 142
```

Either the test is stale or the page no longer shows the button. Find which,
fix the right side of it, and make the suite trustworthy again — the Run UI
will be built on these browser suites.

## Setup

- Repo: `github.com/Harshksaw/agent-control-pane`. On the VPS the clone is
  `/home/ubuntu/agentic-control-plane`. Branch off `origin/main`:
  `git fetch origin && git switch -c fix/terminal-copy-test origin/main`.
  Do not commit to `main`; one PR at the end.
- Read `AGENTS.md` first.

## What the test does (facts, from reading it)

- Build first: `pnpm build` in `apps/web` (the file's own docstring says
  so), then `python3 tests/test_terminal_ui.py`.
- Harness: a mock control plane on `127.0.0.1:8399`
  (`MockControlPlaneHandler`, imported from `tests/test_workspace_ui.py`),
  Next.js via `pnpm start --port 3399` pointed at the mock, and the test's
  own WebSocket stream server on `127.0.0.1:8398` that sends a snapshot
  ("agent$ ready"), a `STATE_RUNNING` status, then whatever the checks push.
- `REDIRECT_STREAM` (line 91) rewrites any page WebSocket URL matching
  `ws(s)://…/api/v1/sessions/` to `127.0.0.1:8398`.
- The page is `/workers/wrk_online01`, a session the mock lists.
- The button still exists on `main`:
  `apps/web/app/session-terminal.tsx` (~line 650), but it renders only
  inside the status bar, only while `status !== null` — i.e. after a status
  frame arrives from the stream — and is disabled while there is no
  selection and no OSC 52.

## Known history

- Found on 1 Nov while building H5; re-run on `main` built at `8b40156`
  (the #142 merge, before H5's web changes) — it fails there too
  (`docs/context/log/2026-11-01.md`). So the cause is **not** the Home tab's
  own changes.
- On the same tree, `test_workspace_ui.py`, `test_agent_tabs_ui.py` and
  `test_home_ui.py` pass; they visit the same worker page but do not listen
  on the stream socket.
- Environment traps to rule out first: stale `.next` builds produced by a
  different suite (suites share `point_build_at_mock` from
  `test_full_width_ui.py`, and #64 made them restore
  `.next/routes-manifest.json` for a reason). Rebuild fresh and run this
  test alone reproducing twice before believing the failure.

## Check, in this order

1. **What the page actually does.** Run the harness, screenshot the page,
   read its console errors and network requests. Does `.xterm-rows` exist?
   Did the StreamServer get a connection (`stream.connected`, what is in
   `stream.received`)?
2. **A dead stream is the top suspect.** If no socket reaches the stream
   server, diff the WebSocket URL the page opens today against
   `REDIRECT_STREAM`'s pattern (`/api/v1/sessions/`). Sessions have moved
   recently (`role: "home"`, `start_request_id`, #137/#142/D-051); if the
   pattern no longer matches, the page's terminal socket goes to the mock
   control plane instead, no stream frames arrive, so no status bar and no
   button. Fix the test's redirect (and, if moved, the page it opens).
3. **A not-mounted terminal.** If the socket connects but the button never
   appears, check whether the agent terminal is still what
   `/workers/{id}` shows first — the tab model changed in U14 and H5 — and
   whether another suite clicks a tab first. Fix the test, or the page's
   default tab if that broke.
4. **A genuinely changed behaviour.** #92 pinned the copy/OSC 52/OSC 8
   behaviour; if the page's behaviour changed deliberately, say so and
   rewrite the four checks against the new UI. Do not weaken a check by
   only deleting it — replace it with one that asserts the new behaviour.

## Before the PR

- `python3 tests/test_terminal_ui.py` passes three times in a row.
- These still pass, since your fix touches the shared mock or the page:
  `test_workspace_ui.py`, `test_agent_tabs_ui.py`, `test_home_ui.py`,
  `test_full_width_ui.py`. And in `apps/web`: lint, typecheck, vitest,
  `pnpm build`.

## Report

One PR against `main`, description says why, what changed and how it was
verified; state plainly which side was wrong (test or page / `apps/web`
code), the root cause, and the commands. Do not merge; the owner merges.
