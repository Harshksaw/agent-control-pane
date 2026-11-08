"use client";

import { useState } from "react";
import type { TerminalRequest, TerminalSession, Worker } from "@ro/api-client";
import {
  Button,
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  cn,
} from "@ro/ui";

import { folderChoices, folderName, typedPathProblem } from "@/lib/agent-folders";
import { agentChoices, formatAgentLabel } from "@/lib/agents";
import { commandErrorText } from "@/lib/terminal-commands";
import { type FolderValue, FolderPicker } from "./folder-picker";

/**
 * What the dialog is for:
 * - new: "+ Agent", a new tab (optionally prefilled, for Try again);
 * - slot: start an ended tab with a chosen agent and folder;
 * - folder: pick another folder for a running tab (a confirmation follows).
 */
export type StartDialogMode =
  | { kind: "new"; agentType?: string; directory?: string }
  | { kind: "slot"; session: TerminalSession }
  | { kind: "folder"; session: TerminalSession };

interface StartAgentDialogProps {
  mode: StartDialogMode | null;
  onClose: () => void;
  worker: Worker;
  sessions: TerminalSession[];
  requests: TerminalRequest[];
  /** Sends it; the dialog closes when it resolves and shows the error when it throws. */
  onSubmit: (agentType: string, directory: string) => Promise<void>;
}

/** The "+ Agent" dialog (spec §4.9): which agent, in which folder. "Start"; nothing is lost. */
export function StartAgentDialog({ mode, onClose, ...rest }: StartAgentDialogProps) {
  return (
    <Dialog open={mode !== null} onOpenChange={(open) => !open && onClose()}>
      <DialogContent data-testid="start-agent-dialog" className="max-w-xl">
        {/* Mounted only while open, so each opening starts afresh. */}
        {mode && <StartForm mode={mode} onClose={onClose} {...rest} />}
      </DialogContent>
    </Dialog>
  );
}

function initialFolder(directory: string | undefined, listed: string[]): FolderValue | null {
  if (!directory) return null;
  return listed.includes(directory)
    ? { kind: "listed", path: directory }
    : { kind: "typed", path: directory };
}

