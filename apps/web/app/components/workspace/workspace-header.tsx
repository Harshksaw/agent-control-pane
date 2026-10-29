"use client";

import Link from "next/link";
import type { TerminalSessionStatus, Worker } from "@ro/api-client";
import {
  Badge,
  Focus,
  FolderTree,
  PanelLeftClose,
  PanelLeftOpen,
  PanelRightClose,
  PanelRightOpen,
  Pencil,
  cn,
} from "@ro/ui";

import { iconOf } from "@/lib/worker-appearance";
import { ActivityDot } from "../activity-dot";
import { WorkerAvatar } from "../worker-avatar";

export type WorkspaceTab = "terminal" | "activity" | "sessions" | "details";

export interface HeaderActivity {
  sessionStatus: TerminalSessionStatus | null;
  lastOutputUnixMs?: number | undefined;
  endedAt?: string | null | undefined;
  /** Shown instead of the activity dot for an agent not running yet: "starting…". */
  note?: string | undefined;
}

interface WorkspaceHeaderProps {
  worker: Worker;
  agentLabel: string;
  activity: HeaderActivity;
  activeTab: WorkspaceTab;
  sessionCount: number;
  onTabChange: (tab: WorkspaceTab) => void;
  onRename: () => void;
  /** Null when the rail does not apply (another tab is open). */
  rail: { open: boolean; onToggle: () => void } | null;
  /**
   * The Explorer's controls, null on other tabs: from 1024 px a toggle for
   * the panel, below it a Files button that opens the drawer (spec §4.6).
   */
  explorer: { open: boolean; onToggle: () => void; onOpenDrawer: () => void } | null;
  /** Null when there is no live terminal to focus on. */
  onEnterFocus: (() => void) | null;
}

const iconButton =
  "inline-flex h-8 w-8 items-center justify-center rounded-lg border border-zinc-200 bg-white text-zinc-500 transition-colors hover:border-blue-400 hover:text-blue-600 dark:border-zinc-800 dark:bg-zinc-900 dark:text-zinc-400 dark:hover:border-blue-500 dark:hover:text-blue-300";

/**
 * One row (§11.2): who and what on the left, the tabs and the layout
 * controls on the right. Below 768 px the tabs wrap under the identity.
 */
