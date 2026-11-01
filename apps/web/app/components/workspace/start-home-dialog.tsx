"use client";

import { useState } from "react";
import type { Worker } from "@ro/api-client";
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

import { KNOWN_AGENTS, agentChoices } from "@/lib/agents";
import { homeErrorText } from "@/lib/terminal-commands";

/** What Home is, in one line: the tab bar's hint and the dialog's description. */
export const HOME_HINT =
  "Home is an agent in your projects root that can list your projects and agents, open new ones, and ask you before ending one.";

interface StartHomeDialogProps {
  open: boolean;
  onClose: () => void;
  worker: Worker;
  /** Sends it; the dialog closes when it resolves and shows the error when it throws. */
  onSubmit: (agentType: string) => Promise<void>;
}

/** "Start Home" (D-046): which agent runs the Home tab. Its folder is always the projects root. */
export function StartHomeDialog({ open, onClose, ...rest }: StartHomeDialogProps) {
  return (
    <Dialog open={open} onOpenChange={(o) => !o && onClose()}>
      <DialogContent data-testid="start-home-dialog" className="max-w-lg">
        {/* Mounted only while open, so each opening starts afresh. */}
        {open && <HomeForm onClose={onClose} {...rest} />}
      </DialogContent>
    </Dialog>
  );
}

function HomeForm({ onClose, worker, onSubmit }: Omit<StartHomeDialogProps, "open">) {
  // Home runs Claude Code, Codex or OpenCode: the agents its tools are made for.
  const agents = agentChoices(worker.capabilities.agents).filter((a) =>
    KNOWN_AGENTS.includes(a.type),
  );
  const installed = agents.filter((a) => a.installed).map((a) => a.type);
  const [agent, setAgent] = useState<string | null>(installed[0] ?? null);
  const [sending, setSending] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (agent === null || sending) return;
    setSending(true);
    setError(null);
    try {
      await onSubmit(agent);
      onClose();
    } catch (err) {
      setError(homeErrorText(err, worker.max_terminal_sessions));
      setSending(false);
    }
  };

  return (
    <form onSubmit={submit} className="min-w-0 space-y-4">
      <DialogHeader>
        <DialogTitle>Start Home</DialogTitle>
        <DialogDescription>{HOME_HINT}</DialogDescription>
      </DialogHeader>

      <fieldset className="space-y-1.5">
        <legend className="text-xs font-medium text-zinc-600 dark:text-zinc-300">Agent</legend>
        <div className="grid gap-1.5 sm:grid-cols-3">
          {agents.map((a) => {
            const checked = agent === a.type;
            return (
              <label
                key={a.type}
                data-testid={`home-agent-option-${a.type}`}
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
                  name="home-agent-type"
                  value={a.type}
                  checked={checked}
                  disabled={!a.installed}
                  onChange={() => setAgent(a.type)}
                  className="mt-0.5 accent-blue-600"
                />
                <span className="min-w-0">
                  <span className="block text-sm font-medium">{a.label}</span>
                  {!a.installed && (
                    <span className="block text-[11px] leading-snug">
                      Not installed on this machine.
                    </span>
                  )}
                </span>
              </label>
            );
          })}
        </div>
        {installed.length === 0 && (
          <p className="text-xs text-rose-600 dark:text-rose-400">
            Home needs Claude Code, Codex or OpenCode on this machine.
          </p>
        )}
      </fieldset>

      <p className="text-xs text-zinc-500 dark:text-zinc-400">
        It runs in{" "}
        <span className="break-all font-mono">{worker.projects?.root || "the projects root"}</span>.
        Ending an agent always asks you first.
      </p>

      {error && (
        <p
          role="alert"
          data-testid="start-home-error"
          className="rounded-lg border border-rose-200 bg-rose-50 px-3 py-2 text-xs text-rose-700 dark:border-rose-900/60 dark:bg-rose-950/40 dark:text-rose-300"
        >
          {error}
        </p>
      )}

      <DialogFooter className="gap-2">
        <Button type="button" variant="outline" onClick={onClose} disabled={sending}>
          Cancel
        </Button>
        <Button type="submit" data-testid="start-home-submit" disabled={agent === null || sending}>
          {sending ? "Starting…" : "Start Home"}
        </Button>
      </DialogFooter>
    </form>
  );
}
