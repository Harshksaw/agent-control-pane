"use client";

import { useState } from "react";
import type { Worker, WorkerUpdate } from "@ro/api-client";
import { Badge, Button, CollapsibleSection } from "@ro/ui";

import { formatAgentLabel } from "@/lib/agents";
import { formatEndReason, formatMemoryBytes } from "@/lib/status";
import { formatFullTime, formatTimeAgo, parseTime } from "@/lib/time";
import { iconOf } from "@/lib/worker-appearance";
import { WorkerAvatar } from "../worker-avatar";
import { UsageDetails } from "../usage";
import { NotesSection } from "./notes-section";
import { SupervisedRunsSection } from "./supervised-runs-section";
import { WorkerControls, type WorkerControlsState } from "./worker-controls";
import { WorkerUpdatePanel } from "./worker-update-panel";

const panel =
  "rounded-xl border border-zinc-200 bg-white p-4 shadow-sm sm:p-6 dark:border-zinc-800 dark:bg-zinc-900";
const panelTitle = "text-sm font-semibold text-zinc-900 dark:text-zinc-100";

interface DetailsTabProps {
  worker: Worker;
  onRename: () => void;
  onRevoke: () => void;
  /** Opens Remove's confirmation (D-060). Offered only while the worker is offline. */
  onRemove: () => void;
  /** The worker's update state may have changed: ask for it again soon (D-056). */
  onUpdateChanged: () => void;
  /** Restart worker and End all agents (D-057). */
  controls: WorkerControlsState;
  /** Saves the worker's tags and notes (D-034). */
  onSaveNotes: (update: WorkerUpdate) => Promise<void>;
}

/**
 * Machine facts, the connection, revoking (§5.2) and removing (D-060). Machine facts and the
 * connection start open; the danger zone starts closed (§11.2).
 */
