# Workspace UI Verification and Improvement Plan

> **For agentic workers:** Use superpowers:executing-plans to carry out each approved implementation task. Checkboxes track independently reviewable work; investigate first and implement only findings supported by evidence.

**Goal:** Verify the workspace audit, protect terminal and file-browser behavior, and deliver justified UI improvements in small, independently reviewable changes.

**Architecture:** Start with repeatable browser checks and measurements against the existing UI and mocked API. Record findings and evidence before choosing fixes; isolate terminal, file tree, and presentation changes into separate PRs. No proposed algorithm is assumed correct until its failure and acceptance criteria are demonstrated.

**Tech stack:** Next.js, React, xterm.js, Tailwind CSS, Vitest, Python Playwright and the existing mocked control plane.

**References:** `docs/superpowers/specs/2026-10-18-dashboard-and-worker-workspace-design.md`, `docs/superpowers/specs/2026-10-24-file-browser-design.md`, `docs/context/DECISIONS.md` (especially D-017, D-035, D-047), and the workspace UI audit supplied on 2026-11-03.

## Constraints and review focus

- UI work stays in `apps/web` and `packages/ts/ui`; record any backend or API need for Claude Code under D-017.
- Keep browsing read-only, filenames and contents unpersisted, terminal bytes unchanged, and input bytes unpersisted. Preserve URL scheme checks, OSC 8 confirmation, clipboard safeguards, and bidi isolation.
- Never clear an existing terminal solely because a poll fails. Respect existing session and Home-tab behavior.
- Work from a branch based on current `main`; check current assignments and PRs before changing shared files. The terminal-copy browser test is already assigned under D-065; coordinate rather than duplicating that work.
- Do not infer a defect from the presence of a debounce, hidden scrollbar, or unbounded cache alone. Document tested revision, environment, steps, expected/actual behavior, and evidence; distinguish a real device test from touch emulation.
- Test slow or out-of-order responses, hidden/unmounted views, focused keyboard interactions, touch plus mouse-reporting, and storage/network failure. Avoid changing unrelated backend, generated code, or production infrastructure.
- Use `task test:web` and `task lint:web` where available; confirm actual targets in `Taskfile.yml`. Browser suite: `task test:web:ui` builds the app and installs Chromium; do not run infrastructure tasks. For selected Python browser tests, follow the setup in `Taskfile.yml` and the test file, including its mocked API and server lifecycle.

## Task 1: Baseline and reproducible findings

**Files to inspect:** `apps/web/tests/test_terminal_ui.py`, `apps/web/tests/test_workspace_ui.py`, `apps/web/tests/test_file_browser_ui.py`, `apps/web/app/session-terminal.tsx`, `apps/web/app/workers/[id]/page.tsx`, `apps/web/lib/hooks/use-file-tree.ts`, `apps/web/app/components/workspace/terminal-tab.tsx`.

- [ ] Record the current commit, branch, existing local changes and relevant open work. Establish whether the known terminal-copy test failure has been resolved; do not take over the assigned fix without coordination.
- [ ] Run the existing web unit tests and relevant browser suite if dependencies are available. Record exact commands, failures, and whether they predate new work.
- [ ] Reproduce each audit claim using desktop and phone-sized views in light and dark themes. Record observed behavior rather than relying on screenshots or code inspection alone. Mark real-device and screen-reader checks unavailable if the hardware or software is not present.
- [ ] Capture a findings table with severity, steps, expected/actual results, affected revision, evidence, and a recommendation: fix, measure further, or defer. Keep the evidence free of real file names, terminal input and sensitive contents.

## Task 2: Terminal lifecycle and resize

**Files:** `apps/web/app/session-terminal.tsx`, `apps/web/app/workers/[id]/page.tsx`, `apps/web/tests/test_terminal_ui.py`, `apps/web/tests/test_workspace_ui.py`.

- [ ] Check tab switching, temporary sessions-poll failure, reconnect, hidden/visible transition and focus-mode changes. Verify an existing terminal retains its scrollback through transient failures and input remains associated with the selected session; distinguish intentional session termination from a failed poll.
- [ ] Measure fit timing and outbound resize messages during repeated window, rail and explorer changes, and mobile orientation changes. Note terminal geometry and any clipped or stale columns, including while hidden.
- [ ] If a user-visible resize problem is reproduced, add a regression check using existing terminal test hooks. Consider a single coalesced animation-frame fit, cancellation on cleanup, and sending size only when appropriate; preserve the initial fit and reconnect sizing. Compare message volume and visible responsiveness with the baseline. If not reproduced, retain the existing debounce and record the result.
- [ ] Run the relevant browser tests plus `task test:web`; document real-device limitations and open a separate PR only if a change is justified.

