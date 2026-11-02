// The agent tabs over a worker's terminal (D-035, spec §4.9): which tabs
// exist, in what order, which is selected, and what each is waiting for.
// The control plane answers a command with 202 (sent, not done); the result
// shows up in the next polls, as a new session or as a refusal in the
// worker's terminal_requests. This file turns those polls into tabs. It is
// pure, so the transitions are tested without a browser.

import type { TerminalRequest, TerminalSession, Worker } from "@ro/api-client";

import { HOME_TMUX, formatAgentLabel } from "./agents";
import { folderInUse, sameFolder } from "./agent-folders";

/** The feature both sides list when a worker can run agents in parallel. */
export const PARALLEL_FEATURE = "parallel_terminals";

/**
 * How long a request may go unanswered before the tab says so. The control
 * plane forgets a pending request after 30 s; the rest is the poll's slack.
 */
export const NO_ANSWER_MS = 40_000;

/** How many ended sessions this page remembers ending. */
const ENDED_MEMORY = 50;

export type AgentTabState = "live" | "exited" | "pending" | "refused" | "lost";

export interface AgentTab {
  /** The tmux name of the slot, or `new:<request id>` for an agent not started yet. */
  key: string;
  tmuxName: string | null;
  slot: TerminalSession["slot"];
  /** The slot's newest session: the live one, else the one that ended last. */
  session: TerminalSession | null;
  agentType: string;
  directory: string;
  state: AgentTabState;
  /** A request for this tab still waiting for the worker. */
  pending: TerminalRequest | null;
  /** The worker's refusal, or a request it never answered (lost), until dismissed. */
  failed: { request: TerminalRequest; lost: boolean } | null;
  /** The Home agent opened it (D-046), as far as this browser has seen. */
  byHome: boolean;
}

/** A request this page sent, followed until the polls show its result. */
export interface TrackedRequest {
  /** The latest copy: the 202's, then the control plane's. */
  request: TerminalRequest;
  sentAtMs: number;
  /** Session ids, and slots with a live agent, when it was sent. */
  knownSessions: string[];
  liveSlots: string[];
  /** Neither done nor refused after NO_ANSWER_MS. */
  lost: boolean;
}

export interface AgentTabsState {
  /** The selected tab's key; null, or a key no tab has, selects the first. */
  selected: string | null;
  tracked: TrackedRequest[];
  /** Extra slots whose agent exited by itself while shown: kept, to offer Start again. */
  kept: string[];
  /** Sessions this page asked to end: their tabs close rather than stay. */
  endedByMe: string[];
  /** Refusals the user dismissed. */
  dismissed: string[];
  /** The page's own requests seen done while the control plane still lists them. */
  completed: string[];
  /** Slots with a live agent at the last poll; null before the first. */
  liveSlots: string[] | null;
  /**
   * Start requests the Home agent made, seen in the polls (D-046). The
   * control plane forgets a request once it is done, and a session does not
   * say who started it, so "by Home" lasts as long as this list.
   */
  byHome: string[];
}

/** Where a browser keeps the refusals dismissed on a worker's page, a convenience (D-031). */
export function dismissedKey(workerId: string): string {
  return `ro.workspace.dismissed.${workerId}`;
}

/** Where it keeps the start requests the Home agent made, kept the same way. */
export function byHomeKey(workerId: string): string {
  return `ro.workspace.by-home.${workerId}`;
}

/** The request ids stored, or none: storage may be missing, blocked or hold junk. */
export function readDismissed(storage: Pick<Storage, "getItem"> | null, key: string): string[] {
  try {
    const parsed: unknown = JSON.parse(storage?.getItem(key) ?? "[]");
    return Array.isArray(parsed)
      ? parsed.filter((id): id is string => typeof id === "string").slice(-ENDED_MEMORY)
      : [];
  } catch {
    return [];
  }
}

