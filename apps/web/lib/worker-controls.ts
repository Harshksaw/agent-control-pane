// What the worker controls show and allow (D-057, spec
// docs/superpowers/specs/2026-10-30-worker-controls-design.md §3-5): the
// auto-update switch, Restart worker and End all agents. Pure functions, so
// they are tested without a browser; every state has words, never only a
// colour.
import {
  ApiError,
  type EndAllResult,
  type TerminalSession,
  type UpdateInfo,
  type Worker,
} from "@ro/api-client";

import { folderName } from "./agent-folders";
import { PARALLEL_FEATURE } from "./agent-tabs";
import { formatAgentLabel } from "./agents";
import { updateProblemText } from "./worker-update";

const OFFLINE = "The worker is offline.";

/** How long a restarted worker may take to come back before the panel says so. */
export const RESTART_BACK_WITHIN_MS = 60_000;
/** The control plane restarts a worker at most once a minute (OpenAPI restartWorker). */
export const RESTART_EVERY_MS = 60_000;

// ---- the auto-update switch ------------------------------------------------

export interface AutoUpdateSwitch {
  /** Whether the switch is drawn on. */
  checked: boolean;
  /** The setting in words, beside the switch: On, Off, Off — set on the machine… */
  text: string;
  enabled: boolean;
  /** Why it cannot be used; "" when it can. */
  reason: string;
  /** A note under it: Update now still works, or the running download goes on. "" for none. */
  note: string;
  /** A download is running: shown beside the switch, since turning it off does not stop it. */
  downloading: boolean;
}

/**
 * The switch for a worker. `saving` is true while a change is on its way;
 * `pending` is the value the worker last answered with, until a poll shows
 * it (null when there is none).
 */
export function autoUpdateSwitch(
  worker: Worker,
  saving: boolean,
  pending: boolean | null,
): AutoUpdateSwitch | null {
  const info = worker.update;
  if (info === undefined) return null;
  if (info === null) {
    return {
      checked: false,
      text: "Not known while offline",
      enabled: false,
      reason: OFFLINE,
      note: "",
      downloading: false,
    };
  }
  const downloading = info.state === "downloading";
  if (info.auto_update_locked) {
    return {
      checked: false,
      text: "Off — set on the machine",
      enabled: false,
      reason:
        "RO_AUTO_UPDATE=off is set on the machine, which the dashboard cannot change. Update now still works.",
      note: downloading ? DOWNLOAD_GOES_ON : "",
      downloading,
    };
  }
  const on = pending ?? info.auto_update;
  const base = {
    checked: on,
    text: saving ? "Saving…" : on ? "On" : "Off",
    downloading,
    note:
      downloading && !on ? DOWNLOAD_GOES_ON : !on ? "Update now still works while it is off." : "",
  };
  if (!info.supported || !info.can_set_auto_update) {
    return {
      ...base,
      enabled: false,
      reason: "Update this worker first: it is older than the auto-update switch.",
    };
  }
  return { ...base, enabled: !saving, reason: "" };
}

const DOWNLOAD_GOES_ON =
  "A download is already running. Turning auto-update off does not stop it: it installs and the worker restarts.";

/** What a saved switch tells the owner. */
export function autoUpdateSavedText(enabled: boolean, info: UpdateInfo): string {
  if (!enabled) {
    const stays = info.current_version
      ? `The worker stays on ${info.current_version} until you choose Update now.`
      : "The worker waits for you to choose Update now.";
    return info.state === "downloading"
      ? "Auto-update is off. The download already running goes on and installs."
      : `Auto-update is off. ${stays}`;
  }
  if (info.state === "pending" || info.state === "downloading") {
    return `Auto-update is on. ${info.offered_version || "The offered release"} is installing now.`;
  }
  if (info.state === "waiting_for_run") {
    return `Auto-update is on. ${info.offered_version || "The offered release"} installs when the run ends.`;
  }
  return "Auto-update is on.";
}

