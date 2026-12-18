// Install CodeBurn from the dashboard (D-089): what the Usage section offers,
// from the worker's usage_reader. Pure functions, so they are tested without
// a browser.
import { ApiError, type UsageReaderInfo } from "@ro/api-client";

import { updateProblemText } from "./worker-update";

export type ReaderInstallView =
  /** Nothing to offer here: the section keeps its command to run by hand. */
  | { kind: "hidden" }
  | { kind: "offer"; label: string; version: string }
  | { kind: "no_npm"; text: string }
  | { kind: "installing"; text: string }
  | { kind: "installed"; text: string }
  | { kind: "failed"; text: string; label: string | null; version: string };

/** The button's words: Install, or Update when an older CodeBurn is there. */
function offerLabel(r: UsageReaderInfo): string {
  return r.installed_version
    ? `Update CodeBurn to ${r.offered_version}`
    : `Install CodeBurn ${r.offered_version}`;
}

/**
 * What to show for a worker's CodeBurn. sending is a request on its way.
 * startedOn is the reported_at of the status the owner clicked on, once the
 * worker took the request: until the worker reports again, the page still
 * holds that older status, so it says installing; any newer report (the
 * install's own, or one after a worker restart) is believed instead.
 */
export function readerInstallView(
  r: UsageReaderInfo | null | undefined,
  sending: boolean,
  startedOn: string | null | undefined,
): ReaderInstallView {
  if (!r || r.state === "unknown") return { kind: "hidden" };
  const v = r.offered_version;
  if (r.state === "installed") {
    return {
      kind: "installed",
      text: `CodeBurn ${v} is installed. Claude Code's plan limits appear with the next read, in a few seconds.`,
    };
  }
  const waitingForReport =
    startedOn !== undefined && startedOn !== null && r.reported_at === startedOn;
  if (sending || r.state === "installing" || waitingForReport) {
    return {
      kind: "installing",
      text: `Installing CodeBurn ${v} on this machine. It takes up to a few minutes.`,
    };
  }
  if (r.state === "failed") {
    return {
      kind: "failed",
      text: `The last install failed: ${r.reason || "the worker did not say why"}.`,
      label: r.npm_available ? offerLabel(r) : null,
      version: v,
    };
  }
  if (r.installed_version === v) return { kind: "hidden" };
  if (!r.npm_available) {
    return {
      kind: "no_npm",
      text: "npm is not on this machine's PATH, so the dashboard cannot install CodeBurn. Install Node.js there, or run the command below by hand.",
    };
  }
  return { kind: "offer", label: offerLabel(r), version: v };
}

/** The confirmation: what runs, where, and as whom. */
export function readerInstallQuestion(
  workerName: string,
  version: string,
): {
  title: string;
  body: string;
} {
  return {
    title: `Install CodeBurn ${version} on ${workerName}?`,
    body: `The worker runs "npm install --global --prefix ~/.local --ignore-scripts codeburn@${version}" as the user that runs ro-worker. CodeBurn then reads Claude Code's usage files on that machine to show its plan limits, every five minutes. Nothing else is changed, and Node.js is never installed.`,
  };
}

/** Why a request did not start an install, in words for the owner. */
export function readerInstallProblemText(err: unknown): string {
  if (err instanceof ApiError) {
    switch (err.problem?.code) {
      case "refused": {
        const why = err.problem.detail?.trim();
        return why
          ? `The worker did not install CodeBurn: ${why}.`
          : "The worker did not install CodeBurn.";
      }
      case "worker_offline":
        return "The worker is offline, or went away before it answered.";
      case "not_supported":
        return "This worker cannot install CodeBurn from the dashboard. Update it, or run the command by hand.";
      case "worker_timeout":
        return "The worker did not answer within 25 s. It may still be checking; look again in a moment.";
    }
  }
  return updateProblemText(err);
}
