"use client";

import type { Worker } from "@ro/api-client";
import { Minimize2 } from "@ro/ui";

import { iconOf } from "@/lib/worker-appearance";
import { ActivityDot } from "../activity-dot";
import { WorkerAvatar } from "../worker-avatar";
import type { HeaderActivity } from "./workspace-header";

interface FocusBarProps {
  worker: Worker;
  agentLabel: string;
  activity: HeaderActivity;
  onExit: () => void;
}

/**
 * The slim bar that is all focus mode keeps above the terminal (§11.2).
 * `Esc` belongs to the terminal, so the exit is this button or `⌘⇧F`.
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
        <span className="shrink-0">{agentLabel}</span>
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
        <kbd className="hidden rounded bg-zinc-800 px-1.5 py-0.5 font-mono text-[10px] text-zinc-400 sm:inline-block">
          ⌘⇧F
        </kbd>
      </button>
    </div>
  );
}
