// What the dashboard shows of a worker's AI usage (D-053, spec
// docs/superpowers/specs/2026-10-28-worker-usage-design.md §4.5; the native
// reader's additions, D-058, N7). Pure functions, so they are tested without
// a browser.
import type { AgentUsageToday, Worker, WorkerUsage } from "@ro/api-client";

import { formatTimeAgo } from "./time";

type Agent = WorkerUsage["agents"][number];

/** The command that gives a worker usage, run as the user that runs its agents. */
export const INSTALL_COMMAND = "npm install -g codeburn@0.9.27";

/** Figures older than this show an age stamp (spec §4.5). */
export const STALE_MS = 10 * 60_000;

/** A plan window is amber from here, and red from RED_PCT. */
export const AMBER_PCT = 75;
export const RED_PCT = 90;

/** $9.68; under a cent but not nothing: <$0.01. */
export function formatCost(usd: number): string {
  if (usd > 0 && usd < 0.005) return "<$0.01";
  if (usd >= 1000) return `$${Math.round(usd).toLocaleString("en-US")}`;
  return `$${usd.toFixed(2)}`;
}

/** 950, 1.2K, 34K, 5.6M, 1.2B. */
export function formatTokens(n: number): string {
  const units: [number, string][] = [
    [1e9, "B"],
    [1e6, "M"],
    [1e3, "K"],
  ];
  for (const [size, suffix] of units) {
    if (n >= size) {
      const v = n / size;
      return `${v >= 100 ? Math.round(v) : v >= 10 ? v.toFixed(0) : v.toFixed(1)}${suffix}`.replace(
        ".0",
        "",
      );
    }
  }
  return String(Math.round(n));
}

/** Every token of the day: input, output and both cache kinds. */
export function totalTokens(t: AgentUsageToday): number {
  return t.input_tokens + t.output_tokens + t.cache_read_tokens + t.cache_write_tokens;
}

/** The cost of a day with calls to a model the worker has no price for is low (D-058). */
export function costIncomplete(t: AgentUsageToday | null | undefined): boolean {
  return t?.cost_incomplete === true;
}

/** $9.68, or $9.68+ when some calls have no price. */
export function formatAgentCost(t: AgentUsageToday): string {
  return costIncomplete(t) ? `${formatCost(t.cost_usd)}+` : formatCost(t.cost_usd);
}

/** "99% hit", "75% hit"; "" when hit rate is zero or missing. */
export function formatCacheHit(hitPct: number | null | undefined): string {
  if (hitPct == null || hitPct <= 0) return "";
  return `${Math.round(hitPct)}% hit`;
}

export const COST_INCOMPLETE_NOTE =
  "Cost incomplete: some of today's calls came without a known price. Their tokens count, their cost does not, so the real figure may be higher.";

/**
 * "as of 2h ago" for plan windows read from the agent's own files (Codex
 * without CodeBurn, D-058); "" for windows read live, or none.
 */
export function quotaAsOf(agent: Agent, nowMs = Date.now()): string {
  if (!agent.quota_as_of || agent.quota.length === 0) return "";
  const at = Date.parse(agent.quota_as_of);
  if (Number.isNaN(at)) return "";
  return `as of ${formatTimeAgo(at, nowMs)}`;
}

/**
 * Who read the figures, for the worker page's caption. On the worker's own
 * reader, windows without an "as of" were read live by CodeBurn (D-058).
 */
export function readerCaption(usage: WorkerUsage): string {
  const v = usage.reader_version ? ` ${usage.reader_version}` : "";
  if (usage.reader === "native") {
    const live = usage.agents.some((a) => a.quota.length > 0 && !a.quota_as_of);
    return `by the worker itself (ro-worker${v})${live ? ", plan limits by CodeBurn" : ""}`;
  }
  if (usage.reader === "codeburn") return `by CodeBurn${v}`;
  return usage.reader ? `by ${usage.reader}${v}` : "";
}

/**
 * Why an agent has no plan windows, by reader: on the worker's own reader
 * Claude Code's need CodeBurn, and Codex's come from its files (D-058).
 */
export function noQuotaText(usage: WorkerUsage, agent: Agent): { text: string; command?: string } {
  const still = "Today's figures above still count.";
  const off = "or they are turned off (RO_USAGE_QUOTA=off)";
  if (usage.reader === "native" && agent.agent_type === "claude-code") {
    return {
      text: `No plan limits: Claude Code's come only from CodeBurn, so they are missing when it is not installed, not signed in or refused by the provider, when RO_USAGE_READER=native, ${off}. ${still} If CodeBurn is not installed, run this as the user that runs the worker's agents:`,
      command: INSTALL_COMMAND,
    };
  }
  if (usage.reader === "native") {
    return {
      text: `No plan limits: none current in the agent's own files and none from CodeBurn, ${off}. ${still}`,
    };
  }
  return {
    text: `The plan limits could not be read (not signed in, the provider refused, ${off}). ${still}`,
  };
}

