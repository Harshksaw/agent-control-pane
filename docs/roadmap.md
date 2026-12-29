# Roadmap

The whole journey on one page: what is built, what is in review, what comes
next, and how the pieces connect. The diagrams are Mermaid, so GitHub renders
them in place.

Snapshot: **2026-11-21** (the hosted product is live at `cockpit.harshsaw.ca` and deploys itself from `main` on every green commit (D-040); VPS CI checks every PR and signs releases; `v0.7.0` is out and `v0.8.0` is ready to tag; the supervised-run backend A0–A10 and Run UI B2–B4 are complete and live; host hardening D-083/D-084 merged with H11 `ro-build` active; tags & notes UI merged; no open PRs; next-step order in §7). Sections 2–5 are the Phase 1 record. Keep it current with the rest of the shared context
(see `AGENTS.md`): when a PR merges or the next step changes, update the
status colours and the tables here in the same commit as `STATUS.md`.

Legend, used in every diagram:

| Colour | Meaning |
|---|---|
| 🟩 green | Merged to `main` |
| 🟨 amber | PR open, CI green, waiting for review |
| 🟦 blue | Next to build |
| ⬜ grey, dashed | Later, planned but not started |

## 1. The journey so far and ahead

```mermaid
flowchart LR
    subgraph DONE["Built · Sep – 21 Nov"]
        direction TB
        f1["Foundation · protocol, Go control plane,<br/>worker, CLI (PR #2–#7)"]
        p1["Phase 1 · browser terminal over tmux,<br/>reconnect, snapshot (PR #8–#19, #34)"]
        au["Accounts, join codes, worker secrets<br/>(D-009, PR #21–#38)"]
        dep["Hosted at cockpit.harshsaw.ca<br/>(D-014, D-019), open sign-up,<br/>browser connect (D-029)"]
        ag["Codex + OpenCode agents,<br/>installer menus, releases v0.1–v0.3"]
        fl["Fleet dashboard, workspace,<br/>rename + icons, tags + notes API,<br/>mobile layout, terminal copy + links,<br/>Run Control brand (D-044),<br/>workspace space (U14), full width (U18)"]
        par["Parallel agents backend + tabs UI<br/>(D-035, PR #75–#81, P8 #101),<br/>start_request_id (D-051, #106)"]
        fbd["File browser F1–F6: protocol,<br/>worker, relay, e2e, Explorer, docs<br/>(D-047, #98–#109, #119)"]
        ops["VPS CI ro-ci, signed releases<br/>v0.4.0–v0.5.0, main deploys itself<br/>(D-036, D-040, D-041, #110, #123)"]
        wc["Worker panel: check + update now<br/>(D-056, #118), AI usage (D-053, #120),<br/>controls W-8a–W-8g (D-057, #121, #122, #132)"]
        nur["Native usage reader N0–N6: agents' own<br/>files, price table, Codex plan windows,<br/>RO_USAGE_READER (D-058, #124–#134),<br/>Install CodeBurn button (D-089, #217)"]
        cslot["Context slot C1–C8: upload,<br/>clipboard paste, caps, docs<br/>(D-069, PR #165–#178)"]
        sr["Supervised-run backend A0–A10:<br/>runs tables, ACP executor, cgroups,<br/>run user, service + API, approvals,<br/>diffs, sign-in (D-021–D-028, D-077)"]
        rui["Run UI B2–B4: list, new run,<br/>review page, diff, approvals inbox<br/>(D-080, D-081, PR #191–#195, #198)"]
        hm["Home agent v1 (D-046, #136–#145),<br/>credential boundary (D-049, CB2–CB7),<br/>reconnect + backoff (A4a/A4b)"]
        ws["Workspace: shell, Markdown pane,<br/>remove worker, tab names + last view<br/>(D-075, D-076, D-060, D-078)"]
        tn["Tags & notes UI N3 (PR #202),<br/>time formatting U15 (PR #204),<br/>terminal footer (PR #205)"]
        hard["Host hardening: signed installer (#200),<br/>ro-build builds production (PR #201, H11)"]
        f1 --> p1 --> au --> dep --> ag --> fl
        dep --> par --> fbd --> cslot
        dep --> ops --> wc --> nur
        p1 --> sr --> rui
        par --> hm --> sr
        fl --> ws --> tn
        ops --> hard
    end

    subgraph NOW["Waiting on the owner"]
        direction TB
        prs["#105–#213 merged (28 Nov);<br/>no PR open"]
        ci["Tag v0.8.0 (#200 in; the run's sign-in);<br/>turn supervised runs on (D-062)?<br/>update workers; production's own<br/>Postgres (F-20); CI token"]
        prs --> ci
    end

    subgraph NEXT["Next"]
        direction TB
        ui["Dashboard 1.5: U11b, U16, U17<br/>(U12 #208, U13 #213 done;<br/>U11b-1 to U11b-8 #218–#226)"]
        hard_next["Production Postgres in own<br/>container (infra/deploy/containers.md)"]
        em["Email verification,<br/>password reset"]
        ui --> em
        hard_next
    end

    DONE --> NOW --> NEXT

    classDef done fill:#e2f2e8,stroke:#2c7a4b,color:#17212b
    classDef pr fill:#fbf0d6,stroke:#9a6a07,color:#17212b
    classDef next fill:#e3eef6,stroke:#1d5b86,color:#17212b
    classDef later fill:#eceff2,stroke:#6b7782,stroke-dasharray:4 3,color:#3d4852
    class f1,p1,au,dep,ag,fl,par,fbd,cslot,sr,rui,hm,ws,tn,hard,ops,wc,nur done
    class prs,ci pr
    class ui next
    class hard_next,em later
```

