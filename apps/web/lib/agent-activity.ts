// Activity lines for a worker's agents (spec §4.9): "Codex started in
// website by you", "Agent changed to OpenCode", "… ended", and refusals.
// Built from what the workspace page already polls, the sessions and the
// worker's terminal_requests, until the ledger timeline has an API (B4).

import type { TerminalRequest, TerminalSession, Worker } from "@ro/api-client";

import { folderName } from "./agent-folders";
import { formatAgentLabel } from "./agents";
import { describeRequest, refusalText } from "./terminal-commands";

/**
 * A session that starts within this long of the previous one in its tab
 * ending replaced it. The control plane ends the old row and starts the new
 * one in one transaction (§4.8), or a moment apart when the old agent's exit
 * report comes first.
 */
export const REPLACED_WITHIN_MS = 5_000;

export interface ActivityLine {
  key: string;
  atMs: number;
  text: string;
  /** The worker's words, for a refusal. */
  detail?: string;
  tone: "info" | "warning";
}

const ms = (iso: string | null | undefined) => Date.parse(iso ?? "");

function where(dir: string): string {
  const name = folderName(dir);
  return name ? ` in ${name}` : "";
}

/**
 * Newest first. Only the browser starts extra tabs, and only the worker's
 * owner can, so a start there is "by you"; the main tab also starts on its
 * own with the worker, so its starts do not say who.
 */
export function agentActivity(
  sessions: TerminalSession[],
  requests: TerminalRequest[],
  worker?: Worker | null,
): ActivityLine[] {
  const lines: ActivityLine[] = [];
  const bySlot = new Map<string, TerminalSession[]>();
  for (const s of sessions) bySlot.set(s.tmux_name, [...(bySlot.get(s.tmux_name) ?? []), s]);

  for (const list of bySlot.values()) {
    list.sort((a, b) => ms(a.started_at) - ms(b.started_at) || a.id.localeCompare(b.id));
    list.forEach((s, i) => {
      const prev = list[i - 1];
      const next = list[i + 1];
      const agent = formatAgentLabel(s.agent_type);
      const startMs = ms(s.started_at);
      const replaced =
        prev?.ended_at != null && Math.abs(startMs - ms(prev.ended_at)) <= REPLACED_WITHIN_MS;
      let text: string;
      // With several tabs, each line names the folder, so it says which tab.
      if (prev && replaced) {
        if (prev.agent_type !== s.agent_type) {
          text = `Agent changed to ${agent}${where(s.workspace_dir)}`;
        } else if (prev.workspace_dir !== s.workspace_dir) {
          const from = folderName(prev.workspace_dir);
          text = `${agent} moved${from ? ` from ${from}` : ""} to ${folderName(s.workspace_dir) || s.workspace_dir}`;
        } else {
          text = `${agent} restarted${where(s.workspace_dir)}`;
        }
      } else {
        const again =
          prev !== undefined &&
          prev.agent_type === s.agent_type &&
          prev.workspace_dir === s.workspace_dir;
        text = `${agent} started${again ? " again" : ""}${where(s.workspace_dir)}${
          s.slot === "extra" ? " by you" : ""
        }`;
      }
      lines.push({ key: `${s.id}:start`, atMs: startMs, text, tone: "info" });

      if (s.ended_at) {
        const endMs = ms(s.ended_at);
        const replacedByNext =
          next !== undefined && Math.abs(ms(next.started_at) - endMs) <= REPLACED_WITHIN_MS;
        if (!replacedByNext) {
          lines.push({
            key: `${s.id}:end`,
            atMs: endMs,
            text: `${agent} ended${where(s.workspace_dir)}`,
            tone: "info",
          });
        }
      }
    });
  }

  for (const r of requests) {
    if (r.state !== "refused") continue;
    const session = sessions.find((s) => s.id === r.session_id);
    lines.push({
      key: `${r.id}:refused`,
      atMs: ms(r.at),
      text: describeRequest(r, session).failed,
      detail: refusalText(r),
      tone: "warning",
    });
  }

  if (worker?.session) {
    lines.push({
      key: `${worker.session.id}:connect`,
      atMs: ms(worker.session.started_at),
      text: "Worker connected",
      tone: "info",
    });
  }

  return lines.filter((l) => Number.isFinite(l.atMs)).sort((a, b) => b.atMs - a.atMs);
}
