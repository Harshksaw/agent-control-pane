# Remote Orchestrator (Run Control) — Product Truth

> Generated via `/impeccable init`  
> Canonical Product Document: `docs/product.md` · Architecture: `docs/architecture/state-model.md` · Decisions: `docs/context/DECISIONS.md`

---

## 1. Product Purpose & Job to Be Done

> **"Give an agent a real task on a real machine, walk away, and not be afraid."**

Remote Orchestrator is the supervision, deployment, and control plane for harness-only AI coding agents (Claude Code, Codex, OpenCode, shell) running on machines you own. It provides a browser-based operations center (`cockpit.harshsaw.ca`), live terminal streaming over tmux, supervised task execution, approval gates, and multi-agent parallel workspaces.

### The Four Fears
Nobody installs a control plane because they want a control plane. What is sold is **relief from fear**. The product decomposes into four fears, and every feature must kill at least one:

| Fear | What Kills It | Product Guarantee |
|---|---|---|
| **1. It will burn $300 overnight** | Budgets, enforced wall-clock deadlines, token tracking, quota countdowns | Strict wall-clock timeouts via systemd scopes; best-effort token accounting; real-time burn velocity. |
| **2. It will break something I cannot undo** | Policy gates, isolated cgroups, git worktree per run, diff reviews | Disposable worktrees; separate `ro-run` execution user; human-in-the-loop approval checkpoints. |
| **3. I will come back and not know what happened** | Append-only event ledger, live diff extraction, tool execution timeline | Chronological audit trail; five-second post-run review surface; diffs pulled on-demand. |
| **4. It is wedged and I cannot tell or stop it** | Heartbeat liveness, last-output telemetry, one-click cancel/stop | Sub-second activity dots (working / idle / exited); hard cancellation via systemd scopes. |

**The Golden Rule:** *A feature that does not kill one of those four fears is an unnecessary plugin.*

---

## 2. Target Audience

* **Post-Pain Developers & Operators:** Engineers who have already experienced an AI agent hallucinating destructive shell commands, force-pushing bad commits, or running up unexpected API bills.
* **Homelab & Multi-Machine Builders:** Developers managing 2–10 heterogeneous machines (Mac mini, Linux VPS, local workstation, GPU boxes) who need seamless agent access across NAT without opening inbound ports.
* **Security & Privacy-Conscious Teams:** Teams whose code cannot leave their private infrastructure, requiring self-hosted workers where agents run strictly on local worktrees.

---

## 3. Platform & Technical Boundaries

* **Web Operations Center (`apps/web`):** Next.js 16 (App Router), React 19, Tailwind CSS v4, `@ro/ui` (Radix primitives, Lucide icons), `@xterm/xterm`, Zustand state management.
* **Control Plane (`go/`):** Go daemon, WebSocket viewer hub, event router, OpenAPI contract. The control plane is the **sole** entity permitted to communicate with PostgreSQL.
* **Worker Daemon (`ro-worker`):** Go binary running on user machines; dials outbound to control plane (NAT traversal); manages tmux sessions inside PTYs; executes supervised ACP runs.
* **Agent Harnesses Supported:** Claude Code, Codex CLI, OpenCode, Home Agent (v1), and system Shell.

---

## 4. Immutable Product Commitments & Non-Negotiables

1. **Nothing Parses Terminal Output (D-002):**
   * Output bytes travel end-to-end completely unchanged from tmux PTY to xterm.js.
   * State (working, idle, stopped) is derived strictly from the timestamp of the last output byte (`last_output_unix_ms`), never by scraping terminal TUI sequences.
2. **Terminal Input Bytes are Never Persisted:**
   * Only input byte counts are stored in the event ledger (`terminal_session.input_sent`). Keystrokes are never logged.
3. **Diffs are Pulled, Never Stored (D-024):**
   * Git diffs are fetched on-demand from the worker worktree when viewed. Diffs are never persisted in the database.
4. **Agent-Neutral Domain Names (D-003):**
   * Core entities are `TerminalSession` (`tsess_`), `AgentRun` (`arun_`), `Worker` (`wrk_`). Agent vendors are recorded strictly in the `agent_type` field.
5. **No Terminal Key Hijacking (D-031):**
   * When the terminal has keyboard focus, application hotkeys are suspended to ensure tmux control (`Ctrl-B`), shell signals (`Ctrl-C`, `Ctrl-Z`), and editor keys belong entirely to the agent.
6. **Honesty Over Polish:**
   * No synthetic or simulated "demo" states. Missing figures are clearly marked; incomplete prices show `+$`; offline machines clearly state disconnect reasons.
