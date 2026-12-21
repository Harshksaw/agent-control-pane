"use client";

import { useState } from "react";
import type { Worker, WorkerUpdate } from "@ro/api-client";
import { Badge, Button, CollapsibleSection, KeyValue, KeyValueList } from "@ro/ui";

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
        <KeyValueList>
          <KeyValue label="Worker ID" className="flex items-center gap-2 font-mono">
            <span className="truncate">{worker.id}</span>
            <button
              type="button"
              onClick={copyWorkerId}
              className="shrink-0 text-zinc-400 transition-colors hover:text-zinc-600 dark:hover:text-zinc-200"
              title="Copy ID"
            >
              {copiedId ? "✓" : "Copy"}
            </button>
          </KeyValue>

          <KeyValue label="Name" className="flex items-center gap-2 font-medium">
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
          </KeyValue>

          <KeyValue label="Host Name" data-testid="details-host-name" className="font-mono">
            {worker.host_name}
          </KeyValue>

          <KeyValue label="Operating System / Arch" className="font-mono">
            {worker.os} / {worker.architecture}
          </KeyValue>

          <KeyValue label="Worker Version" className="font-mono">
            {worker.worker_version}
          </KeyValue>

          <KeyValue label="CPUs" className="font-mono">
            {worker.capabilities.cpu_count} cores
          </KeyValue>

          {worker.capabilities.memory_bytes > 0 && (
            <KeyValue label="Memory" className="font-mono">
              {formatMemoryBytes(worker.capabilities.memory_bytes)}
            </KeyValue>
          )}

          <KeyValue label="Supported Agents" className="flex flex-wrap gap-1.5" tone="">
            {worker.capabilities.agents.map((ag) => (
              <Badge key={ag} variant="secondary" className="px-2 py-0 text-[10px]">
                {formatAgentLabel(ag)}
              </Badge>
            ))}
          </KeyValue>

          {/* Known only while the worker is online with parallel agents (D-035). */}
          {worker.max_terminal_sessions != null && (
            <KeyValue label="Agents at Once" className="font-mono">
              {worker.max_terminal_sessions} at most
            </KeyValue>
          )}

          {worker.projects && (
            <KeyValue label="Projects Folder" className="break-all font-mono">
              {worker.projects.root}
            </KeyValue>
          )}

          <KeyValue label="First Seen" className="font-mono">
            {formatFullTime(parseTime(worker.first_seen_at))}
          </KeyValue>
        </KeyValueList>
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
          <KeyValueList className="font-mono">
            <KeyValue label="Session ID" className="truncate">
              {worker.session.id}
            </KeyValue>
            <KeyValue label="Protocol Version">{worker.session.protocol_version}</KeyValue>
            <KeyValue label="Started">
              {formatFullTime(parseTime(worker.session.started_at))}
            </KeyValue>
            <KeyValue label="Last Heartbeat">
              {formatTimeAgo(new Date(worker.session.last_heartbeat_at).getTime())}
            </KeyValue>
            {worker.session.end_reason && (
              <KeyValue label="End Reason" className="font-sans" tone="text-rose-500">
                {formatEndReason(worker.session.end_reason)}
              </KeyValue>
            )}
          </KeyValueList>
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
