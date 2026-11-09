import type { TerminalRequest, TerminalSession, Worker } from "@ro/api-client";
import { describe, expect, it } from "vitest";

import {
  type AgentTabsAction,
  type AgentTabsState,
  NO_ANSWER_MS,
  addAgentBlock,
  agentTabsReducer,
  buildAgentTabs,
  dismissedKey,
  homeEndRequests,
  initialAgentTabs,
  latestInSlot,
  readDismissed,
  requestsForActivity,
  requestsInView,
  startAgainBlock,
  startHomeOffer,
  writeDismissed,
} from "./agent-tabs";

const T0 = Date.parse("2026-10-24T10:00:00Z");
const iso = (s: number) => new Date(T0 + s * 1000).toISOString();

const main = (over: Partial<TerminalSession> = {}): TerminalSession => ({
  id: "tsess_main",
  tmux_name: "ro-main",
  slot: "main",
  agent_type: "claude-code",
  workspace_dir: "/home/me/projects/shop-api",
  status: "running",
  start_request_id: "",
  title: null,
  started_at: iso(0),
  ended_at: null,
  ...over,
});

const extra = (over: Partial<TerminalSession> = {}): TerminalSession => ({
  id: "tsess_k3f9",
  tmux_name: "ro-k3f9",
  slot: "extra",
  agent_type: "codex",
  workspace_dir: "/home/me/projects/website",
  status: "running",
  start_request_id: "",
  title: null,
  started_at: iso(60),
  ended_at: null,
  ...over,
});

const req = (over: Partial<TerminalRequest> = {}): TerminalRequest => ({
  id: "treq_1",
  kind: "start",
  agent_type: "codex",
  directory: "/home/me/projects/website",
  session_id: "",
  tmux_name: "",
  state: "pending",
  reason: "",
  detail: "",
  at: iso(100),
  requested_by: "owner",
  end_reason: "",
  ...over,
});

const worker = (over: Partial<Worker> = {}): Worker => ({
  id: "worker_a",
  display_name: "box",
  host_name: "box",
  name: null,
  icon: null,
  tags: [],
  notes: null,
  view: { tab: null, panel: null },
  status: "online",
  os: "linux",
  architecture: "arm64",
  worker_version: "v0.4.0",
  capabilities: {
    agents: ["claude-code", "codex"],
    features: ["pty", "tmux", "parallel_terminals"],
    cpu_count: 4,
    memory_bytes: 0,
  },
  first_seen_at: iso(0),
  last_connected_at: iso(0),
  session: null,
  terminal_requests: [],
  projects: null,
  max_terminal_sessions: 3,
  ...over,
});

function run(actions: AgentTabsAction[], from: AgentTabsState = initialAgentTabs) {
  return actions.reduce(agentTabsReducer, from);
}

const polled = (
  sessions: TerminalSession[],
  requests: TerminalRequest[] = [],
  nowMs = T0 + 200_000,
): AgentTabsAction => ({ type: "polled", sessions, requests, nowMs });

const keys = (
  state: AgentTabsState,
  sessions: TerminalSession[],
  requests: TerminalRequest[] = [],
) => buildAgentTabs(state, sessions, requests).tabs.map((t) => `${t.key}:${t.state}`);

