/**
 * The run review page's words and folding (design 2026-11-10 §4, plan B3).
 *
 * A finished run must be understood in five seconds: what it was asked,
 * what it changed, what it cost, what it asked permission for, and where it
 * stopped. Everything here is pure, so the page only lays it out.
 */
import type {
  ApprovalRequest,
  Execution,
  Run,
  RunEvent,
  RunOutcome,
  StopReason,
} from "@ro/api-client";

import { formatTokens } from "./usage";

/** While a run is active the page asks again this often (§4). */
export const ACTIVE_POLL_MS = 2000;
/** Timeline events shown before "Show all" (§4.6). */
export const TIMELINE_FOLD = 50;
/** Diff files shown before "Show all" (§4.3). */
export const DIFF_FILE_FOLD = 20;

export type VerdictKey = "queued" | "running" | "stopping" | RunOutcome;
export type VerdictTone = "ok" | "bad" | "warn" | "lost" | "active";

export interface Verdict {
  key: VerdictKey;
  word: string;
  tone: VerdictTone;
}

const OUTCOME_WORD: Record<RunOutcome, string> = {
  succeeded: "Succeeded",
  failed: "Failed",
  cancelled: "Cancelled",
  limit_reached: "Limit reached",
  lost: "Lost",
};

const OUTCOME_TONE: Record<RunOutcome, VerdictTone> = {
  succeeded: "ok",
  failed: "bad",
  cancelled: "warn",
  limit_reached: "warn",
  lost: "lost",
};

export function isActive(run: Pick<Run, "state">): boolean {
  return run.state !== "ended";
}

/** The outcome word, or the state's while the run goes on. */
export function verdictOf(run: Pick<Run, "state" | "outcome">): Verdict {
  if (run.state === "ended" && run.outcome) {
    return { key: run.outcome, word: OUTCOME_WORD[run.outcome], tone: OUTCOME_TONE[run.outcome] };
  }
  if (run.state === "ended") return { key: "lost", word: "Ended", tone: "lost" };
  const word = { queued: "Queued", running: "Running", stopping: "Stopping" }[run.state];
  return { key: run.state, word, tone: "active" };
}

export function outcomeWord(outcome: string | null | undefined): string {
  return outcome && outcome in OUTCOME_WORD ? OUTCOME_WORD[outcome as RunOutcome] : "Ended";
}

/** "30-minute", "1-hour", "90-second": a limit, as an adjective. */
export function formatLimit(seconds: number): string {
  if (seconds > 0 && seconds % 3600 === 0) return `${seconds / 3600}-hour`;
  if (seconds > 0 && seconds % 60 === 0) return `${seconds / 60}-minute`;
  return `${seconds}-second`;
}

type ReasonRun = Pick<Run, "wall_clock_seconds" | "token_limit">;

/** Why it ended, in plain words, within its outcome (StopReason). */
export function reasonWords(
  reason: StopReason | string | null | undefined,
  outcome: RunOutcome | string | null | undefined,
  run: ReasonRun,
): string {
  switch (reason) {
    case "completed":
      return "Finished on its own";
    case "agent_failed":
      return "The agent stopped with an error";
    case "refused":
      return "The worker refused to start it; nothing ran";
    case "worker_restarted":
      return "Stopped: the worker restarted";
    case "worker_shutdown":
      return outcome === "cancelled"
        ? "Cancelled: the worker shut down"
        : "Stopped: the worker shut down";
    case "cancel_requested":
      return "Cancelled by you";
    case "wall_clock":
      return `Stopped: the ${formatLimit(run.wall_clock_seconds)} limit`;
    case "token_limit":
      return run.token_limit
        ? `Stopped: the ${formatTokens(run.token_limit)}-token limit`
        : "Stopped: the token limit";
    case "unreachable":
      return "Lost: the worker went silent; not verified stopped";
    default:
      return reason ? `Stopped: ${reason}` : "Ended";
  }
}

