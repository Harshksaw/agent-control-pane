// The New run form (Run UI design §3) and the worker's Supervised runs
// state (§1, §6): which workers and agents can be chosen and why not, the
// recent folders, the request, and which field a refusal belongs to. Pure,
// so it is tested without a browser.

import type { CreateRun, TerminalSession, Worker } from "@ro/api-client";

import { formatAgentLabel } from "./agents";

/** Turns supervised runs on, on the worker (D-080). */
export const RUNS_ON_COMMAND = "ro-worker runs on";
/** Gives the worker its run user, which every real agent needs (D-049). */
export const SETUP_RUN_USER_COMMAND = "sudo ro-worker setup-run-user";

/**
 * What a worker offers for supervised runs. unknown: the control plane does
 * not say (it predates runs). offline: known once it connects. off: it does
 * not take them. no_run_user: on, the mock agent only. on: real agents too.
 */
export type RunsOffer = "unknown" | "offline" | "off" | "no_run_user" | "on";

export function runsOffer(worker: Pick<Worker, "status" | "supervised_runs">): RunsOffer {
  if (worker.supervised_runs === undefined) return "unknown";
  if (worker.status !== "online" || worker.supervised_runs === null) return "offline";
  if (!worker.supervised_runs.available) return "off";
  return worker.supervised_runs.run_user ? "on" : "no_run_user";
}

export interface WorkerChoice {
  id: string;
  name: string;
  offer: RunsOffer;
  /** The isolation a run started there now would get, as the API labels it. */
  isolation: string | null;
  /** It can be chosen: online with supervised runs on. */
  selectable: boolean;
  /** Why it cannot be chosen, or what it lacks; null when nothing. */
  note: string | null;
}

const NOTE: Record<RunsOffer, string | null> = {
  on: null,
  no_run_user: "No run user: the mock agent only",
  off: `Supervised runs are off: run ${RUNS_ON_COMMAND} there`,
  offline: "Offline",
  unknown: "Supervised runs are not available",
};

const ORDER: Record<RunsOffer, number> = { on: 0, no_run_user: 1, off: 2, offline: 3, unknown: 4 };

/**
 * Every worker, those that can take a run first, then the others with the
 * reason they cannot; by name within each.
 */
export function workerChoices(
  workers: Pick<Worker, "id" | "display_name" | "status" | "supervised_runs">[],
): WorkerChoice[] {
  return workers
    .map((w) => {
      const offer = runsOffer(w);
      return {
        id: w.id,
        name: w.display_name,
        offer,
        isolation: w.supervised_runs?.isolation?.label ?? null,
        selectable: offer === "on" || offer === "no_run_user",
        note: NOTE[offer],
      };
    })
    .sort((a, b) => ORDER[a.offer] - ORDER[b.offer] || a.name.localeCompare(b.name));
}

/** The worker to start with: the one asked for if it can take a run, else the first that can. */
export function defaultWorker(choices: WorkerChoice[], asked: string | null): string | null {
  const wanted = choices.find((c) => c.id === asked && c.selectable);
  return (wanted ?? choices.find((c) => c.selectable))?.id ?? null;
}

/** The agents a run can use (the worker's ACP adapters); OpenCode has none. */
export const RUN_AGENTS: readonly string[] = ["claude-code", "codex"];
/** The test agent: the only one a worker without a run user runs (D-049). */
export const MOCK_AGENT = "mock";

export interface RunAgentOption {
  type: string;
  label: string;
  /** Why it cannot be chosen on this worker, or null. */
  disabled: string | null;
}

/**
 * Claude Code and Codex, which need the run user; the mock agent only on a
 * worker without one.
 */
export function agentOptions(offer: RunsOffer): RunAgentOption[] {
  const runUser = offer === "on";
  const real = RUN_AGENTS.map((type) => ({
    type,
    label: formatAgentLabel(type),
    disabled: runUser ? null : "Needs the worker's run user",
  }));
  return runUser
    ? real
    : [...real, { type: MOCK_AGENT, label: "Mock (test agent)", disabled: null }];
}

/** The agent chosen at first: Claude Code with a run user, else the mock agent. */
export function defaultAgent(offer: RunsOffer): string {
  return offer === "on" ? "claude-code" : MOCK_AGENT;
}

/**
 * The folders the worker's agents ran in, most recent first, each once: the
 * repositories the owner works in there. The Home tab runs in the projects
 * root, so it is left out.
 */
export function recentFolders(
  sessions: Pick<TerminalSession, "slot" | "workspace_dir" | "started_at">[],
): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  const sorted = [...sessions].sort((a, b) =>
    a.started_at < b.started_at ? 1 : a.started_at > b.started_at ? -1 : 0,
  );
  for (const s of sorted) {
    if (s.slot === "home" || !s.workspace_dir?.startsWith("/")) continue;
    const dir = s.workspace_dir.length > 1 ? s.workspace_dir.replace(/\/+$/, "") : "/";
    if (seen.has(dir)) continue;
    seen.add(dir);
    out.push(dir);
  }
  return out;
}

export type RunPolicy = NonNullable<CreateRun["policy"]>;

export interface PolicyOption {
  value: RunPolicy;
  label: string;
  description: string;
}

