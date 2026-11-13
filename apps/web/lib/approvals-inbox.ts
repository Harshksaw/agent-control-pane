// The approvals inbox's rules (Run UI design §5, plan B4). Pure, so they are
// tested without a browser.
//
// The list comes from GET /api/v1/approvals?state=pending. A request a
// person has answered stays in that list until its worker applies the
// answer, so the inbox keeps the ids it answered and leaves them out.

import type { ApprovalChoice, PendingApproval } from "@ro/api-client";

/** How often the inbox reads the list while the tab is visible. */
export const INBOX_POLL_MS = 5000;

/** The ids this page answered, with the answer, until the list drops them. */
export type Answered = ReadonlyMap<string, ApprovalChoice>;

/** The requests still waiting for this person: not yet answered here. */
export function waiting(list: readonly PendingApproval[], answered: Answered): PendingApproval[] {
  return list.filter((a) => !answered.has(a.id));
}

/**
 * Forget answers the server no longer lists (the worker applied them), so
 * the map does not grow; keep those it still lists.
 */
export function pruneAnswered(
  list: readonly PendingApproval[],
  answered: Answered,
): Map<string, ApprovalChoice> {
  const listed = new Set(list.map((a) => a.id));
  return new Map([...answered].filter(([id]) => listed.has(id)));
}

/** The badge's text: nothing at 0, the count up to 99, then "99+". */
export function badgeText(count: number): string {
  if (count <= 0) return "";
  return count > 99 ? "99+" : String(count);
}

/** Time left before a request expires, e.g. "4m 05s left"; "Expired" at 0. */
export function timeLeft(expiresAt: string, now: number): string {
  const ms = Date.parse(expiresAt) - now;
  if (!Number.isFinite(ms) || ms <= 0) return "Expired";
  const s = Math.floor(ms / 1000);
  const h = Math.floor(s / 3600);
  const m = Math.floor((s % 3600) / 60);
  const sec = s % 60;
  if (h > 0) return `${h}h ${String(m).padStart(2, "0")}m left`;
  if (m > 0) return `${m}m ${String(sec).padStart(2, "0")}s left`;
  return `${sec}s left`;
}

/** A task's first non-blank line, for one row. */
export function firstLine(text: string): string {
  return (
    text
      .split("\n")
      .map((l) => l.trim())
      .find((l) => l !== "") ?? ""
  );
}

/** What the row says once answered, from the decision's answer. */
export function answeredText(choice: ApprovalChoice, delivered: boolean): string {
  const word = choice === "allow_once" ? "Allowed once" : "Denied";
  return delivered ? `${word}: sent to the worker` : `${word}: sent when the worker reconnects`;
}
