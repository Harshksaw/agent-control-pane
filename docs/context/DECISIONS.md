# Decisions

The newest entry goes at the bottom. Each entry gives the decision, the reason,
and what it rules out. To change a decision, add a new entry that supersedes
the old one; don't edit the old one.

## D-001 · 2026-09-30 · tmux runs inside a PTY

The worker `forkpty`s and execs `tmux new-session -A -s <name> <agent>`.
**Why:** tmux provides scrollback, survives worker restarts, and makes dropped
bytes recoverable; the PTY gives correct resize. **Rules out:** pipes only,
`send-keys` without a PTY, and Windows support. Source: the Phase 1 spec, §4.

## D-002 · 2026-09-30 · Nothing parses terminal output

The working/idle/stopped indicator comes from the time since the last output
byte, not from reading the output. **Why:** parsing TUI escape sequences is
fragile and agent-specific. **Rules out:** `DetectState(output)`. Structured
agent events must come from a side channel, such as the agent's own
machine-readable mode or hooks.

## D-003 · 2026-10-10 · Agent-neutral session entity

`ClaudeSession` / `csess_` / `claude_sessions` / `claude_session.*` are
renamed to `TerminalSession` / `tsess_` / `terminal_sessions` /
`terminal_session.*` (PR #5). **Why:** the same terminal runs Claude Code,
Codex or a shell, and ids are durable; renaming after Task 2 would need a
data migration. "Terminal" rather than "agent" keeps `AgentRun` free for
orchestration, and `asess_` would look too much like `wsess_`.

## D-004 · 2026-10-10 · `agent_type` uses the adapter name

Each session row stores `agent_type`, set when the row is created. Its value
is the same string as `RO_AGENT`: `claude-code`, `codex`, `shell`.
**Why:** one vocabulary, with no mapping table. **Rule:** if a live session
is found whose `agent_type` differs from the worker's configured agent, that
is an error, not a reuse. The check lands with Task 8.

## D-005 · 2026-10-10 · Session handshake and routing

The Phase 1 plan has gaps that must be closed before Task 2:

- The worker never learns its session id (Task 7 uses `r.sessionID`, which
  is never set).
- Nothing in production calls `sessions.Service.Ensure`.
- There is no registry from worker id to its live connection, which Task 9
  needs in order to send messages to the worker.
- Incoming `SessionOutput`, `SessionSnapshot` and `SessionStatus` aren't
  routed to the browser hub or to the session service.
- The browser has no way to find the session id it should open.

**Agreed direction:**

- The worker sends `SessionAnnounce{tmux_name, workspace_dir, agent_type}`.
  The control plane finds or creates the row and replies
  `SessionAssigned{session_id}`.
- Add a connection registry for connected workers, with one writer per
  connection.
- Route incoming worker messages by type. A process exit is reported as
  `SessionStatus` with `STATE_EXITED`; there is no separate `SessionExited`
  message.
- Discovery uses `GET /api/v1/workers/{worker_id}/sessions`.

That gives 8 protocol messages, all added as new fields.
**Status:** completed by D-008.

## D-006 · 2026-10-10 · Shared context lives in the repo

Plans, decisions and progress are written to `AGENTS.md` and `docs/context/`
so that Claude Code, Codex and other agents work from the same facts.
`CLAUDE.md` imports `AGENTS.md`. **Why:** chat history isn't visible to other
agents or to later sessions.

## D-007 · 2026-10-10 · One owner per name, using the existing contracts

Every name (ID prefix, event type, agent type, state, message) is defined in
one file. Other languages get it from the existing proto and OpenAPI codegen,
not from a new `names.yaml` generator. Go-only names stay as Go constants in
their package. Where a hand-written copy can't be avoided, a test guards it,
such as `TestMigrationIDPrefixesAreKnown` for SQL `CHECK` prefixes. Retired
names are banned by `task lint:names`. The map of what is defined where is
`docs/architecture/naming.md` (PR #5). **Why:** proto and OpenAPI already
generate Go, TypeScript and Python code, with drift checks in CI; a second
generator would overlap with them. **Rules out:** retyping a shared name in
another language.

## D-008 · 2026-10-10 · Session wiring: four choices settled (completes D-005)

Reading `gateway.go` and `connection.go` turned up three more gaps on top of
the D-005 list:

- **G6:** the control plane would also have two writers on one worker
  connection (heartbeat acks and forwarded keystrokes). The plan only fixed
  this on the worker side.
- **G7:** both sides close the connection on any message type they don't
  expect, so a new worker sending `SessionAnnounce` to an older control plane
  would disconnect and reconnect forever.
- The `controlplane/realtime` doc comment says the package "reads; it never
  writes", but a terminal writes keystrokes.

Decided by the owner:

1. **The control plane mints `tsess_` ids**, through
   `SessionAnnounce` → `SessionAssigned`. It owns the database, so it is the
   only place that can tell an existing `(worker_id, tmux_name)` from a new
   one. This matches how `wsess_` ids are minted.
2. **`WorkerWelcome` gets a `features` list**, which includes
   `terminal_sessions`. The worker sends session messages only when it sees
   that feature. Both sides also log and ignore unknown message types instead
   of closing the connection. Closes G7.
3. **Terminal code lives in a new `controlplane/terminals` package**: the
   session service, the viewer hub, the stream endpoint and the discovery
   endpoint. `realtime` keeps its read-only job.
4. **A browser tab survives a worker disconnect.** The control plane sends it
   a "worker offline" notice and keeps it registered; when the worker
   re-announces, the tab is re-attached automatically.

Each worker connection gets one outbound queue on both sides (closes G6). The
full walkthrough is in the guide page
https://claude.ai/artifact/QkBAqfLyMBTG8e8fKDqcSZ (private to the owner).
**Done 2026-10-10:** written into the Phase 1 spec (§4.3–4.8, §5, §7.0, §8.8–8.10) and plan (Tasks 2, 3, 6, 7, 8 revised; Task 9 gateway and Task 13 end-to-end added; old Tasks 9–11 are now 10–12). Writing it also found that the plan would have restarted the PTY on every reconnect, and that Task 2's queries left out `agent_type`; both are fixed in the plan.

## D-009 · 2026-10-10 · Accounts, login and worker joining

The product is multi-user. Each user has an account and sees only their own
workers and sessions. This replaces the Phase 1 spec's position that the
network (Tailscale, loopback) is the security boundary. Network limits remain
an extra layer, not the only one.

- **Ownership chain:** account → worker → terminal session. A session belongs
  to whoever owns its worker, so `terminal_sessions` needs no owner column
  and Task 2 isn't blocked. `workers` gains an owner column when the accounts
  table arrives.
- **User login:** email and password first, so it works fully self-hosted.
  GitHub or Google sign-in can be added later.
- **Worker joining:** a one-time join code. The dashboard shows
  `ro-worker join --code XXXX-XXXX`; the worker exchanges the code for its own
  long-term secret, stores it on the machine, and presents it on every
  connection. Unknown or revoked secrets are refused. This resolves the
  `TODO(auth)` in `workers/gateway/gateway.go`.
- **Every request is checked:** the browser stream and REST reads verify that
  the session's worker belongs to the logged-in user.
- **Timing:** built right after the Phase 1 terminal, and before anyone else
  uses the system or it is exposed beyond a private network. Until then the
  terminal is single-user over Tailscale.
- **First run stays quick** (`docs/product.md`): first setup creates the
  account and joins the local worker automatically.

## D-010 · 2026-10-10 · Session lifetime options (future idea)

An idea from the owner, not scheduled: let each session choose how long it
lives. The options: keep running (today's behaviour), stop when the agent
exits, stop after a period of no output, or stop after a maximum time. The
policy is enforced by the worker, because it runs on the machine, and
reported to the control plane as the reason the session ended. No current
design blocks this.

## D-011 · 2026-10-11 · `lint:names` skips generated `*_pb2.py`

Task 3 added `SessionInput`. The serialized descriptor in the generated
`worker_pb2.py` writes its name as `\x0csessionInput` (a length byte of 12,
then the name), which `task lint:names` read as the retired `csess`. The check
now skips `*_pb2.py`. **Why:** the file is generated from the `.proto`, and the
`.proto` source and the generated `.pyi` stub carry the same names as plain
text, so a retired name still cannot hide there. A word-boundary regex was the
other option; it was not chosen because it would also miss real retired names
glued to other identifiers. **Rules out:** skipping any other generated
files, which have no escaped byte blobs.

## D-012 · 2026-10-11 · Shared status files are updated on `main`, not in PRs

Code PRs carry the code and their plan checkboxes. `docs/context/STATUS.md`,
`docs/roadmap.md` and `docs/context/log/` are updated by a direct commit to
`main` when a PR opens or merges. **Why:** Phase 1 now runs several PRs at
once (Tasks 6 and 8), and each one editing the same lines of `STATUS.md` and
appending to the same log file conflicts on merge. Plan checkboxes sit in a
different section per task, so they merge cleanly and stay in the PR. It
also matches the owner's rule that doc-only changes go straight to `main`.
**Rules out:** status edits inside code PRs. A status line may now lag a
merge until the follow-up commit lands.

## D-013 · 2026-10-11 · v1 keeps no terminal output; tmux scrollback is the history

Decided by the owner.

1. **No new database.** Postgres stores only metadata and events: terminal
   sessions, their start and exit, and worker online and offline.
2. **Output is never stored in v1.** It streams live to open tabs. tmux
   scrollback is the record of what happened while no tab was open.
3. **tmux keeps about 50,000 lines** (`RO_TMUX_HISTORY_LIMIT`, default
   50000). A tab that opens gets that scrollback as its snapshot
   (`RO_SNAPSHOT_LINES` defaults to the history limit). Built in Task 7:
   `history-limit` is set in the same tmux invocation before `new-session`,
   because tmux applies it only to windows created afterwards.
4. **No autopilot in v1.** The agent keeps running with no tab open, and
   nothing acts on its output.
5. **Room for later.** The viewer hub's fan-out and per-chunk sequence
   numbers let a recorder join as one more viewer, writing output to files
   with an index in Postgres. Nothing in Tasks 7–10 blocks that.

**Why:** it keeps Phase 1 to the planned tasks, and keeps D-002 (nothing
parses terminal output) and the rule that input bytes are never stored.
**Cost:** a full snapshot can be several megabytes, since 50,000 lines
include escape sequences. It is sent in 32 KiB chunks when a tab opens, which
is fine for one user over Tailscale; lower `RO_SNAPSHOT_LINES` if it is not.
History is lost if the tmux session is killed or the machine reboots.
**Rules out for v1:** storing output, searching history, and replaying a
session after its tmux session is gone.

## D-014 · 2026-10-12 · Public on the owner's domain once accounts ship

Decided by the owner.

The dashboard will be served on the owner's own domain over HTTPS, as an
ordinary public website, once D-009 (accounts, login, worker joining) is
built. The order after Phase 1 is now: first test by hand, then D-009, then
deploy on the domain.

**Why:** the owner wants to reach it like any other website, without a VPN
on each device. D-009 already required login before anything is public, so
the login is built first instead of fencing the site with Tailscale.
**Replaces:** roadmap §7's proposal of a deploy v0 "over Tailscale only"
before accounts. Tailscale is installed on the VPS but optional and unused.
**Rules out:** putting the terminal on a public address before D-009 merges.
Until then the hand test runs privately (SSH tunnel or Tailscale), and the
control plane stays bound to `127.0.0.1`.
**Plan:** `docs/superpowers/specs/2026-10-12-accounts-and-worker-joining-design.md`
and `docs/superpowers/plans/2026-10-12-accounts-and-worker-joining.md`, both
awaiting approval of their choices A1–A5 and the proposed entities.


## D-015 · 2026-10-12 · Accounts and worker joining: choices A1–A5 approved

Approved by the owner ("approve all"), with the four entities proposed in
`docs/architecture/state-model.md` (Account, LoginSession, JoinCode,
WorkerCredential, and `workers.account_id`). Design:
`docs/superpowers/specs/2026-10-12-accounts-and-worker-joining-design.md`.

1. **A1, no open sign-up.** The first account comes from first-run setup;
   later ones from `control-plane account create`.
2. **A2, setup token.** Printed in the control-plane log while no account
   exists, or set with `RO_SETUP_TOKEN`. Spent by setup.
3. **A3, server-side login sessions.** An opaque cookie whose SHA-256 is a row
   in `login_sessions`; logout and revoke take effect at once. No JWTs.
4. **A4, the local worker joins with one copied command**, like any other
   machine. This narrows D-009's "joins the local worker automatically": no
   connection is trusted for being on loopback.
5. **A5, a revoked worker exits** with status 3 and says to run
   `ro-worker join`, instead of retrying.

**Why:** the site goes public on the owner's domain (D-014), so every path in
must be locked and first-run setup can't be claimed by a stranger.
**Room left:** GitHub and Google sign-in later (design §9): one more table,
the same login sessions, linking only from a signed-in session.
`accounts.password_hash` is nullable for that.
**Rules out:** open sign-up, first-visitor-is-admin, stateless session
tokens, and trusting loopback connections without a secret.

## D-016 · 2026-10-13 · Stage open-source adoption behind capability tests

Planning outcome of the owner's request to check the open-source candidates
against our goals and add worthwhile work to the plan. This records an
evaluation backlog, not approval of a managed-run schema or a chosen SDK.

Keep the Phase 1 hand test → accounts/worker joining → domain delivery order.
For the product phase, plan native Codex terminal support, then an ACP v1
compatibility spike across Claude and Codex with both candidate Go SDKs,
before designing managed runs or extending `worker.proto`. Keep terminal
sessions and managed agent conversations separate, following D-002/D-003.
Moby and react-diff-view are preferred candidates for the first supervised
run; River is conditional on a durable dispatch requirement and runs only
inside the control plane. Leases, fencing, stop semantics and budgets remain
our responsibility. OpenHands is a design reference; gVisor/VM isolation,
OPA, Hatchet and additional providers depend on concrete later requirements.

**Why:** these integrations address the four product fears without replacing
the working transport and terminal infrastructure. Protocol conformance is
not evidence of recovery, process termination or strict spending limits.
**Rules out:** terminal parsing, treating ACP as attachment to an existing
tmux process, choosing a Go SDK from its version number, workers consuming
a Postgres queue directly, duplicate scheduling systems, adopting archived
AgentAPI/original Daytona/original Zed Codex ACP, and creating orchestration
tables before the state-model gate.
**Evidence and gates:** `docs/research/2026-10-13-open-source-fit.md` and
`docs/roadmap.md` §8. No implementation has started under this decision.

## D-017 · 2026-10-14 · Claude Code builds logic and design; Gemini or Codex build the UI

The owner's division of work between agents. Claude Code takes design
(specs, plans, state model, protocol), core logic and backend
implementation: the control plane, worker, gateway, CLI, protocol, data
and auth logic, and the API client contract. Gemini or Codex take UI work
in `apps/web` and `packages/ui`: pages, components, styling, and UI tests.

Claude Code still writes the contract the UI builds on (OpenAPI,
`@ro/api-client`, the plan's task text for UI work). It reviews UI PRs
for contract and security issues, not for look and feel.

**Why:** the owner wants Claude's time on the hard core of the system.
**Rules out:** Claude Code building or restyling pages and components. If
a backend change needs UI follow-up, Claude Code writes it up as a task
for Gemini or Codex (in the plan or STATUS) instead of doing it.

## D-019 · 2026-10-15 · The dashboard's host name is cockpit.harshsaw.ca

Deploy plan choice P1, made by the owner. The other choices (P2–P6) are
taken as proposed: nginx in front, `/api/` straight to the control plane,
the existing Postgres container (own role and database, `ro_prod`), the
first worker on this VPS, and port 3000 closed in the firewall.

**Why:** `ro` (Remote Orchestrator) says nothing to anyone else; the
dashboard is where the owner steers agents from.
**Rules out:** `ro.harshsaw.ca`, used as a placeholder in the plan. D-018 is
taken on the unmerged `ui/radix-primitives` branch, hence D-019.

## D-020 · 2026-10-15 · Release packages are published to the deployment's own server

CI (`.github/workflows/release.yml`) builds `ro`, `ro-worker` and (Linux
only) `control-plane` on each `v*` tag, for linux and darwin on amd64 and
arm64. It uploads them to `https://cockpit.harshsaw.ca/downloads/<version>/`,
with `SHA256SUMS`, `install.sh` and `LATEST`. A new machine installs with
`curl -fsSL https://cockpit.harshsaw.ca/downloads/install.sh | sh`.

CI uploads as `ro-release`, whose one SSH key is forced to `rrsync -wo
-no-del` on the download directory. It can add files there and nothing
else. A published version is never overwritten. `LATEST` moves only for a
final release.

**Why:** the repository is private. GitHub Release assets would need a
token to download, so a new worker machine would need a GitHub login first.
The owner chose this over making the repository public.
**Rules out, for now:** GitHub Releases as the distribution channel,
package repositories (apt, Homebrew) and signed packages. The checksums
come from the same server, so they catch a broken download, not a
compromised server. Signing (e.g. minisign or cosign) is the next step if
others install from it. The binaries are public; the source is not.

## D-021 · 2026-10-17 · Supervised runs: three tables and a per-subject event sequence

Approved by the owner, together with D-022 to D-028: spec §13 of
`docs/superpowers/specs/2026-10-15-supervised-runs-design.md`, as written.
The state model gets AgentRun (`arun_`), Execution (`exec_`) and
ApprovalRequest (`appr_`), and Event gets a per-subject sequence
(`subject_seq`). The cut list and the reasons are in `state-model.md`.

**Why:** this is the minimum that lets one agent do one task on one worker
under limits, and leave a record a person can read.
**Rules out, for v1:** tables for Objective, WorkUnit, Lease, Checkpoint,
Artifact and Knowledge, and storing tool output, intermediate messages or
diff bytes.

## D-022 · 2026-10-17 · One possible writer per execution

Only the worker instance that accepted an execution may report on it. A
second instance of the same worker is refused while the first is connected;
it is never swapped in. There is no Lease table or generation in v1, and
leases decide display only. An execution becomes `lost` only after its
deadline plus a grace period, and late reports are accepted and marked.

**Why:** fencing by generation protected nothing in v1. Declaring a run
lost too early refused the worker's true record forever (spec §14).
**Rules out:** lease-based fencing and takeover by a second instance in v1.

## D-023 · 2026-10-17 · Approvals are advisory on the host

Approvals are stated as advisory on the host. The session mode is pinned
and checked. Project agent settings are neutralised or refused. There is one
expiry rule, and a request fails closed when it expires. The worker's answer
is the record. Only "this once" is offered.

**Why:** ACP permission is cooperative. Repository settings and session
modes can bypass a policy, so claiming more would mislead.
**Rules out:** "always allow", and presenting host approvals as a security
boundary.

## D-024 · 2026-10-17 · Diffs are pulled through, never stored

A diff is pulled over the worker's connection when someone views it. It is
never stored; its sha256 is recorded.

**Why:** diffs can be large and can contain secrets. The worktree on the
worker is the source of truth.
**Rules out:** diff storage in Postgres or object storage, in v1.

## D-025 · 2026-10-17 · Wall clock is the only hard limit

The wall clock is enforced by the worker and by systemd's `RuntimeMaxSec`,
which holds even if the worker dies. Token limits are best effort. Money is
display only.

**Why:** only the wall clock can be enforced without the agent's
cooperation.
**Rules out:** promising hard token or spending limits.

## D-026 · 2026-10-17 · One cgroup per execution; not a sandbox

Every execution runs in its own cgroup (a systemd user scope). Managed runs
require lingering or a delegated system service. Host isolation is labelled
"not a sandbox"; container isolation comes later.

**Why:** the ACP spike (#40) showed that neither SDK reliably ends the
agent's process tree, and a scope does. Checked on the VPS on 17 Oct: a
scope stop killed a `setsid` child.
**Rules out:** relying on process groups alone, and calling host isolation
a sandbox. Open, before real-agent runs (A0): the agent currently runs as
`ubuntu`, which has passwordless sudo (review 2026-10-17, F-01).

## D-027 · 2026-10-17 · The ACP client is Go, in ro-worker, on the Caelis SDK

The ACP client lives in `ro-worker`, in Go, on
`github.com/caelis-labs/acp-go-sdk`, under the spike's conditions. Every
stop sends `session/cancel` explicitly (never a context cancel), and
containment is verified separately.

**Why:** in the spike (#40), Caelis passed all mock scenarios and was the
only SDK that killed the agent's process group, including the Claude
adapter's MCP grandchildren.
**Rules out:** `coder/acp-go-sdk`, and an ACP client outside the worker.

## D-028 · 2026-10-17 · Tamper-evidence is a non-goal for v1

The run record is not tamper-evident in v1, and the design says so.

**Why:** the worker runs as the same user as the agent, so a record it
writes cannot be proven against that user.
**Rules out:** hash chains or signed records in v1.

## D-029 · 2026-10-17 · Hosted service first: open sign-up, connect a worker from the browser

Decided by the owner.

The product is the hosted service at `cockpit.harshsaw.ca`; self-hosting is
not a goal for now. Anyone can sign up on the website with an email and
password. A new machine connects with one command (`curl … install.sh | sh`)
that prints a link; approving it in the browser joins the machine, as
Claude Code and Codex sign in. The join code from Add worker stays as the
second option. Design:
`docs/superpowers/specs/2026-10-17-open-signup-and-browser-connect-design.md`
(choices C1–C4 there: no email verification yet; pending connect requests in
memory, no table; the browser flow ends in an ordinary join code; sign-up is
the setting `RO_SIGNUP=open`, default closed).

**Why:** the setup token and the code-only join make the first minutes
harder than the tools people compare this with. A stranger cannot sign up at
all.
**Replaces:** D-015 A1 (no open sign-up) and A2 (setup token) on the hosted
service. A self-hosted install with sign-up closed behaves as before.
**Rules out, for now:** building for self-hosting, and email verification
before mail delivery exists (needed before the service is advertised widely).

## D-030 · 2026-10-18 · OpenCode is a terminal agent; the installer draws its questions with `ro-worker ui`

Asked for by the owner: OpenCode as a third agent, chosen at install time,
in a better terminal UI than plain prompts.

- **OpenCode** is the adapter `opencode` (runs `opencode`, no arguments). It
  is terminal-only: it does not implement `ACPAdapter`, so a supervised run
  on it is refused ("cannot run supervised") until it has been through the
  ACP compatibility matrix (#40), although `opencode acp` exists.
- **The installer's menus** come from `ro-worker ui` (choose, confirm),
  built on `charmbracelet/huh`. `install.sh` stays POSIX sh and calls it
  once ro-worker is installed and checksummed; it falls back to plain
  prompts when `ui check` fails (older ro-worker, TERM=dumb, no terminal).

**Why:** the installer already downloads a verified Go binary, so the menus
need no extra download and run the same on Linux and macOS. ro-worker grows
by about 1.4 MB (8.3 to 9.7 MB, stripped).
**Rules out:** downloading `gum` or relying on `whiptail`/`dialog` at
install time (an unverified extra download, or absent on macOS and minimal
images); rewriting the installer in Go for now.

## D-031 · 2026-10-18 · Signed-in pages get a status top bar and a management sidebar; the workspace gets the screen

Asked for by the owner after seeing the Phase 1 dashboard: more space for
the worker workspace, collapsible panels, a sidebar and a top bar each with
its own job, and modular UI code. Design in
`docs/superpowers/specs/2026-10-18-dashboard-and-worker-workspace-design.md` §11,
tasks U11–U17 for Gemini or Codex (D-017).

- **Top bar = status, fleet-wide:** where you are, the fleet numbers
  (online, running/working, offline; each filters the fleet), a service
  health dot, `⌘K`, the account. The fleet page's summary line moves here.
  Anything about one worker stays in the workspace header.
- **Sidebar = management:** Add worker first, the workers list with a `⋯`
  menu per worker, the install guide. Collapses to a 56 px rail; a drawer
  below 1024 px.
- **Only what works is shown.** Approvals, runs, budgets, alerts,
  workspaces and settings each appear when their backend exists, never as
  "coming soon".
- Workspace pages use the full width; the terminal fills the height; the
  right rail and the Details sections are collapsible; a focus mode shows
  only the terminal.
- The UI is split into hooks (data), feature components (props only) and
  `@ro/ui` primitives; one shared `listWorkers` poll.
- Shell shortcuts never fire while the terminal has focus.
- "Worker out of date" in the top bar only from v0.3.0, read from
  `/downloads/LATEST`.

**Why:** with a top bar, a tab row and a fixed-width container, the
terminal, which is the product, got about half the screen, and the bars
mixed status with navigation. The 781-line workspace page was hard to
change safely.
**Rules out:** a sidebar-only or top-bar-only layout; placeholder nav for
unbuilt features; per-page copies of polling and auth logic; storing
layout preferences on the server (they are per-browser conveniences).

## D-032 · 2026-10-18 · Workers are renamed in the dashboard and get an icon; new workers get a random name

Asked for by the owner: rename a worker from the dashboard, and give
workers random names or icons. This settles §9 P3 of
`docs/superpowers/specs/2026-10-18-dashboard-and-worker-workspace-design.md`
the other way from its recommendation; the design is its §12.

- **The dashboard name wins.** `workers` gains two nullable columns:
  `name` (set from the dashboard) and `icon` (`glyph:colour`).
  `display_name` stays what the machine reports on every connect (its host
  name or `RO_WORKER_DISPLAY_NAME`) and is shown as the host name. The API's
  `display_name` is the name to show: `name` when set, otherwise the
  reported one. Clearing `name` falls back to the host name.
- **Icons are a curated Lucide glyph plus a colour** from fixed lists (24
  glyphs, 8 colours), enumerated in the OpenAPI spec. No emoji, no uploads.
  A worker with no icon gets one derived from its id, so every worker has
  one without a backfill.
- **A new worker gets a random `adjective-animal` name and a random icon
  when it joins** (by code or by browser approval). Existing workers keep
  their names until renamed. The rename dialog can reroll a name.
- `PATCH /api/v1/workers/{id}` changes either field, for the owner only;
  each change is a ledger event (`worker.renamed`, `worker.icon_changed`).
- At the owner's request Claude Code builds the UI too (an exception to
  D-017, like `/connect` and `/signup`), kept in new components so the
  Phase 1.5 refactor (U11) can move them.

**Why:** host names such as `ubuntu` or `instance-20261018` do not tell
machines apart, and a name typed in the browser must survive the next
reconnect.
**Rules out:** renaming only on the machine (`RO_WORKER_DISPLAY_NAME`) as
the way to change what the dashboard shows; the machine overwriting a
dashboard name; free-form emoji or uploaded images as icons for now.


## D-033 · 2026-10-18 · Releases deploy themselves, and workers update themselves

Asked for by the owner: production and workers should update without
anyone re-running an installer. Design:
`docs/superpowers/specs/2026-10-18-automatic-updates-design.md`.

- **Production deploys from CI over SSH (owner's choice).** After
  `publish`, a `deploy` job in `release.yml` connects as `ro-deploy`,
  whose one key runs only `sudo /usr/local/sbin/ro-deploy <tag>`. The
  wrapper deploys only a final tag that is on `main` and equals `LATEST`,
  takes a backup first, and redeploys the previous tag if the health
  checks fail. It never restores the database by itself.
- **Releases are signed.** CI signs `SHA256SUMS` (bound to the version)
  with an ed25519 key held in the `downloads` environment; `ro-worker`
  carries the public key and installs nothing that is not signed.
  `install.sh` keeps checking checksums only.
- **Workers update automatically** to the control plane's
  `server_version` (already in `WorkerWelcome`) when it is a newer final
  release: download, verify, swap the binary, re-exec. Not while a
  supervised run is active, never a downgrade, never from a dev build;
  `RO_AUTO_UPDATE=off` opts a machine out. tmux and the agent keep
  running. Three failed starts roll back to the previous binary and mark
  that version failed.
- **Root installs move their binaries** into the agent user's
  `~/.local/bin`, so the worker can replace them, and nothing root runs
  points at a file the agent user can write.

**Why:** every release so far needed a manual deploy and a manual
re-run on each machine, and "workers out of date" would only grow with
more machines. Tying workers to the deployed control plane's version
means a worker is never newer than the server it talks to.
**Rules out:** a polling timer on the server (the owner chose CI push);
unsigned self-updates; asking before each worker update (the dashboard
button); workers following `LATEST` directly instead of the control
plane; any root-run path that executes a file the agent user can write.

## D-034 · 2026-10-18 · Workers get tags and notes; signed-in pages use the full width

Asked for by the owner: "apart from a name, a place for notes and
description or tags on the side, to remember, like the project", and "in
the UI, utilize more side space; width flexible, responsive". The owner
chose tags plus notes, on workers only. Design:
`docs/superpowers/specs/2026-10-18-dashboard-and-worker-workspace-design.md`
§13, and §11.1 revised.

- **Two owner columns on `workers`:** `tags` (`text[]`, normalised
  lower-case labels, at most 12) and `notes` (plain text, at most 4000
  characters). The machine never writes them. `PATCH /api/v1/workers/{id}`
  sets them; changes are ledger events, and the notes' text stays out of
  the ledger (only its length).
- **No description field:** the first line of the notes is the card's
  subtitle.
- **No tag table and no server-side tag filter:** the dashboard filters
  the workers it has loaded.
- **The notes are plain text,** never rendered as Markdown or HTML.
- **Full width:** the top bar and page area drop `max-w-7xl`; the fleet
  grid auto-fills columns of at least 300 px; the workspace rail is
  `clamp(280px, 24vw, 420px)`. Reading widths (auth cards, landing,
  `/install`, the empty fleet) stay narrow.
- Backend by Claude Code; UI by Gemini or Codex (D-017).

**Why:** a name and an icon say which machine it is, not what it is for;
with several projects across machines the owner needs to see that on the
card and the workspace. On a wide monitor the 1280 px container left
large empty bands while the terminal and cards were cramped.
**Rules out:** tags or notes on terminal sessions for now (workers only,
the owner's choice); a tag registry with colours or permissions; Markdown
or rich text in notes; storing secrets in notes; a fixed breakpoint list
for the fleet grid.

## D-035 · 2026-10-18 · Several agents run in parallel on a worker, each in a folder chosen in the browser

Asked for by the owner, after an audit of OpenCode: switch between agents
"all working in parallel", towards orchestrating several agents to get a
goal done, reached step by step. For this version the owner asked for two
things: choose the folder an agent runs in, so it has the project's
context, and run other agents at the same time. Revised twice the same day
(first one agent switched in place, then a worktree per agent). Design:
`docs/superpowers/specs/2026-10-18-parallel-agents-design.md`.

- **Slots.** `ro-main` starts with the worker as today; extra slots
  (`ro-<4 chars>`) start from the browser. `RO_MAX_TERMINALS` (default 4)
  bounds them.
- **Folders under one root (owner's choice).** The browser chooses any
  folder under `RO_PROJECTS_DIR` (default the worker user's home), plus
  `RO_WORKSPACE_DIR`; the worker resolves symlinks and checks. It reports a
  project list (depth 2, git repositories marked), held in memory by the
  control plane, never stored. A typed path is allowed.
- **One agent per folder (owner's choice).** A folder equal to, inside or
  around another live agent's is refused. Two agents on one project through
  git worktrees is the next step (spec §6).
- **tmux is the registry.** Each session records `@ro_agent` and `@ro_dir`;
  the worker re-attaches every `ro-*` session on start and announces what
  tmux records, not `RO_AGENT`. The main slot's browser choice survives
  reboots in `main-slot.json`; a later `worker.env` edit wins.
- **Commands:** `SessionStart` (new slot, or change agent or folder, or
  restart) and `SessionEnd`; refusals in `SessionCommandRefused`. Feature
  `parallel_terminals` on both sides; without it, one slot as today. The
  new announce names the session it replaces, ended in the same
  transaction, because status and announce frames travel on different
  queues. `SessionAssigned` echoes `tmux_name`.
- **API:** `POST /api/v1/workers/{id}/terminals`,
  `POST /api/v1/terminal-sessions/{id}/restart`, `.../end`; 202 means sent.
- **`capabilities.agents`** lists adapters found on `PATH`, plus running
  ones.
- **No table or column.** Who started, changed or ended an agent, and
  where, is in the ledger (`terminal_session.start_requested`,
  `end_requested`, `command_refused`).
- Backend P1–P7 by Claude Code; UI P8 by Gemini or Codex (D-017).

**Why:** an agent started in the right project folder has that project's
instructions and history; several agents in different projects at once is
the first, smallest step of orchestration. Announcing what tmux runs
removes the mismatch that made changing agents need SSH.
**Rules out, for this version:** two agents in one folder (worktrees come
next); folders outside `RO_PROJECTS_DIR` other than `RO_WORKSPACE_DIR`;
creating or cloning folders from the dashboard; carrying a conversation
between agents; tab labels or first prompts; restarting agents
automatically; queuing commands for an offline worker; typing into an
agent to end it.

## D-036 · 2026-10-18 · CI, releases and deploys run on the VPS; GitHub Actions is retired

Asked for by the owner: "move away from GitHub Actions … do all in house on
the VPS". The owner chose a fully in-house setup over a self-hosted GitHub
runner, and to disable the workflows at once. Design:
`docs/superpowers/specs/2026-10-18-in-house-ci-design.md`.

- **Both workflows were disabled on 18 Oct** and are deleted at cut-over.
  GitHub stays the git host and keeps pull requests and branch protection.
- **`ro-ci` on the VPS** polls GitHub every 30 s and runs the five checks
  of the old `ci.yml` (same names, same Task targets) on `main` and every
  open PR into `main`, one commit at a time, and posts them as commit
  statuses. Branch protection's checks move from the GitHub Actions app
  to any source.
- **The commit's code runs as `ro-ci-run`,** which has no token and no
  secrets; `ro-ci` holds the token and may only run `ro-ci-check` as
  `ro-ci-run`. Tests use their own Postgres container on tmpfs, never the
  one that hosts `ro_prod`. The CI units run at low CPU, IO and memory
  priority, so production comes first.
- **`ro-release` on the VPS** builds, smoke-tests, signs and publishes a
  `v*` tag on `main` once its five checks are green, then runs
  `ro-deploy` locally for a final release. D-033's deploy over SSH is
  dropped before it was ever set up.
- **A new signing key,** made on the VPS; `keys.go` swaps the GitHub one
  out before v0.4.0, the first release to carry any key.
- Until cut-over, PR authors run the checks on the VPS by hand and the
  owner merges with an admin override; no release is cut.

**Why:** the owner no longer wants GitHub Actions (a private repository
runs on the plan's monthly minutes). The VPS already builds and serves
the releases and hosts production, so it can check, release and deploy
too.
**Rules out:** a self-hosted GitHub runner; another hosted CI; an inbound
webhook (polling needs nothing exposed); running a commit's code as a user
that can write statuses or as `ubuntu`; testing against the production
Postgres container; D-033's `ro-deploy` SSH user and forced key.

## D-037 · 2026-10-21 · For now Claude Code also builds the UI, and merges its own PRs once a challenger passes them

Asked for by the owner on 21 Oct: "continue, run agents one by one for
each, in detail, and accomplish, verify, challenge all … forget other
agents for now".

- **D-017 is suspended, not withdrawn.** Claude Code takes the UI tasks
  too (P8, N3, U11–U18) until the owner hands UI back to Gemini or Codex.
  UI work still follows the API contract (OpenAPI, `@ro/api-client`).
- **One task at a time.** For each task a builder agent works in its own
  worktree and opens a PR into `main`. A separate challenger agent then
  reviews the PR adversarially and re-runs the five D-036 checks by hand
  (the `ro-ci-check` script, against a throwaway Postgres, never the one
  that hosts `ro_prod`). Findings are fixed and challenged again.
- **Claude Code admin-merges a PR** once the challenger passes it and all
  five checks are green, then starts the next task from the new `main`.
  There are no stacked PRs.

**Why:** the owner wants the open work finished without waiting on other
agents, and in-house CI (D-036) is not installed yet, so branch protection
cannot pass on its own.
**Rules out:** parallel builder agents on overlapping files; merging
without an independent challenge; stacking PRs on unmerged branches.

## D-038 · 2026-10-21 · Runs store reads are scoped by account; an empty account matches nothing; one lock order

From review findings on #45 (A3), fixed in #85.

- Every runs-store read that serves a person (`GetAgentRun`, `ListAgentRuns`,
  `GetExecution`, `ListExecutions`, `GetApprovalRequest`,
  `ListApprovalRequests`, `ListExecutionEvents`) takes the account and
  filters by the run's owner in SQL. Another account's id behaves like an
  unknown id (`ErrNotFound` or an empty list). **An empty account matches
  nothing.** Internal paths that need any account call a method named
  `…Unscoped`.
- An approval request is inserted pending, and only the run's account (or
  the policy) can decide it; the UPDATE repeats the rule.
- Lock order in every transaction: worker, worker session, execution, run,
  approval request (documented on `store.Tx`). A worker write holds its
  session `FOR SHARE` until commit, so it must not then update that session.

**Why:** a decision could be stored as another tenant's, reads leaked across
accounts, and two paths took locks in opposite orders (deadlock reproduced).
**Rules out:** "" meaning "any account" in runs reads; scoping only in Go
without SQL; new code taking these locks in another order. Workers'
`GetWorker`/`ListWorkers` still treat "" as any account; aligning them is a
follow-up.

## D-039 · 2026-10-21 · A worker forgets an execution only once its whole timeline is stored

From the challenge of #87 (A5/A6 lifecycle).

- The control plane sends `end_recorded` only when `last_contiguous_seq`
  has reached `ExecutionEnded.last_seq`, so every event of the execution
  is stored before the end is acknowledged. **Exception, recovery:** an
  end reported by an instance other than the one that accepted the
  execution (a restarted worker) is acknowledged once the end is stored,
  because the control plane fences off events from any other instance, so
  the earlier instance's missing events can never arrive. The worker then
  releases on `end_recorded` alone.
- The worker checks this too: on `end_recorded` it releases the execution
  (stops the pump, closes and drops the buffer, releases the scope, and
  records `Released` in its local record) only when its acked seq has
  reached the end's `last_seq`. Otherwise it keeps the execution held,
  re-sends the missing events on the next reconnect (`Resume`; not while
  connected, a gap for A8), and releases when the ack catches up.
- A release that fails or times out is not recorded, so a restart retries
  it.

**Why:** `end_recorded` alone let the worker drop events the control plane
never stored (a database blip or a dropped send), making the timeline
permanently incomplete.
**Rules out:** acknowledging an end while events are missing; releasing on
`end_recorded` alone.

## D-040 · 2026-10-22 · Every green commit on `main` deploys to production; tags still cut releases

Asked for by the owner on 22 Oct: "make deployment automatic on changes or a
version bump … a cron/service, maybe a 5-minute check". Given the choice,
the owner picked: every new commit on `main` deploys once its five checks
are green, and `vX.Y.Z` tags keep cutting releases for workers as D-036
does. Extends D-036, which deployed only release tags. Design: §6 of
`docs/superpowers/specs/2026-10-18-in-house-ci-design.md`.

- **`ro-release` asks for it,** in the same 30-second loop that releases
  tags, after them: when no tag is ready and the head of `main` (its own
  mirror) has all five statuses `success` and was not asked for before, it
  writes the commit to the same request file a release uses, and root's
  `ro-deploy-request.path` runs `ro-deploy <commit>`. Root never holds the
  GitHub token. One loop asks for both kinds, one at a time, so a release
  and a main deploy never race; `ro-deploy`'s lock covers deploys by hand.
- **`ro-deploy` takes a full 40-hex commit** as well as a final tag, checked
  before anything else. A commit deploys only if it is the head of
  `origin/main` after a fetch and the deployed commit is part of it;
  otherwise it does nothing (exit 75, "skipped") or refuses. Same lock,
  backup, `install.sh update` of that commit, record and rollback as a
  release.
- **Coalescing:** only the current head is ever considered. A head that
  moved on is never deployed; a red or pending head is not asked for (and
  is looked at again, so a re-run that turns it green deploys it); a
  deployed, failed or skipped head is not asked for again, the next commit
  is.
- **A release never takes the site back.** If the deployed commit already
  contains a newly published tag (main went out first), `ro-deploy <tag>`
  builds that deployed commit again rather than the older tag; if the tag
  is the deployed commit, it rebuilds it as the release. Main's next
  request for a commit that is deployed is a no-op.
- **Workers follow releases, not main.** A build of `main` stays
  `0.0.0-dev+<commit>` (D-033: workers never follow a dev build). The
  control plane now offers workers `WorkerWelcome.worker_release` (field 6,
  with the feature `worker_release`): the newest final release that is part
  of the deployed commit, published, and not newer than `LATEST`, stamped
  at build time by `install.sh`. A worker without the feature still follows
  `server_version`.
- **Records:** `DEPLOYED` keeps one line, the ref to redeploy (a tag, or now
  a full commit); `DEPLOYED_INFO` adds `ref`, `commit`, `version`,
  `worker_release` and `deployed_at`.
- **Off switch:** `RO_DEPLOY_MAIN=off` in
  `/etc/remote-orchestrator/deploy.env` (root's; read on every deploy, no
  restart). `RO_RELEASE_DEPLOY_MAIN=off` in `ro-release`'s unit stops it
  asking at all. Releases deploy either way.

**Why:** merged work waited for a hand deploy or a release, so production
lagged `main` by days. `ro-release` already polls, holds the token,
checks statuses and owns the one root request path; reusing it keeps D-036's
trust split (root acts only on the head of `main`, which it fetches
itself, so a compromised `ro-release` could at most deploy merged code
early) and needs no new unit. Polling every 30 s is faster than the 5
minutes the owner suggested, at the cost of one statuses call per poll
while the head is not yet deployed.
**Rules out:** a separate systemd timer or cron job (a second requester
that would race `ro-release` on the request file); `ro-ci` asking for
deploys (it runs pull requests' code in its cgroup); root reading GitHub;
deploying a commit that is not the head of `main`, or one older than what
runs; workers following a dev build or `LATEST` directly.

## D-041 · 2026-10-22 · Automatic deploys retry what changed nothing, and are bounded in time

From the challenge of #89 (D-040), before it is installed on the host.
Changes D-040's answers; the rest of D-040 stands. Spec §6.1, §6.2 and §6.7
of `docs/superpowers/specs/2026-10-18-in-house-ci-design.md`.

- **A fourth answer, `retry` (exit 76):** root changed nothing (the fetch
  or the backup failed, another deploy held the lock, or root did not see
  the commit as the head of `main`; D-040 called that last one `skipped`).
  `ro-release` asks for the same head again after 1 minute, doubling up to
  15, and gives up after 6 asks (`gave-up`). `ro-release-build` retries a
  tag's deploy 4 times. A real update failure (`failed`) stays final.
- **No answer is bounded:** `ro-release` waits 150 minutes, longer than
  `ro-deploy-request.service` may run (100 to start, 30 to stop), asks once
  more, then records `timeout`.
- **`ro-deploy` bounds its own steps** (lock 10 minutes, fetch 5, backup
  20, each `install.sh update` 25) and rolls back when one runs over. It
  refuses limits that would not fit the service's (a step at most 27
  minutes; everything, with a rollback, at most 95). A TERM, INT or HUP
  (a dropped SSH session) during an update still ends in the update
  finished or the previous deploy, and its journal output (tee,
  systemd-cat) ignores all three, so the rollback is not killed by a
  broken pipe; one before the update ends in `retry`, nothing changed.
- **One lock for every deploy:** `install.sh app` and `update` take
  `/run/ro-deploy.lock` too. Every `ro-deploy`, D-033's and D-040's
  included, holds it on fd 9 and runs `install.sh` with that fd open:
  `install.sh` goes on when its fd 9 is the lock file and holds the lock,
  and waits for anyone else.
- **`ro-deploy` keeps itself installed:** after deploying a ref whose
  `ro-deploy` is older (`RO_DEPLOY_API`; one without the line, as D-033's
  and D-040's, counts as older), it puts its own copy back.
- **Root's answer is written safely:** beside, then renamed in, in a folder
  that must be root's own; the CI installer makes `/var/lib/ro-deploy`
  afresh. When it cannot be written, the unit fails with an ERROR in its
  journal. It fetches only `main` and the release asked for, forced.

**Why:** the challenge found that a hung deploy was killed with no
rollback and then asked for forever; that one moved tag upstream failed
every fetch; that a passing glitch (a network error, a deploy by hand) left
production behind `main` until the next merge; and that a rollback to an
old release silently ended main deploys.
**Rules out:** retrying a deploy that changed the site and failed;
unbounded waits or asks; an update by hand outside the lock; trusting
`/var/lib/ro-deploy` as found.

## D-042 · 2026-10-23 · A read or search that names no path goes to a human; paths are resolved on the host before the policy decides

From review findings on #43 (A2). D-041 is taken by #91.

- **Path-less reads and searches.** Under `ask` and `read-only`, a `read` or
  `search` tool call whose permission request carries no path (ACP
  `locations` empty) is sent to a human, like an edit with no path already
  was. `trusted` still allows it.
- **Symlinks.** The approval policy (`domain/approval`) stays pure and
  compares paths as written. On the worker, `executor.Classify` resolves
  the worktree and every path on the host first: it follows each symlink as
  the kernel does (`..` after a link steps out of where the link led),
  places a file not yet created by its deepest existing ancestor, and also
  checks a path with `..` as an adapter that cleans it first would open
  it. A path it cannot resolve (dangling or looping link, `..` after a
  missing directory, an unreadable directory) is never inside, so it goes
  to a human. The A7 approver must classify through it.
- **Paths a tool may expand.** A path with a leading `~` or any `$`
  (`~/.bashrc`, `$HOME/.ssh/authorized_keys`) is never inside, in the pure
  policy and before resolving: taken as written it is a new file in the
  worktree, expanded it is in the home directory. A path longer than
  PATH_MAX (4096 bytes) is not resolved and goes to a human. A worktree of
  `/` places nothing inside it. Some real names then go to a human too,
  most often route files (`routes/posts.$slug.tsx` in Remix and TanStack
  Router), also `Foo$Bar.class` and `~$doc.docx`; that errs toward asking.
  Globs (`out*/x`, `[slug]`) are taken as literal names: the agents' file
  tools take literal paths, and treating `[` as special would send every
  Next.js `[slug]` file to a human. If A0 shows an adapter sending a
  pattern as a path, this is revisited. There is no bound on the total
  resolve time of a call with many paths; a slow one only delays the
  agent's own request.

**Why:** the session's cwd is pinned to the worktree (`session/new` with
`cwd` = the worktree), but nothing shows the agent's read and search tools
are confined to it: the ACP spike (#40) ran no real prompt, so what the
adapters put in `kind` and `locations` is untested (plan task A0), both
adapters advertise `additionalDirectories`, and a search tool takes any
directory. An agent usually asks before reading only when the read is
outside its working directory, so asking costs little. A symlink committed
in the repository made an edit outside the worktree look inside, and was
allowed under `ask`.
**Rules out:** allowing a path-less read or search on the assumption that
it is scoped to the worktree, until A0 shows what the adapters send;
calling `approval.Policy.Classify` on a host without resolving paths. Not
covered, and the policy stays advisory (D-023): a link swapped in between
the check and the action, and hard links.

## D-043 · 2026-10-23 · Terminal clipboard: agent copies need a recent key or click; links ride OSC 8 through tmux

The owner reported that copying in Claude Code never reached the browser
clipboard and that long links opened cut short (#93).

- **Copy.** Claude Code copies inside tmux with `tmux load-buffer -w`.
  tmux sends that to the attached client as OSC 52, byte for byte, and the
  browser terminal now takes it.
  - It takes **writes only**. A `?` read is refused, so the agent never
    sees the user's clipboard.
  - It writes **at once only straight after a key or click in the page**
    (`navigator.userActivation.isActive`), as when the user runs the
    agent's copy command. Any other OSC 52 waits on the terminal's Copy
    button, whose title previews the text. Why: tmux drops a program's own
    OSC 52 by default (`set-clipboard external`), but a `tmux.conf` with
    `set-clipboard on` or `allow-passthrough on` lets it through, and so
    does tmux before 3.3. In those cases `cat` on a hostile file could
    otherwise fill the clipboard unseen. The worker uses the user's tmux
    server, so their config applies.
  - The **residual risk**, accepted: an OSC 52 that a program sends within
    about 5 s of the user's own key press, under such a config, is copied
    without a click.
- **Links.** Claude Code hard-wraps long URLs, so only OSC 8 carries all of
  one, and tmux drops OSC 8 for a client without the `hyperlinks` feature.
  - On tmux 3.4 or later (a running server's `#{version}` first, else
    `tmux -V`), the worker's client declares `-T clipboard,hyperlinks`.
    This is **per client**: the server's options and other sessions are
    untouched.
  - Claude Code turns hyperlinks on by itself under tmux 3.4.
  - Rules out `FORCE_HYPERLINK` and server-wide `terminal-features`:
    - on tmux 3.2 and 3.3, `FORCE_HYPERLINK` made Claude Code print a
      markdown link's label and no URL;
    - a server option would change a developer's own tmux;
    - before 3.2 an unknown flag aborts the whole command and the agent
      would not start.
- OSC 8 links ask before opening and only open `http(s)`, as #92 set.

## D-044 · 2026-10-23 · The public product name is Run Control

Chosen by the owner with Codex on 22 Oct, confirmed to Claude Code on
23 Oct. Spec `docs/superpowers/specs/2026-10-22-run-control-brand-design.md`,
plan `docs/superpowers/plans/2026-10-22-run-control-brand.md`.

- The name everywhere a person reads it in `apps/web` is **Run Control**:
  page titles, the signed-in header, the landing page, `/install`, and the
  sign-in, sign-up, setup and connect pages. The tagline is "Run coding
  agents on your machines. Keep control."
- The mark is a bounded terminal: a graphite rounded square, an incomplete
  blue boundary, a white prompt chevron and a short control bar. One SVG is
  the source; the favicon and the React component follow its geometry. The
  mark always sits next to the visible name, with one exception: below
  640 px the signed-in header shows the mark alone (no room beside the
  worker switcher and account menu), and its link carries
  `aria-label="Run Control"` (#95's challenge, 23 Oct).
- Internal names stay: the repository, binaries, `ro` and `ro-worker`, the
  `RO_*` variables, packages, API routes, protobufs and the data model. The
  host name stays `cockpit.harshsaw.ca` (D-019) until the owner moves it.
- Codex's "Cockpit" icon (22 Oct, never committed) is the starting sketch,
  not the brand. It is kept in `~/worktree-archive/2026-10-23/` and in a
  stash.

**Why:** "Remote Orchestrator" names the architecture, not the benefit. The
product's promise is that the operator stays in control of agents on
machines they own.
**Rules out:** "Cockpit" or "Remote Orchestrator" as the public name; robot,
brain, sparkle, shield or padlock marks; copy that claims a sandbox,
guaranteed safety or policy enforcement the product does not have.

## D-045 · 2026-10-23 · A supervised agent does not inherit the worker's ambient credentials or user bus

From review findings A5-4 and #41-2 (`docs/reviews/notes/phase-4.md`), and the challenge of #96.

- The agent of a supervised execution starts from the worker's environment, **minus a named denylist**:
  - the worker's `RO_*`;
  - the SSH agent (`SSH_AUTH_SOCK`, `SSH_AGENT_PID`);
  - askpass helpers (`GIT_ASKPASS`, `SSH_ASKPASS`, `VSCODE_GIT_*`);
  - git config and SSH commands from the environment (`GIT_CONFIG_*`, `GIT_SSH_COMMAND`, `GIT_SSH`);
  - Kerberos tickets;
  - forge tokens (`GH_TOKEN`, `GITHUB_TOKEN`, GitLab, Gitea, Bitbucket, `CI_JOB_TOKEN`);
  - package-registry publish tokens and container registry credentials (`DOCKER_AUTH_CONFIG`), secrets and hosting-platform tokens;
  - channels into the owner's programs (`VSCODE_IPC_HOOK_CLI`, `TMUX`, `TMUX_PANE`, Claude Code's messaging socket and token);
  - the session bus: `DBUS_SESSION_BUS_ADDRESS`, `DBUS_STARTER_ADDRESS` **and** `XDG_RUNTIME_DIR`. sd-bus falls back from `DBUS_SESSION_BUS_ADDRESS` to `$XDG_RUNTIME_DIR/bus`, so withholding only the first changes nothing. `DBUS_STARTER_ADDRESS` is the bus a D-Bus-activated process came from.

  The list lives in `executor/env.go`.
- **What stays:**
  - the agent's own provider sign-in (`ANTHROPIC_API_KEY`, `OPENAI_API_KEY`, `CODEX_API_KEY`, `CLAUDE_CODE_OAUTH_TOKEN`, `CLAUDE_CODE_USE_*`, base URLs, Bedrock/Vertex cloud credentials; design §8);
  - the toolchain;
  - the adapter's own `AgentSpec.Env`, kept as given.
- **The worker's environment is unchanged.** `systemd-run` is lent the worker's bus variables to create the scope. **`/usr/bin/env`** (the worker's `PATH` only if it is missing) unsets them before it execs the agent in place. So the agent keeps the scope's PID, and starts with its spec's environment plus systemd's `INVOCATION_ID`. An agent path with `=` is refused under the wrap.
- **Interactive terminal sessions are not affected.** There the user works in their own environment on purpose.

**Why:** these variables hand any tool the owner's authority by default:

- `git push` uses the SSH agent;
- `gh` uses `GH_TOKEN`;
- `systemctl --user` reaches the user manager by default, and through it an agent could stop or escape its own scope.

A denylist removes that without breaking builds, tests or provider sign-in. An allowlist would have to guess them, and buys little while the files stay readable.

**Rules out:**

- An allowlist environment for supervised agents, until a separate user or HOME override (#41-2) makes the environment part of a real boundary.
- Calling this a credential boundary, or containment.
  - Files (`~/.ssh`, `~/.config/gh/hosts.yml`, `~/.git-credentials`) and sockets at their usual paths stay reachable to the worker's user.
  - The agent can still set `XDG_RUNTIME_DIR` itself and reach the user manager.
  - It can type into the worker's tmux sessions (the owner's default tmux server): those commands run outside its scope with the owner's full environment.
  - It can read the worker's `/proc/<pid>/environ`, which holds every withheld variable.
  - A verified stop covers only the scope.

  That is #41-2, open, with F-01. `PR_SET_DUMPABLE` on the worker is a listed follow-up, not part of this decision.

## D-046 · 2026-10-24 · The "main brain" is the owner's own agent in a Home tab, given Run Control's controls as tools

Asked for by the owner on 24 Oct: Run Control as "the main brain that can
navigate for the user rather than just a remote control". Two options were
put to them (this one, or an agent loop inside Run Control); they chose this
one. Spec `docs/superpowers/specs/2026-10-24-home-agent-design.md`; it is
built after the file browser (D-047).

- **A Home tab per worker** runs the owner's agent (Claude Code or Codex) in
  the projects root (`RO_PROJECTS_DIR`), so it can read, search and explain
  every project there with its own tools.
  **30 Oct, H0:** OpenCode too. The spec admitted it if H0 found a
  per-launch config, and H0 found one: `opencode --standalone` with
  `OPENCODE_CONFIG_CONTENT`. Codex's brief goes in `developer_instructions`
  (`docs/research/2026-10-30-home-agent-h0-spike.md`).
- **`ro-worker mcp`**, a stdio MCP server the Home agent loads, adds what it
  cannot do by itself:
  - v1: list the projects (with git state); list running agents; open an
    agent in a project (a new tab appears for the owner, with no prompt
    typed); end an agent (the owner confirms in the browser).
  - Later, after supervised runs (A7–A10), the credential boundary (#41-2)
    and A0: start a supervised run with a task and limits in a project,
    follow it, read its outcome and diff summary, and cancel it.
- **Every tool call goes through the control plane** over the worker's
  connection. It is checked like the owner's own requests (ownership,
  limits, one agent per folder), recorded in the ledger as made by the Home
  agent, and shown in the dashboard. The Home agent works within the owner's
  limits and cannot raise them.
- **The Home slot is exempt from one agent per folder** (D-035): it runs in
  the projects root, which contains every project. Nothing stops it editing
  files on the host; its instructions tell it to hand work out instead, and
  the docs say so.
- **It does not type into other agents' terminals** (D-035's rule stays) and
  **does not read their output** (the parsing rule stays). It sees run
  events, git state and files.
- **Name:** "Home" in the UI, never "brain" (D-044 rules out brain marks,
  and the copy must not overclaim).

**Why:** `docs/product.md` places Run Control as the deployment and
supervision plane for harness-only agents. The owner's own agent costs us no
model tokens, needs no API key held by us, uses the subscription the owner
already has, and is better at code than a loop we would write. Giving it
Run Control's controls as tools makes Run Control's checks and records apply
to what it does.

**Rules out:**

- an agent loop (model calls) inside the control plane, for now;
- the Home agent typing prompts into terminal tabs: tasks with prompts go
  through supervised runs only;
- tools that reach account settings, join codes, revocation or other
  accounts;
- a Home agent that sees every machine of the account, until it works on
  one;
- storing goals and their pieces (Objective, WorkUnit) before
  `state-model.md` approves them.

## D-047 · 2026-10-24 · A read-only file browser in the workspace; next: P8, the file browser, the Home agent

Asked for by the owner on 24 Oct: a tree on the side showing all files and
folders. They chose read-only for v1 and this order. Spec
`docs/superpowers/specs/2026-10-24-file-browser-design.md`.

- **The workspace gets an Explorer panel** on the left: the active tab's
  folder, up to the projects root; folders load as they open; git badges;
  read-only previews of text files (512 KiB cap); "Start agent here" and
  "Copy path".
- **Listings and contents are relayed** by the control plane, never stored
  or logged. Paths are checked on the worker against the projects root
  after resolving symlinks. Sensitive names (`.env`, keys) ask before
  showing, against accidents only.
- **Order:** P8 (tabs and the project picker, started 24 Oct), then the file
  browser, then the Home agent v1 (D-046). Supervised runs follow, and the
  Home agent's delegation waits for them. The owner's VPS CI install and the
  first release since v0.3.0 stay first: without a release, no worker gets
  P8's backend or the file browser.

**Why:** the owner has several projects on a VPS and wants an agent in each,
with the files beside the terminal. Seeing what changed in each project
without asking the agent kills "I will come back and not know what
happened" for terminal sessions.

**Rules out (v1):** writing files from the browser (edit, create, rename,
delete, upload), downloads, search across files, a file watcher, image
previews.

## D-048 · 2026-10-25 · Production is watched by Uptime Kuma and Netdata, reachable only through SSH

Asked for by the owner: a free tool to see whether the service and its
jobs are healthy. Setup in `infra/monitoring/README.md`.

- **Uptime Kuma** (one container, pinned `2.5.7`, `127.0.0.1:3001`) checks
  the public site and certificate, the control plane's `/ready`, and the
  dashboard every minute, and takes a push from each successful nightly
  backup (later, each deploy). Alert channels are the owner's to add.
- **Netdata**, already on the host, stays the metrics view.
- **Both are reached through an SSH tunnel;** neither gets a public port or
  an nginx route for now.
- Monitoring runs outside the product: nothing in Run Control depends on
  it, and the control plane stays the only thing that talks to Postgres.

**Why:** auto-deploy is not installed yet and nothing told anyone when the
site, the database or the backup failed. Kuma is light, free, and has push
monitors for jobs; Netdata was already there.
**Rules out, for now:** Grafana, Prometheus and Loki (too heavy for one
VPS); a hosted monitoring service; a public status page.
**Amended by D-070 (5 Nov):** a hosted service, Better Stack, now watches from
outside the VPS and takes an allowlist of errors, traffic, logs and metrics.

## D-049 · 2026-10-25 · Supervised agents run as a separate run user; same-user runs are for tests only

Approved by the owner on 25 Oct, with "run user only" for real agents.
Spec `docs/superpowers/specs/2026-10-25-credential-boundary-design.md`,
tasks CB1–CB7. Closes the design half of #41-2 and F-01.

- **A run user, `ro-run`** (group `ro-runs`), created by the root
  installer, runs every supervised agent. The worker user enters it through
  one sudoers line that allows only `ro-run`, never root. Kernel
  permissions then keep the agent from the worker's home, state and `rowk_`
  secret, the owner's git/SSH/`gh` credentials, the worker's tmux server
  and user bus, and its `/proc/<pid>/environ`.
- **The scope stays in the worker user's manager** (D-026). Checked on the
  VPS: a stop kills another user's processes in it (S2), and another user
  cannot move out of it (S4).
- **Real-agent supervised runs need `ISOLATION_RUN_USER`** (new, value 3).
  `ISOLATION_HOST` remains for tests and the fake agent only, and no longer
  reports a verified stop: a same-user agent can move itself into another
  of the user's cgroups and survive the stop (S3, found 25 Oct).
- **Each run works in a `--no-local` clone** under `RO_RUNS_DIR`
  (default `/var/lib/remote-orchestrator/runs`, `2770`, group `ro-runs`),
  not a worktree; the worker fetches the run branch back.
- **The run's environment is an allowlist** (D-045's denylist stays for
  `ISOLATION_HOST`).
- **`ro-worker` sets `PR_SET_DUMPABLE` to 0.**
- **Production services get their own users,** none in `sudo`, `docker`
  or `adm`; the control plane's database role is its own (Part B).

**Why:** on Ubuntu 24.04 unprivileged user namespaces are blocked by
AppArmor (S1), so bubblewrap needs a root-installed profile anyway;
rootful Docker would hand the worker root; Landlock leaves tmux sockets and
the cgroup escape open. A separate user needs root once, at install, and
closes both the credential gap and S3.
**Rules out:** real-agent runs as the worker's user; user namespaces,
Landlock or rootful Docker as the boundary; sharing the source repository
with the agent. **Not protected, and said so:** the network (and the
agent's own provider token), world-readable files, and other runs of the
same worker, which share `ro-run`. Interactive terminals and the Home agent
are unchanged.

**Added 25 Oct after CB1 (spec §3, S5–S10):** the worker user is a member
of `ro-runs` (otherwise the kernel drops the runs root's setgid). The
worker never runs git inside a run's clone: a `git status` there ran the
agent's `core.fsmonitor` as the worker. It fetches the run's commits with
`--upload-pack` run as `ro-run`, computes diffs in its own repository, and
removes run directories as `ro-run`.

## D-050 · 2026-10-26 · The file browser trusts a repository only if no one else can write any folder on its paths; group-write only for a private group

From the delta challenges of #102 (`a4ed89e`) and #103 (`0a00d3d`).

- **Every folder from `/` down to the top level, the git dir, the common
  dir and the config files, and those paths themselves,** must be owned by
  the worker's uid or root, and not writable by others. A sticky folder
  above (`/tmp`) may be group- and world-writable, since others cannot
  rename the worker's entries in it; the checked paths themselves get no
  such exception (a git dir others can write lets them add `commondir`). `lstat` on each component; a symlink among the resolved
  components is `git.unavailable`. Checked on every listing, as before.
- **Group-write is allowed only for the worker's private group:** its
  primary group, when no other account in `/etc/passwd` has it as primary
  and its `/etc/group` line lists no member but the worker. Decided once
  at start; unreadable files or a shared group mean group-write is refused.
- **A relative `RO_RUNS_DIR` is refused at start.**
- **Amended 26 Oct, from the joint challenge of #102 (`206a5c2`) and #103
  (`d5ff585`):**
  - A path with a POSIX access ACL (`system.posix_acl_access`) whose
    mask grants write (the group-write bit) counts as writable by others:
    with an ACL the group bits are the mask, so a named user could write
    (a foreign filter ran 278 times in 1,000 listings through
    `user:nobody:rwx`).
  - A `config`, `config.worktree` or `commondir` symlink is walked link
    by link, and each link, not only the last target, passes the same
    check: git follows the whole chain on every call.
  - `commondir` in the git dir is a checked file, like `config`.
  - Pinned calls also set `GIT_COMMON_DIR` to the checked common dir: git
    re-reads the path written in `commondir` on every call (third joint
    challenge: 278 runs in 1,000 through a link on that path).
  - Members listed only in `/etc/gshadow`, or a group password there, can
    still `newgrp` into a private group; the worker cannot read gshadow.
    An owner who does that has shared the group.

**Why:** the pinned git calls run by path, so a user who can rename
anything on the path can swap `.git` for a planted git dir between the
checks and the calls: the challenger's `renameat2(RENAME_EXCHANGE)` loop
had a foreign clean filter run as the worker 82 times in 1,000 listings,
through a top level writable by others. Refusing every group-writable path
would turn git off for every repository under Ubuntu's umask 002, but a
shared primary group (`users`, `ro-runs`) would let any member edit
`.git/config`. A private group is the common Ubuntu case and has only the
worker in it.
**Rules out:** trusting a repository by the ownership of its git dir
alone; trusting any group-writable path because its group is the worker's
primary group; reading accounts from NSS sources other than the two files
(a host with LDAP accounts gives the worker a private primary group, or git
badges stay off).

## D-051 · 2026-10-27 · A TerminalSession records the request that started it

From #101's challenge (25 Oct): the web matches a start request to its
session by agent and folder, which fails for a folder reached through a
symlink or typed with `~/`.

- **`terminal_sessions.start_request_id`** (migration 00007,
  `text NOT NULL DEFAULT ''`): the `treq_` of the start or restart request
  whose `SessionAnnounce.start_request_id` created the row. Set once, in the
  same transaction as `EnsureTerminalSession`; an announce for an existing
  row never changes it. `''` for main sessions, sessions found on reconnect
  and rows from before 00007. No index: it is read with the worker's
  sessions, never looked up on its own.
- **API:** `TerminalSession.start_request_id`, required, a string, empty or
  `^treq_[0-9a-z]{26}$`. Additive in OpenAPI and `@ro/api-client`; no
  protobuf change (field 5 of `SessionAnnounce` already carries it).
- **The web** matches a start by `start_request_id` once the API has it, and
  keeps the agent-and-folder match only for an empty value.

**Why:** the announce already carries the id and the event ledger already
stores it, but a session list must not be built by scanning events. A
column fixed at creation is the smallest durable answer, and makes the
worker's home folder unnecessary in the API.
**Rules out:** keeping the request in memory after its announce (lost on a
control-plane restart, and requests are dropped once announced); matching
by resolved folder in the browser; putting the worker's home folder in the
API for this.

## D-052 · 2026-10-28 · AI usage is watched with CodeBurn, on localhost, fed into Netdata

Asked for by the owner on 28 Oct: "use codeburn and that monitor we show it
on as stats engine".

- **CodeBurn 0.9.27** (MIT, npm, pinned) runs as `ubuntu` under user units,
  no root: `codeburn web` on `127.0.0.1:4747` (reached through the D-048
  SSH tunnel), and a five-minute timer (`codeburn-statsd`) that sends
  gauges to Netdata's statsd on `127.0.0.1:8125`: today's tokens, calls,
  sessions, cache hit and API-equivalent cost per provider (Claude Code,
  Codex, OpenCode), and each plan window's used percent from
  `codeburn quota`. Files in `infra/monitoring/codeburn/`.
- **Numbers only leave CodeBurn:** no prompt, path, project or session
  name goes into Netdata. `codeburn share`, `devices` and `sync` stay off.
- **Scope:** it counts the operator's own sessions on this host (`ubuntu`).
  It is not a product feature and doesn't see agents that workers run as
  `ro-agent`.

**Why:** the owner wants to see Claude and Codex usage and plan limits
next to the machine's health, and it saves building a usage reader of our
own. CodeBurn only reads files the tools already write.
**Rules out:** exposing the dashboard publicly or through nginx; CodeBurn's
cross-device sharing or OTLP sync; reading agent usage inside Run Control
from these files. Per-worker usage in the product would need its own spec,
and nothing may parse agent terminal output (AGENTS.md).

## D-053 · 2026-10-28 · Every worker reports its AI usage, read by CodeBurn when installed

Asked for by the owner on 28 Oct: "for every ro worker we can integrate
codeburn that monitor things". Spec:
`docs/superpowers/specs/2026-10-28-worker-usage-design.md`.

- **CodeBurn is optional and detected** (owner's choice): `ro-worker` runs
  `codeburn report` and `codeburn quota` (0.9.x) every five minutes when
  it's on the worker user's PATH, else reports `not_installed`. The
  installer menu offers to install it with npm; `install.sh` never
  installs Node.
- **Latest numbers only** (owner's choice): the control plane keeps each
  worker's last `UsageReport` in memory and serves it as `Worker.usage`.
  No table, no history.
- **Per worker and agent** (owner's choice): today's tokens, calls,
  sessions, cache hit and API-equivalent cost, and plan-window percentages,
  keyed by `agent_type`. Not per terminal session.
- **Numbers only leave the machine:** an allow-list of fields; no project,
  path, session or model names.

**Why:** the owner wants to see, before starting another agent, which
machine and which plan has room. CodeBurn already reads every agent's own
files; most workers have Node for their agents anyway.
**Rules out:** parsing terminal output for usage; storing usage in the
database before state-model.md approves it; sending CodeBurn's per-project
data; usage of supervised runs (D-052's rule for Run Control stands).
Narrows D-052's "per-worker usage needs its own spec": this is that spec.

## D-054 · 2026-10-29 · Development Postgres is its own compose project; production's container is never recreated

Asked for by the owner on 29 Oct: "properly group [the] containers … of
that project to keep record of it". Closes the development half of review
F-20.

- **`compose.yaml` is project `ro-dev`** on 127.0.0.1:**5440**, with its own
  volume `ro-dev_postgres-data` (#111). Before this, it shared the project
  name `remote-orchestrator` and port 5432 with the container that holds
  `ro_prod`, which is how `task infra:up` recreated production's container
  on 17 Oct.
- **This project's containers carry `org.remote-orchestrator.role`**
  (`dev-postgres`, `ci-postgres`; `prod-postgres` once production has its
  own container). `infra/deploy/containers.md` records every container on
  the VPS. Update it whenever one is added, recreated or removed.
- **`remote-orchestrator-postgres-1` is never stopped, recreated or brought
  `down`.** Moving `ro_prod` into a container of its own (the proposed
  runbook is in `containers.md`) waits for the owner to be present.
- **CI scripts are installed before merging changes that depend on them.**
  #111 changed `.env.example` and `ro-ci-check` together. `main` went red
  until `install.sh` was re-run, because the installed `ro-ci-check` still
  rewrote only `:5432`.

**Rules out:** dev and production sharing a compose project, port or
volume; removing a container on this host (including stale ones) without
the owner's go-ahead.


## D-055 · 2026-10-29 · A worker that is behind says so; it still updates itself

Raised by the owner on 29 Oct after opening the Explorer on a worker that
showed "Update this worker to browse files". The cause: the file-browser
worker code (F2) merged after `v0.3.0`, and no later tag exists, so no
published `ro-worker` reports `file_browser`. Workers update only to a
tagged release the control plane offers (D-033, D-040).

- **Updates stay automatic (D-033).** No per-worker "Update" button, and
  nothing in the dashboard starts an update.
- **The dashboard may explain, not act.** The "Update this worker" notice
  can say the worker is behind the server and will update on its own, with
  the reasons it may wait (a supervised run, `RO_AUTO_UPDATE=off`, a rolled
  back version). It needs the worker's version and the version the control
  plane offers in the Worker API. That is a Claude Code task (contract);
  the notice itself is a Gemini or Codex task (D-017).
- **Tagging is the owner's step.** Pushing `vX.Y.Z` on a green `main` is
  what builds and offers a release.

**Why:** the notice tells the owner what to do ("update") but the only action
is a tag, which the dashboard cannot take. **Rules out:** an update button;
the control plane pushing a binary to a worker.

## D-056 · 2026-10-29 · The dashboard can ask a worker to check for an update, and to update

Amends D-055 and D-033. Asked for by the owner on 29 Oct: "check for update
so we can control and update … yes full", with a panel in the workspace
sidebar. Design: `docs/superpowers/specs/2026-10-29-worker-control-panel-design.md`.

- **Two owner-only actions:** *Check for update* and *Update now*, relayed
  to the worker as a new additive protocol message. The worker reports its
  update state (up to date, pending, waiting for a run, auto-update off,
  not writable, failed here, and so on) so the panel can show the reason.
- **The trust model is D-033's, unchanged.** The command carries no
  binary, URL or version. The worker updates only to the release the
  control plane offers, verifies the signature, refuses a downgrade or a
  dev build, and waits during a supervised run.
- **Who builds it is the owner's choice;** the spec lists D-017 defaults. The
  owner chose Claude Code for all of W-1 to W-7 on 29 Oct, the dashboard
  panel included, so D-017's split was not followed for this feature.

**Why:** the owner has no access to the machines and could not see why a
worker stayed on an old version. **Rules out:** the dashboard sending a
binary or a version to install; forcing an update during a run; "Update
now" overriding the downgrade or failed-version rules.

## D-057 · 2026-10-30 · W-8 is three worker controls: auto-update on/off, restart worker, end all agents

The owner chose the scope on 30 Oct, out of four options. Design, approved
the same day with all three proposals accepted:
`docs/superpowers/specs/2026-10-30-worker-controls-design.md`.

- **Auto-update on/off** from the panel. The setting lives in the worker's
  own state directory, so there is no new table. The machine's
  `RO_AUTO_UPDATE=off` locks it off.
- **Restart worker:** the worker re-execs its own binary, and agents survive
  in tmux. Refused during a supervised run; at most once a minute.
- **End all agents:** the control plane calls the existing per-session end
  for each live session, the main slot included. There is no protocol change.
- **Not part of W-8:** changing or restarting one agent. Each tab's menu
  already does that (P8).
- **Turning auto-update off stops nothing already downloading** (owner, 30
  Oct, #121 LOW-4, option (a) in #122). The download finishes, the verified
  release goes in and the worker restarts, whether auto-update or Update
  now started it; the panel shows `downloading` next to the switch. Every
  later update waits. Rules out cancelling an in-flight install from the
  switch.
- **Built by Claude Code, UI included (D-037).**

**Why:** the owner has no access to the machines (D-056), and stopping a
fleet tab by tab is slow. **Rules out:** any of these commands carrying a
path, binary, URL or version; restarting a worker that does not answer
(that is the machine's job, e.g. a systemd watchdog).

## D-058 · 2026-10-30 · ro-worker reads today's AI usage itself; CodeBurn stays optional, for plan windows

Amends D-053. The owner approved the design on 30 Oct and answered its three
questions, and two more after N0's findings
(`docs/research/2026-10-30-native-usage-reader-formats.md`). Spec: `docs/superpowers/specs/2026-10-30-native-usage-reader-design.md`.

- **A reader inside `ro-worker`** (`reader = "native"`) reads the agents' own
  files for today's tokens, calls, sessions, cache hit and API-equivalent
  cost: Claude Code's JSONL and Codex's rollouts, and OpenCode through its
  own `opencode stats --json`. It ships in the signed binary, so auto-update
  brings it, and there is nothing to install or consent to.
- **Plan windows:** from CodeBurn when it is on PATH
  (`RO_USAGE_READER=auto`, the default), since they are the account's and it
  reads them live. Without it, Codex's come from its newest rollout's
  `rate_limits`, with the time they are as of (`quota_as_of_unix_ms`), and
  Claude Code's and OpenCode's are unavailable. No credentials are read for
  any of them. (Owner, 30 Oct, after N2 found a rollout's limits can be
  older than the account's.)
- **Cost:** for Claude Code and Codex, from a price table in the binary,
  updated by hand at each release, with a test that every model in the
  fixtures has a price. An unknown model's tokens count but its cost does
  not, and the report says so (`cost_incomplete`). **OpenCode's cost is
  OpenCode's own,** which knows its free models.
- **Unchanged from D-053:** latest only, no table, numbers only leave the
  machine (no paths, project, session or model names).
- **N0 first:** the formats are undocumented, so real samples and their
  field names come before any parser.

**Why:** a worker without Node or the installer's yes never reports usage,
and updating the worker does not fix it. **Rules out:** a SQLite driver in
`ro-worker` and reading OpenCode's database; reading credentials or the
providers' usage endpoints for plan windows; guessing a price, or pricing a
model OpenCode itself prices; parsing terminal output for usage.


## D-059 · 2026-10-31 · A TerminalSession records its role; the Home agent's requests stay in memory

Made in H3 of the Home agent (D-046). The spec held requests and
confirmations in memory and added no table, but the control plane must also
know which session is the Home slot: to leave it out of one agent per
folder, to allow one per worker, to take Home commands only from it, and to
show it as Home after it ends.

- **`terminal_sessions.role`** (migration 00008, `text NOT NULL DEFAULT ''`,
  `CHECK (role IN ('', 'home'))`): `'home'` for the Home slot, `''` for main
  and extra slots, which the tmux name tells apart as before. Set once from
  the announce's `SessionRole`, in the same transaction as
  `EnsureTerminalSession`; an announce for a live row with another role is
  refused (`REFUSAL_INVALID`). A role of home is accepted only under the tmux
  name `ro-home`, and only on a connection where both sides listed
  `home_agent`: elsewhere the gateway clears it. No index.
- **The Home agent's requests stay in memory,** like the owner's: an end
  waits 5 minutes for the owner; what became of each request is kept an
  hour (at most 64 per worker) for `request_status`. A control plane
  restart forgets them, and `request_status` says it has no record.
- **The worker's request id is the request's id.** An open's `treq_` from
  the `HomeCommand` goes into `SessionStart`, so the session's
  `start_request_id` names the Home agent's request.

**Why:** the slot cannot be told from the tmux name alone (an older worker
may have named an extra slot `ro-home`), and a role held only in memory
would be lost for ended sessions at each control plane restart. A column
fixed at creation is the smallest durable answer, as D-051's was.
**Rules out:** a table for Home requests or confirmations; recognising the
Home slot by tmux name; a ledger scan to find it.

## D-060 · 2026-11-02 · Removing a worker is a soft delete, for offline workers only

The owner asked for a way to delete a worker that is no longer connected,
and answered the spec's three questions
(`docs/superpowers/specs/2026-11-02-remove-worker-design.md`, §8): soft
delete, refuse for now when a run has not ended, offline only.

- **`workers.removed_at`** (migration 00009, nullable). `DELETE
  /api/v1/workers/{id}` sets it, revokes the worker's credentials and
  records `worker.removed`, in one transaction under the worker's row lock.
- **Offline only:** `409 worker_online` while the worker counts as online on
  the dashboard (an open session that heartbeated within the timeout). A
  stale open session is ended first, as expiry would end it.
- **Unended executions:** `409 executions_unended`. Revisit in A8, when
  runs exist, whether removing should end them instead.
- **Hidden, not deleted:** owner-scoped reads (`ListWorkers` and
  `GetWorker` with an account) skip a removed worker, so every
  worker-scoped route answers 404. Unscoped internal reads still see it.
  Its sessions, terminal sessions, runs and events are kept.
- **A re-join restores it.** `Join` clears `removed_at` in the transaction
  that claims the worker, and `worker.joined` carries `was_removed`. A hello
  from a removed worker (possible only in a race with the removal) is
  refused with `worker.ErrRemoved`, as unauthorised.

**Why:** a hard delete would erase the audit trail and need every foreign
key to `workers` to cascade. Removing an online worker would leave its tmux
sessions running on a machine nobody can see.
**Rules out:** hard-deleting worker rows; removing a connected worker;
purging removed workers (out of scope until a retention policy is asked
for).


## D-061 · 2026-11-02 · Production services run as their own users; the owner moves them

CB6 (spec `docs/superpowers/specs/2026-10-25-credential-boundary-design.md`
§6, F-01, under D-049).

- **Three system users,** `ro-control-plane`, `ro-web` and `ro-backup`:
  no login, no home, in none of `sudo`, `docker`, `adm` or `lxd`
  (`install.sh` checks). Each unit adds a systemd sandbox (`ProtectSystem=strict`,
  `ProtectHome`, no capabilities); only `ro-backup` may write, and only to
  `/var/backups/remote-orchestrator`.
- **The dashboard runs on the deploy's own `node`** (`/opt/remote-orchestrator/node`),
  copied from nvm at each build, and starts `next` directly, without pnpm.
- **Backups dump over TCP as `ro_backup`,** a role that may read `ro_prod`
  and nothing else (default privileges cover tables later migrations add;
  its sessions are read only), with `pg_dump` 17 from PostgreSQL's apt
  repository. No docker, which is root.
- **The cluster superuser's password is rotated** once, to a random one kept
  root-only in `/etc/remote-orchestrator/postgres-superuser.env`: the old
  one came from a `.env` every user on the host can read. `install.sh` uses
  `docker exec` (a socket trusted inside the container) and needs none.
- **Environment files are root-only** (`0600`, directory `0750 root:root`);
  systemd reads them for the services.
- **The owner runs the move:** `install.sh users`, once. `update` (and so
  every automatic deploy) installs the new units only after that stage has
  written `/etc/remote-orchestrator/service-users`; before, the installed
  units stay. If a service does not come up, the stage puts the old units
  and settings back; `install.sh users-undo` does the same later.
- **A worker on the VPS** comes from the worker's root installer
  (`install.sh worker CODE`): `ro-agent` with `ro-run`. The system
  `ro-worker.service` that ran as `ubuntu` is gone; a stopped copy is removed.
- **Builds stay as `ubuntu`:** the repository is private and the checkout
  uses its GitHub sign-in. Nothing that runs afterwards is `ubuntu`.

**Why:** F-01: every service was `ubuntu`, who is in `sudo`, `docker` and
`adm`, so a bug in any of them owned the host. Switching users on a live
host is the owner's call, so a merge alone does not do it.
**Rules out:** services in `sudo`/`docker`/`adm`; backups through
`docker exec`; a deploy that switches users by itself. Not done here: a
build user apart from `ubuntu`.

## D-062 · 2026-11-02 · Workers keep supervised runs off until they are turned on

Plan task A4 wires the executor to the worker's connection: it is built
at start, the run user's self-check runs, and the hello can list
`managed_runs` and `isolation_run_user`. Until approvals (A7) and the
real-prompt run (A0, the provider sign-in copied per run) exist, a real
agent's run would deny every tool call and find no sign-in.

- **`RO_MANAGED_RUNS=on` turns supervised runs on** for a worker; the
  default is off. Off, the worker builds no executor, runs no probe
  (`systemd-run`, `sudo -n -u ro-run`) and lists neither feature, exactly
  as today.
- **On, an executor that cannot be built is logged and left off;** the
  worker still serves its terminals. A failed run-user self-check leaves
  the executor without the run user (host isolation, mock agent only).
- The default flips to on, by a new decision, when A0 and A7 are done.

**Why:** building the executor has side effects at every start (recovery
of old records, systemd and sudo probes) on every worker, for a feature
no control plane can use yet (A8 is not on `main`).
**Rules out:** advertising `managed_runs` from every worker before runs can
succeed; a control-plane switch for it (the worker decides what it offers).

## D-063 · 2026-11-02 · A dispatch the worker may not report on gets no answer

From the challenge of #154 (A4b, M3 and M2). Some dispatches reach a
worker that holds a record for the execution but may not say how it went:

- an execution whose recovery after a restart could not verify the end
  (a silent end, failure model F4);
- a record whose host `machine_id` is another machine's (a copied state
  directory, F12);
- an execution the control plane answered `unknown` and the worker
  forgot, or is forgetting.

**The worker sends nothing for such a dispatch:** neither
`ExecutionAccepted` nor `ExecutionRefused`. The control plane keeps the
execution `dispatched`, re-sends it on each hello, and judges it `lost`
after its deadline plus grace, as F3 and F4 describe.
`ExecutionRefused` stays for dispatches where nothing was started on this
worker: invalid, unknown agent, no such repository, isolation unavailable,
shutting down, no room for state.

**Why:** a refusal means "nothing was started", and the control plane may
then start another attempt. Here an agent may still be alive (an
unverified stop), and its branch `ro/<id>` exists.
**Rules out:** refusing these with a reason; reusing an execution id the
control plane once answered `unknown` for.

## D-064 · 2026-11-02 · Which ends a restarted worker may report

From the third challenge of #154 (A4b), which found the code, the proto
and failure model F12 giving three different rules. One rule now:

- **A record from another machine** (its `machine_id` is not this one's)
  gets no answer and reports nothing, **whatever its state**, ended
  included (D-063). It is not listed in `HeldExecutions`.
- **On the same machine,** a restarted instance reports one of two ends,
  flagged `recovery`:
  - an end it determined and verified itself: it stopped the scope,
    found `Result=timeout`, or saw a new boot;
  - the end the accepting instance (or an earlier restarted one) had
    recorded before it stopped, relayed unchanged, with that end's own
    termination, unverified included.
  Anything else, such as an end it cannot verify itself, is silent.
- Identical repeats of that one end (per connection, take-up or restart)
  are allowed; the control plane ignores them.

**Why:** a recorded end is the accepting process's own report; relaying
it is more truthful than letting the run become `lost`, and the control
plane reads its termination. A copied state directory on another machine
knows nothing about what still runs where the record was made.
**Amends:** D-063 (ended records from another machine included) and
failure model F12 (the relayed end).

## D-065 · 2026-11-02 · Two more tasks go to Kimi K3 Pro; macOS Home skipped

At the owner's word, Kimi K3 Pro takes on two tasks alongside its challenge
of #155:

- **R4**, the "Remove this worker" button on the dashboard. Backend already
  merged (#151); spec §7 of
  `docs/superpowers/specs/2026-11-02-remove-worker-design.md` is complete.
  Brief: `docs/context/handoff/2026-11-02-kimi-r4-remove-worker.md`.
- **The `test_terminal_ui.py` fix** (times out waiting for
  `terminal-copy-button`, on `main` since 1 Nov). Brief:
  `docs/context/handoff/2026-11-02-kimi-terminal-copy-test.md`.

**Why:** neither depends on #155 nor touches the files it changes, so they
cannot conflict with the A8 review; R4 needs nothing but the merged
contract, and fixing the browser test makes the suites trustworthy before
the Run UI is built on them.

**Deliberately not given to Kimi:** the Home agent on macOS (its tools are
Linux-only today) — verifying it needs a Mac, which Kimi may not have; the
owner said skip it if so. **Also still Claude Code's** (while #155 is under
review): A9, the runs API, which builds directly on #155's service, and A7
(approvals), which touches the same code — giving them out now would invite
conflicts.

**Changes against D-017:** only these two tasks. D-017 stands generally:
Gemini or Codex still own dashboard UI; future UI tasks default to them.

## D-066 · 2026-11-03 · The runs API's shape (A9)

The choices #156 made where plan A9 left them open, recorded from its
challenge (L5):

- **A run's timeline is paged in ledger order,** with the cursor being the
  last event's id. Each event carries its worker `seq`, or null for the
  control plane's own events (cancel requested, decision requested, ended).
  A gap shows as `kind: gap` with its range, and an event of a kind this
  control plane does not know as `kind: unknown` with its raw type.
  `next_cursor` comes back on the last page too, so a live reader keeps
  polling. Every write to an execution's timeline happens under that
  execution's row lock, so ledger order is commit order per execution and
  a live reader misses nothing (fixed in #156 from its challenge).
- **The run list** pages by run id within the account's list, filtered by
  `state` and `worker_id`, with `limit` 50 by default and 200 at most.
- **Status codes:** 400 for a malformed body or query (`bad_request`,
  `invalid_cursor`), 422 for a request that is well formed but invalid
  (`invalid_run`, `invalid_decision`), 404 for anything unknown or another
  account's (D-038), 409 for the worker's state (`worker_offline`,
  `not_supported`, `isolation_unavailable`) or a decision too late
  (`not_pending`).
- **Decisions are `allow_once` and `deny`:** v1 answers "this once" only.
  The route answers 202 with whether the decision was delivered.
- **Cancel answers 202 with the run, every time:** the intent is recorded
  once, and the cancel is sent to the worker again on each call. The
  worker ignores repeats.
- **No idempotency key on create** for now: a retried POST makes a second
  run, and the docs say so. Revisit when the dashboard's New run form (B2)
  shows a need.

**Why:** consistent with the terminal and worker routes, and nothing in
the timeline can be missed by a reader who keeps polling.
**Rules out:** paging a timeline by worker seq alone (the control plane's
own events have none); answering another account's ids with anything but
404.

## D-067 · 2026-11-03 · Approvals for supervised runs (A7)

From #157 (A7):

- **The worker decides with the policy first:** allow or deny is answered
  at once (decided by "policy"); "ask" becomes a request with an `appr_`
  id, sent to the control plane and re-sent after each reconnect.
- **Expiry is 30 minutes by default, on the worker's clock,** and denies at
  expiry; a lost connection never answers anything.
- **The first click per request counts.** A person's decision applies only
  while the request is pending; a later different click is recorded once
  as `APPROVAL_OUTCOME_TOO_LATE` (additive) and leaves the request as it
  was. On the API, a second click that differs from the first stored one
  answers `409 already_decided` (an identical repeat stays 202), and the
  control plane only ever sends the first stored intent, even after a
  full queue (from #157's challenge).
- **The person's window is timed on the control plane's clock:** a
  request's `expires_at` is the control plane's receive time plus the
  worker's `expires_after`, so a skewed worker clock cannot shorten it;
  the worker still denies at its own expiry.
- **The control plane closes requests nobody can answer any more,** as
  `cancelled`: the execution recorded lost, ended by a recovery end, or
  ended with its whole timeline stored.
- **Agents' project settings stay out of supervised runs.** claude-code's
  session gets `settingSources: ["user"]` and no bypass mode. codex-acp has
  no such option, so a base ref holding `.codex/` is refused
  (`REASON_AGENT_SETTINGS`) until A0 shows another way. OpenCode has no ACP
  adapter and cannot run supervised.

**Why:** an approval must never be granted by a blip, a stale click or a
repository's own agent settings; a request nobody can answer must not stay
pending in the owner's inbox.
**Rules out:** "allow always" answers; denying on disconnect; letting a
repository's agent settings widen what the agent may do unasked.

## D-068 · 2026-11-03 · Run diffs (A10)

From #158 (A10) and its challenge, as revised in #159.

**What the diff is.** The diff of a run is the canonical `git diff` of its branch `ro/<id>` against its base commit: only what the agent committed.
- The worker never commits for the agent and never runs git in the agent's workspace (S8).
- The agent's prompt ends with: "When you finish, commit your work to the current branch; uncommitted changes are not kept."

**How git runs.** It is computed in the worker's own repository:
- an environment built from an allowlist (PATH, HOME, TMPDIR and fixed values);
- no system or global config, `-c` overrides for hooks, fsmonitor, pager, external diff and every output-shaping key, and every output option on the command line, including `--full-index`;
- the empty tree as the attribute source, and no replace refs;
- the diff runs in an empty, worker-owned bare repository whose only link to the source is `objects/info/alternates`; base and head are resolved once in the source with hardened `rev-parse` and passed as object ids, so the source's config, `info/attributes`, replace refs and hooks are never read;
- files over 1 MiB show as binary; on Linux each diff git runs under a 1 GiB address-space limit set before exec, and at most two diff git processes run per worker, review requests and end-of-run summaries alike (a summary waits at most 2 minutes for a slot, then records the head without a sha256);
- with the same git, the same commits give the same bytes. A git upgrade can change them and show `diff_changed`.

**End report.** It records the summary: base, head, files, lines, bytes, sha256. If the fetch back failed it records the base alone; if the summary failed it records the head without a sha256. Both show as `unrecorded`, never as a match.

**Transport.** On request, the control plane asks over the connection, gated on `run_diffs` riding on `managed_runs`.
- The worker sends at most 20 MiB, cut without breaking a hunk, in 48 KiB parts on a bulk queue below terminal output.
- A `DiffRequest` with `cancel` stops a diff.

**Control plane and API.** The control plane joins the parts in memory and never stores them. Each diff holds a per-worker slot (two), a per-account slot (two) and a share of a 64 MiB global budget sized from its recorded bytes plus slack (grown as parts arrive, up to the cap) until its response is written, under a write deadline; over that it answers `503 busy`. It answers `GET /api/v1/runs/{id}/diff` as a `text/x-diff` attachment under `Content-Security-Policy: sandbox`, with `X-RO-Diff-*` headers. A diff whose sha256 or head differs from the recorded one is `409 diff_changed` unless `allow_changed=true`.

**Rules out:** storing diffs on the control plane; running git in an agent-controlled clone, to commit or to look; committing on the agent's behalf; a JSON-wrapped diff; and showing a changed diff as the run's.

## D-068.1 · 2026-11-03 · The diff budget's share, the minimum read rate, omitted files (A10 follow-up, #161)

From the two MEDIUMs the third challenge of #159 left open, which #159 merged without.

**The budget is fair across accounts.** The global budget is 96 MiB (was 64 MiB). Each account holds at most `AccountShare`, a third of it (32 MiB), whatever anyone asked; beyond its share an account may hold more only while no other account holds any of the budget — a lone account can still use it all, and a second account is always admitted. Reservation growth checks the share like admission does. A refused diff says its account's share is held.
**The budget has a minimum read rate.** Once a diff's parts flow, a stream with no part for `IdleRead` (15 s) ends with the timeout error, its slot and bytes go back, and the worker is asked to stop. Before the first part the whole timeout still bounds the wait: the worker may legitimately be computing.
**A run that adds or deletes one huge file stays reviewable.** Files over a new `git.OmitThreshold` (64 MiB), added or deleted, are listed beside the summary — path, blob size (at the base for a deletion, at the head for an addition), direction, at most 16 entries — and the patch's bytes do not change, so a recorded sha256 keeps meaning what it meant. The list rides additive protocol field `DiffSummary.omitted = 9` (`OmittedFile`) through the end report, the `diff_summary` jsonb column, `Execution.diff.omitted` and the OpenAPI; sizes come from one hardened `cat-file --batch-check` in the diff's scratch repository, inside the diff slot.
**Rules out:** one account starving another's diffs (the third challenge's finding); a stalled stream holding the budget to the whole timeout; a review of a huge-file run that cannot say what the run holds; changing the canonical diff's bytes to carry the list.

## D-068.2 · 2026-11-04 · The idle window, the reservation and the omitted list (A10 follow-up, #164)

#161 merged without its challenge (the challenger hit a usage limit); these come from its audit subagents' reports and a CI failure, each checked against the code.

**`IdleRead` runs from the latest part.** Before, the timer ran from the request and the first part did not reset it, so a stream could be cut off just after its first part.
**What a call allocates is within what it reserved.** The buffer grows to the reservation and no further; when doubling the reservation does not fit, the call takes just what it needs.
**A lone account leaves one share free.** This replaces D-068.1's "a lone account can still use it all": past its share an account may hold at most `Budget - AccountShare`, so a second account's share always fits, with no queue to manage. It holds while `AccountShare` is at most half the budget.
**The omitted list reads `git diff --raw -z`, not the patch's headers.** This replaces D-068.1's "one `cat-file`": the rename settings match the patch's, sizes come in batches of 1024, and the list stops at the first 16 files strictly over the threshold. The listing runs only when the patch has a `Binary files` marker. The patch's bytes do not change.
**Rules out:** parsing paths out of patch headers; padding that hides a huge file; a budget that does not bound the bytes allocated.

## D-068.3 · 2026-11-04 · A huge file no longer costs a run its diff (A10 follow-up, #166)

The challenge of #164 proved one 1.2 GiB file, or a swap of two 600 MiB files, left a run with no diff and no list.

**The listing runs before the patch and reads no blob:** `git diff --raw --no-renames` and `cat-file --batch-check`, with its own 20 s deadline. This replaces D-068.2's listing with the patch's rename settings, so a renamed huge file is listed as one deleted and one added.
**A blob too large for git is left out of the patch** with a literal exclude pathspec, and named in the list: over three tenths of `memoryLimit` (307 MiB), for an added, deleted, modified or type-changed file. This replaces D-068.1's "the patch's bytes do not change" for those files. It is safe now because nothing is recorded while `RO_MANAGED_RUNS` is off (D-062); **after supervised runs are on, changing this threshold changes recorded sha256s.** Two fifths was tried at the real limit and ran out, because mapped pack windows count against it.
**The summary says when its list may not be whole:** `omitted_incomplete` (past 16, a cut listing, a failed lookup). `OmittedFile.modified` marks a rewrite left out of the patch.
**A share is promised to a second account only.** Three accounts can fill the budget and refuse a fourth, at the defaults. The budget bounds live bytes, not the heap.
**Rules out:** an agent making its branch unviewable with one large commit; a list that is silently cut.
**Left open:** `IdleRead` also measures the worker's queue, so a terminal flood can end a healthy diff at 15 s.

## D-068.4 · 2026-11-04 · A diff fails closed: nothing is left out of a patch (A10 follow-up, #166; replaces D-068.3's exclusion)

The owner's choice, 4 Nov, on the challenge of #166. That challenge proved that leaving a huge file out of the patch with an exclude pathspec can hide what lies beside it: a file `src` replacing `src/` removed the whole folder with `omitted_incomplete` false, and a huge file replaced by a symlink hid the symlink. No threshold makes git's memory safe either: a rename pair of deltas costs three blobs, and rename detection alone can run out with no file near any threshold.

**The patch is always git's own bytes for the two commits.** Nothing filters it, so the same commits give the same bytes whatever the load, and no threshold reaches a recorded sha256.
**A branch too large for its git has no diff.** `git.Diff` returns an error, no sha256 is claimed, and `GET /runs/{id}/diff` answers 502 `worker_error`.
**The list outlives the patch.** It runs first and reads no blob, so the end report and the 502 (`RunDiffProblem`, additive) still name the files over 64 MiB. It is information: a cut listing says so and changes nothing else. It now covers every changed file with a blob over the threshold, symlink entries included, with `OmittedFile.modified` for a path on both sides (M or T); a change of mode alone reads no blob and is not listed.
**The run UI must treat a run without a diff as not reviewed.** No gate exists today: approvals (A7) are for tool calls, and the completion review (roadmap §8 step 9) is not built. That review must offer no way to accept a run without a diff.
**Rules out:** any filtered patch; a list that is silently wrong.
**A recorded head still counts.** A run that recorded a head and no sha256 is `changed` if the branch has moved, and answers 409 `diff_changed` like any other; `unrecorded` now means the head is unchanged or none was recorded. A summary from before the listing ran says its list may be incomplete. (Both from the second challenge.)
**Accepts:** an agent can make its own run unreviewable with one large commit. It gains nothing by it: the run shows no diff and says why. Also: a legitimate run holding a huge file cannot be reviewed through the dashboard, only with git on the worker.
**Rules back in, later, only with real runs hitting this:** synthesized trees, with their own decision. Those would change recorded sha256s for runs that hit the threshold.
**Left open:** `IdleRead` also measures the worker's queue (D-068.3).

## D-069 · 2026-11-03 · A context slot: the owner can give an agent a file from the workspace (amends D-047)

Asked for by the owner on 3 Nov: a place to upload a PDF or any other file so an
agent in a terminal can use it. They took the recommended choices. Spec
`docs/superpowers/specs/2026-11-03-context-slot-design.md`, tasks C1–C8.

- **A slot is a folder on the worker:** `<project>/.ro-context/`, `0700`, with its
  own `.gitignore` holding `*`. No table and no entity. Any agent in that folder
  can read it, and the files stay after the agent ends.
- **Files are relayed and never stored** by the control plane, whose logs and
  ledger never hold a name. The ledger records `bytes` and `sha256` only.
- **The browser writes only there.** D-047's "no writing from the browser" stands
  for everywhere else. The worker builds the path and cleans the name, never
  overwrites a file, and refuses a symlinked slot or a folder under `RO_RUNS_DIR`.
- **Insert puts the path in the terminal on an explicit click, never with Enter.**
  This amends the file browser spec's "nothing types into an agent", for that
  click only. It takes the same path as a paste.
- **Caps, first guesses to revisit:** 50 MiB a file, 200 MiB and 100 files a slot,
  1 GiB of disk left free, one upload at a time per worker. At most 4 chunks of
  32 KiB are unacknowledged, so an upload cannot crowd out terminal input.

**Why:** the owner runs agents on machines other than the one in front of them,
and `scp` plus a typed path is the only way to hand one a file. A folder in the
project needs no storage on the control plane, works with every agent, and lets
agents read the file without asking permission to leave their folder.

By `docs/product.md`'s rule this kills none of the four fears, so it is a plugin
built at the owner's word. That is why it stays one folder with no processing.

**Rules out (v1):** one inbox per worker; a library on the control plane; reading
or processing contents (OCR, extraction, embeddings, the context engine); telling
agents about the slot automatically; supervised runs seeing it (`ro-run` must
never be pointed at the source folder, D-049); resuming an upload; folders and
archives.

## D-070 · 2026-11-05 · Better Stack watches production from outside; only an allowlist leaves the VPS (amends D-048)

Asked for by the owner on 5 Nov: a free tool for "load, users and traffic",
using as much of it as possible. They chose Better Stack alone over Sentry plus
Better Stack, and over a self-hosted Prometheus and Grafana. Setup in
`infra/monitoring/betterstack/README.md`.

- **Outside the box:** uptime monitors (the site, `/downloads/LATEST`) and
  heartbeats (the control plane with its database, the dashboard, `ro-ci`,
  `ro-release`, the nightly backup). A failure is pushed at once with a reason
  the machine wrote; a dead machine is noticed by the missed beat. This is what
  D-048's tools on the VPS could not do.
- **Error reports** from the control plane through the Sentry SDK
  (`sentry-go`), to any Sentry-protocol DSN in `RO_ERROR_DSN`: panics in HTTP
  handlers (answered 500, reported once with the stack and the route pattern)
  and every `Error` log record. At most 30 a minute. Off when the variable is
  empty.
- **Traffic, the app log and host metrics** through Vector: nginx's own
  `ro_traffic` log, the control plane's journal, and `host_metrics` by
  Prometheus remote write.
- **Only an allowlist leaves the machine.** Error reports: the message, the
  `error` text, ids, `code`, `status`, the route pattern; no request, user,
  breadcrumbs, source lines or other attributes; secrets masked as the log
  redactor masks them (`observability.ReportedAttr`). Traffic: `$uri` (never a
  query string, which carries names), each non-route path segment as `{id}`, a
  /24 or /48 instead of the address, no cookie, referer or header. The app log:
  the same fields as reports. A test keeps the two lists equal.
- **Users are counted from traffic,** as events Vector derives (login, sign-up,
  worker connected, terminal opened, run created) and distinct networks a day.
  Nothing new is recorded by the control plane.
- **Monitoring stays outside the product:** nothing waits on Better Stack, and
  `observability.Setup` never fails a start. D-048's Uptime Kuma, Netdata and
  CodeBurn stay as the local view.

**Why:** nothing told the owner when production broke (Kuma had no alert
channel), and there was no view of errors, traffic or use. Better Stack's free
plan covers all of it in one place, takes the Sentry SDK as it is, and is the one
tool that can see the VPS stop.

**Rules out:** session replay (it would record the terminal); sending request
data, file names, folder paths, prompts or terminal bytes to any third party;
reports from workers (other people's machines); the default nginx access log
leaving the machine (it holds query strings); a self-hosted Prometheus, Loki and
Grafana on this VPS (D-048's reason stands).

**Left for later:** the dashboard's own errors (`@sentry/nextjs`, UI side under
D-017), exact product counts as a localhost `/metrics`, Postgres metrics.

## D-071 · 2026-11-05 · Metrics for everything the service does, labelled by nothing personal (extends D-070)

Asked for by the owner on 5 Nov ("integrate Better Stack deeply, all possible
metrics"), with three choices made: this builds on #169; Claude Code adds the
dashboard's error reporting this once (configuration only, no page or
component changed, an exception to D-017); and `install.sh` creates the
Postgres monitoring role. Alerts go to email.

- **The control plane serves Prometheus `/metrics`** on `RO_METRICS_ADDR`, which
  must be a loopback address (refused otherwise; empty serves none). Vector
  scrapes it every 30 s. It has:
  - **HTTP:** requests by route pattern, method and status; timings by route
    (WebSocket upgrades counted, not timed); requests in flight.
  - **Workers:** connected now; connections, reconnects, instance refusals, and
    messages dropped on a full queue.
  - **Product counts**, read at scrape time with a 3 s limit: accounts; accounts
    active in 1, 7 and 30 days (by login sessions seen); live login sessions;
    workers by OS and release; open worker sessions; open terminals by agent
    type; runs by state; unended executions; pending approvals; approvals
    decided in 24 h by outcome. `ro_db_counts_up` says whether they were read.
  - **The pool, the Go runtime and the process,** and `ro_build_info{version}`.
- **Labels are bounded and impersonal:** route pattern, method, status, agent
  type, state, outcome, OS, release. Never an account, a worker, an email, a path
  or a name. A grouped count stops at 20 series and sums the rest as "other".
- **Postgres** through Vector's `postgresql_metrics` as `ro_monitor`: `pg_monitor`
  and `CONNECT` on `ro_prod`, read-only, three connections at most, no table
  grants. Its password is made once and kept root-only.
- **The dashboard reports errors** with `@sentry/nextjs` (server: `RO_WEB_ERROR_DSN`
  at start; browser: built in from the same value by `infra/deploy/install.sh`,
  a public-by-design DSN). Only the error's type, message and stack leave, with
  secrets masked and query strings cut; no request, user, breadcrumbs, tracing,
  replay, source lines or variables. `@sentry/cli`'s postinstall stays denied:
  no source maps are uploaded.

**Why:** the owner wants the whole service visible: who uses it, how much, how
fast, and what breaks. Counting from the database's own state is exact where
D-070's traffic events are estimates, and a scrape-time read adds no table and
no write.

**Rules out:** per-account or per-worker series; a public `/metrics`; metrics
from workers; tracing, Web Vitals and replay in the browser; uploading source
maps.

## D-072 · 2026-11-06 · The dashboard's rewrite carries a 51 MiB body (C4, D-069)

Found by C4: Next.js copies every request body its `/api/v1` rewrite proxies and
passes on only the first 10 MB, so the context slot's 50 MiB upload reached the
control plane short and timed out. `apps/web/next.config.ts` sets
`experimental.proxyClientMaxBodySize: "51mb"`, the same as nginx's limit on that
route.

- **Production is unchanged in practice:** its nginx sends `/api/` straight to the
  control plane (`infra/deploy/nginx/ro.conf`), so Next never sees an upload.
- **An install without that nginx site** holds up to 51 MiB per request in the
  dashboard's memory: Next reads the whole body as fast as the client sends it,
  whatever the control plane's pace (C4's challenge: 51 MiB in 0.1 s against a
  52 s upstream; four uploads added about 130 MB). This applies to every
  `/api/v1` route through the rewrite, signed in or not, until the control plane
  answers; the control plane takes one upload per worker and eight in all.
- **Next logs the target URL** on a proxy error ("Failed to proxy …") and past
  its body limit, and the upload's URL holds the folder and the file name. That
  is Next's own logging and cannot be turned off here; it is one more reason
  production keeps `/api/` off the rewrite. nginx's access log for the route
  leaves the query out (`ro_no_query`).
- **A refusal through the rewrite may arrive as a connection reset** (6 of 32 in
  C4's runs), not the control plane's answer. The browser (C6) checks size, slot
  total and sensitive names first, and treats a network error as "refused or cut
  off": it refreshes the worker and the list before saying which.

**Why:** without it, every upload over 10 MB fails after 30 s on dev and LAN
installs, with an error that names the worker, not the proxy.

**Rules out:** a second upload route that bypasses Next; streaming through a
custom Next route handler; lowering the file cap to 10 MB.

## D-073 · 2026-11-06 · Insert never takes the focus by itself (amends the context slot spec §4.6)

The spec said that after an upload "Insert has focus, so the common case is two
keys". C6's challenge (#175) found, in each of five rounds, a way for that focus
move to turn the owner's next key into an Insert: a path typed into the middle
of their prompt, often followed by their own Enter sending it. Narrowing the rule
each round (only when nothing held the focus; only from the section; only from
+; only from the + that chose the file) moved the hole, not closed it: the
drawer focuses + by itself, Tab returns to +, a second pick, a cancelled picker.

- **Nothing moves the focus to Insert.** A stored file's row is marked for 6 s;
  Insert is a click, or Tab to it and press it. A mouse press never focuses
  Insert either, so a double click or a press dragged off leaves the focus
  where it was (round 6).
- Kept: the sensitive question moves the focus to Don't add (the safe answer)
  for each file, and dialogs give the focus back where it was.

**Why:** typing into an agent is the one thing the browser must never do
unasked (D-069: Insert puts the path in the terminal on an explicit click, and
never presses Enter after it). A saved
key is worth less than a prompt sent with a path in it.

**Rules out:** any automatic focus move onto Insert or the strip's Insert.

## D-074 · 2026-11-07 · Zustand owns only the workspace's shared agent-tab state for now

At the owner's request, the dashboard adopts Zustand for shared client state,
beginning with the agent tabs in `apps/web`. The full inventory and migration
boundaries are in `docs/superpowers/plans/2026-11-07-zustand-state-management.md`.

- A typed factory and client provider create one agent-tab store per mounted
  worker workspace, never a module singleton. Worker navigation replaces the
  scope, and cleanup resets its memory on worker change, logout and unmount.
  The first server and client snapshots are identical; existing browser values
  load after hydration.
- `agentTabsReducer` stays the transition authority. Selection, tracked
  requests and kept tabs remain memory-only. Only the already-persisted
  dismissed-request and Home-attribution IDs use their existing per-worker
  localStorage keys and failure behavior. Reset leaves those preferences
  intact. Neither Zustand persist middleware nor devtools is enabled.
- Worker/session/account snapshots stay under server/resource ownership;
  route state stays in the URL; component interaction state stays in React.
  Rail/Explorer preferences keep their existing persisted-toggle hook.
- Terminal connections and bytes, xterm objects, file contents, upload queues,
  local files and abort controllers do not enter this store. Fleet/shell worker
  polling deduplication is a separate resource-hook proposal, not a reason to
  turn Zustand into a server cache.

**Why:** agent tabs already have one owner, several consumers, tested pure
transitions and two deliberately persisted lists. A narrow vertical slice
gains the requested shared-store foundation without changing product behavior
or risking live upload/terminal resources.

**Rules out:** Redux, a request-shared store, rewriting every `useState` or
`useReducer`, new persistence, a server-state dependency without a separate
justification, and migrating terminal/upload/live-resource handles for
consistency.

## D-075 · 2026-11-06 · A plain shell terminal, always available, with an off switch per machine

**Decision:**
- **`shell` is a terminal type like `claude-code` and `codex`.** It is a
  `TerminalSession` whose `agent_type` is `shell`; the worker runs the login
  shell (`$SHELL -l`, else bash, else sh) of the user it runs as, in a folder
  chosen as for any agent. It uses the same tmux, PTY and WebSocket path and
  nothing new on the wire or in the data model.
- **The owner chooses in the dashboard, per terminal:** an agent, or a plain
  shell. Every worker reports `shell` in `capabilities.agents` unless it is
  started with `RO_SHELL=off`, which also makes it refuse a start, not adopt a
  surviving shell tmux session, and fail `RO_AGENT=shell`. The switch is only
  on the machine, for a machine where the dashboard should not give a shell
  (a shared one, say). It is not a gate on the owner's own machines.
- **Privilege is the machine's.** There is no root shell and no sudo helper.
  `sudo` runs in the terminal and asks its own password there, or does not
  ask where sudoers says so. Nothing stores, forwards or caches the password.
  The dashboard never launches anything as root.
- **Never a Home agent, never a supervised run.** `shell` implements neither
  `HomeLauncher` nor `ACPAdapter`, so both refuse it. Supervised runs'
  isolation (`ro-run`, D-049) is unaffected: a shell is the worker's user,
  and is not started in a run's clone.
- **Audit stays as D-047/the hard rules say:** terminal input bytes are not
  persisted, only their count. For a shell this means no record of what was
  typed. That is accepted for a single-owner tool. A command log, if wanted,
  is a separate decision.

**Why:** installing a tool, checking a path or fixing a machine meant leaving
the dashboard for ssh, even though the worker already runs a PTY there. An
agent such as Claude Code can already run commands on the machine, so a shell
the owner drives directly adds control, not a new kind of reach. (Considered
and dropped: an off-by-default `RO_SHELL=on` opt-in.)

**Rules out (for now):** a root shell started by the control plane; stored
sudo passwords or a "run this as root" button; recording shell input; a shell
inside a run's worktree.

## D-076 · 2026-11-05 · Markdown files render, and files open in a pane beside the terminal (amends D-047)

**Decision:**
- **A `.md` file previews rendered**, with a Rendered / Source switch. Rendering
  is `react-markdown` with GitHub tables and task lists. Raw HTML is dropped,
  images are not loaded (a placeholder says so), and only `http(s):` and
  `mailto:` links go out, in a new tab with `noopener`. Nothing the file holds
  runs or is fetched.
- **Links between files stay inside the pane.** A relative link resolves
  against the file's folder, a leading `/` against the folder the Explorer
  shows. A path above that folder, or any other scheme, is not followed.
  Following a link pins the file you left, so it stays as a tab to go back to.
- **Files open in a split pane beside the terminal** at 1024 px and up, as tabs
  (an editor's preview tab: one click replaces the unpinned tab, pinning keeps
  it; at most 12). The width is draggable or set with the arrow keys, kept
  between 25% and 75%, and remembered in `localStorage`. Below 1024 px the
  active file covers the terminal as before and Esc closes it. Beside the
  terminal Esc is the agent's, so it does not close the pane.
- **The open file is in the page address** as `#file=<absolute path>`, so the
  page can be reloaded or shared with the file open. It is a fragment, never a
  query, so the path is not sent to the server or written to its logs. This
  is the fragment only: nothing new is stored by the control plane.
- **Browser only.** No API, protocol or data change; it reads through the same
  `readFile` route, with the same sensitive-name confirmation.

**Why:** reading a plan or README next to the agent that is working from it was
not possible: the overlay hid the terminal. Following a link was copy, close,
find, open.

**Rules out (for now):** a back/forward history for file navigation (tabs and
the address cover going back); rendering images from the worker; editing; HTML in
Markdown; opening a file outside the Explorer's folder by link.

**Process note:** UI is Gemini/Codex's side under D-017. The owner asked Claude
to build this one directly; that is not a change to the split.

## D-077 · 2026-11-08 · A supervised run's sign-in: a cut-down copy, never a refresh token (design §8, A0)

Evidence: `docs/research/2026-11-08-a0-real-prompt.md` (plan task A0, six
real-prompt runs through claude-agent-acp 0.90.0 and codex-acp 2.2.2).

**Decision:**
- **Where a run's sign-in comes from, per agent, first found wins:**
  - **Claude Code:** (1) the worker's environment already has
    `ANTHROPIC_API_KEY` or `CLAUDE_CODE_OAUTH_TOKEN` (passed through as
    before, D-045, D-049): nothing is copied. (2) A long-lived token from
    `claude setup-token`, stored once on the worker with
    `ro-worker sign-in claude-code` (reads it from stdin; `--remove` deletes
    it) in the worker's state directory, mode 0600. It is given to the run as
    `CLAUDE_CODE_OAUTH_TOKEN`, and no file is written. (3) The owner's own
    sign-in, cut down: a `.credentials.json` holding only `claudeAiOauth`
    without `refreshToken` and `refreshTokenExpiresAt`. Never `mcpOAuth`.
  - **Codex:** (1) `OPENAI_API_KEY` or `CODEX_API_KEY` in the worker's
    environment: nothing is copied. (2) The owner's own sign-in, cut down: an
    `auth.json` holding `auth_mode`, `tokens` with `refresh_token: ""`
    (present but empty: Codex reads a file without the field as signed out),
    and `last_refresh`. `OPENAI_API_KEY` from the file is kept only if set.
  - The owner's files are read from the worker user's own config
    (`$CLAUDE_CONFIG_DIR` or `~/.claude`, `$CODEX_HOME` or `~/.codex`). Nothing
    else from those folders is copied.
- **A copied access token must outlive the run.** Its expiry (`expiresAt`
  for Claude, the access token's `exp` for Codex) must come after the run's
  wall-clock limit plus 15 minutes (amended 9 Nov, was 5). A worker with no sign-in for the agent, or
  only one that expires too soon, **refuses the dispatch** before anything
  starts, with the new reason `sign_in_unavailable` (protocol
  `REASON_SIGN_IN_UNAVAILABLE = 7`, additive). The detail says which agent,
  when the token expires, and the fix (`claude setup-token` and
  `ro-worker sign-in claude-code`; for Codex, open Codex once on the worker
  so it refreshes). A token from the environment or `setup-token` is not
  checked: its expiry is not known locally.
- **Claude never loads the account's claude.ai connectors in a run:**
  `ENABLE_CLAUDEAI_MCP_SERVERS=false` in its environment and
  `strictMcpConfig: true` in the session's `_meta` options (each alone was
  enough in A0; both are set).
- **Files:** 0600 under host isolation; 0640 with the run's group under the
  run user (credential boundary spec §5.3). They are deleted with the config
  directory when the execution ends, as today.
- **Amended 9 Nov (#187, from #185's challenge):** the margin is 15
  minutes, since setup runs before the wall clock starts and Claude Code
  treats a token as expired early. Claude's copy is an allowlist
  (`accessToken`, `expiresAt`, `scopes`, `subscriptionType`,
  `rateLimitTier`). `ANTHROPIC_AUTH_TOKEN` and a truthy
  `CLAUDE_CODE_USE_BEDROCK`, `_VERTEX` or `_FOUNDRY` also count as a sign-in
  from the environment (nothing copied). A Codex `auth.json` in `apikey`
  mode copies only the key. The worker deletes the copy itself at every end
  and again at start-up, whatever happens to the run's folder.
  `ro-worker sign-in` must run as the worker's user and refuses otherwise.
- **Never** in a log, an event, the ledger or anything sent to the control
  plane: a token, or which file it came from beyond the source's name
  (`env`, `setup_token`, `copy`).

**Why:** a whole-file copy hands the run every MCP and plugin token in
Claude's `.credentials.json`, and a refresh token in a copy could rotate the
owner's own sign-in and sign them out. A0 showed both adapters run on a copy
that cannot refresh, and that the copy's short life (Claude's interactive
token had 131 minutes left) is the cost; `setup-token` removes it for Claude.
Refusing up front is clearer than a run that fails mid-way when its token
expires.

**Rules out:** copying the whole config folder; the worker refreshing tokens
on a run's behalf (it would race the owner's own CLI for the same refresh
token); testing a provider's refresh rotation against the owner's live
sign-in. On macOS Claude keeps its sign-in in the Keychain, so source (3) does
not exist there: `setup-token` or an API key.

**Not kept out (recorded in the failure model):** the account's synced
plugins and skills (Claude) and the vendor's bundled skills (Codex) arrive
with the sign-in; the agent can read its own token and send it anywhere;
`session/cancel` ends the turn but not the tool's processes (only the scope
stop does, D-026); Claude runs commands it judges safe without asking, so
approvals never see them; Codex writes files through shell commands, so a
path policy cannot see its writes.

## D-078 · 2026-11-09 · The workspace remembers tab names and the last view, for every device

Asked for by the owner on 9 Nov; design
`docs/superpowers/specs/2026-11-09-workspace-memory-design.md`, approved by
the owner the same day with its state-model change. Built by Claude Code at
the owner's word (D-037), UI included.

**Decision:**
- **A tab's heading names it first, then its agent:** the owner's name for
  it, else its folder's last segment ("website · Codex", "Auth refactor ·
  Codex"). Home stays "Home · <agent>" and cannot be renamed.
- **The name belongs to the owner and lives on the session row**
  (`terminal_sessions.title`, nullable, at most 60 characters, no control
  characters). A row that replaces another in its slot (restart, change of
  agent or folder) is created with the old row's title, whether the old
  row's exit was recorded first or not; a new start in a slot is not.
  `PATCH /api/v1/sessions/{id}`; the ledger records
  `terminal_session.renamed` with the account and the name's length, never
  its text.
- **The last selected tab and panel live on the worker row**
  (`workers.view_tab`, `workers.view_panel`, nullable, owner columns like
  `name`). `PUT /api/v1/workers/{id}/view`, saved a second after the
  selection settles; not recorded in the ledger. The first load of a worker's
  page selects them; a panel in the URL wins; a remembered tab that is gone
  falls back to the first tab. A page already open elsewhere is not moved.

**Why:** the owner works from more than one device and wanted names that
say what each agent is doing, kept everywhere. A worker has one owner, so
its columns are the owner's view of it.

**Rules out:** browser-only storage for these (the owner chose every
device); a preferences table; moving other devices' open pages live.


## D-079 · 2026-11-10 · Postgres's statistics come from the control plane, not Vector (amends D-070)

- **The control plane reports the database's own statistics** on its
  loopback `/metrics`, read at scrape time with its own connection:
  `ro_pg_connections`, `ro_pg_xact_commit_total`, `ro_pg_xact_rollback_total`,
  `ro_pg_deadlocks_total`, `ro_pg_blocks_hit_total`, `ro_pg_blocks_read_total`,
  `ro_pg_database_size_bytes`, `ro_pg_locks_waiting`, and `ro_pg_stats_up`.
  Only `current_database()`'s row; no table is read.
- **Vector no longer logs in to Postgres.** Its `postgresql_metrics` source
  and the `ro_monitor` role are gone; `install.sh` drops the role where an
  earlier install made it.

**Why:** Vector 0.61's `postgresql_metrics` queries
`pg_stat_bgwriter.checkpoints_timed`, which Postgres 17 moved, so every
scrape failed and the Server dashboard's Postgres charts stayed empty. The
control plane already holds a connection, and the hard rule says it is the
only component that talks to Postgres; D-070's exception for Vector is no
longer needed. One login fewer.

**Rules out:** a separate Postgres exporter; waiting for Vector to support
Postgres 17.

## D-080 · 2026-11-10 · Supervised runs: on per worker first (amends D-062)

The owner chose, on 10 Nov, to turn supervised runs on worker by worker
rather than by default, now that A0, A0b and A7 are done.

- **The default stays off.** A worker offers supervised runs only once its
  owner turns them on there; D-062's rule that the worker decides what it
  offers stands.
- **The switch is on the worker:** `ro-worker runs on|off|status` writes
  `RO_MANAGED_RUNS` to the worker's env file and restarts it; `status` says
  what is missing (run user, sign-in). The dashboard shows each worker's
  state and, when off, the command (Run UI design §6).
- Making it the default is a later decision, after runs have been used on
  a few workers.

**Why:** a worker turned on without a run user or a provider sign-in can
only fail its runs; turning it on where the owner has signed in keeps the
first runs real.
**Rules out:** flipping the default now; a control-plane switch.

## D-081 · 2026-11-10 · Claude Code builds UI, the Run UI included

The owner chose, on 10 Nov, Claude Code to build the Run UI. This settles
the conflict between D-017 (UI is Gemini's or Codex's), D-037 (suspended
it), D-065 ("D-017 stands generally") and D-076/D-078 (Claude Code built
UI): **Claude Code builds UI in `apps/web` and `packages/ui` until the owner
hands it back.** `AGENTS.md`'s "Who does what" says so.

**Why:** one builder for the contract and the screens that use it; the
owner has had Claude Code build each recent UI.
**Rules out:** splitting the Run UI between agents.

## D-082 · 2026-11-10 · The traffic log reads no request header (amends D-070)

- **nginx's `ro_traffic` format names no `$http_` or `$cookie_` variable.**
  The user agent and the `Upgrade` header that #169 logged are gone; a
  WebSocket is recognised by its status, 101.
- What leaves the machine for a request: time, host, method, the route
  pattern, status, bytes, request and upstream time, the client's /24 (IPv6
  /48), and whether it was a WebSocket.

**Why:** the owner's rule for Better Stack (6 Nov) is that nothing reads
request bodies, cookies or headers. The user agent was shipped, cut to 200
characters, and no chart used it.
**Rules out:** browser or bot breakdowns from the traffic stream.

## D-083 · 2026-11-15 · Production is built by `ro-build` and installed root-owned

The owner approved the host-hardening design on 15 Nov
(`docs/superpowers/specs/2026-11-13-host-hardening-design.md` §1).

- **A system user `ro-build`** builds production. It has no login and is in
  none of `sudo`, `docker` or `adm`. Its home `/var/lib/ro-build` holds the
  Go and pnpm caches.
- `ubuntu` still fetches. Root exports the commit with `git archive` into
  `ro-build`'s work folder, and `ro-build` builds there.
- **Root installs the outputs root-owned:** binaries into
  `/opt/remote-orchestrator/bin` (root, 0755); the dashboard as a Next
  standalone server in `/opt/remote-orchestrator/web/<commit>`, with
  `web/current` pointing at it and the last three kept.
- **`migrate` runs as `ro-control-plane`**, not root.
- It is off until the owner runs `install.sh build-user`, which writes
  `/etc/remote-orchestrator/build-user`. Without that file, `update` builds
  as today. Deleting it and running `update` rolls back.

**Why:** `ubuntu` has passwordless sudo and docker, so any install script
in the dependency tree ran as root in effect, and `migrate` ran a binary
`ubuntu` could replace as root (review F-01).
**Rules out:** building as root; building in a container (for now);
`next start` from a checkout chowned after the build. It does not stop a
poisoned dependency reaching the app, only reaching root. `ubuntu` keeps
its sudo.

## D-084 · 2026-11-15 · The first install verifies the release signature

The owner approved §2 of the same design on 15 Nov.

- `scripts/install.sh` checks `SHA256SUMS.sig` before it trusts
  `SHA256SUMS`, with `openssl pkeyutl -verify -rawin` against the release
  keys written in the script. The signed message is the one
  `release.Verify` checks (`ro-release-v1\n<version>\n` + the sums).
- The keys live in `scripts/install.sh` itself, not baked in at publish
  time; a Go test fails when they differ from
  `go/internal/worker/update/keys.go`. Same effect, one less build step.
- **A bad or missing signature stops the install.** When it can't be
  checked (no OpenSSL 3, as on macOS's LibreSSL), a non-root install warns
  and goes on with the checksum; a root install stops.
  `RO_SKIP_SIGNATURE=1` skips the check, with a warning (for releases
  before v0.4.0, which have no signature).
- `docs/install.md` documents a verified install: `install.sh` from GitHub
  at the tag, checked against the signed sums.

**Why:** self-update already checks the signature (D-033); the first
install, which runs `ro-worker` as root, did not.
**Rules out:** checking with the downloaded `ro-worker` (circular);
minisign or cosign on the user's machine. It does not protect the default
`curl … | sh` from a compromised download folder, which serves the script
too; the docs say so.

## D-085 · 2026-11-21 · Releases cut themselves when worker code changes (amends D-036)

Asked for by the owner on 21 Nov: "publishing a tag should be auto on
commit". Until now a person pushed every `v*` tag, so worker changes sat
unreleased (101 commits after v0.7.0).

- **`ro-release` tags the head of `main`** with the next patch version when
  all five checks are green on it and it changed something a worker
  downloads since the newest final release on `main`: `go/` less the
  control plane, CI, `ro-release-sign`, tests and `testdata`; `protocol/`;
  `scripts/install.sh`; `scripts/release/`. The tag then goes through the
  release path unchanged (build, smoke test, sign, publish, deploy).
- **Only patch versions,** after the highest version on `main`, counting
  changes from the newest release that went out. Minor and major stay a
  person's call, by hand on the head of `main`, as do the first release on
  a host and the one after a pre-release.
- **It pushes with a deploy key** (`/etc/ro-release/deploy-key`, made by
  the installer, added on GitHub with write access by the owner), not with
  the CI token. A deploy key is scoped to this repository and is held back
  by `main`'s branch protection, where a token of the owner's would bypass
  it. Only `ro-release`, which already holds the signing key, can read it;
  `ro-ci` and `ro-ci-run` cannot. GitHub's host keys are pinned from its
  HTTPS API.
- **Never forced:** it does not move or delete a tag, and does nothing
  while any tag is unreleased.

**Why:** the owner wants releases without a manual step; a tag push from
Claude Code is refused here, so a person was the bottleneck.
**Rules out:** releasing every green commit (a dashboard or docs change
would make workers update for nothing); giving the CI token write access.

## D-086 · 2026-11-22 · The shell polls each online worker's sessions (U12)

The owner chose this on 22 Nov, before U12 (top bar, spec
`2026-10-18-dashboard-and-worker-workspace-design.md` §11.1).

- The per-worker `listWorkerSessions` poll moves from the fleet page into
  the shell's `WorkersProvider`, beside `listWorkers`: every 5 s while the
  tab is visible, one call per online worker.
- The top bar's "N running" and the fleet cards read the same sessions, so
  the number and the cards always agree and the fleet page makes no extra
  calls.

**Why:** the spec moves the fleet summary, "running" included, into the
top bar on every page; "running" needs sessions (the cards' rule, §11.4.2),
and only the fleet page asked for them.
**Rules out:** a top bar with online/offline only; a second sessions poll
in the top bar. **Cost:** pages other than the fleet (workspace, runs) now
also make one sessions call per online worker every 5 s.

## D-088 · 2026-11-24 · A VS Code extension is the second client

The owner chose this on 24 Nov, with its four features: live agent status,
approvals with notifications, starting and handing off work, and fan-out
of one task to several agents. Spec
`docs/superpowers/specs/2026-11-24-vscode-extension-design.md`; its §10
questions are still open.

- `apps/vscode`, TypeScript, on the public API through `@ro/api-client`
  with the Bearer login token, kept in VS Code's `SecretStorage`.
- `extensionKind: ["ui"]`: it runs on the person's machine, also under
  Remote-SSH, so the token stays there.
- Terminals are VS Code terminals over the existing stream; the frame
  module moves into `@ro/protocol` and is shared with the dashboard.
- Phases E1 to E4 change no server code; browser sign-in (E5) needs new
  routes; fan-out (E6) keeps its group in the extension until an
  Objective design is approved.

**Why:** people who run coding agents work in their editor; the dashboard
needs a browser tab kept open to see status or answer an approval.
**Rules out (for now):** a browser extension, a PWA, JetBrains; a webview
copy of the dashboard; a push endpoint for fleet changes (polling, as the
dashboard does, D-086).

## D-089 · 2026-11-22 · The dashboard installs CodeBurn on a worker, at the owner's click (amends D-053)

Asked for by the owner on 22 Nov: "an option, a click button, to install,
so at least in that workspace we can have it". The owner took both
defaults: the workspace's Usage section only, and allowed while a
supervised run is active. Spec
`docs/superpowers/specs/2026-11-22-install-codeburn-design.md`.

- **One button, in the workspace's Usage section** (Details tab), where
  the hand-run command was. Not on the fleet card. It reads "Update
  CodeBurn to …" over an older or unknown version.
- **What runs:** on the worker, as its own user, `npm install --global
  --prefix ~/.local --ignore-scripts` of the version `ro-worker` pins
  (`usage.CodeBurnVersion`, 0.9.29), at most 3 minutes. Node is never
  installed; without npm there is no button, and the command stays.
- **Consent is the click,** after a question that names the command, the
  machine and the user. Owner only.
- **Offered only where CodeBurn would be read:** not with `RO_USAGE=off`,
  `RO_USAGE_QUOTA=off` or `RO_USAGE_READER=native` (the worker doesn't
  list the `usage_reader_install` feature).
- **The reader looks in `~/.local/bin` first,** so an older copy earlier
  on the PATH can't hide the one the button installed.
- **Its state is held in memory** with the connection (`Worker.usage_reader`),
  like `update`; never stored. Two ledger events: install requested, and
  its end.
- **Nothing else leaves the worker:** npm's output stays in its log; a
  failure's reason is fixed words.

**Why:** Claude Code's plan windows come only from CodeBurn (D-058), and
D-053's terminal-only install means most workers never get it.
**Rules out (for now):** installing Node; installing CodeBurn without a
click; a fleet-wide install; pinning CodeBurn's whole dependency tree (its
dependencies are still resolved by npm at install time, as with
`install.sh`).
Amends D-053: CodeBurn is still optional and detected, and can now also be
installed from the dashboard.
