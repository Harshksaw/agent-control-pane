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

/** Whether a status answer has every component the dashboard reads (the contract's required fields). */
export function isSystemStatus(value: unknown): value is SystemStatus {
  if (typeof value !== "object" || value === null) return false;
  const v = value as Record<string, unknown>;
  const component = (c: unknown) =>
    typeof c === "object" && c !== null && typeof (c as { status?: unknown }).status === "string";
  const workers = v.workers as { total?: unknown; online?: unknown } | undefined;
  return (
    component(v.control_plane) &&
    component(v.database) &&
    component(v.context_engine) &&
    typeof workers === "object" &&
    workers !== null &&
    typeof workers.total === "number" &&
    typeof workers.online === "number"
  );
}

const COMPONENTS = ["Control Plane", "Database", "Context Engine", "Workers"] as const;

/** "connected", with the component's version when it reports one. */
function componentValue(c: { status: string; version?: string | undefined }): string {
  const word = c.status === "ok" ? "connected" : "unavailable";
  return c.version ? `${word} · ${c.version}` : word;
}

/** Maps the latest status poll to display rows, components and versions (§11.1). Pure, so it is unit tested. */
export function toRows(result: StatusResult): StatusRow[] {
  if (result.kind === "loading") {
    return COMPONENTS.map((label) => ({ label, value: "…", tone: "unknown" }));
  }
  if (result.kind === "unreachable") {
    return COMPONENTS.map((label) =>
      label === "Control Plane"
        ? { label, value: "unreachable", tone: "down" }
        : { label, value: "unknown", tone: "unknown" },
    );
  }
  const { status } = result;
  const online = status.workers.online;
  const tone = (c: { status: string }): StatusTone => (c.status === "ok" ? "ok" : "down");
  return [
    {
      label: "Control Plane",
      value: componentValue(status.control_plane),
      tone: tone(status.control_plane),
    },
    { label: "Database", value: componentValue(status.database), tone: tone(status.database) },
    {
      label: "Context Engine",
      value: componentValue(status.context_engine),
      tone: tone(status.context_engine),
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

export interface FleetCounts {
  total: number;
  online: number;
  offline: number;
  running: number;
}

/** The top bar's fleet numbers (§11.1); "running" is the cards' rule (isAgentRunning). */
export function fleetCounts(
  workers: readonly Worker[],
  sessionsByWorker: Readonly<Record<string, readonly TerminalSession[]>>,
): FleetCounts {
  const online = workers.filter((w) => w.status === "online").length;
  const running = workers.filter((w) => isAgentRunning(w, sessionsByWorker[w.id] ?? [])).length;
  return { total: workers.length, online, offline: workers.length - online, running };
}

/**
 * The service health dot (§11.1): ok when every component is ok; degraded
 * when only the context engine is unavailable; down when the database is,
 * or the control plane cannot be reached; unknown before the first answer.
 */
export type ServiceHealth = "ok" | "degraded" | "down" | "unknown";

export function serviceHealth(result: StatusResult): ServiceHealth {
  if (result.kind === "loading") return "unknown";
  if (result.kind === "unreachable") return "down";
  const { status } = result;
  if (status.control_plane.status !== "ok" || status.database.status !== "ok") return "down";
  if (status.context_engine.status !== "ok") return "degraded";
  return "ok";
}

/**
 * The narrow screen's one dot (§11.1): the worse of the fleet (an offline
 * worker is degraded) and the service.
 */
export function combinedHealth(counts: FleetCounts, service: ServiceHealth): ServiceHealth {
  const rank: Record<ServiceHealth, number> = { ok: 0, unknown: 1, degraded: 2, down: 3 };
  const fleet: ServiceHealth = counts.offline > 0 ? "degraded" : "ok";
  return rank[fleet] >= rank[service] ? fleet : service;
}