describe("buildAgentTabs", () => {
  it("shows one tab per live agent, main first, the rest in the order they started", () => {
    const later = extra({ id: "tsess_a2b3", tmux_name: "ro-a2b3", started_at: iso(30) });
    const sessions = [extra(), later, main({ started_at: iso(90) })];
    expect(keys(initialAgentTabs, sessions)).toEqual([
      "ro-main:live",
      "ro-a2b3:live",
      "ro-k3f9:live",
    ]);
  });

  it("keeps a tab's place when its agent is changed", () => {
    const changed = [
      main(),
      extra({ status: "exited", ended_at: iso(120) }),
      extra({ id: "tsess_new", agent_type: "claude-code", started_at: iso(120) }),
      extra({ id: "tsess_late", tmux_name: "ro-late", started_at: iso(90) }),
    ];
    const { tabs } = buildAgentTabs(initialAgentTabs, changed, []);
    expect(tabs.map((t) => t.key)).toEqual(["ro-main", "ro-k3f9", "ro-late"]);
    expect(tabs[1]?.session?.id).toBe("tsess_new");
  });

  it("keeps the main tab when its agent has ended, and drops an ended extra one", () => {
    const sessions = [
      main({ status: "exited", ended_at: iso(50) }),
      extra({ status: "exited", ended_at: iso(80) }),
    ];
    expect(keys(initialAgentTabs, sessions)).toEqual(["ro-main:exited"]);
  });

  it("selects the first tab when nothing, or a tab that is gone, is selected", () => {
    const sessions = [main(), extra()];
    expect(buildAgentTabs(initialAgentTabs, sessions, []).selected?.key).toBe("ro-main");
    const gone = run([{ type: "select", key: "ro-zzzz" }]);
    expect(buildAgentTabs(gone, sessions, []).selected?.key).toBe("ro-main");
    const chosen = run([{ type: "select", key: "ro-k3f9" }]);
    expect(buildAgentTabs(chosen, sessions, []).selected?.key).toBe("ro-k3f9");
  });

  it("shows requests from elsewhere: a pending start as a new tab, a refusal on its tab", () => {
    const sessions = [main()];
    const refused = req({
      id: "treq_2",
      kind: "restart",
      tmux_name: "ro-main",
      session_id: "tsess_main",
      state: "refused",
      reason: "stale",
      detail: "refresh and try again",
    });
    const { tabs } = buildAgentTabs(initialAgentTabs, sessions, [req(), refused]);
    expect(tabs.map((t) => `${t.key}:${t.state}`)).toEqual(["ro-main:live", "new:treq_1:pending"]);
    expect(tabs[0]?.failed?.request.id).toBe("treq_2");
    const dismissed = run([{ type: "dismiss", requestId: "treq_2" }]);
    expect(buildAgentTabs(dismissed, sessions, [refused]).tabs[0]?.failed).toBeNull();
  });

  it("hides a refusal older than the tab's current agent", () => {
    const sessions = [main({ started_at: iso(300) })];
    const old = req({ kind: "restart", tmux_name: "ro-main", state: "refused", at: iso(200) });
    expect(buildAgentTabs(initialAgentTabs, sessions, [old]).tabs[0]?.failed).toBeNull();
  });
});

describe("a new agent from this page", () => {
  const sessions = [main()];
  const sent: AgentTabsAction = {
    type: "sent",
    request: req(),
    sessions,
    nowMs: T0 + 100_000,
    select: true,
  };

  it("opens a selected Starting tab at once, before any poll", () => {
    const state = run([sent]);
    const { tabs, selected } = buildAgentTabs(state, sessions, []);
    expect(tabs.map((t) => `${t.key}:${t.state}`)).toEqual(["ro-main:live", "new:treq_1:pending"]);
    expect(selected?.key).toBe("new:treq_1");
    expect(selected?.pending?.id).toBe("treq_1");
  });

  it("becomes the agent's tab, still selected, when the worker starts it", () => {
    const started = [main(), extra({ started_at: iso(101) })];
    // The request leaves the list once announced, perhaps a poll before the session shows.
    const state = run([sent, polled(sessions, [req()]), polled(sessions), polled(started)]);
    const { tabs, selected } = buildAgentTabs(state, started, []);
    expect(tabs.map((t) => `${t.key}:${t.state}`)).toEqual(["ro-main:live", "ro-k3f9:live"]);
    expect(selected?.key).toBe("ro-k3f9");
    expect(state.tracked).toEqual([]);
  });

  it("does not steal the selection if another tab was chosen meanwhile", () => {
    const started = [main(), extra({ started_at: iso(101) })];
    const state = run([sent, { type: "select", key: "ro-main" }, polled(started)]);
    expect(buildAgentTabs(state, started, []).selected?.key).toBe("ro-main");
  });

  it("shows the worker's refusal on its tab, and keeps it after the control plane forgets it", () => {
    const refused = req({ state: "refused", reason: "bad_directory", detail: "no such folder" });
    const state = run([sent, polled(sessions, [refused]), polled(sessions, [])]);
    const tab = buildAgentTabs(state, sessions, []).tabs[1];
    expect(tab?.state).toBe("refused");
    expect(tab?.failed?.request.detail).toBe("no such folder");
    const closed = agentTabsReducer(state, { type: "close", key: "new:treq_1" });
    expect(keys(closed, sessions, [refused])).toEqual(["ro-main:live"]);
  });

  it("says when the worker never answered, and still completes if it answers late", () => {
    const quiet = run([sent, polled(sessions, [], T0 + 100_000 + NO_ANSWER_MS + 1)]);
    expect(keys(quiet, sessions)).toEqual(["ro-main:live", "new:treq_1:lost"]);
    // A lost request no longer counts as pending for "+ Agent".
    expect(requestsInView(quiet, [], sessions)).toEqual([]);
    const late = [main(), extra({ started_at: iso(150) })];
    const done = agentTabsReducer(quiet, polled(late, [], T0 + 160_000));
    expect(keys(done, late)).toEqual(["ro-main:live", "ro-k3f9:live"]);
  });

  it("keeps the tab of an agent that exited at once, to offer Start again", () => {
    const exitedAtOnce = [
      main(),
      extra({ started_at: iso(101), status: "exited", ended_at: iso(103) }),
    ];
    const state = run([sent, polled(exitedAtOnce)]);
    const { selected } = buildAgentTabs(state, exitedAtOnce, []);
    expect(selected?.key).toBe("ro-k3f9");
    expect(selected?.state).toBe("exited");
  });
});

