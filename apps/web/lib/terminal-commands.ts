// Words for the commands that start, change and end agents (D-035): what a
// request is doing, why the worker refused it, and what an API error means.

import { ApiError, type TerminalRequest, type TerminalSession } from "@ro/api-client";

import { folderName } from "./agent-folders";
import { HOME_TMUX, formatAgentLabel, homeLabel } from "./agents";

/** What a request does, in words: while pending, and when it failed. */
export interface RequestWords {
  pending: string;
  failed: string;
}

function inFolder(path: string): string {
  const name = folderName(path);
  return name ? ` in ${name}` : "";
}

/** `session` is the one the request restarts or ends, when known. */
export function describeRequest(
  request: TerminalRequest,
  session: TerminalSession | null | undefined,
): RequestWords {
  const agent = formatAgentLabel(request.agent_type || session?.agent_type);
  switch (request.kind) {
    case "start":
      if (request.tmux_name === HOME_TMUX) {
        return {
          pending: `Starting ${homeLabel(request.agent_type)}…`,
          failed: `${homeLabel(request.agent_type)} could not start`,
        };
      }
      return {
        pending: `Starting ${agent}${inFolder(request.directory)}…`,
        failed: `${agent} could not start${inFolder(request.directory)}`,
      };
    case "end": {
      const ending = formatAgentLabel(session?.agent_type);
      return { pending: `Ending ${ending}…`, failed: `${ending} could not be ended` };
    }
    case "restart": {
      if (session?.status === "exited") {
        const folder = request.directory || session.workspace_dir;
        const same = request.agent_type === session.agent_type && folder === session.workspace_dir;
        return same
          ? {
              pending: `Starting ${agent} again${inFolder(folder)}…`,
              failed: `${agent} could not start again`,
            }
          : {
              pending: `Starting ${agent}${inFolder(folder)}…`,
              failed: `${agent} could not start${inFolder(folder)}`,
            };
      }
      if (session && request.agent_type !== session.agent_type) {
        return { pending: `Switching to ${agent}…`, failed: `Could not switch to ${agent}` };
      }
      if (request.directory) {
        const to = folderName(request.directory) || request.directory;
        return {
          pending: `Moving ${agent} to ${to}…`,
          failed: `Could not move ${agent} to ${to}`,
        };
      }
      return { pending: `Restarting ${agent}…`, failed: `${agent} could not restart` };
    }
  }
  return { pending: "Working…", failed: "Refused" };
}

const REFUSAL_REASONS: Record<string, string> = {
  unknown_agent: "The worker does not know that agent.",
  not_installed: "That agent is not installed on this machine.",
  stale: "The tab changed since this page last looked. Try again.",
  busy: "That tab is already starting or ending.",
  limit: "The machine already runs as many agents as it allows.",
  bad_directory: "The machine cannot use that folder.",
  folder_in_use: "Another agent runs in that folder.",
  failed: "tmux could not start the agent.",
};

/** The worker's own words for a refusal, else what its reason means. */
export function refusalText(request: TerminalRequest): string {
  if (request.detail) return request.detail;
  return REFUSAL_REASONS[request.reason] ?? "The worker refused.";
}

export const NO_ANSWER_TEXT = "The machine did not answer within 30 seconds. Try again.";

/**
 * What an error from startTerminal, restartTerminal or endTerminal means,
 * for the dialog that sent it. `max` is the worker's agent limit, if known.
 */
export function commandErrorText(err: unknown, max?: number | null): string {
  if (!(err instanceof ApiError)) return "Could not reach the control plane. Try again.";
  switch (err.problem?.code) {
    case "worker_offline":
      return "This machine is offline. Try again once it reconnects.";
    case "not_supported":
      return "Update this worker to run agents in parallel.";
    case "busy":
      return "Another request for this tab is still in progress. Wait a moment and try again.";
    case "limit_reached":
      return max
        ? `This machine already runs ${max} agents, the most it allows. End one first.`
        : "This machine already runs as many agents as it allows. End one first.";
    case "folder_in_use":
      return "Another agent is already running in that folder, or in one inside or around it.";
    case "not_live":
      return "That agent is no longer the one in this tab. The page refreshes in a moment.";
    case "agent_not_installed":
      return "That agent is not installed on this machine.";
    case "invalid_directory":
      return "Use an absolute path, or one starting with ~/";
    case "not_found":
      return "This machine or agent no longer exists.";
    case "home_exists":
      return "This machine already runs a Home tab.";
    case "home_folder":
      return "The Home tab always runs in the projects root.";
    case "not_awaiting":
      return "That request is no longer waiting for you: it was answered, it expired, or its agent ended.";
  }
  return err.problem?.detail || `The control plane answered ${err.status}. Try again.`;
}

/** What an error from starting the Home tab means: an old worker needs updating for Home. */
export function homeErrorText(err: unknown, max?: number | null): string {
  if (err instanceof ApiError && err.problem?.code === "not_supported") {
    return "Update this worker to run a Home tab.";
  }
  return commandErrorText(err, max);
}