## Task 3: File tree races and cache growth

**Files:** `apps/web/lib/hooks/use-file-tree.ts`, `apps/web/lib/file-browser.ts`, `apps/web/lib/file-browser.test.ts`, `apps/web/tests/test_file_browser_ui.py`.

- [ ] Exercise overlapping refreshes, reversed responses for one path, a removed expanded folder, switching worker or tree top during requests, and reopening a collapsed folder. Check loading/error states and that late responses do not restore obsolete or foreign-worker listings.
- [ ] Profile a synthetic large tree: record directory count, total entry count, memory before and after browsing and collapse, and responsiveness. Directory count alone is not a byte bound because each listing can contain many entries.
- [ ] If measurements justify bounded caching, design eviction before implementation: define recency on use, protect the current top and visible expanded paths, handle in-flight responses and metadata, and specify behavior when protected paths exceed any target. A 100-directory limit is a candidate, not an established requirement. Preserve `dropFolder` and sequence guarantees; add tests for eviction, revisit/refetch, expanded trees and late responses.
- [ ] If a reproducible slow refresh leaves users unable to tell which branch is loading, test branch-level feedback with assistive technology and implement it in a separate reviewable change; avoid treating cached contents as absent.
- [ ] Run file-browser tests and `task test:web`; open separate PRs for independently justified cache and feedback changes.

## Task 4: Touch links and keyboard focus

**Files:** `apps/web/lib/terminal-keys.ts`, `apps/web/lib/terminal-keys.test.ts`, `apps/web/app/session-terminal.tsx`, `apps/web/app/components/workspace/terminal-tab.tsx`, `packages/ts/ui/src/menu.tsx`, `apps/web/tests/test_terminal_ui.py`, `apps/web/tests/test_file_browser_ui.py`.

- [ ] Verify both plain URLs and OSC 8 links on a real touch device if available, with and without terminal mouse reporting. Test text selection, hybrid mouse/touch hardware, and confirmation displaying the real destination. Coarse pointer capability alone must not turn an ordinary mouse click into a tap.
- [ ] If touch links cannot be opened, specify and test an explicit touch interaction that preserves selection and mouse reporting, retains HTTP(S)-only validation, confirms the actual destination, and leaves modifier-click behavior intact. Record any device combinations not tested.
- [ ] Reproduce Escape with the folder menu open in the mobile drawer, including keyboard focus movement and focus return. Inspect the existing shared menu implementation before assuming Radix Dropdown is in use. Only change dismissal behavior if the failure is demonstrated; add a regression check for first Escape closing the menu and a subsequent Escape closing the drawer.
- [ ] Run terminal-key unit tests, relevant browser tests, and `task test:web`. Ship link and drawer fixes independently if each is warranted.

## Task 5: Visual and accessibility review

**Files:** `apps/web/app/globals.css`, `apps/web/app/components/workspace/agent-tab-strip.tsx`, `apps/web/app/components/workspace/workspace-header.tsx`, `apps/web/app/components/workspace/file-explorer.tsx`, `apps/web/app/components/activity-dot.tsx`, `apps/web/app/session-terminal.tsx`.

- [ ] Check overflow discoverability with mouse, keyboard and touch, including when a scrollbar is hidden by the OS; verify the focused tab remains visible. Compare subtle scrollbars or edge indicators only if an actual discoverability problem is found.
- [ ] Measure rendered badge text and focus indicators against their actual backgrounds in light/dark and hover/selected states; capture results and applicable contrast criteria. Check 200% zoom and reduced-motion settings. Change dividers or badge styling only where checks identify a problem.
- [ ] Test activity status with a screen reader. If an announcement is useful, specify meaningful state transitions and rate limits so repeated output does not flood speech; retain existing live notices and do not announce terminal content.
- [ ] Reproduce the focus-mode height jump before redesigning header geometry. Check drawer behavior at phone width and orientation changes. Keep visual changes in a separate PR with before/after evidence.

## Task 6: Closeout

- [ ] Run the applicable tests for each resulting PR, plus `task test:web:ui` and the repository's web lint/typecheck targets when available. Report pre-existing failures separately, with exact commands and limitations.
- [ ] Record decisions only when made, tick completed tasks in the relevant plan with the work, and update `STATUS.md` and the session log as required by `AGENTS.md`, coordinating the shared-context updates on `main` under D-012. Do not commit directly to `main`.
- [ ] Summarize verified findings, deferred work, test results, device coverage and any backend handoff. Do not describe an untested or deferred hypothesis as fixed.