describe("which session a request became", () => {
  const sent = (request: TerminalRequest, sessions: TerminalSession[], nowMs = T0 + 100_000) =>
    ({ type: "sent", request, sessions, nowMs, select: true }) as AgentTabsAction;
  const selectedAfter = (actions: AgentTabsAction[], sessions: TerminalSession[]) =>
    buildAgentTabs(run(actions), sessions, []).selected?.key;

  it("takes the session in the folder asked for when two browsers start the same agent", () => {
    const theirs = extra({
      id: "tsess_b",
      tmux_name: "ro-bbbb",
      workspace_dir: "/home/me/blog",
      started_at: iso(101),
    });
    const mine = extra({ started_at: iso(102) });
    const both = [main(), theirs, mine];
    expect(selectedAfter([sent(req(), [main()]), polled(both)], both)).toBe("ro-k3f9");
  });

  it("does not take another browser's session for a folder asked for with ~/", () => {
    // ~/blog is /home/me/blog, not the /home/me/projects/blog another browser
    // started; with the worker's home unknown, a ~/ folder matches nothing.
    const theirs = extra({
      id: "tsess_b",
      tmux_name: "ro-bbbb",
      workspace_dir: "/home/me/projects/blog",
      started_at: iso(101),
    });
    const sessions = [main(), theirs];
    const home = req({ directory: "~/blog" });
    const state = run([sent(home, [main()]), polled(sessions, [home])]);
    expect(state.tracked.map((t) => t.request.id)).toEqual(["treq_1"]);
    expect(buildAgentTabs(state, sessions, [home]).selected?.key).toBe("new:treq_1");
    // Once the control plane forgets it, it shows as unanswered.
    const lost = agentTabsReducer(state, polled(sessions, [], T0 + 100_000 + NO_ANSWER_MS + 1));
    expect(buildAgentTabs(lost, sessions, []).selected?.state).toBe("lost");
  });

  it("is not the same agent started in another folder by another browser", () => {
    const theirs = extra({
      id: "tsess_b",
      tmux_name: "ro-bbbb",
      workspace_dir: "/home/me/projects/blog",
      started_at: iso(99),
    });
    const sessions = [main(), theirs];
    const state = run([sent(req(), [main()]), polled(sessions, [req()])]);
    expect(state.tracked.map((t) => t.request.id)).toEqual(["treq_1"]);
    expect(state.completed).toEqual([]);
    const { selected } = buildAgentTabs(state, sessions, [req()]);
    expect(selected?.key).toBe("new:treq_1");
    expect(selected?.state).toBe("pending");
    // The worker refuses this page's request later: the refusal shows.
    const refusal = req({ state: "refused", reason: "folder_in_use", at: iso(103) });
    const refused = agentTabsReducer(state, polled(sessions, [refusal]));
    const after = buildAgentTabs(refused, sessions, [refusal]).selected;
    expect(after?.key).toBe("new:treq_1");
    expect(after?.state).toBe("refused");
    expect(after?.failed?.request.reason).toBe("folder_in_use");
  });

  it("does not take a session in another folder for a request never answered", () => {
    const at = T0 + 100_000;
    const lost = run([sent(req(), [main()], at), polled([main()], [], at + NO_ANSWER_MS + 1)]);
    expect(lost.tracked[0]?.lost).toBe(true);
    const elsewhere = [
      main(),
      extra({ id: "tsess_b", tmux_name: "ro-bbbb", workspace_dir: "/home/me/projects/blog" }),
    ];
    const later = agentTabsReducer(lost, polled(elsewhere, [], at + NO_ANSWER_MS + 2));
    expect(later.tracked.map((t) => [t.request.id, t.lost])).toEqual([["treq_1", true]]);
    expect(buildAgentTabs(later, elsewhere, []).selected?.key).toBe("new:treq_1");
  });

  it("is not the main tab started again, another agent, or a tab that was running", () => {
    const endedMain = main({ status: "exited", ended_at: iso(50) });
    const running = extra({
      id: "tsess_run",
      tmux_name: "ro-runn",
      workspace_dir: "/home/me/x",
      started_at: iso(10),
    });
    const before = [endedMain, running];
    const notMine = [
      endedMain,
      main({ id: "tsess_main2", agent_type: "codex", started_at: iso(101) }),
      { ...running, status: "exited" as const, ended_at: iso(101) },
      extra({
        id: "tsess_run2",
        tmux_name: "ro-runn",
        workspace_dir: "/home/me/x",
        started_at: iso(101),
      }),
      extra({
        id: "tsess_cc",
        tmux_name: "ro-cccc",
        agent_type: "claude-code",
        started_at: iso(101),
      }),
    ];
    const state = run([sent(req(), before), polled(notMine)]);
    expect(state.tracked.map((t) => t.request.id)).toEqual(["treq_1"]);
    expect(buildAgentTabs(state, notMine, []).selected?.key).toBe("new:treq_1");
    const mine = [...notMine, extra({ started_at: iso(102) })];
    expect(buildAgentTabs(agentTabsReducer(state, polled(mine)), mine, []).selected?.key).toBe(
      "ro-k3f9",
    );
  });

  it("completes a restart only with a new session in its own tab", () => {
    const both = [main(), extra()];
    const restart = req({
      id: "treq_r",
      kind: "restart",
      agent_type: "codex",
      directory: "",
      session_id: "tsess_k3f9",
      tmux_name: "ro-k3f9",
    });
    const elsewhere = [
      ...both,
      extra({ id: "tsess_z", tmux_name: "ro-zzzz", started_at: iso(101) }),
    ];
    const waiting = run([polled(both), sent(restart, both), polled(elsewhere)]);
    expect(waiting.tracked.map((t) => t.request.id)).toEqual(["treq_r"]);
    const replaced = [
      main(),
      extra({ status: "exited", ended_at: iso(102) }),
      extra({ id: "tsess_new", started_at: iso(102) }),
    ];
    expect(agentTabsReducer(waiting, polled(replaced)).tracked).toEqual([]);
  });

  it("is lost only after NO_ANSWER_MS, and found again when the control plane lists it", () => {
    const at = T0 + 100_000;
    const edge = run([sent(req(), [main()], at), polled([main()], [], at + NO_ANSWER_MS)]);
    expect(edge.tracked[0]?.lost).toBe(false);
    const lost = agentTabsReducer(edge, polled([main()], [], at + NO_ANSWER_MS + 1));
    expect(lost.tracked[0]?.lost).toBe(true);
    const listed = agentTabsReducer(lost, polled([main()], [req()], at + NO_ANSWER_MS + 2));
    expect(listed.tracked[0]?.lost).toBe(false);
    expect(keys(listed, [main()], [req()])).toEqual(["ro-main:live", "new:treq_1:pending"]);
  });

  it("shows no Starting tab beside the agent's own once it runs, though still listed", () => {
    const started = [main(), extra({ started_at: iso(101) })];
    const state = run([sent(req(), [main()]), polled(started, [req()])]);
    expect(keys(state, started, [req()])).toEqual(["ro-main:live", "ro-k3f9:live"]);
    expect(state.completed).toEqual(["treq_1"]);
    expect(requestsInView(state, [req()], started)).toEqual([]);
    expect(agentTabsReducer(state, polled(started)).completed).toEqual([]);
  });

  it("shows no Starting tab for another browser's start once its agent runs", () => {
    const theirs = req({ id: "treq_theirs" });
    expect(keys(initialAgentTabs, [main()], [theirs])).toEqual([
      "ro-main:live",
      "new:treq_theirs:pending",
    ]);
    const started = [main(), extra({ started_at: iso(101) })];
    expect(keys(initialAgentTabs, started, [theirs])).toEqual(["ro-main:live", "ro-k3f9:live"]);
    // An older session in that folder is not the one it started.
    const older = [main(), extra({ started_at: iso(50) })];
    expect(keys(initialAgentTabs, older, [theirs])).toEqual([
      "ro-main:live",
      "ro-k3f9:live",
      "new:treq_theirs:pending",
    ]);
  });
});

