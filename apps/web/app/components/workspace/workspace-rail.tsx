"use client";

import type { Worker, WorkerUpdate } from "@ro/api-client";
import { CollapsibleSection, cn } from "@ro/ui";

import type { ActivityLine } from "@/lib/agent-activity";
import { usePersistedToggle } from "@/lib/hooks/use-persisted-toggle";
import { formatDuration } from "@/lib/status";
import { formatFullTime, formatWhen } from "@/lib/time";
import {
  RAIL_ACTIVITY_KEY,
  RAIL_MACHINE_KEY,
  RAIL_NOTES_KEY,
  RAIL_UPDATE_KEY,
} from "@/lib/workspace-layout";
import { NotesSection } from "./notes-section";
import { WorkerControls, type WorkerControlsState } from "./worker-controls";
import { WorkerUpdatePanel } from "./worker-update-panel";

const RECENT_LIMIT = 5;
const openByDefault = () => true;

const sectionTitle =
  "font-mono text-[11px] font-semibold uppercase tracking-wider text-zinc-600 dark:text-zinc-300";
const panel =
  "rounded-xl border border-zinc-200 bg-white p-3.5 text-xs shadow-sm dark:border-[var(--ro-border)] dark:bg-[var(--ro-surface)]";

interface WorkspaceRailProps {
  worker: Worker;
  /** The worker's activity, newest first (lib/agent-activity). */
  activity: ActivityLine[];
  onShowActivity: () => void;
  /** The worker's update state may have changed: ask for it again soon (D-056). */
  onUpdateChanged: () => void;
  /** Restart worker and End all agents (D-057). */
  controls: WorkerControlsState;
  /** Saves the worker's tags and notes (D-034). */
  onSaveNotes: (update: WorkerUpdate) => Promise<void>;
}

/** The terminal tab's side panel (§5.3, §11.2, §13.3): Notes, Machine and Recent activity. */
export function WorkspaceRail({
  worker,
  activity,
  onShowActivity,
  onUpdateChanged,
  controls,
  onSaveNotes,
}: WorkspaceRailProps) {
  const [notesOpen, setNotesOpen] = usePersistedToggle(RAIL_NOTES_KEY, openByDefault);
  const [machineOpen, setMachineOpen] = usePersistedToggle(RAIL_MACHINE_KEY, openByDefault);
  const [activityOpen, setActivityOpen] = usePersistedToggle(RAIL_ACTIVITY_KEY, openByDefault);
  const [updateOpen, setUpdateOpen] = usePersistedToggle(RAIL_UPDATE_KEY, openByDefault);
  const isOnline = worker.status === "online";
  const recent = activity.slice(0, RECENT_LIMIT);

  return (
    <aside
      data-testid="workspace-rail"
      className="hidden w-[clamp(280px,24vw,420px)] shrink-0 flex-col gap-3 overflow-y-auto lg:flex"
    >
      <NotesSection
        variant="rail"
        worker={worker}
        onSave={onSaveNotes}
        open={notesOpen ?? true}
        onOpenChange={setNotesOpen}
      />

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

      {worker.update !== undefined && (
        <CollapsibleSection
          data-testid="rail-update"
          title={<span className={sectionTitle}>Worker control</span>}
          open={updateOpen ?? true}
          onOpenChange={setUpdateOpen}
          className={panel}
          bodyClassName="mt-3"
        >
          <div className="space-y-3">
            <WorkerUpdatePanel worker={worker} onChanged={onUpdateChanged} />
            <WorkerControls worker={worker} onChanged={onUpdateChanged} {...controls} />
          </div>
        </CollapsibleSection>
      )}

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
                <span
                  className={cn(
                    "truncate",
                    e.tone === "warning"
                      ? "text-amber-700 dark:text-amber-400"
                      : "text-zinc-600 dark:text-zinc-400",
                  )}
                  title={e.detail ? `${e.text}: ${e.detail}` : e.text}
                >
                  {e.text}
                </span>
                <span className="shrink-0 text-zinc-400" title={formatFullTime(e.atMs)}>
                  {formatWhen(e.atMs)}
                </span>
              </li>
            ))}
          </ul>
        )}
      </CollapsibleSection>
    </aside>
  );
}
