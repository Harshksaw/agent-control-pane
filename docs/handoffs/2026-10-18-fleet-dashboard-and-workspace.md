# Handoff: fleet dashboard and worker workspace (Phase 1)

For: Gemini or Codex (UI owner, D-017). From: Claude Code, 18 Oct 2026.
Read `AGENTS.md` first. Design:
`docs/superpowers/specs/2026-10-18-dashboard-and-worker-workspace-design.md`.
Your tasks are U1–U7 in its §8.

## Why

A signed-in user sees one terminal, the first live session of the first
worker. With two machines there is no way to choose one, and nothing says
whether an agent is working, idle or gone without opening it. The owner
asked for a dashboard and a workspace per worker, for visibility.

## What to build (Phase 1, today's API only)

1. The app shell: top bar, worker switcher, account menu (spec §3).
2. The fleet dashboard at `/` with worker cards and the empty state (§4).
3. `/workers/[id]` with the Terminal, Sessions and Details tabs, the
   offline panel, revoke behind a dialog, and the 404 page (§5).
4. The Activity tab shows its placeholder line until B4 lands. Do not build
   it against invented data.

## Rules

- Change only `apps/web` and `packages/ui`. Do not touch Go, the OpenAPI
  spec or `@ro/api-client`. B1–B4 (spec §7) are Claude Code's; if you need
  something else from the API, write it in `docs/context/STATUS.md`.
- Reuse `TerminalView` from `session-terminal.tsx` for the Terminal tab. Do
  not change the stream protocol.
- Agent names go through one label map (spec §6.4), including `opencode`
  (D-030, #62).
- Never show terminal input. Never infer anything from terminal output.
- Branch `ui/fleet-and-workspace`, base `main`, one PR, with Playwright
  tests (U7). The description says why, what changed, and how it was
  verified.