describe("the request a session names (D-051)", () => {
  const sent = (request: TerminalRequest, sessions: TerminalSession[], nowMs = T0 + 100_000) =>
    ({ type: "sent", request, sessions, nowMs, select: true }) as AgentTabsAction;

  it("finds the session its request started, though the folder reads differently", () => {
    // Asked for with ~/, resolved by the worker through a symlink: no folder
    // match could tie them, the id does.
    const home = req({ directory: "~/blog" });
    const mine = extra({
      workspace_dir: "/srv/data/blog",
      start_request_id: "treq_1",
      started_at: iso(101),
    });
    const sessions = [main(), mine];
    const state = run([sent(home, [main()]), polled(sessions, [home])]);
    expect(state.tracked).toEqual([]);
    expect(state.completed).toEqual(["treq_1"]);
    const { tabs, selected } = buildAgentTabs(state, sessions, [home]);
    expect(selected?.key).toBe("ro-k3f9");
    expect(tabs.map((t) => `${t.key}:${t.state}`)).toEqual(["ro-main:live", "ro-k3f9:live"]);
  });

  it("is not a session another request started, though agent and folder match", () => {
    const theirs = extra({ start_request_id: "treq_theirs", started_at: iso(101) });
    const sessions = [main(), theirs];
    const state = run([sent(req(), [main()]), polled(sessions, [req()])]);
    expect(state.tracked.map((t) => t.request.id)).toEqual(["treq_1"]);
    expect(state.completed).toEqual([]);
    expect(buildAgentTabs(state, sessions, [req()]).selected?.key).toBe("new:treq_1");
  });

  it("prefers the session that names it over an older one that only matches agent and folder", () => {
    // One found on reconnect (no request named), in the folder asked for and
    // started first; the one the worker started, through a symlink.
    const unnamed = extra({ id: "tsess_old", tmux_name: "ro-old", started_at: iso(101) });
    const mine = extra({
      workspace_dir: "/srv/data/website",
      start_request_id: "treq_1",
      started_at: iso(102),
    });
    const sessions = [main(), unnamed, mine];
    const state = run([sent(req(), [main()]), polled(sessions, [req()])]);
    expect(state.tracked).toEqual([]);
    expect(buildAgentTabs(state, sessions, [req()]).selected?.key).toBe("ro-k3f9");
  });

  it("matches agent and folder only for a session that names no request", () => {
    const unnamed = extra({ start_request_id: "", started_at: iso(101) });
    const sessions = [main(), unnamed];
    const state = run([sent(req(), [main()]), polled(sessions, [req()])]);
    expect(state.tracked).toEqual([]);
    expect(buildAgentTabs(state, sessions, [req()]).selected?.key).toBe("ro-k3f9");
    // In another folder, it is not this request's, as before.
    const elsewhere = [
      main(),
      extra({ workspace_dir: "/home/me/projects/blog", started_at: iso(101) }),
    ];
    const waiting = run([sent(req(), [main()]), polled(elsewhere, [req()])]);
    expect(waiting.tracked.map((t) => t.request.id)).toEqual(["treq_1"]);
  });

  it("hides another browser's start once a session names it, whatever its folder", () => {
    const theirs = req({ id: "treq_theirs", directory: "~/blog" });
    const started = [
      main(),
      extra({
        workspace_dir: "/srv/data/blog",
        start_request_id: "treq_theirs",
        started_at: iso(101),
      }),
    ];
    expect(keys(initialAgentTabs, started, [theirs])).toEqual(["ro-main:live", "ro-k3f9:live"]);
    // A session that names another request does not hide it.
    const other = [main(), extra({ start_request_id: "treq_else", started_at: iso(101) })];
    expect(keys(initialAgentTabs, other, [req({ id: "treq_theirs" })])).toEqual([
      "ro-main:live",
      "ro-k3f9:live",
      "new:treq_theirs:pending",
    ]);
  });

  it("completes a restart with the session that names it, not another browser's", () => {
    const both = [main(), extra()];
    const restart = req({
      id: "treq_r",
      kind: "restart",
      directory: "",
      session_id: "tsess_k3f9",
      tmux_name: "ro-k3f9",
    });
    const theirs = [
      main(),
      extra({ status: "exited", ended_at: iso(102) }),
      extra({ id: "tsess_theirs", start_request_id: "treq_other", started_at: iso(102) }),
    ];
    const waiting = run([polled(both), sent(restart, both), polled(theirs)]);
    expect(waiting.tracked.map((t) => t.request.id)).toEqual(["treq_r"]);
    const mine = [
      ...theirs,
      extra({ id: "tsess_mine", start_request_id: "treq_r", started_at: iso(103) }),
    ];
    expect(agentTabsReducer(waiting, polled(mine)).tracked).toEqual([]);
  });
});

