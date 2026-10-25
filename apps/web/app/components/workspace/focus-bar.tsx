"use client";

import type { Worker } from "@ro/api-client";
import { Minimize2 } from "@ro/ui";

import { iconOf } from "@/lib/worker-appearance";
import { ActivityDot } from "../activity-dot";
import { WorkerAvatar } from "../worker-avatar";
import type { HeaderActivity } from "./workspace-header";

interface FocusBarProps {
  worker: Worker;
  /** The selected tab: "Codex · website". */
  agentLabel: string;
  activity: HeaderActivity;
  onExit: () => void;
}

/**
 * The slim bar that is all focus mode keeps above the terminal (§11.2).
 * Every key typed into the terminal belongs to the agent, `Esc` and `⌘⇧F`
 * included, so this button is the exit; `⌘⇧F` works only from outside it.
 */
export function FocusBar({ worker, agentLabel, activity, onExit }: FocusBarProps) {
  return (
    <div
      data-testid="focus-bar"
      className="flex h-9 shrink-0 items-center justify-between gap-3 border-b border-zinc-800 bg-zinc-900 px-3 text-xs text-zinc-300"
    >
      <div className="flex min-w-0 items-center gap-2">
        <WorkerAvatar icon={iconOf(worker)} size="sm" />
        <span className="truncate font-semibold text-zinc-100">{worker.display_name}</span>
        <span className="text-zinc-600">·</span>
        <span className="min-w-0 truncate">{agentLabel}</span>
        <ActivityDot
          workerStatus={worker.status}
          sessionStatus={activity.sessionStatus}
          lastOutputUnixMs={activity.lastOutputUnixMs}
          endedAt={activity.endedAt}
          lastHeartbeatAt={worker.session?.last_heartbeat_at}
        />
      </div>
      <button
        type="button"
        data-testid="focus-exit-button"
        onClick={onExit}
        className="flex shrink-0 items-center gap-1.5 rounded-md px-2 py-1 font-medium text-zinc-300 transition-colors hover:bg-zinc-800 hover:text-white"
      >
        <Minimize2 className="h-3.5 w-3.5" />
        <span>Exit focus</span>
      </button>
    </div>
  );
}