export function WorkspaceHeader({
  worker,
  agentLabel,
  activity,
  activeTab,
  sessionCount,
  onTabChange,
  onRename,
  rail,
  explorer,
  onEnterFocus,
}: WorkspaceHeaderProps) {
  const isOnline = worker.status === "online";
  const tabs: { id: WorkspaceTab; label: string }[] = [
    { id: "terminal", label: "Terminal" },
    { id: "activity", label: "Activity" },
    { id: "sessions", label: `Sessions (${sessionCount})` },
    { id: "details", label: "Details" },
  ];

  return (
    <div
      data-testid="workspace-header"
      className="flex flex-wrap items-center justify-between gap-x-4 gap-y-2 border-b border-zinc-200 pb-2.5 dark:border-zinc-800"
    >
      <div className="flex min-w-0 flex-wrap items-center gap-x-2.5 gap-y-1.5">
        <Link
          href="/"
          className="shrink-0 text-xs font-semibold text-zinc-600 transition-colors hover:text-blue-600 dark:text-zinc-400 dark:hover:text-blue-400"
        >
          ← Fleet
        </Link>
        <span className="text-zinc-300 dark:text-zinc-700">/</span>

        <div className="flex min-w-0 items-center gap-2">
          <WorkerAvatar icon={iconOf(worker)} size="md" />
          <h1
            data-testid="workspace-worker-name"
            className="max-w-[160px] truncate text-base font-bold tracking-tight text-zinc-950 xs:max-w-[220px] sm:max-w-[320px] sm:text-lg dark:text-zinc-50"
            title={
              worker.host_name !== worker.display_name
                ? `Host name: ${worker.host_name}`
                : undefined
            }
          >
            {worker.display_name}
          </h1>
          <button
            type="button"
            data-testid="workspace-rename-button"
            onClick={onRename}
            aria-label="Rename worker"
            title="Rename"
            className="shrink-0 rounded p-1 text-zinc-400 transition-colors hover:bg-zinc-100 hover:text-zinc-700 dark:hover:bg-zinc-800 dark:hover:text-zinc-200"
          >
            <Pencil className="h-3.5 w-3.5" />
          </button>
        </div>

        <Badge
          variant={isOnline ? "success" : "outline"}
          className="shrink-0 gap-1.5 font-mono text-xs"
        >
          <span
            className={cn(
              "h-2 w-2 rounded-full",
              isOnline
                ? "bg-emerald-500 shadow-xs shadow-emerald-500/50"
                : "bg-zinc-400 dark:bg-zinc-600",
            )}
          />
          <span>{isOnline ? "online" : "offline"}</span>
        </Badge>

        {/* Agent label and activity state (§5.1, §6.2) */}
        <div className="flex shrink-0 items-center gap-2">
          <span className="text-xs font-semibold text-zinc-900 sm:text-sm dark:text-zinc-100">
            {agentLabel}
          </span>
          {activity.note ? (
            <span
              data-testid="header-agent-note"
              className="font-mono text-xs text-zinc-500 dark:text-zinc-400"
            >
              {activity.note}
            </span>
          ) : (
            <ActivityDot
              workerStatus={worker.status}
              sessionStatus={activity.sessionStatus}
              lastOutputUnixMs={activity.lastOutputUnixMs}
              endedAt={activity.endedAt}
              lastHeartbeatAt={worker.session?.last_heartbeat_at}
            />
          )}
        </div>
      </div>

      <div className="flex w-full min-w-0 items-center justify-between gap-2 md:w-auto md:justify-end">
        <nav
          aria-label="Workspace"
          className="flex min-w-0 items-center gap-0.5 overflow-x-auto rounded-lg bg-zinc-100 p-0.5 text-xs font-medium scrollbar-none sm:text-sm dark:bg-zinc-900"
        >
          {tabs.map((tab) => (
            <button
              key={tab.id}
              type="button"
              aria-current={activeTab === tab.id ? "page" : undefined}
              data-testid={`tab-${tab.id}`}
              onClick={() => onTabChange(tab.id)}
              className={cn(
                "shrink-0 whitespace-nowrap rounded-md px-2.5 py-1 transition-colors sm:px-3",
                activeTab === tab.id
                  ? "bg-white font-semibold text-blue-600 shadow-xs dark:bg-zinc-800 dark:text-blue-400"
                  : "text-zinc-600 hover:text-zinc-900 dark:text-zinc-400 dark:hover:text-zinc-200",
              )}
            >
              {tab.label}
            </button>
          ))}
        </nav>

        <div className="flex shrink-0 items-center gap-1.5">
          {explorer && (
            <>
              <button
                type="button"
                data-testid="files-button"
                onClick={explorer.onOpenDrawer}
                aria-haspopup="dialog"
                title="Files"
                className={cn(iconButton, "w-auto gap-1.5 px-2.5 text-xs font-semibold lg:hidden")}
              >
                <FolderTree aria-hidden="true" className="h-4 w-4" />
                Files
              </button>
              <button
                type="button"
                data-testid="explorer-toggle"
                onClick={explorer.onToggle}
                aria-pressed={explorer.open}
                aria-label={explorer.open ? "Hide files" : "Show files"}
                title={explorer.open ? "Hide files" : "Show files"}
                // Below 1024 px the Files button opens a drawer instead.
                className={cn(iconButton, "hidden lg:inline-flex")}
              >
                {explorer.open ? (
                  <PanelLeftClose className="h-4 w-4" />
                ) : (
                  <PanelLeftOpen className="h-4 w-4" />
                )}
              </button>
            </>
          )}
          {onEnterFocus && (
            <button
              type="button"
              data-testid="focus-mode-button"
              onClick={onEnterFocus}
              aria-label="Focus mode"
              title="Focus mode: only the terminal (⌘⇧F)"
              className={iconButton}
            >
              <Focus className="h-4 w-4" />
            </button>
          )}
          {rail && (
            <button
              type="button"
              data-testid="rail-toggle"
              onClick={rail.onToggle}
              aria-pressed={rail.open}
              aria-label={rail.open ? "Hide side panel" : "Show side panel"}
              title={rail.open ? "Hide side panel (⌘.)" : "Show side panel (⌘.)"}
              // The rail is absent below 1024 px (§5.3), so is its toggle.
              className={cn(iconButton, "hidden lg:inline-flex")}
            >
              {rail.open ? (
                <PanelRightClose className="h-4 w-4" />
              ) : (
                <PanelRightOpen className="h-4 w-4" />
              )}
            </button>
          )}
        </div>
      </div>
    </div>
  );
}
