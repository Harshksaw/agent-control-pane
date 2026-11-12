// The runs list (Run UI design §2): its filters, kept in the URL, and what
// each column says. Pure, so it is tested without a browser.

import type { ApprovalRequest, ListRunsQuery, Run, RunState, Worker } from "@ro/api-client";

import { folderName } from "./agent-folders";
import { formatDuration } from "./status";

/** Runs per page (the API's default), and the most one refresh reads again. */
export const RUNS_PAGE = 50;
export const RUNS_REFRESH_MAX = 200;
/** While any listed run is active, the list refreshes this often. */
export const RUNS_REFRESH_MS = 3000;

export type StateFilter = "all" | "active" | "ended";

export interface RunFilters {
  state: StateFilter;
  /** A worker id, or null for every worker. */
  worker: string | null;
}

/** The filters in ?state= and ?worker=; anything unknown means all. */
export function parseRunFilters(params: { get(name: string): string | null }): RunFilters {
  const s = params.get("state");
  const w = params.get("worker")?.trim();
  return {
    state: s === "active" || s === "ended" ? s : "all",
    worker: w ? w : null,
  };
}

/** The list's URL for these filters: /runs, /runs?state=active&worker=… */
export function runsHref(filters: RunFilters): string {
  const params = new URLSearchParams();
  if (filters.state !== "all") params.set("state", filters.state);
  if (filters.worker) params.set("worker", filters.worker);
  const qs = params.toString();
  return qs ? `/runs?${qs}` : "/runs";
}

/** The API's states that are active: not ended. */
export const ACTIVE_STATES: readonly RunState[] = ["queued", "running", "stopping"];

/**
 * The queries that make up one filter. The API filters on one state at a
 * time, so Active is three lists read side by side and merged.
 */
export function runQueries(filters: RunFilters): ListRunsQuery[] {
  const workerId = filters.worker ?? undefined;
  const states: (RunState | undefined)[] =
    filters.state === "active"
      ? [...ACTIVE_STATES]
      : filters.state === "ended"
        ? ["ended"]
        : [undefined];
  return states.map((state) => ({
    ...(state ? { state } : {}),
    ...(workerId ? { workerId } : {}),
  }));
}

/** Newest first, as the API lists them; ties by id, also newest first. */
function newestFirst(a: Run, b: Run): number {
  if (a.created_at !== b.created_at) return a.created_at < b.created_at ? 1 : -1;
  return a.id < b.id ? 1 : a.id > b.id ? -1 : 0;
}

/**
 * The runs of several pages as one list, newest first. A run in more than
 * one keeps the copy from the later list, so a refreshed page replaces what
 * was there.
 */
export function mergeRuns(...lists: Run[][]): Run[] {
  const byId = new Map<string, Run>();
  for (const list of lists) for (const r of list) byId.set(r.id, r);
  return [...byId.values()].sort(newestFirst);
}

/**
 * The page size a refresh reads, so it covers what is on screen: never
 * less than one page, never more than the API allows.
 */
export function refreshLimit(shown: number): number {
  return Math.min(RUNS_REFRESH_MAX, Math.max(RUNS_PAGE, shown));
}

/** The task's first line that has any text, for a one-line cell. */
export function taskFirstLine(task: string): string {
  for (const line of task.split(/\r?\n/)) {
    const t = line.trim();
    if (t) return t;
  }
  return "";
}

/** "web" and "laptop": the repository's folder name and the worker's name. */
export function runWhere(
  run: Pick<Run, "repo_path" | "worker_id">,
  workers: Pick<Worker, "id" | "display_name">[],
): { repo: string; worker: string } {
  const w = workers.find((x) => x.id === run.worker_id);
  return {
    repo: folderName(run.repo_path) || run.repo_path,
    worker: w ? w.display_name : run.worker_id,
  };
}

/**
 * How long it took: from the worker accepting it to its end, or so far,
 * with "…" while it runs. null when it never started (queued, or refused).
 */
export function runTook(
  run: Pick<Run, "state" | "ended_at" | "execution">,
  nowMs: number,
): string | null {
  const started = run.execution?.accepted_at;
  if (!started) return null;
  const startMs = Date.parse(started);
  if (Number.isNaN(startMs)) return null;
  if (run.state === "ended") {
    const end = run.ended_at ?? run.execution?.ended_at;
    const endMs = end ? Date.parse(end) : Number.NaN;
    return Number.isNaN(endMs) ? null : formatDuration(startMs, endMs);
  }
  return `${formatDuration(startMs, nowMs)}…`;
}

/** "3 files +41 −7" from the summary the worker sent at the end; null before it. */
export function runChanged(run: Pick<Run, "execution">): string | null {
  const d = run.execution?.diff;
  if (!d) return null;
  if (d.files_changed === 0 && d.lines_added === 0 && d.lines_deleted === 0) return "No changes";
  const files = `${d.files_changed} ${d.files_changed === 1 ? "file" : "files"}`;
  return `${files} +${d.lines_added} −${d.lines_deleted}`;
}

/**
 * What the Asked column says, from a run's approvals: "2 waiting" while any
 * waits for an answer, else how many it asked. null when unknown: the list
 * carries no approvals, so only runs read one by one have them.
 */
export function askedText(
  approvals: Pick<ApprovalRequest, "outcome">[] | undefined,
): { text: string; waiting: number } | null {
  if (!approvals) return null;
  const waiting = approvals.filter((a) => a.outcome === null).length;
  if (waiting > 0) return { text: `${waiting} waiting`, waiting };
  return { text: approvals.length === 0 ? "None" : String(approvals.length), waiting: 0 };
}
