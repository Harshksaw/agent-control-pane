// What the worker update panel shows and allows (D-056, spec
// docs/superpowers/specs/2026-10-29-worker-control-panel-design.md §3-4).
// Pure functions, so they are tested without a browser.
import { ApiError, type UpdateInfo, type UpdateState, type Worker } from "@ro/api-client";

export type UpdateTone = "ok" | "info" | "warn" | "bad" | "muted";

export interface UpdateView {
  /** The chip's words and colour. */
  label: string;
  tone: UpdateTone;
  /** One or two sentences for the owner: what is happening and what to do. */
  summary: string;
  /** The running version, or "" when unknown. */
  current: string;
  /** The version the server offers, or "" when none. */
  offered: string;
  /** Words the worker gave for waiting or failing; empty when none. */
  reason: string;
  autoUpdate: boolean;
  /** The buttons: disabled with the reason, or enabled (reason ""). */
  check: { enabled: boolean; reason: string };
  install: { enabled: boolean; reason: string };
  /** While the worker is updating or restarting the page asks again sooner. */
  busy: boolean;
}

const OFFLINE = "The worker is offline.";
const OLD_WORKER =
  "This worker is older than update control. Update it once on its machine (run the install command again); after that you can update it from here.";

const COPY: Record<
  UpdateState,
  { label: string; tone: UpdateTone; summary: (v: Facts) => string }
> = {
  unknown: {
    label: "Not reported",
    tone: "muted",
    summary: () => "The worker has not said yet where it stands. Check for an update to ask it.",
  },
  up_to_date: {
    label: "Up to date",
    tone: "ok",
    summary: (v) =>
      v.offered
        ? `Running ${v.current}; the server offers ${v.offered}.`
        : `Running ${v.current || "the current version"}; the server offers no newer release.`,
  },
  pending: {
    label: "Update pending",
    tone: "info",
    summary: (v) => `${v.offered} is offered and will install on its own.`,
  },
  waiting_for_run: {
    label: "Waiting for a run",
    tone: "warn",
    summary: (v) =>
      `${v.offered} is offered. A supervised run is active, so the worker waits and tries again every minute.`,
  },
  auto_update_off: {
    label: "Update available",
    tone: "info",
    summary: (v) =>
      `${v.offered} is offered. This worker has auto-update off, so it waits for you: choose Update now.`,
  },
  not_writable: {
    label: "Cannot self-update",
    tone: "warn",
    summary: () =>
      "The worker cannot replace its own program here (a root install). Run the install command again on the machine.",
  },
  failed_here: {
    label: "Failed here before",
    tone: "bad",
    summary: (v) =>
      `${v.offered} started badly on this machine before and was rolled back. Run the install command again on the machine to try it.`,
  },
  downloading: {
    label: "Updating…",
    tone: "info",
    summary: (v) => `Downloading and checking ${v.offered}. The worker will restart by itself.`,
  },
  restarting: {
    label: "Restarting…",
    tone: "info",
    summary: () => "The new version is in place. The worker is restarting and will reconnect.",
  },
  dev_build: {
    label: "Development build",
    tone: "muted",
    summary: () => "This is a development build; it never updates itself.",
  },
  no_release_key: {
    label: "No release key",
    tone: "warn",
    summary: () => "This build carries no release key, so it installs nothing.",
  },
  error: {
    label: "Update failed",
    tone: "bad",
    summary: () => "The last attempt did not work and the worker stayed on its version. Try again.",
  },
};

interface Facts {
  current: string;
  offered: string;
}

/** States in which Update now can do something. */
const CAN_INSTALL: UpdateState[] = ["auto_update_off", "pending", "error"];

