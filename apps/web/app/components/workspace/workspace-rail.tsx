"use client";

import type { TerminalSession, Worker } from "@ro/api-client";
import { CollapsibleSection } from "@ro/ui";

import { formatAgentLabel } from "@/lib/agents";
import { usePersistedToggle } from "@/lib/hooks/use-persisted-toggle";
import { formatDuration, formatTimeAgo } from "@/lib/status";
import { RAIL_ACTIVITY_KEY, RAIL_MACHINE_KEY } from "@/lib/workspace-layout";

const RECENT_LIMIT = 5;
const openByDefault = () => true;

interface RecentEntry {
  key: string;
  label: string;
  atMs: number;
}

// Session starts and exits and the worker's connect, newest first.
function recentEntries(worker: Worker, sessions: TerminalSession[]): RecentEntry[] {
  const entries: RecentEntry[] = [];
  for (const s of sessions) {
    const agent = formatAgentLabel(s.agent_type);
    entries.push({
      key: `${s.id}:start`,
      label: `${agent} started`,
      atMs: Date.parse(s.started_at),
    });
    if (s.ended_at) {
      entries.push({ key: `${s.id}:end`, label: `${agent} exited`, atMs: Date.parse(s.ended_at) });
    }
  }
  if (worker.session) {
    entries.push({
      key: `${worker.session.id}:connect`,
      label: "worker connected",
      atMs: Date.parse(worker.session.started_at),
    });
  }
  return entries
    .filter((e) => Number.isFinite(e.atMs))
    .sort((a, b) => b.atMs - a.atMs)
    .slice(0, RECENT_LIMIT);
}

const sectionTitle =
  "font-mono text-[11px] font-semibold uppercase tracking-wider text-zinc-500 dark:text-zinc-400";
const panel =
  "rounded-xl border border-zinc-200 bg-white p-3.5 text-xs shadow-sm dark:border-zinc-800 dark:bg-zinc-900";

interface WorkspaceRailProps {
  worker: Worker;
  sessions: TerminalSession[];
  onShowActivity: () => void;
}

/** The terminal tab's side panel (§5.3, §11.2): Machine and Recent activity. */
export function WorkspaceRail({ worker, sessions, onShowActivity }: WorkspaceRailProps) {
  const [machineOpen, setMachineOpen] = usePersistedToggle(RAIL_MACHINE_KEY, openByDefault);
  const [activityOpen, setActivityOpen] = usePersistedToggle(RAIL_ACTIVITY_KEY, openByDefault);
  const isOnline = worker.status === "online";
  const recent = recentEntries(worker, sessions);

  return (
    <aside
      data-testid="workspace-rail"
      className="hidden w-[clamp(280px,24vw,420px)] shrink-0 flex-col gap-3 overflow-y-auto lg:flex"
    >
      <CollapsibleSection
        data-testid="rail-machine"
        title={<span className={sectionTitle}>Machine</span>}
        open={machineOpen ?? true}
        onOpenChange={setMachineOpen}
        className={panel}
        bodyClassName="mt-3"
      >
        <dl className="space-y-2 font-mono">
          <div className="flex justify-between gap-3">
            <dt className="text-zinc-500 dark:text-zinc-400">Platform</dt>
            <dd className="font-medium text-zinc-900 dark:text-zinc-100">
              {worker.os}/{worker.architecture}
            </dd>
          </div>
          <div className="flex justify-between gap-3">
            <dt className="text-zinc-500 dark:text-zinc-400">CPU</dt>
            <dd className="text-zinc-900 dark:text-zinc-100">
              {worker.capabilities.cpu_count} CPU
            </dd>
          </div>
          <div className="flex justify-between gap-3">
            <dt className="text-zinc-500 dark:text-zinc-400">Worker</dt>
            <dd className="text-zinc-900 dark:text-zinc-100">{worker.worker_version}</dd>
          </div>
          <div className="flex justify-between gap-3">
            <dt className="text-zinc-500 dark:text-zinc-400">Uptime</dt>
            <dd
              className={
                isOnline && worker.session?.started_at
                  ? "font-semibold text-blue-600 dark:text-blue-400"
                  : "text-zinc-500 dark:text-zinc-400"
              }
            >
              {isOnline && worker.session?.started_at
                ? `connected ${formatDuration(Date.parse(worker.session.started_at))}`
                : "offline"}
            </dd>
          </div>
        </dl>
      </CollapsibleSection>

      <CollapsibleSection
        data-testid="rail-activity"
        title={<span className={sectionTitle}>Recent Activity</span>}
        open={activityOpen ?? true}
        onOpenChange={setActivityOpen}
        className={panel}
        bodyClassName="mt-3"
        actions={
          <button
            type="button"
            onClick={onShowActivity}
            className="shrink-0 text-xs font-semibold text-blue-600 transition-colors hover:text-blue-700 dark:text-blue-400 dark:hover:text-blue-300"
          >
            All activity →
          </button>
        }
      >
        {recent.length === 0 ? (
          <p className="text-zinc-400">Nothing yet.</p>
        ) : (
          <ul className="space-y-2 font-mono text-[11px]">
            {recent.map((e) => (
              <li key={e.key} className="flex items-center justify-between gap-3">
                <span className="truncate text-zinc-600 dark:text-zinc-400">{e.label}</span>
                <span className="shrink-0 text-zinc-400" title={new Date(e.atMs).toLocaleString()}>
                  {formatTimeAgo(e.atMs)}
                </span>
              </li>
            ))}
          </ul>
        )}
      </CollapsibleSection>
    </aside>
  );
}
