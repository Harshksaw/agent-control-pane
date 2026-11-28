"use client";

import Link from "next/link";
import { useRouter } from "next/navigation";
import type { TerminalSession, Worker } from "@ro/api-client";
import {
  Ban,
  BookOpen,
  Button,
  Copy,
  Ellipsis,
  Info,
  Menu,
  MenuItem,
  MenuSeparator,
  PanelLeftClose,
  PanelLeftOpen,
  Pencil,
  Plus,
  SquareTerminal,
  cn,
} from "@ro/ui";

import { writeClipboard } from "@/lib/clipboard";
import { sidebarOrder, workerHref } from "@/lib/sidebar";
import { isAgentRunning } from "@/lib/status";
import { iconOf } from "@/lib/worker-appearance";
import { WorkerAvatar } from "../worker-avatar";

export interface AppSidebarProps {
  workers: readonly Worker[];
  sessionsByWorker: Readonly<Record<string, readonly TerminalSession[]>>;
  loaded: boolean;
  currentWorkerId?: string | undefined;
  /** 56 px: icons and dots only, names in tooltips. */
  collapsed: boolean;
  /** The collapse button; absent in the drawer, which is always expanded. */
  onToggleCollapsed?: (() => void) | undefined;
  onAddWorker: () => void;
  onRename: (worker: Worker) => void;
  onRevoke: (worker: Worker) => void;
  /** Called after any link or action that leaves the page (the drawer closes). */
  onNavigate?: (() => void) | undefined;
}

/**
 * The sidebar (dashboard spec §11.1, U13): where you manage workers and go
 * next. Add worker on top; the workers, online first, each with a ⋯ menu;
 * the install guide and the collapse button at the foot. Status and
 * numbers stay in the top bar. It takes everything as props.
 */
export function AppSidebar({
  workers,
  sessionsByWorker,
  loaded,
  currentWorkerId,
  collapsed,
  onToggleCollapsed,
  onAddWorker,
  onRename,
  onRevoke,
  onNavigate,
}: AppSidebarProps) {
  const ordered = sidebarOrder(workers);

  return (
    <nav
      aria-label="Workers"
      data-testid="app-sidebar"
      data-collapsed={collapsed ? "true" : "false"}
      className="flex h-full min-h-0 flex-col gap-3 p-2"
    >
      {collapsed ? (
        <button
          type="button"
          data-testid="sidebar-add-worker"
          aria-label="Add worker"
          title="Add worker"
          onClick={onAddWorker}
          className="mx-auto flex h-9 w-9 items-center justify-center rounded-lg bg-blue-600 text-white transition-colors hover:bg-blue-700"
        >
          <Plus className="h-4 w-4" aria-hidden />
        </button>
      ) : (
        <Button
          type="button"
          data-testid="sidebar-add-worker"
          onClick={onAddWorker}
          className="w-full justify-center gap-1.5"
        >
          <Plus className="h-4 w-4" aria-hidden /> Add worker
        </Button>
      )}

      <div className="flex min-h-0 flex-1 flex-col">
        {!collapsed && (
          <p className="flex items-center justify-between px-2 pb-1 text-[11px] font-semibold uppercase tracking-wider text-zinc-500 dark:text-zinc-400">
            <span>Workers</span>
            {loaded && (
              <span data-testid="sidebar-worker-count" className="font-mono tabular-nums">
                {workers.length}
              </span>
            )}
          </p>
        )}

        {loaded && ordered.length === 0 && !collapsed && (
          <p data-testid="sidebar-empty" className="px-2 py-2 text-xs text-zinc-500">
            No workers yet. Add one to start.
          </p>
        )}

        <ul className="min-h-0 flex-1 space-y-0.5 overflow-y-auto">
          {ordered.map((w) => (
            <WorkerRow
              key={w.id}
              worker={w}
              running={isAgentRunning(w, sessionsByWorker[w.id] ?? [])}
              current={w.id === currentWorkerId}
              collapsed={collapsed}
              onRename={onRename}
              onRevoke={onRevoke}
              onNavigate={onNavigate}
            />
          ))}
        </ul>
      </div>

      <div className="space-y-0.5 border-t border-zinc-200 pt-2 dark:border-zinc-800">
        <Link
          href="/install"
          data-testid="sidebar-install-guide"
          onClick={() => onNavigate?.()}
          title={collapsed ? "Install guide" : undefined}
          aria-label={collapsed ? "Install guide" : undefined}
          className={cn(
            "flex items-center gap-2 rounded-lg px-2 py-1.5 text-xs text-zinc-600 transition-colors hover:bg-zinc-100 hover:text-zinc-900 dark:text-zinc-400 dark:hover:bg-zinc-800 dark:hover:text-zinc-100",
            collapsed && "justify-center",
          )}
        >
          <BookOpen className="h-4 w-4 shrink-0" aria-hidden />
          {!collapsed && <span>Install guide</span>}
        </Link>
        {onToggleCollapsed && (
          <button
            type="button"
            data-testid="sidebar-collapse"
            aria-label={collapsed ? "Expand the sidebar" : "Collapse the sidebar"}
            aria-expanded={!collapsed}
            title={`${collapsed ? "Expand" : "Collapse"} (⌘B)`}
            onClick={onToggleCollapsed}
            className={cn(
              "flex w-full items-center gap-2 rounded-lg px-2 py-1.5 text-xs text-zinc-600 transition-colors hover:bg-zinc-100 hover:text-zinc-900 dark:text-zinc-400 dark:hover:bg-zinc-800 dark:hover:text-zinc-100",
              collapsed && "justify-center",
            )}
          >
            {collapsed ? (
              <PanelLeftOpen className="h-4 w-4 shrink-0" aria-hidden />
            ) : (
              <>
                <PanelLeftClose className="h-4 w-4 shrink-0" aria-hidden />
                <span>Collapse</span>
              </>
            )}
          </button>
        )}
      </div>
    </nav>
  );
}