describe("tabs whose agent ends", () => {
  const both = [main(), extra()];
  const ended = [main(), extra({ status: "exited", ended_at: iso(150) })];

  it("keeps an extra tab whose agent exited by itself, until closed", () => {
    const state = run([polled(both), polled(ended)]);
    expect(keys(state, ended)).toEqual(["ro-main:live", "ro-k3f9:exited"]);
    const closed = agentTabsReducer(state, { type: "close", key: "ro-k3f9" });
    expect(keys(closed, ended)).toEqual(["ro-main:live"]);
  });

  it("closes the tab of an agent this page ended", () => {
    const end = req({
      id: "treq_end",
      kind: "end",
      agent_type: "",
      directory: "",
      session_id: "tsess_k3f9",
      tmux_name: "ro-k3f9",
    });
    const state = run([
      polled(both),
      { type: "sent", request: end, sessions: both, nowMs: T0 + 140_000, select: false },
    ]);
    expect(buildAgentTabs(state, both, []).tabs[1]?.pending?.id).toBe("treq_end");
    const after = agentTabsReducer(state, polled(ended));
    expect(keys(after, ended)).toEqual(["ro-main:live"]);
    expect(after.tracked).toEqual([]);
  });

  it("keeps the tab of an agent that exits by itself after its End was refused", () => {
    const end = req({
      id: "treq_end",
      kind: "end",
      agent_type: "",
      directory: "",
      session_id: "tsess_k3f9",
      tmux_name: "ro-k3f9",
    });
    const refused = { ...end, state: "refused" as const, reason: "stale" };
    const state = run([
      polled(both),
      { type: "sent", request: end, sessions: both, nowMs: T0 + 140_000, select: false },
      polled(both, [refused]),
    ]);
    expect(state.endedByMe).toEqual([]);
    const after = agentTabsReducer(state, polled(ended, [refused]));
    expect(keys(after, ended, [refused])).toEqual(["ro-main:live", "ro-k3f9:exited"]);
  });

  it("does not keep a tab that was ended before the page opened", () => {
    expect(keys(run([polled(ended)]), ended)).toEqual(["ro-main:live"]);
  });

  it("shows a switch in progress, not an exit, between the old agent ending and the new one", () => {
    const sw = req({
      id: "treq_sw",
      kind: "restart",
      agent_type: "claude-code",
      directory: "",
      session_id: "tsess_k3f9",
      tmux_name: "ro-k3f9",
    });
    const state = run([
      polled(both),
      { type: "sent", request: sw, sessions: both, nowMs: T0 + 140_000, select: false },
      polled(ended, [sw]),
    ]);
    expect(keys(state, ended, [sw])).toEqual(["ro-main:live", "ro-k3f9:pending"]);
    const next = [
      ...ended,
      extra({ id: "tsess_cc", agent_type: "claude-code", started_at: iso(151) }),
    ];
    const done = agentTabsReducer(state, polled(next));
    expect(keys(done, next)).toEqual(["ro-main:live", "ro-k3f9:live"]);
    expect(done.kept).toEqual([]);
    expect(done.tracked).toEqual([]);
  });
});