Why this order: the protocol had to be right before anything could stand on
it, but nobody feels a worker turning green (`docs/product.md`). Phase 1 was
the first thing a person could use: Claude Code on your own VPS, in a browser
tab. The hosted service came next (D-029), so the product is real before the
harder promise is built: give an agent a task, set limits, walk away, and come
back to a clear result.

## 2. Phase 1: what runs where

Goal: open a browser tab and watch and type into a Claude Code session running
in tmux on your VPS. Bytes pass through unchanged and nothing parses agent
output (D-002). Output is never stored in v1 (D-013): it streams live, and
tmux keeps about 50,000 lines of scrollback (`RO_TMUX_HISTORY_LIMIT`), which a
newly opened tab receives as its snapshot. Postgres holds only session
metadata and events.

```mermaid
flowchart LR
    subgraph B["Browser · private SSH tunnel<br/>or optional Tailscale"]
        direction TB
        xterm["xterm.js terminal<br/>Task 11 · PR #19"]
        dot["Activity dot<br/>Task 12 · PR #63"]
    end

    web["Next.js web app<br/>proxies /api/v1/*<br/>exists"]

    subgraph CP["Control plane · Go"]
        direction TB
        stream["Stream + viewer hub<br/>/api/v1/sessions/:id/stream<br/>Task 10"]
        disc["Session discovery<br/>/api/v1/workers/:id/sessions<br/>Task 10"]
        bridge["Bridge<br/>gateway ↔ hub ↔ service<br/>Task 10"]
        gw["Gateway: registry, queue,<br/>one writer, router<br/>Task 9"]
        reg["Registration + heartbeat<br/>exists"]
        svc["Terminals service<br/>creates session rows<br/>Task 8"]
    end

    db[("Postgres<br/>terminal_sessions<br/>Task 2")]

    subgraph W["ro-worker · on the VPS"]
        direction TB
        conn["Connection: one writer + router<br/>Task 6"]
        rt["Session runtime<br/>announce, chunks + seq,<br/>snapshot, input, resize<br/>Task 7"]
        pty["pty + tmux<br/>Task 4"]
        ad["Agent adapter<br/>claude-code → claude<br/>Task 5"]
        tmux["tmux new-session -A<br/>→ claude"]
        conn --> rt
        rt --> pty
        rt --> ad
        pty --> tmux
    end

    xterm <-- "WebSocket, binary frames<br/>(risk R1)" --> web
    web <--> stream
    web --> disc
    stream <--> bridge
    bridge <--> gw
    bridge --> svc
    disc --> svc
    svc --> db
    reg --> db
    gw <-- "worker WebSocket<br/>protobuf v1 · Task 3" --> conn

    classDef done fill:#e2f2e8,stroke:#2c7a4b,color:#17212b
    classDef pr fill:#fbf0d6,stroke:#9a6a07,color:#17212b
    classDef next fill:#e3eef6,stroke:#1d5b86,color:#17212b
    classDef later fill:#eceff2,stroke:#6b7782,stroke-dasharray:4 3,color:#3d4852
    classDef plain fill:#ffffff,stroke:#9aa5b1,color:#17212b
    class web,reg,db,pty,ad,conn,svc,gw,stream,disc,bridge,rt done
    class xterm done
    class dot done
    class tmux plain
```