function StatusDot({ online, className }: { online: boolean; className?: string }) {
  return (
    <span
      data-testid="sidebar-status-dot"
      title={online ? "Online" : "Offline"}
      className={cn(
        "h-2 w-2 shrink-0 rounded-full",
        online ? "bg-emerald-500" : "bg-zinc-400",
        className,
      )}
    />
  );
}

function WorkerRow({
  worker,
  running,
  current,
  collapsed,
  onRename,
  onRevoke,
  onNavigate,
}: {
  worker: Worker;
  running: boolean;
  current: boolean;
  collapsed: boolean;
  onRename: (worker: Worker) => void;
  onRevoke: (worker: Worker) => void;
  onNavigate?: (() => void) | undefined;
}) {
  const router = useRouter();
  const online = worker.status === "online";
  const name = worker.display_name;
  const go = (href: string) => {
    onNavigate?.();
    router.push(href);
  };

  if (collapsed) {
    return (
      <li data-testid={`sidebar-worker-${worker.id}`}>
        <Link
          href={workerHref(worker.id)}
          onClick={() => onNavigate?.()}
          title={`${name} · ${online ? "online" : "offline"}${running ? " · agent running" : ""}`}
          aria-label={name}
          aria-current={current ? "page" : undefined}
          className={cn(
            "relative mx-auto flex h-9 w-9 items-center justify-center rounded-lg transition-colors hover:bg-zinc-100 dark:hover:bg-zinc-800",
            current && "bg-blue-50 ring-1 ring-blue-300 dark:bg-blue-950/50 dark:ring-blue-800",
          )}
        >
          <WorkerAvatar icon={iconOf(worker)} size="sm" />
          <StatusDot
            online={online}
            className="absolute bottom-1 right-1 ring-2 ring-white dark:ring-zinc-900"
          />
        </Link>
      </li>
    );
  }

  return (
    <li
      data-testid={`sidebar-worker-${worker.id}`}
      className={cn(
        "group flex items-center gap-1 rounded-lg pr-0.5 transition-colors",
        current ? "bg-blue-50 dark:bg-blue-950/50" : "hover:bg-zinc-100 dark:hover:bg-zinc-800/70",
      )}
    >
      <Link
        href={workerHref(worker.id)}
        onClick={() => onNavigate?.()}
        aria-current={current ? "page" : undefined}
        title={name}
        className={cn(
          "flex min-w-0 flex-1 items-center gap-2 px-2 py-1.5 text-xs",
          current
            ? "font-semibold text-blue-700 dark:text-blue-300"
            : "text-zinc-800 dark:text-zinc-200",
        )}
      >
        <StatusDot online={online} />
        <WorkerAvatar icon={iconOf(worker)} size="sm" />
        <span className="truncate">{name}</span>
        {running && (
          <span
            data-testid="sidebar-running-dot"
            title="Agent running"
            aria-label="agent running"
            className="ml-auto h-2 w-2 shrink-0 animate-pulse rounded-full bg-blue-500"
          />
        )}
      </Link>

      <Menu
        label={`${name} actions`}
        align="end"
        data-testid="sidebar-worker-menu"
        trigger={(props) => (
          <button
            {...props}
            data-testid="sidebar-worker-menu-button"
            aria-label={`Actions for ${name}`}
            className="flex h-7 w-7 shrink-0 items-center justify-center rounded-md text-zinc-500 transition-colors hover:bg-zinc-200 hover:text-zinc-800 aria-expanded:bg-zinc-200 dark:text-zinc-400 dark:hover:bg-zinc-700 dark:hover:text-zinc-100 dark:aria-expanded:bg-zinc-700"
          >
            <Ellipsis className="h-4 w-4" aria-hidden />
          </button>
        )}
      >
        <MenuItem
          icon={<SquareTerminal />}
          data-testid="sidebar-menu-terminal"
          onSelect={() => go(workerHref(worker.id))}
        >
          Open terminal
        </MenuItem>
        <MenuItem
          icon={<Info />}
          data-testid="sidebar-menu-details"
          onSelect={() => go(workerHref(worker.id, "details"))}
        >
          Details
        </MenuItem>
        <MenuItem
          icon={<Copy />}
          data-testid="sidebar-menu-copy-id"
          hint={<span className="font-mono">{worker.id}</span>}
          onSelect={() => void writeClipboard(worker.id).catch(() => {})}
        >
          Copy ID
        </MenuItem>
        <MenuItem
          icon={<Pencil />}
          data-testid="sidebar-menu-rename"
          onSelect={() => onRename(worker)}
        >
          Rename
        </MenuItem>
        <MenuSeparator />
        <MenuItem
          icon={<Ban />}
          tone="danger"
          data-testid="sidebar-menu-revoke"
          onSelect={() => onRevoke(worker)}
        >
          Revoke…
        </MenuItem>
      </Menu>
    </li>
  );
}
