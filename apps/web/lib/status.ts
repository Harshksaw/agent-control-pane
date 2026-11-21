import type {
  SystemStatus,
  TerminalSession,
  TerminalSessionStatus,
  Worker,
  WorkerStatus,
} from "@ro/api-client";
import type { StatusTone } from "@ro/ui";
import { formatTimeAgo, formatWhenPhrase, parseTime } from "./time";

export type StatusResult =
  { kind: "loading" } | { kind: "unreachable" } | { kind: "ok"; status: SystemStatus };

export interface StatusRow {
  label: string;
  value: string;
  tone: StatusTone;
}

/** Maps the latest status poll to display rows. Pure, so it is unit tested. */
export function toRows(result: StatusResult): StatusRow[] {
  if (result.kind === "loading") {
    return ["Control Plane", "Context Engine", "Workers"].map((label) => ({
      label,
      value: "…",
      tone: "unknown",
    }));
  }
  if (result.kind === "unreachable") {
    return [
      { label: "Control Plane", value: "offline", tone: "down" },
      { label: "Context Engine", value: "unknown", tone: "unknown" },
      { label: "Workers", value: "unknown", tone: "unknown" },
    ];
  }
  const { status } = result;
  const online = status.workers.online;
  return [
    { label: "Control Plane", value: "connected", tone: "ok" },
    {
      label: "Context Engine",
      value: status.context_engine.status === "ok" ? "connected" : "offline",
      tone: status.context_engine.status === "ok" ? "ok" : "down",
    },
    {
      label: "Workers",
      value: `${online} online / ${status.workers.total}`,
      tone: online > 0 ? "ok" : "unknown",
    },
  ];
}

/**
 * 10s is the UI constant for activity (§6.2).
 * The worker reports status every 2s while output arrives, so 10s covers several reports.
 */
export const ACTIVITY_TIMEOUT_MS = 10_000;

export type ActivityState = "working" | "idle" | "exited" | "unknown";

export interface ActivityInfo {
  state: ActivityState;
  label: string;
  dot: "pulsing" | "hollow" | "grey" | "none";
}

/**
 * Derives the agent's activity state (§6.2):
 * - working: last_output within the last 10s (filled dot, pulsing, "working · 4s ago")
 * - idle: last_output older than 10s or null (hollow dot, "idle · 23 min")
 * - exited: session status = exited (grey, "exited at 10:32", "exited yesterday at 15:05")
 * - unknown: worker offline (no dot, "last seen 2h ago")
 */
export function deriveActivityState(params: {
  workerStatus: WorkerStatus;
  sessionStatus?: TerminalSessionStatus | null | undefined;
  lastOutputUnixMs?: number | null | undefined;
  endedAt?: string | null | undefined;
  lastHeartbeatAt?: string | null | undefined;
  now?: number | undefined;
}): ActivityInfo {
  const {
    workerStatus,
    sessionStatus,
    lastOutputUnixMs,
    endedAt,
    lastHeartbeatAt,
    now = Date.now(),
  } = params;

  if (workerStatus === "offline") {
    const timeText = lastHeartbeatAt ? formatTimeAgo(new Date(lastHeartbeatAt).getTime(), now) : "";
    return {
      state: "unknown",
      label: timeText ? `last seen ${timeText}` : "offline",
      dot: "none",
    };
  }

  if (sessionStatus === "exited") {
    const when = formatWhenPhrase(parseTime(endedAt), now);
    const exitLabel = when ? `exited ${when}` : "exited";
    return {
      state: "exited",
      label: exitLabel,
      dot: "grey",
    };
  }

  if (lastOutputUnixMs && now - lastOutputUnixMs < ACTIVITY_TIMEOUT_MS) {
    const elapsed = Math.max(0, Math.floor((now - lastOutputUnixMs) / 1000));
    return {
      state: "working",
      label: `working · ${elapsed}s ago`,
      dot: "pulsing",
    };
  }

  // Idle state (lastOutput older than 10s or null)
  if (lastOutputUnixMs) {
    const ago = formatTimeAgo(lastOutputUnixMs, now);
    return {
      state: "idle",
      label: `idle · ${ago}`,
      dot: "hollow",
    };
  }

  return {
    state: "idle",
    label: "idle",
    dot: "hollow",
  };
}

/** Formats worker disconnect / session end reason in words (§6.3). */
export function formatEndReason(reason: string | undefined | null): string {
  if (!reason) return "";
  switch (reason) {
    case "closed_by_worker":
      return "the worker stopped";
    case "disconnected":
      return "connection lost";
    case "heartbeat_timeout":
      return "stopped responding";
    case "superseded":
      return "reconnected from another process";
    case "control_plane_restart":
      return "the service restarted";
    default:
      return reason.replace(/_/g, " ");
  }
}

/** The session a worker's card shows: a running one, else the first (the newest). */
export function liveSessionOf(sessions: readonly TerminalSession[]): TerminalSession | undefined {
  return sessions.find((s) => s.status === "running") ?? sessions[0];
}

/**
 * Whether a worker's agent is running: online, with a running session. The
 * fleet's summary and its cards both use this (§11.4.2). Until terminal
 * activity reaches the API (B1), "running" is all the dashboard can say:
 * whether the agent is working or idle needs its last output.
 */
export function isAgentRunning(
  worker: Pick<Worker, "status">,
  sessions: readonly TerminalSession[],
): boolean {
  return worker.status === "online" && liveSessionOf(sessions)?.status === "running";
}

/** Formats elapsed duration (e.g., "3h 12m", "45s", "1m 30s"). */
export function formatDuration(startMs: number, endMs = Date.now()): string {
  const diffSec = Math.max(0, Math.floor((endMs - startMs) / 1000));
  if (diffSec < 60) return `${diffSec}s`;
  const min = Math.floor(diffSec / 60);
  const sec = diffSec % 60;
  if (min < 60) return sec > 0 ? `${min}m ${sec}s` : `${min}m`;
  const hours = Math.floor(min / 60);
  const remMin = min % 60;
  return remMin > 0 ? `${hours}h ${remMin}m` : `${hours}h`;
}

/** Formats memory bytes into human-readable string (e.g., 8 GB). */
export function formatMemoryBytes(bytes: number): string {
  if (!bytes || bytes <= 0) return "";
  const gib = bytes / (1024 * 1024 * 1024);
  if (gib >= 1) {
    return `${gib >= 10 ? Math.round(gib) : gib.toFixed(1)} GB`;
  }
  const mib = Math.round(bytes / (1024 * 1024));
  return `${mib} MB`;
}

/** A terminal's activity from its stream's status frame: working, idle or stopped (§6.2). */
export function activity(
  state: string,
  lastOutputUnixMs: number,
  now = Date.now(),
): "working" | "idle" | "stopped" {
  if (state === "STATE_EXITED") return "stopped";
  return now - lastOutputUnixMs < ACTIVITY_TIMEOUT_MS ? "working" : "idle";
}