export type WindowTone = "ok" | "warn" | "bad";

export function windowTone(usedPct: number): WindowTone {
  if (usedPct >= RED_PCT) return "bad";
  if (usedPct >= AMBER_PCT) return "warn";
  return "ok";
}

/** "5-hour" → "5h", "Weekly" → "week"; another label is kept, shortened. */
export function shortLabel(label: string): string {
  const l = label.trim();
  if (/^5[\s-]?(h|hr|hour)s?$/i.test(l)) return "5h";
  if (/^(week|weekly|7[\s-]?day)s?$/i.test(l)) return "week";
  if (/^(day|daily)$/i.test(l)) return "day";
  if (/^(month|monthly)$/i.test(l)) return "month";
  return l.length > 12 ? `${l.slice(0, 11)}…` : l;
}

/** "resets in 2h 5m", "resets in 3d"; "" without a reset time. */
export function resetText(resetsAt: string | null, nowMs = Date.now()): string {
  if (!resetsAt) return "";
  const at = Date.parse(resetsAt);
  if (Number.isNaN(at)) return "";
  const min = Math.round((at - nowMs) / 60_000);
  if (min <= 0) return "resets now";
  if (min < 60) return `resets in ${min}m`;
  const hours = Math.floor(min / 60);
  if (hours < 24) return min % 60 > 0 ? `resets in ${hours}h ${min % 60}m` : `resets in ${hours}h`;
  const days = Math.floor(hours / 24);
  return `resets in ${days}d`;
}

/**
 * "3 min ago" when the figures are old or the worker is offline, else "":
 * a fresh number needs no stamp.
 */
export function ageStamp(usage: WorkerUsage, online: boolean, nowMs = Date.now()): string {
  const at = Date.parse(usage.collected_at);
  if (Number.isNaN(at)) return "";
  if (online && nowMs - at <= STALE_MS) return "";
  return formatTimeAgo(at, nowMs);
}

export type UsageView =
  | { kind: "none" }
  | { kind: "figures"; usage: WorkerUsage }
  | { kind: "notice"; title: string; body: string; command?: string };

/** What to show for a worker: its figures, a notice saying why there are none, or nothing. */
export function usageView(usage: WorkerUsage | null | undefined): UsageView {
  if (!usage) return { kind: "none" };
  switch (usage.status) {
    case "ok":
      return { kind: "figures", usage };
    case "not_installed":
      return {
        kind: "notice",
        title: "Usage needs CodeBurn on this machine",
        body: "This worker reads usage only with CodeBurn. If it is older than the worker's own reader, updating it is enough. If it is set to RO_USAGE_READER=codeburn, run this as the user that runs the worker's agents, then wait a few minutes:",
        command: INSTALL_COMMAND,
      };
    case "unsupported":
      return {
        kind: "notice",
        title: `CodeBurn ${usage.reader_version ?? "(unknown version)"} is not one this worker reads`,
        body: "Install the version it reads:",
        command: INSTALL_COMMAND,
      };
    case "failed":
      return {
        kind: "notice",
        title: "Usage could not be read",
        body: usage.detail ?? "The reader failed.",
      };
    case "off":
      return {
        kind: "notice",
        title: "Usage off",
        body: "This worker was started with RO_USAGE=off.",
      };
  }
}

export interface FleetCost {
  /** Dollars summed over the workers counted. */
  usd: number;
  /** How many workers were counted. */
  workers: number;
  /** The day they cover, YYYY-MM-DD. */
  day: string;
  /** Some agent counted had calls with no price, so usd is low. */
  incomplete: boolean;
}

/**
 * Today's API-equivalent cost across the fleet: the workers with usage ok for
 * the latest day any of them reports. A worker on another day (another time
 * zone, or silent since yesterday) is left out rather than added to a
 * different day's number. null when no worker has figures.
 */
export function fleetCost(workers: Worker[]): FleetCost | null {
  const counted = workers.flatMap((w) => {
    const u = w.usage;
    if (!u || u.status !== "ok" || !u.day) return [];
    const usd = u.agents.reduce((sum, a) => sum + (a.today?.cost_usd ?? 0), 0);
    const incomplete = u.agents.some((a) => costIncomplete(a.today));
    return [{ day: u.day, usd, incomplete }];
  });
  if (counted.length === 0) return null;
  const day = counted.reduce((latest, c) => (c.day > latest ? c.day : latest), counted[0]!.day);
  const same = counted.filter((c) => c.day === day);
  return {
    usd: same.reduce((sum, c) => sum + c.usd, 0),
    workers: same.length,
    day,
    incomplete: same.some((c) => c.incomplete),
  };
}
