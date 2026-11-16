"use client";

import Link from "next/link";
import type { TerminalSession, Worker } from "@ro/api-client";
import { Badge, Pencil } from "@ro/ui";

import { formatAgentLabel } from "@/lib/agents";
import { formatEndReason } from "@/lib/status";
import { formatTimeAgo } from "@/lib/time";
import { iconOf } from "@/lib/worker-appearance";
import { ActivityDot } from "./activity-dot";
import { UsageSummary } from "./usage";
import { WorkerAvatar } from "./worker-avatar";

interface WorkerCardProps {
  worker: Worker;
  liveSession?: TerminalSession | null | undefined;
  onRename?: (() => void) | undefined;
}

export function WorkerCard({ worker, liveSession, onRename }: WorkerCardProps) {
  const isOnline = worker.status === "online";
  const agentLabel = liveSession
    ? formatAgentLabel(liveSession.agent_type)
    : worker.capabilities.agents.length > 0
      ? formatAgentLabel(worker.capabilities.agents[0])
      : "No agent";

  const endReasonText = formatEndReason(worker.session?.end_reason);

  return (
    <div
      data-testid={`worker-card-${worker.id}`}
      className="flex min-w-0 flex-col justify-between rounded-xl border border-zinc-200/90 bg-white p-3.5 sm:p-5 shadow-sm hover:border-blue-400 hover:shadow-md hover:shadow-blue-500/5 dark:border-zinc-800 dark:bg-zinc-900 dark:hover:border-blue-500/70 transition-all duration-200"
    >
      <div>
        {/* Header: Name and Status */}
        <div className="flex items-start justify-between gap-2">
          <div className="flex min-w-0 items-center gap-2.5 sm:gap-3">
            <WorkerAvatar icon={iconOf(worker)} size="md" />
            <div className="min-w-0">
              <h3
                className="font-semibold text-zinc-950 dark:text-zinc-50 truncate text-sm sm:text-base"
                title={worker.display_name}
              >
                {worker.display_name}
              </h3>
              <p
                className="font-mono text-[11px] sm:text-xs text-zinc-500 dark:text-zinc-400 truncate mt-0.5"
                title={`${worker.host_name} · ${worker.id}`}
              >
                {worker.host_name !== worker.display_name ? worker.host_name : worker.id}
              </p>
            </div>
          </div>

          <Badge
            variant={isOnline ? "success" : "outline"}
            className="shrink-0 gap-1.5 font-mono text-[11px] sm:text-xs px-2 py-0.5"
          >
            <span
              className={`h-2 w-2 rounded-full ${
                isOnline
                  ? "bg-emerald-500 shadow-xs shadow-emerald-500/50"
                  : "bg-zinc-400 dark:bg-zinc-600"
              }`}
            />
            <span>{isOnline ? "online" : "offline"}</span>
          </Badge>
        </div>

        {/* Middle: Agent and Activity Status */}
        <div className="mt-3 sm:mt-4 space-y-1 border-t border-zinc-100 pt-2.5 sm:pt-3 dark:border-zinc-800">
          <div className="flex items-center justify-between gap-2 text-xs sm:text-sm">
            <span
              className="min-w-0 truncate font-semibold text-zinc-900 dark:text-zinc-100"
              title={agentLabel}
            >
              {agentLabel}
            </span>
            {isOnline ? (
              <ActivityDot
                workerStatus="online"
                sessionStatus={liveSession?.status ?? "running"}
                endedAt={liveSession?.ended_at}
                className="shrink-0"
              />
            ) : (
              <span className="shrink-0 text-[11px] sm:text-xs text-zinc-500 dark:text-zinc-400 font-mono">
                {worker.session?.last_heartbeat_at
                  ? `last seen ${formatTimeAgo(new Date(worker.session.last_heartbeat_at).getTime())}`
                  : "never seen"}
              </span>
            )}
          </div>

          {/* Machine info or end reason */}
          <div className="flex items-center justify-between text-[11px] sm:text-xs text-zinc-600 dark:text-zinc-300 font-mono pt-0.5 sm:pt-1">
            <span
              className="min-w-0 truncate"
              title={`${worker.os}/${worker.architecture} ${worker.worker_version}`}
            >
              {worker.os}/{worker.architecture} {worker.worker_version}
            </span>
            {!isOnline && endReasonText && (
              <span
                className="max-w-[60%] shrink-0 text-rose-600 dark:text-rose-400 truncate ml-2 font-medium"
                title={endReasonText}
              >
                {endReasonText}
              </span>
            )}
          </div>
        </div>

        {/* AI usage (D-053): today's cost and plan windows per agent. */}
        <UsageSummary worker={worker} />
      </div>

      {/* Footer Action */}
      <div className="mt-3.5 sm:mt-5 pt-2.5 sm:pt-3 border-t border-zinc-100 dark:border-zinc-800 flex items-center justify-between">
        {onRename ? (
          <button
            type="button"
            data-testid={`rename-worker-${worker.id}`}
            onClick={onRename}
            className="inline-flex items-center gap-1.5 py-1 text-xs font-medium text-zinc-600 hover:text-blue-600 dark:text-zinc-400 dark:hover:text-blue-400 transition-colors"
          >
            <Pencil className="h-3 w-3" />
            <span>Rename</span>
          </button>
        ) : (
          <span />
        )}
        <Link
          href={
            isOnline
              ? `/workers/${encodeURIComponent(worker.id)}`
              : `/workers/${encodeURIComponent(worker.id)}?tab=details`
          }
          className="inline-flex items-center gap-1 py-1 text-xs font-semibold text-blue-600 hover:text-blue-700 dark:text-blue-400 dark:hover:text-blue-300 transition-colors"
        >
          <span>{isOnline ? "Open workspace" : "Details"}</span>
          <span>→</span>
        </Link>
      </div>
    </div>
  );
}