/** Stores them; without storage they last as long as the page. */
export function writeDismissed(
  storage: Pick<Storage, "setItem" | "removeItem"> | null,
  key: string,
  ids: string[],
): void {
  try {
    if (ids.length === 0) storage?.removeItem(key);
    else storage?.setItem(key, JSON.stringify(ids.slice(-ENDED_MEMORY)));
  } catch {
    // Private windows and blocked site data throw.
  }
}

export const initialAgentTabs: AgentTabsState = {
  selected: null,
  tracked: [],
  kept: [],
  endedByMe: [],
  dismissed: [],
  completed: [],
  liveSlots: null,
  byHome: [],
};

export type AgentTabsAction =
  | { type: "polled"; sessions: TerminalSession[]; requests: TerminalRequest[]; nowMs: number }
  | {
      type: "sent";
      request: TerminalRequest;
      sessions: TerminalSession[];
      nowMs: number;
      /** Select the tab the request is for. */
      select: boolean;
    }
  | { type: "select"; key: string }
  /** Hide a refusal, or a request the worker never answered. */
  | { type: "dismiss"; requestId: string }
  /** Close a tab with no live agent: a kept slot, or a new tab that did not start. */
  | { type: "close"; key: string };

const NEW_PREFIX = "new:";

/** The tab a request is for. */
export function tabKeyOf(request: TerminalRequest): string {
  return request.tmux_name || `${NEW_PREFIX}${request.id}`;
}

/** The slot a start request asks for: the Home tab, or a new extra one. */
function startSlot(r: TerminalRequest): TerminalSession["slot"] {
  return r.tmux_name === HOME_TMUX ? "home" : "extra";
}

function liveSlotsOf(sessions: TerminalSession[]): string[] {
  return [...new Set(sessions.filter((s) => s.status === "running").map((s) => s.tmux_name))];
}

function time(at: string | null | undefined): number {
  const ms = Date.parse(at ?? "");
  return Number.isNaN(ms) ? Number.NEGATIVE_INFINITY : ms;
}

/** A slot's newest session: the live one, else the one that ended last. */
export function latestInSlot(
  sessions: TerminalSession[],
  tmuxName: string,
): TerminalSession | null {
  let latest: TerminalSession | null = null;
  for (const s of sessions) {
    if (s.tmux_name !== tmuxName) continue;
    if (s.status === "running") return s;
    if (
      latest === null ||
      time(s.ended_at) > time(latest.ended_at) ||
      (time(s.ended_at) === time(latest.ended_at) && time(s.started_at) > time(latest.started_at))
    ) {
      latest = s;
    }
  }
  return latest;
}

/**
 * Whether session s is the one request r started. A session records the
 * start or restart request that created it (D-051), and then that decides.
 * One that records none (a main session, one found on reconnect, or one
 * from before D-051) is r's only if `guess` says so.
 */
export function startedBy(
  r: TerminalRequest,
  s: TerminalSession,
  guess: (s: TerminalSession) => boolean,
): boolean {
  return s.start_request_id ? s.start_request_id === r.id : guess(s);
}