/** The verdict's second half: why it stopped, or what it is doing now. */
export function stopReasonText(
  run: Pick<
    Run,
    "state" | "outcome" | "stop_reason" | "wall_clock_seconds" | "token_limit" | "execution"
  >,
): string {
  if (run.state === "queued") return "Waiting for the worker to start it";
  if (run.state === "running") return "Working";
  if (run.state === "stopping") return "Stopping: you asked it to stop; waiting for the worker";
  const words = reasonWords(run.stop_reason, run.outcome, run);
  if (run.execution?.termination === "unverified" && run.stop_reason !== "unreachable") {
    return `${words}; not verified stopped`;
  }
  return words;
}

/** 0s, 45s, 4m 12s, 1h 03m. */
export function formatDuration(ms: number): string {
  const s = Math.max(0, Math.floor(ms / 1000));
  if (s < 60) return `${s}s`;
  const m = Math.floor(s / 60);
  if (m < 60) return `${m}m ${String(s % 60).padStart(2, "0")}s`;
  const h = Math.floor(m / 60);
  return `${h}h ${String(m % 60).padStart(2, "0")}m`;
}

/** 30m, 1h, 1h 30m, 90s: a limit, short. */
export function formatLimitShort(seconds: number): string {
  if (seconds % 3600 === 0) return `${seconds / 3600}h`;
  if (seconds >= 3600 && seconds % 60 === 0) {
    return `${Math.floor(seconds / 3600)}h ${(seconds % 3600) / 60}m`;
  }
  if (seconds % 60 === 0) return `${seconds / 60}m`;
  return formatDuration(seconds * 1000);
}

type TimedRun = Pick<Run, "created_at" | "ended_at" | "execution">;

/** When the clock started: the execution's start, else its dispatch, else the run's creation. */
function startMs(run: TimedRun): number {
  const e = run.execution;
  return Date.parse(e?.accepted_at ?? e?.dispatched_at ?? run.created_at);
}

/** How long it took, or has taken so far. */
export function runDurationMs(run: TimedRun, nowMs: number): number {
  const end = run.execution?.ended_at ?? run.ended_at;
  if (!run.execution?.accepted_at && end) {
    // Never started (refused, or lost before it was accepted).
    return Math.max(0, Date.parse(end) - Date.parse(run.created_at));
  }
  return Math.max(0, (end ? Date.parse(end) : nowMs) - startMs(run));
}

export interface WallClock {
  usedMs: number;
  limitMs: number;
  /** 0–100, for the bar. */
  pct: number;
  text: string;
}

/** Wall clock used out of the limit: "4m 12s of 30m". */
export function wallClock(
  run: TimedRun & Pick<Run, "wall_clock_seconds">,
  nowMs: number,
): WallClock {
  const usedMs = runDurationMs(run, nowMs);
  const limitMs = run.wall_clock_seconds * 1000;
  const pct = limitMs > 0 ? Math.min(100, Math.round((usedMs / limitMs) * 100)) : 0;
  return {
    usedMs,
    limitMs,
    pct,
    text: `${formatDuration(usedMs)} of ${formatLimitShort(run.wall_clock_seconds)}`,
  };
}

/** "12K in · 3.1K out", or "not reported" when the adapter said nothing. */
export function tokensText(usage: { input_tokens: number; output_tokens: number } | null): string {
  if (!usage) return "not reported";
  return `${formatTokens(usage.input_tokens)} in · ${formatTokens(usage.output_tokens)} out`;
}

export function tokenLimitText(limit: number | null): string {
  return limit ? `limit ${formatTokens(limit)}` : "no token limit";
}

/** "$0.42" from the last usage report's cost, or null when none was reported. */
export function reportedCost(events: RunEvent[]): string | null {
  for (let i = events.length - 1; i >= 0; i--) {
    const ev = events[i];
    if (ev?.kind !== "usage_reported") continue;
    const micros = num(ev.data.cost_micros);
    const currency = str(ev.data.currency) || "USD";
    if (!micros) return null;
    const amount = micros / 1_000_000;
    try {
      return new Intl.NumberFormat("en-US", { style: "currency", currency }).format(amount);
    } catch {
      return `${amount.toFixed(2)} ${currency}`;
    }
  }
  return null;
}