describe("dismissed refusals in storage", () => {
  const memory = () => {
    const items = new Map<string, string>();
    return {
      items,
      getItem: (k: string) => items.get(k) ?? null,
      setItem: (k: string, v: string) => void items.set(k, v),
      removeItem: (k: string) => void items.delete(k),
    };
  };

  it("round-trips the ids, and removes the key when none are left", () => {
    const s = memory();
    writeDismissed(s, dismissedKey("worker_a"), ["treq_1", "treq_2"]);
    expect(readDismissed(s, "ro.workspace.dismissed.worker_a")).toEqual(["treq_1", "treq_2"]);
    writeDismissed(s, dismissedKey("worker_a"), []);
    expect(s.items.size).toBe(0);
  });

  it("reads junk, a missing key, or storage that throws as nothing dismissed", () => {
    const s = memory();
    s.setItem("k", "{not json");
    expect(readDismissed(s, "k")).toEqual([]);
    s.setItem("k", JSON.stringify(["treq_1", 7, null]));
    expect(readDismissed(s, "k")).toEqual(["treq_1"]);
    expect(readDismissed(null, "k")).toEqual([]);
    const throwing = {
      getItem: () => {
        throw new Error("SecurityError");
      },
      setItem: () => {
        throw new Error("QuotaExceededError");
      },
      removeItem: () => {},
    };
    expect(readDismissed(throwing, "k")).toEqual([]);
    expect(() => writeDismissed(throwing, "k", ["treq_1"])).not.toThrow();
  });
});

describe("requestsForActivity", () => {
  it("keeps a dismissed refusal in the history, and the page's own the server forgot", () => {
    const refused = req({ state: "refused", detail: "no such folder" });
    const mine = req({ id: "treq_mine", state: "refused" });
    const state = run([
      { type: "sent", request: mine, sessions: [], nowMs: T0, select: false },
      { type: "dismiss", requestId: refused.id },
    ]);
    expect(requestsInView(state, [refused], []).map((r) => r.id)).toEqual(["treq_mine"]);
    expect(requestsForActivity(state, [refused]).map((r) => r.id)).toEqual(["treq_1", "treq_mine"]);
  });
});

describe("latestInSlot", () => {
  it("prefers the live session, else the one that ended last", () => {
    const old = extra({ id: "tsess_old", status: "exited", started_at: iso(0), ended_at: iso(10) });
    const newer = extra({
      id: "tsess_newer",
      status: "exited",
      started_at: iso(20),
      ended_at: iso(30),
    });
    expect(latestInSlot([old, newer], "ro-k3f9")?.id).toBe("tsess_newer");
    expect(latestInSlot([old, extra(), newer], "ro-k3f9")?.id).toBe("tsess_k3f9");
    expect(latestInSlot([old], "ro-zzzz")).toBeNull();
  });
});