const INSTALL_WHY_NOT: Partial<Record<UpdateState, string>> = {
  unknown: "Check for an update first.",
  up_to_date: "There is nothing newer to install.",
  waiting_for_run: "It updates by itself when the run ends.",
  not_writable: "The worker cannot replace itself here; use the install command on the machine.",
  failed_here:
    "This release failed on this machine before; use the install command on the machine.",
  downloading: "It is already updating.",
  restarting: "It is already restarting.",
  dev_build: "A development build never updates.",
  no_release_key: "This build cannot verify a release.",
};

/**
 * The panel for a worker, or null when the control plane does not report
 * update state (a response without the field).
 */
export function updateView(worker: Worker): UpdateView | null {
  const info = worker.update;
  if (info === undefined) return null;
  if (info === null) return offlineView(worker);
  if (!info.supported) return unsupportedView(worker);
  const facts = {
    current: info.current_version || worker.worker_version,
    offered: info.offered_version,
  };
  const copy = COPY[info.state];
  const busy = info.state === "downloading" || info.state === "restarting";
  const canInstall = CAN_INSTALL.includes(info.state);
  return {
    label: copy.label,
    tone: copy.tone,
    summary: copy.summary(facts),
    current: facts.current,
    offered: facts.offered,
    // Waiting for a run says its reason in the summary already.
    reason: info.state === "waiting_for_run" ? "" : info.reason,
    autoUpdate: info.auto_update,
    check: busy
      ? { enabled: false, reason: "It is updating right now." }
      : { enabled: true, reason: "" },
    install: canInstall
      ? { enabled: true, reason: "" }
      : { enabled: false, reason: INSTALL_WHY_NOT[info.state] ?? "" },
    busy,
  };
}

function offlineView(worker: Worker): UpdateView {
  return {
    label: "Offline",
    tone: "muted",
    summary: "Update state shows when the worker is connected.",
    current: worker.worker_version,
    offered: "",
    reason: "",
    autoUpdate: true,
    check: { enabled: false, reason: OFFLINE },
    install: { enabled: false, reason: OFFLINE },
    busy: false,
  };
}

function unsupportedView(worker: Worker): UpdateView {
  return {
    label: "Update on the machine",
    tone: "warn",
    summary: OLD_WORKER,
    current: worker.worker_version,
    offered: "",
    reason: "",
    autoUpdate: true,
    check: { enabled: false, reason: OLD_WORKER },
    install: { enabled: false, reason: OLD_WORKER },
    busy: false,
  };
}

/** What a finished Check for update or Update now tells the owner. */
export function outcomeText(kind: "check" | "install", info: UpdateInfo): string {
  const v = info.offered_version;
  switch (info.state) {
    case "up_to_date":
      return v ? `Checked: up to date (the server offers ${v}).` : "Checked: up to date.";
    case "auto_update_off":
      return `Checked: ${v} is available. Choose Update now to install it.`;
    case "pending":
    case "downloading":
      return `Updating to ${v}. The worker restarts by itself when it is done.`;
    case "restarting":
      return "The new version is in place. The worker is restarting.";
    case "waiting_for_run":
      return `${v} will install when the running work ends.`;
    case "failed_here":
    case "not_writable":
    case "dev_build":
    case "no_release_key":
    case "error":
      return kind === "install"
        ? "Not updated. See the reason above."
        : "Checked. See the reason above.";
    default:
      return "The worker answered, but not with a state this page knows.";
  }
}

/** Words for a refused or failed request. */
export function updateProblemText(err: unknown): string {
  if (err instanceof ApiError) {
    switch (err.problem?.code) {
      case "worker_offline":
        return "The worker went offline.";
      case "not_supported":
        return OLD_WORKER;
      case "busy":
        return "A request to this worker is already waiting for its answer. Try again in a moment.";
      case "worker_timeout":
        return "The worker did not answer in time. It may be busy; try again.";
      case "worker_busy":
        return "The worker's connection is not keeping up. Try again in a moment.";
      case "not_found":
        return "This worker no longer exists.";
    }
    if (err.status === 401) return "You are signed out. Sign in again.";
  }
  return "The request failed. Try again.";
}