/** The repository's folder name: /home/ana/projects/web → web. */
export function repoName(path: string): string {
  const parts = path.split("/").filter(Boolean);
  return parts[parts.length - 1] ?? path;
}

export const POLICY_WORD: Record<Run["policy"], string> = {
  ask: "Ask me",
  "read-only": "Read only",
  trusted: "Trust it",
};

// ---- approvals ---------------------------------------------------------------

const ANSWER_WORD: Record<string, string> = {
  allowed: "Allowed once",
  denied: "Denied",
  expired: "Expired",
  cancelled: "Cancelled",
  too_late: "Too late",
};

export function answerWord(outcome: string): string {
  return ANSWER_WORD[outcome] ?? outcome;
}

/** Approvals a person answered after the worker had already: their answer changed nothing. */
export function tooLateIds(events: RunEvent[]): Set<string> {
  const ids = new Set<string>();
  for (const ev of events) {
    if (ev.kind === "approval_answered" && ev.data.outcome === "too_late") {
      ids.add(str(ev.data.approval_request_id));
    }
  }
  return ids;
}

export interface ApprovalAnswer {
  /** null while it waits for an answer. */
  word: string | null;
  /** "you", "the policy", or null when nobody decided (expired, cancelled). */
  by: string | null;
  tooLate: boolean;
}

export function approvalAnswer(a: ApprovalRequest, tooLate: Set<string>): ApprovalAnswer {
  const late = tooLate.has(a.id);
  if (a.outcome === null) return { word: null, by: null, tooLate: late };
  const by = a.decided_by ? (a.decided_by.kind === "policy" ? "the policy" : "you") : null;
  if (late && a.outcome === "expired") return { word: "Too late", by: null, tooLate: true };
  return { word: answerWord(a.outcome), by, tooLate: late };
}

/** "29:41" until expiry, or null once it has passed. */
export function countdown(expiresAt: string, nowMs: number): string | null {
  const left = Math.floor((Date.parse(expiresAt) - nowMs) / 1000);
  if (!(left > 0)) return null;
  const h = Math.floor(left / 3600);
  const m = Math.floor((left % 3600) / 60);
  const s = String(left % 60).padStart(2, "0");
  return h > 0 ? `${h}:${String(m).padStart(2, "0")}:${s}` : `${m}:${s}`;
}

// ---- timeline ----------------------------------------------------------------

export type TimelineTone = "default" | "ok" | "bad" | "warn" | "muted";

export interface TimelineItem {
  id: string;
  kind: RunEvent["kind"];
  at: string;
  seq: number | null;
  title: string;
  detail: string | null;
  tone: TimelineTone;
}

function str(v: unknown): string {
  return typeof v === "string" ? v : "";
}

function num(v: unknown): number {
  return typeof v === "number" && Number.isFinite(v) ? v : 0;
}

function strings(v: unknown): string[] {
  return Array.isArray(v) ? v.filter((s): s is string => typeof s === "string") : [];
}

function joinDetail(...parts: (string | null | undefined | false)[]): string | null {
  const kept = parts.filter((p): p is string => typeof p === "string" && p !== "");
  return kept.length ? kept.join(" · ") : null;
}

function decidedBy(v: unknown): string {
  const s = str(v);
  if (s === "policy") return "the policy";
  return s ? "you" : "";
}

/**
 * The timeline's rows, oldest first. A tool call's start and finish become
 * one row, at its finish, with how long it took; a call that never
 * finished keeps its start.
 */