/** Words for a switch the worker or the control plane refused. */
export function autoUpdateProblemText(err: unknown): string {
  if (err instanceof ApiError) {
    switch (err.problem?.code) {
      case "locked":
        return "Auto-update is turned off on the machine (RO_AUTO_UPDATE=off), which the dashboard cannot change. Nothing was changed.";
      case "not_saved":
        return "The worker could not save the setting, so nothing changed. Its log on the machine says why.";
      case "not_supported":
        return "Update this worker first: it is older than the auto-update switch.";
      case "busy":
        return "Another request to this worker is waiting for its answer. Try again in a moment.";
    }
  }
  return updateProblemText(err);
}

// ---- Restart worker ----------------------------------------------------------

/**
 * A restart the panel follows. It lives in the page, so it survives the
 * panel moving between the rail and the Details tab.
 */
export interface RestartTrack {
  workerId: string;
  /** When the worker accepted, by this browser's clock; null when none is followed. */
  acceptedAtMs: number | null;
  /**
   * The worker's last_connected_at before the restart. It is back once a
   * later one shows: comparing the server's times with each other, not with
   * this browser's clock, which may be off.
   */
  sinceMs: number;
  /** No restart before this: the control plane allows one a minute. */
  notBeforeMs: number;
}

export type RestartPhase = "idle" | "restarting" | "back" | "late";

/** The worker's last_connected_at in ms, or NaN. */
function connectedAtMs(worker: Worker): number {
  return Date.parse(worker.last_connected_at);
}

/** The track for a restart the worker has just accepted. */
export function restartAccepted(worker: Worker, sinceMs: number, nowMs: number): RestartTrack {
  return {
    workerId: worker.id,
    acceptedAtMs: nowMs,
    // An unreadable time: anything readable afterwards counts as back.
    sinceMs: Number.isNaN(sinceMs) ? -Infinity : sinceMs,
    notBeforeMs: nowMs + RESTART_EVERY_MS,
  };
}

/** The last_connected_at to compare with, read before the restart is sent. */
export function restartBaseline(worker: Worker): number {
  return connectedAtMs(worker);
}

/** Where a followed restart is. */
export function restartPhase(
  track: RestartTrack | null,
  worker: Worker,
  nowMs: number,
): RestartPhase {
  if (!track || track.workerId !== worker.id || track.acceptedAtMs === null) return "idle";
  if (worker.status === "online" && connectedAtMs(worker) > track.sinceMs) return "back";
  if (nowMs - track.acceptedAtMs >= RESTART_BACK_WITHIN_MS) return "late";
  return "restarting";
}

export interface RestartView {
  enabled: boolean;
  /** Why it cannot be used now; "" when it can. */
  reason: string;
  phase: RestartPhase;
  /** The followed restart in words; "" when idle. */
  status: string;
}

const RESTART_STATUS: Record<RestartPhase, string> = {
  idle: "",
  restarting: "Restarting… The worker accepted and is reconnecting. Its agents keep running.",
  back: "Restarted. The worker is back; its agents kept running.",
  late: "Not back after 60 s; it may need a look on the machine.",
};

export function restartView(
  worker: Worker,
  track: RestartTrack | null,
  nowMs: number,
): RestartView {
  const phase = restartPhase(track, worker, nowMs);
  const status = RESTART_STATUS[phase];
  const no = (reason: string): RestartView => ({ enabled: false, reason, phase, status });
  // The status says it is restarting; no second line for the same thing.
  if (phase === "restarting") return no("");
  const info = worker.update;
  if (worker.status !== "online" || !info) return no(OFFLINE);
  if (!info.supported || !info.can_restart) {
    return no(
      worker.os === "windows"
        ? "On Windows the worker's service manager restarts it: restart it on the machine."
        : "Update this worker first: it is older than Restart worker. Until then, restart it on the machine.",
    );
  }
  if (info.state === "downloading" || info.state === "restarting") {
    return no("It is installing an update and restarts by itself.");
  }
  if (track && track.workerId === worker.id && nowMs < track.notBeforeMs) {
    return no(tooSoonText(Math.ceil((track.notBeforeMs - nowMs) / 1000)));
  }
  return { enabled: true, reason: "", phase, status };
}

function tooSoonText(seconds: number): string {
  return `It was restarted less than a minute ago. Try again in ${Math.max(1, seconds)} s.`;
}

/** Seconds to wait after a 429, from Retry-After, else the documented minute. */
export function restartRetryAfterMs(err: unknown): number | null {
  if (!(err instanceof ApiError) || err.status !== 429) return null;
  return (err.retryAfterSeconds ?? RESTART_EVERY_MS / 1000) * 1000;
}