The control plane is the only process that touches Postgres. The worker dials
out, so the VPS needs no inbound port for it.

## 3. Build order

Two tracks run at the same time, the worker side and the control-plane side.
Each task gets its own branch, worktree and PR. A task that needs an unmerged
PR branches from it and is retargeted to `main` once that PR merges.

```mermaid
flowchart LR
    T4["Task 4<br/>pty + tmux<br/>PR #11"]
    T5["Task 5<br/>agent adapter<br/>PR #10"]
    T6["Task 6<br/>worker: one writer<br/>+ router<br/>PR #12"]
    T7["Task 7<br/>worker session<br/>runtime<br/>PR #17"]
    T8["Task 8<br/>terminals service<br/>PR #13"]
    T9["Task 9<br/>gateway registry<br/>+ router<br/>PR #14"]
    T10["Task 10<br/>browser endpoint<br/>+ bridge<br/>PR #18"]
    T11["Task 11<br/>xterm.js terminal<br/>PR #19"]
    GOAL(["First test by hand<br/>on the VPS"])
    T12["Task 12<br/>activity dot<br/>PR #63 ✓"]
    T13["Task 13<br/>end-to-end test<br/>incl. reconnect<br/>PR #34 ✓"]
    DEP["D-009 accounts,<br/>then deploy on domain"]

    T4 --> T7
    T5 --> T7
    T6 --> T7
    T8 --> T10
    T9 --> T10
    T10 --> T11
    T7 --> GOAL
    T11 --> GOAL
    GOAL --> T12
    GOAL --> T13
    GOAL --> DEP

    classDef done fill:#e2f2e8,stroke:#2c7a4b,color:#17212b
    classDef pr fill:#fbf0d6,stroke:#9a6a07,color:#17212b
    classDef next fill:#e3eef6,stroke:#1d5b86,color:#17212b
    classDef goalc fill:#ffffff,stroke:#1d5b86,stroke-width:3px,color:#17212b
    classDef later fill:#eceff2,stroke:#6b7782,stroke-dasharray:4 3,color:#3d4852
    class T4,T5,T6,T7,T8,T9,T10 done
    class T11 done
    class GOAL goalc
    class T13 done
    class T12,DEP done
```