describe("addAgentBlock", () => {
  const sessions = [main(), extra()];

  it("is null while there is room", () => {
    expect(addAgentBlock(worker(), sessions, [])).toBeNull();
  });

  it("says when the machine is offline or predates parallel agents", () => {
    expect(addAgentBlock(worker({ status: "offline" }), sessions, [])?.reason).toBe("offline");
    const old = worker({
      capabilities: {
        agents: ["claude-code"],
        features: ["pty", "tmux"],
        cpu_count: 4,
        memory_bytes: 0,
      },
      max_terminal_sessions: null,
    });
    expect(addAgentBlock(old, sessions, [])).toEqual({
      reason: "not_supported",
      text: "Update this worker to run agents in parallel",
    });
  });

  it("counts starts on their way against the limit", () => {
    expect(
      addAgentBlock(worker(), [...sessions, extra({ id: "x", tmux_name: "ro-xxxx" })], []),
    ).toEqual({
      reason: "limit",
      text: "3 of 3 agents running, the most this machine allows",
    });
    const startingAgain = req({ kind: "restart", session_id: "tsess_gone", tmux_name: "ro-gone" });
    const gone = extra({
      id: "tsess_gone",
      tmux_name: "ro-gone",
      status: "exited",
      ended_at: iso(70),
    });
    expect(addAgentBlock(worker(), [...sessions, gone], [startingAgain])?.reason).toBe("limit");
  });

  it("allows one new tab at a time", () => {
    expect(addAgentBlock(worker({ max_terminal_sessions: 8 }), sessions, [req()])?.reason).toBe(
      "starting",
    );
  });

  it("has no limit when the worker sent none", () => {
    expect(addAgentBlock(worker({ max_terminal_sessions: null }), sessions, [])).toBeNull();
  });
});

describe("startAgainBlock", () => {
  const ended = extra({ status: "exited", ended_at: iso(80) });

  it("is null when the agent can start again", () => {
    expect(startAgainBlock(ended, worker(), [main(), ended], [])).toBeNull();
  });

  it("names what stands in the way", () => {
    expect(startAgainBlock(ended, worker({ status: "offline" }), [ended], [])).toBe(
      "This machine is offline",
    );
    const noCodex = worker({
      capabilities: {
        agents: ["claude-code"],
        features: ["parallel_terminals"],
        cpu_count: 1,
        memory_bytes: 0,
      },
    });
    expect(startAgainBlock(ended, noCodex, [ended], [])).toBe(
      "Codex is not installed on this machine",
    );
    const pending = req({ kind: "restart", tmux_name: "ro-k3f9", session_id: ended.id });
    expect(startAgainBlock(ended, worker(), [ended], [pending])).toBe(
      "A request for this tab is in progress",
    );
    const full = [
      main(),
      extra({ id: "a", tmux_name: "ro-aaaa" }),
      extra({ id: "b", tmux_name: "ro-bbbb", workspace_dir: "/srv/b" }),
      ended,
    ];
    expect(startAgainBlock(ended, worker(), full, [])).toBe(
      "3 of 3 agents running, the most this machine allows",
    );
    const sameFolder = main({ workspace_dir: "/home/me/projects" });
    expect(startAgainBlock(ended, worker(), [sameFolder, ended], [])).toBe(
      "Claude Code is running in projects",
    );
  });
});