export function DetailsTab({
  worker,
  onRename,
  onRevoke,
  onRemove,
  onUpdateChanged,
  controls,
  onSaveNotes,
}: DetailsTabProps) {
  const [copiedId, setCopiedId] = useState(false);

  const copyWorkerId = async () => {
    try {
      await navigator.clipboard.writeText(worker.id);
      setCopiedId(true);
      setTimeout(() => setCopiedId(false), 2000);
    } catch {
      // Fallback
    }
  };

  return (
    <div data-testid="details-tab-content" className="space-y-4 sm:space-y-6">
      {/* Tags and notes (§13.3): here on every width, since the rail is the terminal tab's alone. */}
      <NotesSection variant="details" worker={worker} onSave={onSaveNotes} />

      <CollapsibleSection
        data-testid="details-machine"
        title={<span className={panelTitle}>Machine Facts</span>}
        className={panel}
        bodyClassName="mt-4 border-t border-zinc-100 pt-4 dark:border-zinc-800"
      >
        <dl className="grid grid-cols-1 gap-x-6 gap-y-3 text-xs sm:grid-cols-2 sm:gap-y-4">
          <div>
            <dt className="font-mono text-zinc-400">Worker ID</dt>
            <dd className="mt-1 flex items-center gap-2 font-mono text-zinc-900 dark:text-zinc-100">
              <span className="truncate">{worker.id}</span>
              <button
                type="button"
                onClick={copyWorkerId}
                className="shrink-0 text-zinc-400 transition-colors hover:text-zinc-600 dark:hover:text-zinc-200"
                title="Copy ID"
              >
                {copiedId ? "✓" : "Copy"}
              </button>
            </dd>
          </div>

          <div>
            <dt className="font-mono text-zinc-400">Name</dt>
            <dd className="mt-1 flex items-center gap-2 font-medium text-zinc-900 dark:text-zinc-100">
              <WorkerAvatar icon={iconOf(worker)} size="sm" />
              <span className="truncate" data-testid="details-worker-name">
                {worker.display_name}
              </span>
              <button
                type="button"
                data-testid="details-rename-button"
                onClick={onRename}
                className="shrink-0 text-xs font-normal text-zinc-400 underline hover:text-zinc-700 dark:hover:text-zinc-200"
              >
                Rename
              </button>
            </dd>
          </div>

          <div>
            <dt className="font-mono text-zinc-400">Host Name</dt>
            <dd
              data-testid="details-host-name"
              className="mt-1 font-mono text-zinc-900 dark:text-zinc-100"
            >
              {worker.host_name}
            </dd>
          </div>

          <div>
            <dt className="font-mono text-zinc-400">Operating System / Arch</dt>
            <dd className="mt-1 font-mono text-zinc-900 dark:text-zinc-100">
              {worker.os} / {worker.architecture}
            </dd>
          </div>

          <div>
            <dt className="font-mono text-zinc-400">Worker Version</dt>
            <dd className="mt-1 font-mono text-zinc-900 dark:text-zinc-100">
              {worker.worker_version}
            </dd>
          </div>

          <div>
            <dt className="font-mono text-zinc-400">CPUs</dt>
            <dd className="mt-1 font-mono text-zinc-900 dark:text-zinc-100">
              {worker.capabilities.cpu_count} cores
            </dd>
          </div>

          {worker.capabilities.memory_bytes > 0 && (
            <div>
              <dt className="font-mono text-zinc-400">Memory</dt>
              <dd className="mt-1 font-mono text-zinc-900 dark:text-zinc-100">
                {formatMemoryBytes(worker.capabilities.memory_bytes)}
              </dd>
            </div>
          )}

          <div>
            <dt className="font-mono text-zinc-400">Supported Agents</dt>
            <dd className="mt-1 flex flex-wrap gap-1.5">
              {worker.capabilities.agents.map((ag) => (
                <Badge key={ag} variant="secondary" className="px-2 py-0 text-[10px]">
                  {formatAgentLabel(ag)}
                </Badge>
              ))}
            </dd>
          </div>

          {/* Known only while the worker is online with parallel agents (D-035). */}
          {worker.max_terminal_sessions != null && (
            <div>
              <dt className="font-mono text-zinc-400">Agents at Once</dt>
              <dd className="mt-1 font-mono text-zinc-900 dark:text-zinc-100">
                {worker.max_terminal_sessions} at most
              </dd>
            </div>
          )}

          {worker.projects && (
            <div>
              <dt className="font-mono text-zinc-400">Projects Folder</dt>
              <dd className="mt-1 break-all font-mono text-zinc-900 dark:text-zinc-100">
                {worker.projects.root}
              </dd>
            </div>
          )}

          <div>
            <dt className="font-mono text-zinc-400">First Seen</dt>
            <dd className="mt-1 font-mono text-zinc-900 dark:text-zinc-100">
              {formatFullTime(parseTime(worker.first_seen_at))}
            </dd>
          </div>
        </dl>
      </CollapsibleSection>

      {/* Supervised runs (Run UI §1, D-080): absent from a control plane that does not serve them. */}
      {worker.supervised_runs !== undefined && (
        <CollapsibleSection
          data-testid="details-supervised-runs"
          title={<span className={panelTitle}>Supervised Runs</span>}
          className={panel}
          bodyClassName="mt-4 border-t border-zinc-100 pt-4 dark:border-zinc-800"
        >
          <SupervisedRunsSection worker={worker} />
        </CollapsibleSection>
      )}

      {/* Versions, the update controls (D-056), restart and end all (D-057), on every screen size. */}
      {worker.update !== undefined && (
        <CollapsibleSection
          data-testid="details-update"
          title={<span className={panelTitle}>Worker Control</span>}
          className={panel}
          bodyClassName="mt-4 border-t border-zinc-100 pt-4 dark:border-zinc-800"
        >
          <div className="space-y-4">
            <WorkerUpdatePanel worker={worker} onChanged={onUpdateChanged} />
            <WorkerControls worker={worker} onChanged={onUpdateChanged} {...controls} />
          </div>
        </CollapsibleSection>
      )}

      {/* AI usage (D-053): every figure, or why there are none. */}
      {worker.usage !== undefined && (
        <CollapsibleSection
          data-testid="details-usage"
          title={<span className={panelTitle}>AI Usage</span>}
          className={panel}
          bodyClassName="mt-4 border-t border-zinc-100 pt-4 dark:border-zinc-800"
        >
          <UsageDetails worker={worker} onChanged={onUpdateChanged} />
        </CollapsibleSection>
      )}

      {/* Connection History (§5.2 Phase 1) */}
      <CollapsibleSection
        data-testid="details-connection"
        title={<span className={panelTitle}>Current Connection Session</span>}
        className={panel}
        bodyClassName="mt-4 border-t border-zinc-100 pt-4 dark:border-zinc-800"
      >
        {worker.session ? (
          <dl className="grid grid-cols-1 gap-x-6 gap-y-3 font-mono text-xs sm:grid-cols-2 sm:gap-y-4">
            <div>
              <dt className="text-zinc-400">Session ID</dt>
              <dd className="mt-1 truncate text-zinc-900 dark:text-zinc-100">
                {worker.session.id}
              </dd>
            </div>
            <div>
              <dt className="text-zinc-400">Protocol Version</dt>
              <dd className="mt-1 text-zinc-900 dark:text-zinc-100">
                {worker.session.protocol_version}
              </dd>
            </div>
            <div>
              <dt className="text-zinc-400">Started</dt>
              <dd className="mt-1 text-zinc-900 dark:text-zinc-100">
                {formatFullTime(parseTime(worker.session.started_at))}
              </dd>
            </div>
            <div>
              <dt className="text-zinc-400">Last Heartbeat</dt>
              <dd className="mt-1 text-zinc-900 dark:text-zinc-100">
                {formatTimeAgo(new Date(worker.session.last_heartbeat_at).getTime())}
              </dd>
            </div>
            {worker.session.end_reason && (
              <div>
                <dt className="text-zinc-400">End Reason</dt>
                <dd className="mt-1 font-sans text-rose-500">
                  {formatEndReason(worker.session.end_reason)}
                </dd>
              </div>
            )}
          </dl>
        ) : (
          <p className="text-xs text-zinc-400">No active connection session recorded.</p>
        )}
      </CollapsibleSection>

      {/* Danger Zone (§5.2 Revoke) */}
      <CollapsibleSection
        data-testid="details-danger"
        defaultOpen={false}
        title={
          <span className="text-sm font-semibold text-rose-900 dark:text-rose-200">
            Danger Zone
          </span>
        }
        className="rounded-xl border border-rose-200 bg-rose-50/50 p-4 shadow-sm sm:p-6 dark:border-rose-950 dark:bg-rose-950/20"
        bodyClassName="mt-2"
      >
        <p className="text-xs text-rose-700/80 dark:text-rose-400">
          Revoking this machine will invalidate its credential and terminate active streams.
        </p>
        <div className="mt-4">
          <Button
            type="button"
            variant="destructive"
            size="sm"
            data-testid="revoke-worker-button"
            onClick={onRevoke}
          >
            Revoke this worker
          </Button>
        </div>
        <div className="mt-4 border-t border-rose-200 pt-4 dark:border-rose-950">
          <p className="text-xs text-rose-700/80 dark:text-rose-400">
            Removing takes this worker out of your fleet. Its history is kept.
          </p>
          <div className="mt-3">
            <Button
              type="button"
              variant="destructive"
              size="sm"
              data-testid="remove-worker-button"
              onClick={onRemove}
              disabled={worker.status !== "offline"}
              aria-describedby={worker.status !== "offline" ? "remove-worker-hint" : undefined}
            >
              Remove this worker
            </Button>
            {worker.status !== "offline" && (
              <p
                id="remove-worker-hint"
                data-testid="remove-worker-hint"
                className="mt-2 text-xs text-zinc-500 dark:text-zinc-400"
              >
                Stop ro-worker on the machine, or revoke it, to remove it.
              </p>
            )}
          </div>
        </div>
      </CollapsibleSection>
    </div>
  );
}
