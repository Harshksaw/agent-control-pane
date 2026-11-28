"use client";

import Link from "next/link";
import type { TerminalSession, Worker } from "@ro/api-client";
import { Badge, Pencil } from "@ro/ui";

import { formatAgentLabel } from "@/lib/agents";
import { formatEndReason } from "@/lib/status";
import { formatTimeAgo } from "@/lib/time";
import { iconOf } from "@/lib/worker-appearance";
import { CARD_TAGS, notesSummary } from "@/lib/worker-notes";
import { ActivityDot } from "./activity-dot";
import { TagChip } from "./tag-chip";
import { UsageSummary } from "./usage";
import { WorkerAvatar } from "./worker-avatar";

interface WorkerCardProps {
  worker: Worker;
  liveSession?: TerminalSession | null | undefined;
  onRename?: (() => void) | undefined;
  /** The fleet's tag filter: the chip that matches it shows selected. */
  activeTag?: string | null | undefined;
  /** Filters the fleet by a tag (§13.3); without it the chips are plain. */
  onTagClick?: ((tag: string) => void) | undefined;
}

export function WorkerCard({
  worker,
  liveSession,
  onRename,
  activeTag,
  onTagClick,
}: WorkerCardProps) {
  const isOnline = worker.status === "online";
  const agentLabel = liveSession
    ? formatAgentLabel(liveSession.agent_type)
    : worker.capabilities.agents.length > 0
      ? formatAgentLabel(worker.capabilities.agents[0])
      : "No agent";

  const endReasonText = formatEndReason(worker.session?.end_reason);
  const summary = notesSummary(worker.notes);
  const tags = worker.tags ?? [];
  const shownTags = tags.slice(0, CARD_TAGS);
  const moreTags = tags.slice(CARD_TAGS);
  const runsOn = Boolean(worker.supervised_runs?.available);
  const hasUpdate = worker.update?.state === "pending";

  return (
    <div
      data-testid={`worker-card-${worker.id}`}
      className="flex min-w-0 flex-col justify-between rounded-xl border border-zinc-200 bg-white p-4 sm:p-5 shadow-sm hover:border-blue-500 hover:shadow-md hover:shadow-blue-500/10 dark:border-[var(--ro-border)] dark:bg-[var(--ro-surface)] dark:hover:border-blue-400/80 transition-[border-color,box-shadow] duration-200"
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
                className="font-mono text-xs text-zinc-600 dark:text-zinc-300 truncate mt-0.5"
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

        {/* The owner's description and tags (D-034, §13.3): the notes' first line, the first 3 tags. */}
        {(summary || tags.length > 0) && (
          <div className="mt-2.5 space-y-1.5">
            {summary && (
              <p
                data-testid={`worker-summary-${worker.id}`}
                className="truncate text-xs text-zinc-500 dark:text-zinc-400"
                title={summary}
              >
                {summary}
              </p>
            )}
            {tags.length > 0 && (
              <div
                data-testid={`worker-tags-${worker.id}`}
                className="flex min-w-0 items-center gap-1"
              >
                {shownTags.map((t) => (
                  <TagChip
                    key={t}
                    tag={t}
                    active={t === activeTag}
                    onClick={onTagClick ? () => onTagClick(t) : undefined}
                    title={onTagClick ? `Show workers tagged ${t}` : undefined}
                    className="min-w-0"
                  />
                ))}
                {moreTags.length > 0 && (
                  <span
                    data-testid={`worker-more-tags-${worker.id}`}
                    className="shrink-0 font-mono text-[11px] text-zinc-500 dark:text-zinc-400"
                    title={moreTags.join(", ")}
                  >
                    +{moreTags.length}
                  </span>
                )}
              </div>
            )}
          </div>
        )}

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
          <div className="flex items-center justify-between gap-2 text-[11px] sm:text-xs text-zinc-600 dark:text-zinc-300 font-mono pt-0.5 sm:pt-1">
            <div className="flex min-w-0 items-center gap-1.5 truncate">
              <span
                className="truncate"
                title={`${worker.os}/${worker.architecture} ${worker.worker_version}`}
              >
                {worker.os}/{worker.architecture} {worker.worker_version}
              </span>
              {runsOn && (
                <span
                  data-testid={`worker-supervised-badge-${worker.id}`}
                  className="rounded bg-blue-50 px-1 py-0.5 text-[10px] font-medium text-blue-700 dark:bg-blue-950/60 dark:text-blue-300"
                  title="Supervised runs enabled"
                >
                  supervised
                </span>
              )}
            </div>
            {!isOnline && endReasonText ? (
              <span
                className="max-w-[60%] shrink-0 text-rose-600 dark:text-rose-400 truncate ml-2 font-medium"
                title={endReasonText}
              >
                {endReasonText}
              </span>
            ) : hasUpdate ? (
              <span
                data-testid={`worker-update-badge-${worker.id}`}
                className="shrink-0 rounded bg-amber-50 px-1 py-0.5 text-[10px] font-medium text-amber-700 dark:bg-amber-950/60 dark:text-amber-300"
                title="A newer worker release is available"
              >
                update ready
              </span>
            ) : null}
          </div>
        </div>

        {/* AI usage (D-053): today's cost and plan windows per agent. */}
        <UsageSummary worker={worker} />
      </div>

      {/* Footer Action */}
      <div className="mt-4 sm:mt-5 pt-3 border-t border-zinc-100 dark:border-[var(--ro-border)] flex items-center justify-between gap-2">
        {onRename ? (
          <button
            type="button"
            data-testid={`rename-worker-${worker.id}`}
            onClick={onRename}
            className="inline-flex min-h-10 sm:min-h-8 items-center gap-1.5 rounded-lg px-2.5 text-xs font-medium text-zinc-700 hover:bg-zinc-100 hover:text-blue-600 dark:text-zinc-300 dark:hover:bg-[var(--ro-inset)] dark:hover:text-blue-300 transition-colors cursor-pointer"
          >
            <Pencil className="h-3.5 w-3.5" />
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
          className="inline-flex min-h-10 sm:min-h-8 items-center gap-1.5 rounded-lg bg-blue-50 px-3.5 text-xs font-semibold text-blue-700 hover:bg-blue-600 hover:text-white dark:bg-blue-500/15 dark:text-blue-300 dark:hover:bg-blue-500 dark:hover:text-white transition-colors"
        >
          <span>{isOnline ? "Open workspace" : "Details"}</span>
        </Link>
      </div>
    </div>
  );
}
