import type { SystemStatus } from "@ro/api-client";
import type { StatusTone } from "@ro/ui";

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

/** Activity derived from byte timing alone — no agent output is parsed. */
export function activity(
  state: string,
  lastOutputUnixMs: number,
  now: number,
): "working" | "idle" | "stopped" {
  if (state === "STATE_EXITED") return "stopped";
  return now - lastOutputUnixMs < 2_000 ? "working" : "idle";
}