export function timelineItems(events: RunEvent[], run: ReasonRun): TimelineItem[] {
  const firstStart = new Map<string, RunEvent>();
  const finished = new Set<string>();
  const askedTitle = new Map<string, string>();
  for (const ev of events) {
    const id = str(ev.data.tool_call_id);
    if (ev.kind === "tool_call_started" && id && !firstStart.has(id)) firstStart.set(id, ev);
    if (ev.kind === "tool_call_finished" && id) finished.add(id);
    if (ev.kind === "approval_asked") {
      askedTitle.set(str(ev.data.approval_request_id), str(ev.data.title));
    }
  }

  const items: TimelineItem[] = [];
  const shownStart = new Set<string>();
  for (const ev of events) {
    const base = { id: ev.id, kind: ev.kind, at: ev.occurred_at, seq: ev.seq ?? null };
    const d = ev.data ?? {};
    const push = (title: string, detail: string | null, tone: TimelineTone = "default") =>
      items.push({ ...base, title, detail, tone });
    switch (ev.kind) {
      case "started":
        push(
          "Started",
          joinDetail(
            str(d.branch) && `on ${str(d.branch)}`,
            str(d.base_commit) && `from ${str(d.base_commit).slice(0, 12)}`,
          ),
        );
        break;
      case "tool_call_started": {
        const id = str(d.tool_call_id);
        if (id && (finished.has(id) || shownStart.has(id))) break;
        if (id) shownStart.add(id);
        push(
          str(d.title) || "Tool call",
          joinDetail(str(d.kind), strings(d.paths).join(", "), "started, no finish recorded"),
        );
        break;
      }
      case "tool_call_finished": {
        const id = str(d.tool_call_id);
        const start = id ? firstStart.get(id) : undefined;
        const took = start
          ? formatDuration(Date.parse(ev.occurred_at) - Date.parse(start.occurred_at))
          : null;
        const failed = d.status === "failed";
        push(
          str(d.title) || str(start?.data.title) || "Tool call",
          joinDetail(
            str(d.kind) || str(start?.data.kind),
            strings(d.paths).join(", "),
            failed ? "failed" : "done",
            took && `took ${took}`,
          ),
          failed ? "bad" : "default",
        );
        break;
      }
      case "approval_asked":
        push(
          `Asked permission: ${str(d.title) || "a tool call"}`,
          joinDetail(str(d.kind), strings(d.paths).join(", ")),
          "warn",
        );
        break;
      case "approval_answered": {
        const outcome = str(d.outcome);
        const by = decidedBy(d.decided_by);
        const title = askedTitle.get(str(d.approval_request_id));
        const word = answerWord(outcome);
        const late = outcome === "too_late";
        push(
          `${word}${by && !late ? ` by ${by}` : ""}${title ? `: ${title}` : ""}`,
          late
            ? "Your answer reached the worker after the request was closed; it changed nothing"
            : null,
          outcome === "allowed" ? "ok" : outcome === "denied" ? "bad" : "muted",
        );
        break;
      }
      case "approval_decision_requested": {
        const title = askedTitle.get(str(d.approval_request_id));
        const choice = d.decision === "deny" ? "Deny" : "Allow once";
        push(`You answered ${choice}${title ? `: ${title}` : ""}`, "Sent to the worker", "muted");
        break;
      }
      case "usage_reported":
        push(
          "Usage reported",
          tokensText({ input_tokens: num(d.input_tokens), output_tokens: num(d.output_tokens) }),
          "muted",
        );
        break;
      case "message_reported":
        push(
          d.final ? "The agent sent its final message" : "The agent sent a message",
          null,
          "muted",
        );
        break;
      case "limit_reached":
        push(`Reached a limit`, reasonWords(str(d.reason), "limit_reached", run), "warn");
        break;
      case "cancel_requested":
        push("You asked it to stop", null, "warn");
        break;
      case "gap": {
        const g = ev.gap;
        push(
          g
            ? g.from === g.to
              ? `Event ${g.from} was dropped by the worker`
              : `Events ${g.from}–${g.to} were dropped by the worker`
            : "Some events were dropped by the worker",
          "Its buffer was full; what they said is not known",
          "warn",
        );
        break;
      }
      case "ended": {
        const outcome = str(d.outcome);
        const termination = str(d.termination);
        push(
          `Ended: ${outcome ? outcomeWord(outcome) : "no outcome"}`,
          joinDetail(
            str(d.stop_reason) && reasonWords(str(d.stop_reason), outcome, run),
            termination === "verified" && "verified stopped",
            termination === "unverified" &&
              str(d.stop_reason) !== "unreachable" &&
              "not verified stopped",
            d.received_late === true && "reported late",
            str(d.refusal) && `refused: ${str(d.refusal)}`,
            str(d.detail),
          ),
          outcome === "succeeded"
            ? "ok"
            : outcome === "failed" || outcome === "lost"
              ? "bad"
              : "warn",
        );
        break;
      }
      default:
        push(
          `An event this page does not know: ${ev.type || "no type"}`,
          "From a newer worker; shown so nothing is hidden",
          "muted",
        );
    }
  }
  return items;
}