/** Words for a restart the worker or the control plane refused. */
export function restartProblemText(err: unknown): string {
  if (err instanceof ApiError) {
    switch (err.problem?.code) {
      case "busy": {
        const why = err.problem.detail?.trim();
        return why
          ? `The worker did not restart: ${why}. Try again when that is done.`
          : "The worker did not restart: it is busy. Try again in a moment.";
      }
      case "too_soon":
        return tooSoonText(err.retryAfterSeconds ?? RESTART_EVERY_MS / 1000);
      case "worker_timeout":
        return "The worker did not answer within 10 s. It may be stuck; if it does not come back, it needs a look on the machine.";
      case "worker_offline":
        return "The worker is offline, or went away before it answered. If it was restarting, it reconnects by itself.";
      case "not_supported":
        return "This worker cannot be restarted from the dashboard. Update it, or restart it on the machine.";
    }
  }
  return updateProblemText(err);
}

// ---- End all agents ---------------------------------------------------------

/** The live tabs: what End all ends (an ended_at of null, as the control plane counts). */
export function liveSessions(sessions: TerminalSession[]): TerminalSession[] {
  return sessions.filter((s) => s.ended_at === null);
}

export interface EndAllView {
  count: number;
  label: string;
  enabled: boolean;
  reason: string;
}

export function endAllView(worker: Worker, sessions: TerminalSession[]): EndAllView {
  const count = liveSessions(sessions).length;
  const label = `End all agents (${count})`;
  const no = (reason: string): EndAllView => ({ count, label, enabled: false, reason });
  if (worker.status !== "online") return no(OFFLINE);
  if (!worker.capabilities.features.includes(PARALLEL_FEATURE)) {
    return no("Update this worker first: it is older than ending agents from the dashboard.");
  }
  if (count === 0) return no("No agents are running.");
  return { count, label, enabled: true, reason: "" };
}

const agents = (n: number) => (n === 1 ? "1 agent" : `${n} agents`);

/** The confirmation's question and what it leaves alone (spec §5). */
export function endAllQuestion(worker: Worker, count: number): { title: string; body: string } {
  return {
    title: `End ${agents(count)} on ${worker.display_name}?`,
    body:
      count === 1
        ? "Its terminal closes; the folder is not touched."
        : "Their terminals close; the folders are not touched.",
  };
}

const SKIP_WORDS: Record<EndAllResult["skipped"][number]["reason"], string> = {
  busy: "a request for it is still waiting",
  not_live: "it had already ended",
  worker_offline: "the worker went away",
  failed: "the request could not be sent",
};

function tabName(sessionId: string, sessions: TerminalSession[]): string {
  const s = sessions.find((x) => x.id === sessionId);
  if (!s) return "A tab";
  const folder = folderName(s.workspace_dir);
  return `${formatAgentLabel(s.agent_type)}${folder ? ` in ${folder}` : ""}`;
}

/** What End all sent and skipped, in words; one line per skipped tab. */
export function endAllResultText(
  result: EndAllResult,
  sessions: TerminalSession[],
): { summary: string; skipped: string[] } {
  const ended = result.ended.length;
  const skipped = result.skipped.map(
    (s) => `${tabName(s.session_id, sessions)}: skipped, ${SKIP_WORDS[s.reason] ?? s.reason}.`,
  );
  let summary: string;
  if (ended === 0 && skipped.length === 0) summary = "There were no agents to end.";
  else if (ended === 0) summary = `Nothing was ended; ${agents(skipped.length)} skipped.`;
  else if (skipped.length === 0)
    summary = `Ending ${agents(ended)}. Their folders stay as they are.`;
  else summary = `Ending ${agents(ended)}; ${skipped.length} skipped.`;
  return { summary, skipped };
}

/** Words for an End all the control plane refused. */
export function endAllProblemText(err: unknown): string {
  if (err instanceof ApiError) {
    switch (err.problem?.code) {
      case "worker_offline":
        return "The worker is offline; nothing was sent.";
      case "not_supported":
        return "Update this worker first: it is older than ending agents from the dashboard.";
    }
  }
  return updateProblemText(err);
}