/** The three policies, in the order offered (design §6 of supervised runs). */
export const POLICIES: readonly PolicyOption[] = [
  {
    value: "ask",
    label: "Ask me",
    description:
      "Reads and edits inside its copy go ahead; it asks you before commands, deletes, the network or anything outside it.",
  },
  {
    value: "read-only",
    label: "Read only",
    description: "It may read its copy of the repository; edits, deletes and commands are refused.",
  },
  {
    value: "trusted",
    label: "Trust it",
    description: "Everything it asks about is allowed without you, commands included.",
  },
];

/** On a worker without a run user the agent runs on the host, so the policy is advisory. */
export const ADVISORY_POLICY =
  "On this worker the agent runs as the worker's own user, so the permission is advisory: it governs what the agent asks about, not what it can reach.";

/**
 * What the run will be isolated by, before it starts: the API's own label
 * (WorkerRuns.isolation), else which of the two it will be.
 */
export function isolationPreview(offer: RunsOffer, label: string | null = null): string | null {
  if (offer !== "on" && offer !== "no_run_user") return null;
  if (label) return label;
  if (offer === "on")
    return "Runs as the worker's run user (ro-run), in its own clone: out of reach of your and the worker's git, SSH and gh credentials. Not of the network.";
  if (offer === "no_run_user")
    return "Runs on the host as the worker's own user: not a sandbox. For the mock agent only.";
  return null;
}

/** The form's fields, as typed. */
export interface RunFormValues {
  workerId: string | null;
  agentType: string;
  repoPath: string;
  baseRef: string;
  task: string;
  policy: RunPolicy;
  /** Minutes, as typed. */
  wallClockMinutes: string;
  /** Tokens, as typed; empty for none. */
  tokenLimit: string;
}

export type RunField =
  "worker" | "agent" | "repo" | "base" | "task" | "policy" | "wallClock" | "tokenLimit" | "form";

export const WALL_CLOCK_DEFAULT_MINUTES = 30;
export const WALL_CLOCK_MAX_MINUTES = 1440;

/**
 * The request for these values, or the first field that is wrong and why.
 * Only what the form can know is checked; the control plane checks again.
 */
export function buildCreateRun(
  v: RunFormValues,
): { ok: true; req: CreateRun } | { ok: false; field: RunField; message: string } {
  if (!v.workerId) return { ok: false, field: "worker", message: "Choose a worker." };
  if (!v.agentType) return { ok: false, field: "agent", message: "Choose an agent." };
  const repo = v.repoPath.trim();
  if (!repo)
    return { ok: false, field: "repo", message: "Choose or type the repository's folder." };
  if (!repo.startsWith("/"))
    return { ok: false, field: "repo", message: "Type an absolute path, starting with /." };
  if (!v.task.trim()) return { ok: false, field: "task", message: "Say what the agent should do." };
  const minutes =
    v.wallClockMinutes.trim() === "" ? WALL_CLOCK_DEFAULT_MINUTES : Number(v.wallClockMinutes);
  if (!Number.isInteger(minutes) || minutes < 1 || minutes > WALL_CLOCK_MAX_MINUTES)
    return {
      ok: false,
      field: "wallClock",
      message: `A whole number of minutes, 1 to ${WALL_CLOCK_MAX_MINUTES}.`,
    };
  let tokens: number | null = null;
  if (v.tokenLimit.trim() !== "") {
    tokens = Number(v.tokenLimit);
    if (!Number.isInteger(tokens) || tokens < 0)
      return {
        ok: false,
        field: "tokenLimit",
        message: "A whole number of tokens, or empty for none.",
      };
  }
  return {
    ok: true,
    req: {
      worker_id: v.workerId,
      agent_type: v.agentType,
      repo_path: repo,
      // The API says which ref is wrong; an empty one is its to refuse.
      base_ref: v.baseRef.trim(),
      task: v.task,
      policy: v.policy,
      wall_clock_seconds: minutes * 60,
      token_limit: tokens === 0 ? null : tokens,
    },
  };
}

/**
 * The field a refused createRun belongs to, from its problem: 409s by code,
 * a 422 invalid_run by what its detail names. Anything else goes above
 * Start run.
 */
export function problemField(
  status: number,
  code: string | undefined,
  detail: string | undefined,
): RunField {
  if (status === 404) return "worker";
  if (status === 409) {
    if (code === "worker_offline" || code === "not_supported") return "worker";
    if (code === "isolation_unavailable") return "agent";
    return "form";
  }
  if (status !== 422) return "form";
  // "invalid request: invalid agent run: task is required" names the field
  // after its prefixes; match there, so a path holding "task" is not read
  // as the task.
  const d = (detail ?? "")
    .toLowerCase()
    .replace(/^(invalid request:\s*)?(invalid agent run:\s*)?/, "")
    .trim();
  const starts: [string, RunField][] = [
    ["task", "task"],
    ["base ref", "base"],
    ["base_ref", "base"],
    ["repository", "repo"],
    ["repo_path", "repo"],
    ["wall clock", "wallClock"],
    ["wall_clock", "wallClock"],
    ["token", "tokenLimit"],
    ["policy", "policy"],
    ["agent", "agent"],
    ["worker", "worker"],
  ];
  for (const [prefix, field] of starts) if (d.startsWith(prefix)) return field;
  if (d.includes("policy")) return "policy";
  return "form";
}