/** What a tracked request became, if the sessions show it is done. */
function completion(
  t: TrackedRequest,
  sessions: TerminalSession[],
): TerminalSession | "done" | null {
  const r = t.request;
  const fresh = sessions.filter((s) => !t.knownSessions.includes(s.id));
  switch (r.kind) {
    case "start": {
      // A new extra slot, or the Home tab: the session that names this
      // request. For one that names none, a session the page had not seen,
      // in a slot that had no live agent, running the agent asked for, in
      // the folder asked for (Home's is always the projects root): another
      // browser may start the same agent elsewhere at the same time, and
      // that session is not this one. Such a guess misses a folder the
      // worker resolved through a symlink or from ~/; the request then shows
      // as unanswered, and its agent as a tab of its own. A session that
      // names this request wins over any guess.
      const slot = startSlot(r);
      const named = fresh.find((s) => s.slot === slot && s.start_request_id === r.id);
      if (named) return named;
      const started = fresh
        .filter(
          (s) =>
            s.slot === slot &&
            startedBy(
              r,
              s,
              (s) =>
                !t.liveSlots.includes(s.tmux_name) &&
                s.agent_type === r.agent_type &&
                (slot === "home" || sameFolder(r.directory, s.workspace_dir)),
            ),
        )
        .sort((a, b) => time(a.started_at) - time(b.started_at));
      return started[0] ?? null;
    }
    case "restart": {
      const next = fresh.find((s) => startedBy(r, s, (s) => s.tmux_name === r.tmux_name));
      return next ?? null;
    }
    case "end": {
      const s = sessions.find((x) => x.id === r.session_id);
      return s === undefined || s.status === "exited" ? "done" : null;
    }
  }
  return null;
}

export function agentTabsReducer(state: AgentTabsState, action: AgentTabsAction): AgentTabsState {
  switch (action.type) {
    case "select":
      return { ...state, selected: action.key };

    case "sent": {
      const { request, sessions, nowMs } = action;
      const tracked: TrackedRequest = {
        request,
        sentAtMs: nowMs,
        knownSessions: sessions.map((s) => s.id),
        liveSlots: liveSlotsOf(sessions),
        lost: false,
      };
      return {
        ...state,
        tracked: [...state.tracked.filter((t) => t.request.id !== request.id), tracked],
        endedByMe:
          request.kind === "end"
            ? [...state.endedByMe, request.session_id].slice(-ENDED_MEMORY)
            : state.endedByMe,
        selected: action.select ? tabKeyOf(request) : state.selected,
      };
    }

    case "dismiss":
      return {
        ...state,
        tracked: state.tracked.filter((t) => t.request.id !== action.requestId),
        dismissed: state.dismissed.includes(action.requestId)
          ? state.dismissed
          : [...state.dismissed, action.requestId],
      };

    case "close": {
      if (action.key.startsWith(NEW_PREFIX)) {
        return agentTabsReducer(state, {
          type: "dismiss",
          requestId: action.key.slice(NEW_PREFIX.length),
        });
      }
      return { ...state, kept: state.kept.filter((k) => k !== action.key) };
    }

    case "polled": {
      const { sessions, requests, nowMs } = action;
      const server = new Map(requests.map((r) => [r.id, r]));
      const live = liveSlotsOf(sessions);
      const kept = new Set(state.kept);
      let selected = state.selected;

      const completed = new Set(state.completed);
      // An End refused (stale, say) did not end the agent: if it exits by
      // itself later, its tab stays like any other's.
      const notEnded = new Set<string>();

      const tracked: TrackedRequest[] = [];
      for (const t of state.tracked) {
        const listed = server.get(t.request.id);
        if (listed?.state === "refused" && listed.kind === "end") notEnded.add(listed.session_id);
        // The control plane forgets a refusal after 5 minutes; it stays
        // here until dismissed.
        const refused = (listed ?? t.request).state === "refused";
        // Done, perhaps a poll before the control plane stops listing it.
        const done = refused ? null : completion({ ...t, request: listed ?? t.request }, sessions);
        if (done === null) {
          if (listed) tracked.push({ ...t, request: listed, lost: false });
          else if (refused) tracked.push(t);
          else tracked.push(nowMs - t.sentAtMs > NO_ANSWER_MS ? { ...t, lost: true } : t);
          continue;
        }
        if (listed) completed.add(listed.id);
        if (done !== "done" && t.request.kind === "start") {
          if (selected === tabKeyOf(t.request)) selected = done.tmux_name;
          // It exited at once (not signed in, say): its tab offers Start again.
          if (done.status === "exited") kept.add(done.tmux_name);
        }
      }
      const endedByMe = state.endedByMe.filter((id) => !notEnded.has(id));

      // An extra or Home slot whose agent exited by itself stays as a tab,
      // so its exit is seen; one this page ended, or one being switched,
      // does not.
      if (state.liveSlots !== null) {
        const busy = new Set(
          [...requests, ...tracked.map((t) => t.request)]
            .filter((r) => r.state === "pending" && r.tmux_name)
            .map((r) => r.tmux_name),
        );
        for (const slot of state.liveSlots) {
          if (live.includes(slot) || busy.has(slot)) continue;
          const latest = latestInSlot(sessions, slot);
          if (!latest || latest.slot === "main" || latest.status !== "exited") continue;
          if (endedByMe.includes(latest.id)) continue;
          kept.add(slot);
        }
      }
      for (const slot of live) kept.delete(slot);

      const known = new Set([...requests.map((r) => r.id), ...tracked.map((t) => t.request.id)]);
      const byHome = [
        ...state.byHome,
        ...requests
          .filter((r) => r.requested_by === "home" && r.kind === "start")
          .map((r) => r.id)
          .filter((id) => !state.byHome.includes(id)),
      ].slice(-ENDED_MEMORY);
      return {
        selected,
        tracked,
        kept: [...kept],
        endedByMe,
        dismissed: state.dismissed.filter((id) => known.has(id)),
        completed: [...completed].filter((id) => server.has(id)),
        liveSlots: live,
        byHome,
      };
    }
  }
}