export interface Folded<T> {
  shown: T[];
  hidden: number;
}

/** The newest `limit` (the end matters most: where it stopped), unless all are asked for. */
export function foldTail<T>(items: T[], showAll: boolean, limit = TIMELINE_FOLD): Folded<T> {
  if (showAll || items.length <= limit) return { shown: items, hidden: 0 };
  return { shown: items.slice(items.length - limit), hidden: items.length - limit };
}

/** The first `limit`, unless all are asked for. */
export function foldHead<T>(items: T[], showAll: boolean, limit = DIFF_FILE_FOLD): Folded<T> {
  if (showAll || items.length <= limit) return { shown: items, hidden: 0 };
  return { shown: items.slice(0, limit), hidden: items.length - limit };
}

// ---- diff --------------------------------------------------------------------

/** The run's diff summary as recorded at its end (@ro/api-client does not name the type). */
export type DiffSummary = NonNullable<Execution["diff"]>;
export type OmittedFile = NonNullable<DiffSummary["omitted"]>[number];

/** "3 files changed, +41 −7", or what is known instead. */
export function diffSummaryText(diff: DiffSummary | null): string {
  if (!diff) return "No changes recorded";
  if (!diff.sha256) return "The worker could not summarise the branch";
  if (diff.files_changed === 0) return "No changes committed";
  const files = diff.files_changed === 1 ? "1 file changed" : `${diff.files_changed} files changed`;
  return `${files}, +${diff.lines_added} −${diff.lines_deleted}`;
}

/** What the page says when the diff cannot be shown, by the problem's code. */
export function diffErrorText(
  code: string | undefined,
  detail: string | undefined,
  retryAfterSeconds?: number,
): string {
  switch (code) {
    case "worker_offline":
      return "The diff lives on the worker, which is offline. The summary above still stands.";
    case "no_diff":
      return "There is no diff: the run ended before its workspace was made.";
    case "diff_gone":
      return "The worker no longer has this run's branch or its base.";
    case "not_supported":
      return "This worker is too old to send run diffs. Update it to see the diff.";
    case "busy":
      return retryAfterSeconds
        ? `Too many diffs are being fetched. Try again in ${retryAfterSeconds} s.`
        : "Too many diffs are being fetched. Try again shortly.";
    case "worker_timeout":
      return "The worker did not send the whole diff within 2 minutes.";
    case "worker_error":
      return `The worker could not compute the diff${detail ? `: ${detail}` : "."} Treat this run as not reviewed.`;
    case "not_found":
      return "This run is gone.";
    default:
      return detail ? `The diff could not be fetched: ${detail}` : "The diff could not be fetched.";
  }
}

/** Whether the bytes are valid UTF-8; if not, the page says the text shown is a decoding. */
export function isUtf8(bytes: Uint8Array): boolean {
  try {
    new TextDecoder("utf-8", { fatal: true }).decode(bytes);
    return true;
  } catch {
    return false;
  }
}

export interface DiffFileLike {
  oldPath: string;
  newPath: string;
  type: "add" | "delete" | "modify" | "rename" | "copy";
  isBinary?: boolean;
  oldMode?: string;
  newMode?: string;
  hunks: { changes: { type: "insert" | "delete" | "normal" }[] }[];
}

