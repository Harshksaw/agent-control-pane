import type { TerminalSession, Worker } from "@ro/api-client";

import { isAgentRunning } from "./status";

/** The fleet's filter, kept in `?filter=` so the top bar's numbers can link to it (§11.1). */
export const FLEET_FILTERS = ["all", "online", "running", "offline"] as const;
export type FleetFilter = (typeof FLEET_FILTERS)[number];

/** `?filter=` as a filter; anything unknown, or none, is all. */
export function filterFromQuery(value: string | null): FleetFilter {
  return (FLEET_FILTERS as readonly string[]).includes(value ?? "")
    ? (value as FleetFilter)
    : "all";
}

/** The fleet's URL for a filter and a tag (§13.3); "all" and no tag are left out. */
export function fleetHref(filter: FleetFilter, tag: string | null): string {
  const q = new URLSearchParams();
  if (filter !== "all") q.set("filter", filter);
  if (tag !== null) q.set("tag", tag);
  const s = q.toString();
  return s ? `/?${s}` : "/";
}

/** Whether a worker's card shows under a filter; running is the top bar's rule (isAgentRunning). */
export function matchesFilter(
  worker: Worker,
  sessions: readonly TerminalSession[],
  filter: FleetFilter,
): boolean {
  switch (filter) {
    case "all":
      return true;
    case "running":
      return isAgentRunning(worker, sessions);
    default:
      return worker.status === filter;
  }
}