interface ShownRequest {
  request: TerminalRequest;
  lost: boolean;
}

/**
 * A start from another browser whose agent already runs: the control plane
 * stops listing it once the worker announces the session, which a poll can
 * see before the session list does, or after. Matched on the request the
 * session names, or for one that names none, on the agent and folder.
 */
function startedAlready(r: TerminalRequest, sessions: TerminalSession[]): boolean {
  return (
    r.kind === "start" &&
    r.state === "pending" &&
    sessions.some(
      (s) =>
        s.slot === startSlot(r) &&
        startedBy(
          r,
          s,
          (s) =>
            s.agent_type === r.agent_type &&
            time(s.started_at) >= time(r.at) &&
            (s.slot === "home" || sameFolder(r.directory, s.workspace_dir)),
        ),
    )
  );
}

/**
 * The page's own requests, as last seen, and every other one the control
 * plane lists, less those whose result the sessions already show.
 */
function shownRequests(
  state: AgentTabsState,
  requests: TerminalRequest[],
  sessions: TerminalSession[],
): ShownRequest[] {
  const tracked = new Set(state.tracked.map((t) => t.request.id));
  const hidden = new Set([...state.dismissed, ...state.completed]);
  return [
    ...state.tracked.map((t) => ({ request: t.request, lost: t.lost })),
    ...requests
      .filter((r) => !tracked.has(r.id) && !hidden.has(r.id) && !startedAlready(r, sessions))
      .map((r) => ({ request: r, lost: false })),
  ];
}

/**
 * The requests the control plane may still act on, or has refused: the
 * page's own, as last seen, and the rest it lists. Ones the worker never
 * answered are left out; the control plane has forgotten them.
 */
export function requestsInView(
  state: AgentTabsState,
  requests: TerminalRequest[],
  sessions: TerminalSession[],
): TerminalRequest[] {
  return shownRequests(state, requests, sessions)
    .filter((s) => !s.lost)
    .map((s) => s.request);
}

/**
 * The requests for the Activity lines: every one the control plane lists,
 * and the page's own it has since forgotten. Dismissing a refusal from its
 * tab does not take it out of the history.
 */
export function requestsForActivity(
  state: AgentTabsState,
  requests: TerminalRequest[],
): TerminalRequest[] {
  const listed = new Set(requests.map((r) => r.id));
  return [...requests, ...state.tracked.map((t) => t.request).filter((r) => !listed.has(r.id))];
}

const newest = (a: ShownRequest, b: ShownRequest) => time(b.request.at) - time(a.request.at);