interface GitHeader {
  binary: boolean;
  added: boolean;
  deleted: boolean;
  oldMode: string | null;
  newMode: string | null;
}

/** The extended header lines of each `diff --git` section, in order. */
export function gitHeaders(text: string): GitHeader[] {
  const out: GitHeader[] = [];
  let cur: GitHeader | null = null;
  let inHunk = false;
  for (const line of text.split("\n")) {
    if (line.startsWith("diff --git ")) {
      cur = { binary: false, added: false, deleted: false, oldMode: null, newMode: null };
      out.push(cur);
      inHunk = false;
      continue;
    }
    if (!cur || inHunk) continue;
    if (line.startsWith("@@")) inHunk = true;
    else if (line.startsWith("Binary files ") || line === "GIT binary patch") cur.binary = true;
    else if (line.startsWith("new file mode ")) {
      cur.added = true;
      cur.newMode = line.slice(14);
    } else if (line.startsWith("deleted file mode ")) {
      cur.deleted = true;
      cur.oldMode = line.slice(18);
    } else if (line.startsWith("old mode ")) cur.oldMode = line.slice(9);
    else if (line.startsWith("new mode ")) cur.newMode = line.slice(9);
  }
  return out;
}

/**
 * Corrects what the parser (gitdiff-parser, under react-diff-view's
 * parseDiff) misses in git's own headers: a section with no ---/+++ lines (a
 * binary file, an empty new file, a mode change) keeps "modify" and loses its
 * "Binary files … differ" line. Files and sections pair up by order: each
 * starts at its `diff --git` line.
 */
export function withGitHeaders<T extends DiffFileLike>(files: T[], text: string): T[] {
  const heads = gitHeaders(text);
  if (heads.length !== files.length) return files;
  return files.map((f, i) => {
    const h = heads[i];
    if (!h) return f;
    const fixed: T = { ...f };
    if (h.binary) fixed.isBinary = true;
    if (f.type === "modify" && h.added) fixed.type = "add";
    if (f.type === "modify" && h.deleted) fixed.type = "delete";
    if (h.oldMode) fixed.oldMode = h.oldMode;
    if (h.newMode) fixed.newMode = h.newMode;
    return fixed;
  });
}

const FILE_TYPE_WORD: Record<DiffFileLike["type"], string> = {
  add: "added",
  delete: "deleted",
  modify: "modified",
  rename: "renamed",
  copy: "copied",
};

export interface DiffFileHead {
  path: string;
  /** "a → b" for a rename or copy. */
  label: string;
  word: string;
  added: number;
  deleted: number;
  binary: boolean;
  /** "mode 100644 → 100755" when only the mode says so; null otherwise. */
  mode: string | null;
}

/** A diff file's header: its path, what happened to it, and its line counts. */
export function diffFileHead(f: DiffFileLike): DiffFileHead {
  let added = 0;
  let deleted = 0;
  for (const h of f.hunks) {
    for (const c of h.changes) {
      if (c.type === "insert") added++;
      else if (c.type === "delete") deleted++;
    }
  }
  const path = f.type === "delete" ? f.oldPath : f.newPath;
  const moved = (f.type === "rename" || f.type === "copy") && f.oldPath !== f.newPath;
  return {
    path,
    label: moved ? `${f.oldPath} → ${f.newPath}` : path,
    word: FILE_TYPE_WORD[f.type] ?? f.type,
    added,
    deleted,
    binary: Boolean(f.isBinary),
    mode:
      f.type === "modify" && f.oldMode && f.newMode && f.oldMode !== f.newMode
        ? `mode ${f.oldMode} → ${f.newMode}`
        : null,
  };
}

/** What happened to an omitted file: new, deleted, or modified. */
export function omittedWord(f: { added: boolean; modified?: boolean }): string {
  if (f.modified) return "modified";
  return f.added ? "added" : "deleted";
}