describe("the Home tab (D-046)", () => {
  const home = (over: Partial<TerminalSession> = {}): TerminalSession => ({
    id: "tsess_home",
    tmux_name: "ro-home",
    slot: "home",
    agent_type: "claude-code",
    workspace_dir: "/home/me/projects",
    status: "running",
    start_request_id: "treq_home",
    title: null,
    started_at: iso(30),
    ended_at: null,
    ...over,
  });
  const startHome = req({
    id: "treq_home",
    agent_type: "claude-code",
    directory: "",
    tmux_name: "ro-home",
  });
  const homeWorker = worker({ home_agent: true });

  it("is pinned first, before the main tab and those that started earlier", () => {
    const sessions = [extra({ started_at: iso(-60) }), main(), home()];
    const tabs = buildAgentTabs(run([polled(sessions)]), sessions, []).tabs;
    expect(tabs.map((t) => `${t.key}:${t.slot}`)).toEqual([
      "ro-home:home",
      "ro-main:main",
      "ro-k3f9:extra",
    ]);
  });

  it("opens a Starting tab first, and becomes the Home tab when the worker starts it", () => {
    const sessions = [main(), extra()];
    const sent: AgentTabsAction = {
      type: "sent",
      request: startHome,
      sessions,
      nowMs: T0 + 100_000,
      select: true,
    };
    const state = run([sent]);
    const { tabs, selected } = buildAgentTabs(state, sessions, [startHome]);
    expect(tabs.map((t) => `${t.key}:${t.state}:${t.slot}`)).toEqual([
      "ro-home:pending:home",
      "ro-main:live:main",
      "ro-k3f9:live:extra",
    ]);
    expect(selected?.key).toBe("ro-home");

    const started = [...sessions, home({ started_at: iso(101) })];
    const done = agentTabsReducer(state, polled(started));
    expect(done.tracked).toEqual([]);
    expect(keys(done, started)).toEqual(["ro-home:live", "ro-main:live", "ro-k3f9:live"]);
    expect(buildAgentTabs(done, started, []).selected?.key).toBe("ro-home");
  });

  it("stays as a tab when its agent exits by itself, and closes when this page ends it", () => {
    const live = [main(), home()];
    const exited = [main(), home({ status: "exited", ended_at: iso(150) })];
    const kept = run([polled(live), polled(exited)]);
    expect(keys(kept, exited)).toEqual(["ro-home:exited", "ro-main:live"]);
    const end = req({
      id: "treq_end",
      kind: "end",
      agent_type: "",
      directory: "",
      session_id: "tsess_home",
      tmux_name: "ro-home",
    });
    const ended = run([
      polled(live),
      { type: "sent", request: end, sessions: live, nowMs: T0 + 140_000, select: false },
      polled(exited),
    ]);
    expect(keys(ended, exited)).toEqual(["ro-main:live"]);
  });

  it("is offered as Start Home only where the worker can run one and none is shown", () => {
    const sessions = [main()];
    const none = buildAgentTabs(run([polled(sessions)]), sessions, []).tabs;
    expect(startHomeOffer(homeWorker, none, sessions, [])).toEqual({ block: null });
    expect(startHomeOffer(worker(), none, sessions, [])).toBeNull();
    expect(startHomeOffer(worker({ home_agent: false }), none, sessions, [])).toBeNull();
    expect(startHomeOffer({ ...homeWorker, status: "offline" }, none, sessions, [])).toBeNull();
    const withHome = [main(), home()];
    const tabs = buildAgentTabs(run([polled(withHome)]), withHome, []).tabs;
    expect(startHomeOffer(homeWorker, tabs, withHome, [])).toBeNull();
    // At the limit it is offered, disabled, with why.
    const full = [main(), extra(), extra({ id: "tsess_b", tmux_name: "ro-bbbb" })];
    const fullTabs = buildAgentTabs(run([polled(full)]), full, []).tabs;
    expect(startHomeOffer(homeWorker, fullTabs, full, [])?.block?.reason).toBe("limit");
  });

  it("does not take the folder of any other agent", () => {
    const sessions = [main({ status: "exited", ended_at: iso(10) }), home()];
    expect(startAgainBlock(sessions[0]!, worker(), sessions, [])).toBeNull();
    const ended = home({ status: "exited", ended_at: iso(50) });
    expect(startAgainBlock(ended, worker(), [main(), ended], [])).toBeNull();
  });

  it("labels the agents Home opened, and remembers them once the request is gone", () => {
    const open = req({ id: "treq_byhome", requested_by: "home" });
    const sessions = [main(), home()];
    const asked = run([polled(sessions, [open])]);
    expect(asked.byHome).toEqual(["treq_byhome"]);
    const pendingTab = buildAgentTabs(asked, sessions, [open]).tabs.find(
      (t) => t.key === "new:treq_byhome",
    );
    expect(pendingTab?.byHome).toBe(true);

    const started = [...sessions, extra({ start_request_id: "treq_byhome", started_at: iso(101) })];
    const done = agentTabsReducer(asked, polled(started));
    const tabs = buildAgentTabs(done, started, []).tabs;
    expect(tabs.map((t) => `${t.key}:${t.byHome}`)).toEqual([
      "ro-home:false",
      "ro-main:false",
      "ro-k3f9:true",
    ]);
    // The owner's own starts are not remembered.
    expect(run([polled(sessions, [req()])]).byHome).toEqual([]);
  });

  it("lists the end requests waiting for the owner", () => {
    const awaiting = req({
      id: "treq_ask",
      kind: "end",
      session_id: "tsess_k3f9",
      tmux_name: "ro-k3f9",
      state: "awaiting_owner",
      requested_by: "home",
      end_reason: "finished",
    });
    expect(homeEndRequests([req(), awaiting]).map((r) => r.id)).toEqual(["treq_ask"]);
    // It holds nothing up: the tab is neither pending nor busy.
    const sessions = [main(), extra()];
    const tab = buildAgentTabs(run([polled(sessions, [awaiting])]), sessions, [awaiting]).tabs[1];
    expect(tab?.pending).toBeNull();
    expect(tab?.failed).toBeNull();
    expect(
      startAgainBlock(
        extra({ status: "exited", ended_at: iso(90) }),
        worker(),
        [main()],
        [awaiting],
      ),
    ).toBeNull();
  });
});