/**
 * The tabs: Home pinned first (D-046), then main, then the others in the
 * order they first started, then agents still starting. A slot is a tab
 * while its agent runs, while a request for it is pending or refused, and,
 * for the main slot, always: its empty state offers to start it again
 * (§4.9).
 */
export function buildAgentTabs(
  state: AgentTabsState,
  sessions: TerminalSession[],
  requests: TerminalRequest[],
): { tabs: AgentTab[]; selected: AgentTab | null } {
  const shown = shownRequests(state, requests, sessions);
  const byHome = new Set(state.byHome);
  const slots = new Map<string, TerminalSession[]>();
  for (const s of sessions) slots.set(s.tmux_name, [...(slots.get(s.tmux_name) ?? []), s]);

  const mains = sessions
    .filter((s) => s.slot === "main")
    .sort(
      (a, b) =>
        Number(b.status === "running") - Number(a.status === "running") ||
        time(b.started_at) - time(a.started_at),
    );
  const mainSlot = mains[0]?.tmux_name ?? null;

  const slotTabs: AgentTab[] = [];
  for (const [name, list] of slots) {
    const latest = latestInSlot(list, name);
    if (latest === null) continue;
    const live = latest.status === "running";
    const forSlot = shown.filter((s) => s.request.tmux_name === name).sort(newest);
    const pending = forSlot.find((s) => s.request.state === "pending" && !s.lost)?.request ?? null;
    // A refusal older than the slot's session is about an agent gone since.
    const failed =
      forSlot.find(
        (s) =>
          (s.request.state === "refused" || s.lost) &&
          time(s.request.at) >= time(latest.started_at),
      ) ?? null;
    const wanted =
      name === mainSlot || live || pending !== null || failed !== null || state.kept.includes(name);
    if (!wanted) continue;
    slotTabs.push({
      key: name,
      tmuxName: name,
      slot: latest.slot,
      session: latest,
      agentType: latest.agent_type,
      directory: latest.workspace_dir,
      state: live ? "live" : pending ? "pending" : "exited",
      pending,
      failed,
      byHome: latest.start_request_id !== "" && byHome.has(latest.start_request_id),
    });
  }
  const firstStart = (name: string) =>
    Math.min(...(slots.get(name) ?? []).map((s) => time(s.started_at)));
  slotTabs.sort(
    (a, b) =>
      Number(b.slot === "home") - Number(a.slot === "home") ||
      Number(b.tmuxName === mainSlot) - Number(a.tmuxName === mainSlot) ||
      firstStart(a.key) - firstStart(b.key) ||
      a.key.localeCompare(b.key),
  );

  // A start of the Home tab names its slot, which has no session yet the
  // first time; it is a new tab then, pinned first like the Home tab.
  const newTabs: AgentTab[] = shown
    .filter(
      (s) =>
        s.request.kind === "start" &&
        (s.request.tmux_name === "" ||
          (s.request.tmux_name === HOME_TMUX && !slots.has(HOME_TMUX))),
    )
    .sort(
      (a, b) =>
        Number(startSlot(b.request) === "home") - Number(startSlot(a.request) === "home") ||
        time(a.request.at) - time(b.request.at),
    )
    .map(({ request, lost }) => ({
      key: tabKeyOf(request),
      tmuxName: null,
      slot: startSlot(request),
      session: null,
      agentType: request.agent_type,
      directory: request.directory,
      state: lost ? "lost" : request.state === "refused" ? "refused" : "pending",
      pending: lost || request.state !== "pending" ? null : request,
      failed: lost || request.state === "refused" ? { request, lost } : null,
      byHome: request.requested_by === "home",
    }));

  const home = newTabs.filter((t) => t.slot === "home");
  const tabs = [...home, ...slotTabs, ...newTabs.filter((t) => t.slot !== "home")];
  return { tabs, selected: tabs.find((t) => t.key === state.selected) ?? tabs[0] ?? null };
}

