// Where a supervised run stands, as one word (Run UI design §2): Queued,
// Running and Stopping while it is active, its outcome once it has ended.
// The word is always shown beside its icon, never colour alone. Pure, so
// it is tested without a browser.

import type { Run } from "@ro/api-client";

export type RunStatusKey =
  | "queued"
  | "running"
  | "stopping"
  | "succeeded"
  | "failed"
  | "cancelled"
  | "limit_reached"
  | "lost"
  | "ended";

export type RunTone = "active" | "ok" | "bad" | "muted" | "warn";

export interface RunStatus {
  key: RunStatusKey;
  word: string;
  tone: RunTone;
  active: boolean;
}

const ENDED: Record<NonNullable<Run["outcome"]>, Omit<RunStatus, "key" | "active">> = {
  succeeded: { word: "Succeeded", tone: "ok" },
  failed: { word: "Failed", tone: "bad" },
  cancelled: { word: "Cancelled", tone: "muted" },
  limit_reached: { word: "Limit reached", tone: "warn" },
  lost: { word: "Lost", tone: "bad" },
};

/** An ended run's outcome as its word ("Limit reached"), as runStatus says it. */
export function outcomeWord(outcome: Run["outcome"] | string | null | undefined): string {
  return runStatus({ state: "ended", outcome: (outcome || null) as Run["outcome"] }).word;
}

/** Whether the run has not ended: queued, running or stopping. */
export function isActiveRun(run: Pick<Run, "state">): boolean {
  return run.state !== "ended";
}

/** The run's word and tone: its state while active, its outcome once ended. */
export function runStatus(run: Pick<Run, "state" | "outcome">): RunStatus {
  switch (run.state) {
    case "queued":
      return { key: "queued", word: "Queued", tone: "active", active: true };
    case "running":
      return { key: "running", word: "Running", tone: "active", active: true };
    case "stopping":
      return { key: "stopping", word: "Stopping", tone: "active", active: true };
  }
  if (run.outcome && run.outcome in ENDED) {
    return { key: run.outcome, ...ENDED[run.outcome], active: false };
  }
  // An outcome newer than this page: still ended, said plainly.
  return {
    key: "ended",
    word: run.outcome ? String(run.outcome) : "Ended",
    tone: "muted",
    active: false,
  };
}