| Step | Worker track | Control-plane track | Browser |
|---|---|---|---|
| 0 | ✅ Tasks 4 and 5 merged (PR #11, #10) | | |
| 1 | ✅ Task 6 merged (PR #12) | ✅ Task 8 merged (PR #13) | |
| 2 | ✅ Task 7 merged (PR #17) | ✅ Task 9 merged (PR #14) | |
| 3 | | ✅ Task 10 merged (PR #18) | ✅ Task 11 merged (PR #19) |
| 4 | | | Task 11 component → **first test by hand** |
| 5 | ✅ Task 13 end-to-end test (PR #34, with auth Task 12); deploy files PR #39 | | ✅ Task 12 activity dot (PR #63) |

Rough timing at the pace of Tasks 2–5: two to three days to the first manual
test. Tasks 7 and 10 are the largest.

## 4. The path of one keystroke

What has to connect for a key typed in the browser to reach Claude, and for
its output to come back. Before this, the worker announces its tmux session and
the control plane answers with a `tsess_…` id (Tasks 7 and 8).

```mermaid
sequenceDiagram
    autonumber
    participant X as Browser (xterm.js)
    participant S as Stream + hub
    participant G as Gateway
    participant C as Worker connection
    participant R as Session runtime
    participant T as pty → tmux → claude

    Note over X,T: Typing (Tasks 11, 10, 9, 6, 7)
    X->>S: frame 0x01 + raw bytes
    S->>S: count bytes (never store them)
    S->>G: registry.Send(worker, SessionInput)
    G->>C: protobuf, single writer
    C->>R: router → Handle
    R->>T: write bytes to the pty

    Note over X,T: Output (Tasks 7, 6, 9, 10, 11)
    T-->>R: read pty
    R->>R: cut ≤ 32 KiB chunks, number them (seq)
    R->>C: SessionOutput (dropped if queue full)
    C->>G: protobuf
    G->>S: bridge.FromWorker
    S->>X: frame 0x01 + seq + bytes, to every open tab
    Note over X: a gap in seq → reconnect,<br/>redraw from a tmux snapshot
```

## 5. Phase 1 tasks

Full steps, code and tests are in
`docs/superpowers/plans/2026-09-30-remote-claude-session.md`.

| # | Task | State | What it builds | Proven by |
|---|---|---|---|---|
| 1 | Schema gate | 🟩 merged | `docs/architecture/state-model.md` approves the new table | Review |
| 2 | `terminal_sessions` | 🟩 PR #8 | Table, store methods, naming guards | Contract tests on memory and Postgres stores |
| 3 | Session messages | 🟩 PR #9 | `SessionAnnounce/Assigned/Output/Snapshot/Status/Attach/Input/Resize`, `WorkerWelcome.features` | Golden fixtures decoded by Go, TS and Python |
| 4 | pty + tmux | 🟩 PR #11 | `worker/pty`: pty start, resize, `tmux new-session -A`, `capture-pane`, status bar off, `TERM` default | Tests against a private tmux server, also with `TERM` unset |
| 5 | Agent adapter | 🟩 PR #10 | `worker/agents`: `Adapter` interface, `claude-code` → `claude` | Registry and lookup tests |
| 6 | Worker connection | 🟩 PR #12 | One outbound queue and writer, a router by message type, `Hooks` per connection | Unknown messages ignored; hooks run per reconnect |
| 7 | Session runtime | 🟩 PR #17 | Lives across reconnects; announce, chunk + seq, backpressure drop, snapshot, input, resize, status; tmux `history-limit` (D-013) | Unit tests with a fake pty and fake `send` |
| 8 | Terminals service | 🟩 PR #13 | `controlplane/terminals`: answer announces, create rows, record exit and input counts | Same announce → same id; agent mismatch refused |
| 9 | Gateway registry | 🟩 PR #14 | Worker id → outbound queue, non-blocking `Send`, router to a `SessionHandler` | 20 concurrent senders, no corrupted frames |
| 10 | Browser endpoint | 🟩 PR #18 | Binary frames, viewer hub, bridge, discovery route in OpenAPI | Wire, hub and bridge tests; stream through the real proxy |
| 11 | Browser terminal | 🟩 PR #19 | `terminal-wire.ts`, `session-terminal.tsx` with reconnect and resync | Codec tests matching Go byte for byte; manual test |
| 12 | Activity dot | 🟩 PR #63 | Working / idle / stopped from timing only | Unit test of `activity()` |
| 13 | End to end | 🟩 PR #34 | Real control plane + real worker connection with a fake pty, across a reconnect | The test itself |

Each task follows the same loop: write the failing test from the plan, write
the code, run the whole suite under `-race`, lint, check generated code for
drift, and tick the task checkboxes in the code PR. Shared status, roadmap and
session logs go directly to `main` (D-012).

## 6. Risks found ahead

| # | Risk | Plan |
|---|---|---|
| R1 | The browser WebSocket goes through the Next.js rewrite. Nobody has checked that it proxies WebSocket upgrades. The WebSocket library also refuses a connection whose browser origin differs from the host it sees, which a proxy causes. | Task 10 tests the stream through the real proxy and allows the web origin through an `RO_` setting. If the rewrite cannot carry it, deployment routes the stream path straight to the control plane. **Resolved in PR #18:** the rewrite carries the upgrade (`next dev` and `next start`). Set `RO_WEB_ORIGINS` to the actual dashboard origin: `http://localhost:3000` for the hand test, the HTTPS domain after D-009 ships. |
| R2 | There is no login on the terminal until D-009. Anyone who reaches the stream URL can type on the VPS. | Until accounts ship, bind services to `127.0.0.1` and use an SSH tunnel (or optional Tailscale). Public deployment follows D-009, per D-014. **Resolved:** accounts shipped (D-009) before the public deploy. |
| R3 | Claude Code asks for a one-time sign-in the first time it starts on the VPS. | Do it through the web terminal, or once over SSH with `tmux attach`. Documented in Task 12. |
| R4 | A worker run by systemd has no `TERM`, and tmux will not start without one. | Fixed in PR #11: `pty.Start` sets `xterm-256color` when `TERM` is unset. |

## 7. After Phase 1, and what comes next

Done, in the order D-014 set (12 Oct):

1. ✅ **Accounts and worker joining (D-009)**, PRs #21–#38; open sign-up and
   connecting a machine from the browser (D-029), PRs #53–#60.
2. ✅ **Deployed on the owner's domain**, `https://cockpit.harshsaw.ca`
   (D-014, D-019): nginx and Let's Encrypt, systemd units, nightly backups.
3. ✅ **Packaged:** release binaries for four platforms and a guided
   `install.sh` (v0.1.0–v0.7.0); worker self-update (D-033). CI, releases
   and deploys run on the VPS (D-036, D-040, D-041): `ro-ci` checks every
   PR and commit on `main`, signs releases (v0.4.0 29 Oct, v0.5.0 30 Oct),
   and every green commit on `main` deploys itself.
4. ✅ **The product** (`docs/product.md`): the whole supervised-run backend
   (A0–A10: executor, run user, service, routes, approvals, diffs, the run's
   sign-in) and Run UI (B2–B4: runs list, new run form, review page, live diff,
   approvals inbox) are on `main` (D-080, D-081, PRs #191–#195, #198).

Next, in order (details in `docs/context/STATUS.md`):

| # | Step | Who |
|---|---|---|
| 1 | ✅ Merge #94, #91, #93, #95, #96, #97 (24 Oct) | Owner |
| 2–4 | ✅ VPS CI with its signing key (#110), branch protection on `ro-ci`, automatic deploys of `main`, releases v0.4.0 (29 Oct) and v0.5.0 (30 Oct) | Owner, then Claude Code |
| 4a | ✅ P8: agent tabs and the project picker (#101, 27 Oct); D-051 `start_request_id` (#106, 29 Oct) | Claude Code (D-037) |
| 4b | ✅ File browser, read-only (D-047, spec `2026-10-24-file-browser-design.md`): F1–F4 (#98, #100, #102, #105), F5 Explorer (#109), F6 docs (#119) | Claude Code |
| 4b′ | Worker control from the dashboard: ✅ Check for update and Update now (D-056, #118); ✅ AI usage per worker (D-053, #120); worker controls (D-057): ✅ W-8a–W-8e (#121) and its follow-ups (#122), ✅ W-8f panel and W-8g docs (#132); v0.7.0 out (8 Nov), so update workers | Claude Code (D-056, D-057) |
| 4b″ | Native usage reader in `ro-worker` (D-058, amends D-053): ✅ spec (#124, #128), N0 formats and fixtures (#125), N1 Claude Code (#126), N2 Codex and its plan windows (#127), N3 OpenCode (#129), N4 scanner (#130), N5 fields, prices and wiring (#131, #133), N6 e2e, installer and docs (#134); v0.7.0 out (8 Nov), so update workers. CodeBurn stays optional, for Claude Code's plan windows only. ✅ N7, its UI (#135). ✅ Install CodeBurn from the dashboard (D-089, #217; CodeBurn 0.9.29), on workers from the next release | Claude Code |
| 4c | Home agent v1: the owner's agent in the projects root with Run Control tools (D-046): ✅ H0 spike (#136), H1 protocol (#137), H2 worker: the Home slot (#139) and its tools (#140), H3 control plane (#141), H4 API (#142), H5 browser (#143), H6 end-to-end (#144), H7 docs (#145); v0.7.0 out (8 Nov), so update workers. Linux only for now | Claude Code (H5 under D-037) |
| 4d | Context slot (D-069, spec `2026-11-03-context-slot-design.md`): ✅ C1 protocol, ✅ C2 worker (#165), ✅ C3 control plane and API, ✅ C4 nginx (#174), ✅ C5 e2e (#176, #177), ✅ C6 browser Context section (#175), ✅ C7 clipboard paste and terminal drag-and-drop (#178), ✅ C8 docs and real PDF trials, follow-ups #180–#182; v0.7.0 out (8 Nov), so update workers | Claude Code |
| 4e | ✅ Workspace, 8 Nov: Zustand for the agent-tab state (D-074, #183); a plain shell terminal beside the agents, `RO_SHELL=off` to turn it off (D-075, #172); Markdown preview and files in a pane beside the terminal (D-076, #171); the shell reaches workers with v0.7.0 | Claude Code (D-037) |
| 5 | ✅ Agent environment (A5-4, #96); then the credential boundary (#41-2, F-01; D-049, CB1–CB7) before real-agent runs: CB1 spike done but for its real-`ro-run` repeat; CB2 the run user merged in #146; CB3 the executor merged in #147; CB4 the protocol merged in #148; CB5 merged in #149; the run user's backstop fix merged in #150; CB6 (production services under their own users) merged in #152, applied by the owner 3 Nov; CB7 (docs) on `main` | Claude Code |
| 6 | ✅ Reconnect and backoff (A4, F-22): A4a refused hellos retried (#153), A4b the execution bridge (#154), merged 2 Nov | Claude Code |
| 7 | ✅ Supervised-run service and routes: A8 (#155), A9 API (#156), A7 approvals (#157), A10 diffs (#158, follow-ups #159, #161, #164, #166); A0 real prompts (8 Nov) and A0b the run's sign-in (D-077, #185, #187) | Claude Code |
| 7a | Tag v0.8.0, then decide whether `RO_MANAGED_RUNS` turns on by default (D-062) | Owner |
| 8 | ✅ Run UI: start a run, approvals, diff, timeline, budget, five-second completion review (plan B2–B4; PRs #191–#195, #198) | Claude Code (D-081) |
| 8a | ✅ Host hardening: first-install signature check (D-084, PR #200); ro-build builds production (D-083, PR #201, H11 done 21 Nov) | Claude Code, Owner |
| 9 | ✅ Tags and notes UI (dashboard spec §13 task N3; PR #202); dashboard Phase 1.5 progress (U14 ✅ #97, U18 ✅ #104, U11a ✅ #203, U15 ✅ #204, terminal footer ✅ #205, U12 ✅ #208, U13 ✅ #213; U11b, U16, U17 left) | Claude Code |
| 10 | ✅ Run Control brand (D-044, #95) | Claude Code (D-037) |
| 11 | Next: Dashboard Phase 1.5: U11b (U11b-1 to U11b-8 merged, #218–#226; `sidebar` next), U16, U17 | Claude Code |
| 12 | Email verification and password reset, before sign-up is advertised | Claude Code |

Against the four fears in `docs/product.md`:

| Fear | Where it stands |
|---|---|
| "It is wedged and I cannot stop it" | Live terminal today; supervised stop, recovery and cancel built with UI on `/runs/[id]` |
| "It will break something" | Worktree and path policy built; execution under `ro-run` credential boundary |
| "It will burn money overnight" | Wall-clock limit enforced; token usage tracked and shown on review page |
| "I won't know what happened" | Events, audit, and five-second review surface built (`/runs/[id]` verdict, timeline, diffs, approvals) |

## 8. Open-source integrations for product work

Reviewed 13 Oct (D-016). The detailed assessment, upstream sources and future
work checkboxes are in
[Open-source fit and integration backlog](research/2026-10-13-open-source-fit.md).
These additions follow the existing Phase 1 → auth → domain sequence.
Candidates are not installed dependencies, and no prototype has passed yet.

| Order | Work | Candidate | Acceptance gate |
|---|---|---|---|
| 1 | ✅ Second native terminal agent (PR #36, 15 Oct) | Codex CLI through `worker/agents` | Input, resize, reconnect and agent mismatch tested through existing tmux/browser flow |
| 2 | ✅ Structured-agent compatibility spike (PR #40 merged 16 Oct; real prompts await quota approval) | ACP v1; Claude/Codex ACP; compare Coder and Caelis Go SDKs | Both agents tested for prompts, permissions, cancellation/child cleanup, file changes, usage gaps and recovery; exact versions and capability differences recorded |
| 3 | ✅ Managed-run model (PR #41 merged; approved as D-021–D-028) | Our control plane and worker; study OpenHands boundaries | State model approved before tables/messages; ownership, idempotency, leases/fencing, approvals and event recovery defined |
| 4 | First complete supervised run (backend A0–A10 merged through #187, with the run's sign-in; the run UI next) | Git worktree per execution, Moby client, react-diff-view | Local deadline survives control-plane loss, full execution can be stopped, partial work and Git diff are reviewable, unsupported budget limits are explicit |
| Conditional | Durable asynchronous dispatch | River inside the control plane | Restart/retry cannot create a duplicate remote execution; execution leases remain authoritative |
| Conditional | Untrusted execution / configurable policy | gVisor or VM; OPA if policy needs justify it | Isolation validated before admitting untrusted workloads; policy tied to the approved action and execution |

Keep `TerminalSession` separate from managed agent conversations; ACP does
not automatically attach to today's tmux process. Terminal bytes remain
unchanged and unpersisted. Queue processing stays in the control plane, the
only component allowed to access Postgres.

OpenHands and Vibe Kanban are architecture/UX references. OpenCode is a
possible third provider. Hatchet is an alternative only if multi-step
workflow needs outgrow the simpler dispatch design. Archived AgentAPI,
original Daytona and original Zed Codex ACP are not dependency candidates.

## Related

- `docs/context/STATUS.md`: the short current state and open PRs.
- Codebase guide (owner's private page): which folder holds what, and how the
  new Phase 1 code works. https://claude.ai/artifact/TAbLqhVdDh9msz31us6T8N
- `docs/context/DECISIONS.md`: why things are the way they are.
- `docs/superpowers/specs/2026-09-30-remote-claude-session-design.md`: the
  Phase 1 design.