export interface Block {
  reason: "offline" | "not_supported" | "starting" | "limit";
  /** Short, shown beside the control. */
  text: string;
}

/** Why no command can be sent to this worker now, or null. */
export function commandsBlock(worker: Worker): Block | null {
  if (worker.status !== "online") {
    return { reason: "offline", text: "This machine is offline" };
  }
  if (!worker.capabilities.features.includes(PARALLEL_FEATURE)) {
    return { reason: "not_supported", text: "Update this worker to run agents in parallel" };
  }
  return null;
}

/** Agents running, plus requests that will add one: starts, and restarts of ended sessions. */
function agentsCounted(sessions: TerminalSession[], requests: TerminalRequest[]): number {
  const live = sessions.filter((s) => s.status === "running").length;
  const adding = requests.filter(
    (r) =>
      r.state === "pending" &&
      (r.kind === "start" ||
        (r.kind === "restart" && sessions.find((s) => s.id === r.session_id)?.status === "exited")),
  ).length;
  return live + adding;
}

function limitBlock(
  worker: Worker,
  sessions: TerminalSession[],
  requests: TerminalRequest[],
): Block | null {
  const max = worker.max_terminal_sessions;
  if (max === null || max === undefined || agentsCounted(sessions, requests) < max) return null;
  return {
    reason: "limit",
    text: `${max} of ${max} agents running, the most this machine allows`,
  };
}

/** Why "+ Agent" is disabled, or null (§4.9). */
export function addAgentBlock(
  worker: Worker,
  sessions: TerminalSession[],
  requests: TerminalRequest[],
): Block | null {
  const blocked = commandsBlock(worker);
  if (blocked) return blocked;
  // The control plane takes one new tab at a time.
  if (requests.some((r) => r.state === "pending" && r.kind === "start" && r.tmux_name === "")) {
    return { reason: "starting", text: "Another agent is starting" };
  }
  return limitBlock(worker, sessions, requests);
}

/**
 * Why an ended session cannot be started again, or null. Only a slot's
 * latest session can be, and only while nothing runs in that slot; callers
 * check that first.
 */
export function startAgainBlock(
  session: TerminalSession,
  worker: Worker,
  sessions: TerminalSession[],
  requests: TerminalRequest[],
): string | null {
  const blocked = commandsBlock(worker);
  if (blocked) return blocked.text;
  if (!worker.capabilities.agents.includes(session.agent_type)) {
    return `${formatAgentLabel(session.agent_type)} is not installed on this machine`;
  }
  if (requests.some((r) => r.state === "pending" && r.tmux_name === session.tmux_name)) {
    return "A request for this tab is in progress";
  }
  const limit = limitBlock(worker, sessions, requests);
  if (limit) return limit.text;
  // The Home tab's folder is the projects root, which holds every other.
  if (session.slot === "home" || !session.workspace_dir) return null;
  return folderInUse(session.workspace_dir, sessions, session.id);
}

/**
 * Whether the tab bar offers "Start Home" (D-046): only where the worker's
 * connection can run a Home tab and none is shown. Disabled, with why, when
 * no command can be sent or the agents are at the limit.
 */
export function startHomeOffer(
  worker: Worker,
  tabs: AgentTab[],
  sessions: TerminalSession[],
  requests: TerminalRequest[],
): { block: Block | null } | null {
  if (worker.status !== "online" || worker.home_agent !== true) return null;
  if (tabs.some((t) => t.slot === "home")) return null;
  return { block: commandsBlock(worker) ?? limitBlock(worker, sessions, requests) };
}

/** The Home agent's end requests waiting for the owner's answer (D-046). */
export function homeEndRequests(requests: TerminalRequest[]): TerminalRequest[] {
  return requests.filter((r) => r.kind === "end" && r.state === "awaiting_owner");
}