function StartForm({
  mode,
  onClose,
  worker,
  sessions,
  requests,
  onSubmit,
}: StartAgentDialogProps & { mode: StartDialogMode }) {
  const agents = agentChoices(worker.capabilities.agents);
  const installed = agents.filter((a) => a.installed).map((a) => a.type);
  const own = mode.kind === "new" ? undefined : mode.session;
  const choices = folderChoices(worker.projects, sessions, requests, own?.id);
  const listed = choices.map((c) => c.path);

  const [agent, setAgent] = useState<string | null>(() => {
    const wanted = mode.kind === "new" ? mode.agentType : mode.session.agent_type;
    return wanted && installed.includes(wanted) ? wanted : (installed[0] ?? null);
  });
  const [folder, setFolder] = useState<FolderValue | null>(() =>
    mode.kind === "new"
      ? initialFolder(mode.directory, listed)
      : mode.kind === "slot"
        ? initialFolder(mode.session.workspace_dir, listed)
        : null,
  );
  const [sending, setSending] = useState(false);
  const [tried, setTried] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const chosen =
    folder?.kind === "listed" ? choices.find((c) => c.path === folder.path) : undefined;
  const folderOk =
    folder !== null &&
    (folder.kind === "typed"
      ? typedPathProblem(folder.path) === null
      : chosen !== undefined && chosen.busy === null && !chosen.current);
  const ready = (mode.kind === "folder" || agent !== null) && folderOk && !sending;
  const agentLabel = formatAgentLabel(own?.agent_type);

  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    setTried(true);
    if (!ready || folder === null) return;
    setSending(true);
    setError(null);
    try {
      await onSubmit(
        mode.kind === "folder" ? mode.session.agent_type : (agent ?? ""),
        folder.path.trim(),
      );
      onClose();
    } catch (err) {
      setError(commandErrorText(err, worker.max_terminal_sessions));
      setSending(false);
    }
  };

  const title =
    mode.kind === "new"
      ? "Start an agent"
      : mode.kind === "folder"
        ? `Move ${agentLabel} to another folder`
        : mode.session.slot === "main"
          ? "Start the main tab"
          : "Start this tab again";
  const description =
    mode.kind === "new"
      ? "It runs in a tab of its own, in the folder you choose, beside the agents already running."
      : mode.kind === "folder"
        ? `${agentLabel} starts again in the folder you choose. You confirm on the next step.`
        : `Its last agent was ${agentLabel} in ${folderName(mode.session.workspace_dir) || "its folder"}.`;

  return (
    <form onSubmit={submit} className="min-w-0 space-y-4">
      <DialogHeader>
        <DialogTitle>{title}</DialogTitle>
        <DialogDescription>{description}</DialogDescription>
      </DialogHeader>

      {mode.kind !== "folder" && (
        <fieldset className="space-y-1.5">
          <legend className="text-xs font-medium text-zinc-600 dark:text-zinc-300">Agent</legend>
          <div className="grid gap-1.5 sm:grid-cols-3">
            {agents.map((a) => {
              const checked = agent === a.type;
              return (
                <label
                  key={a.type}
                  data-testid={`agent-option-${a.type}`}
                  data-disabled={!a.installed || undefined}
                  className={cn(
                    "flex items-start gap-2 rounded-lg border px-2.5 py-2 transition-colors has-[:focus-visible]:ring-2 has-[:focus-visible]:ring-blue-500/60",
                    !a.installed
                      ? "cursor-not-allowed border-zinc-200 bg-zinc-50 text-zinc-400 dark:border-zinc-800 dark:bg-zinc-900/40 dark:text-zinc-500"
                      : checked
                        ? "cursor-pointer border-blue-500 bg-blue-50/70 text-zinc-900 dark:border-blue-500/70 dark:bg-blue-950/30 dark:text-zinc-100"
                        : "cursor-pointer border-zinc-200 text-zinc-800 hover:border-blue-400 dark:border-zinc-800 dark:text-zinc-200 dark:hover:border-blue-500/70",
                  )}
                >
                  <input
                    type="radio"
                    name="agent-type"
                    value={a.type}
                    checked={checked}
                    disabled={!a.installed}
                    onChange={() => setAgent(a.type)}
                    className="mt-0.5 accent-blue-600"
                  />
                  <span className="min-w-0">
                    <span className="block text-sm font-medium">{a.label}</span>
                    {a.type === "shell" && (
                      <span
                        data-testid="agent-option-shell-note"
                        className="block text-[11px] leading-snug text-zinc-500 dark:text-zinc-400"
                      >
                        A plain terminal as this machine&apos;s user, for installs and quick fixes.
                      </span>
                    )}
                    {!a.installed && (
                      <span className="block text-[11px] leading-snug">
                        Not installed on this machine.{" "}
                        <a
                          href="/install#agents"
                          target="_blank"
                          rel="noopener"
                          className="font-medium text-blue-600 underline hover:text-blue-700 dark:text-blue-400"
                        >
                          How to install
                        </a>
                      </span>
                    )}
                  </span>
                </label>
              );
            })}
          </div>
          {installed.length === 0 && (
            <p className="text-xs text-rose-600 dark:text-rose-400">
              No agent is installed on this machine.
            </p>
          )}
        </fieldset>
      )}

      <FolderPicker
        projects={worker.projects}
        choices={choices}
        value={folder}
        onChange={(v) => {
          setFolder(v);
          setError(null);
        }}
        showProblem={tried}
      />

      {error && (
        <p
          role="alert"
          data-testid="start-agent-error"
          className="rounded-lg border border-rose-200 bg-rose-50 px-3 py-2 text-xs text-rose-700 dark:border-rose-900/60 dark:bg-rose-950/40 dark:text-rose-300"
        >
          {error}
        </p>
      )}

      <DialogFooter className="gap-2">
        <Button type="button" variant="outline" onClick={onClose} disabled={sending}>
          Cancel
        </Button>
        <Button type="submit" data-testid="start-agent-submit" disabled={!ready}>
          {sending ? "Starting…" : mode.kind === "folder" ? "Continue" : "Start"}
        </Button>
      </DialogFooter>
    </form>
  );
}
