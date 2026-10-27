"use client";

import { type ReactNode, useState } from "react";
import type { TerminalSession } from "@ro/api-client";
import {
  Button,
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@ro/ui";

import { folderName } from "@/lib/agent-folders";
import { formatAgentLabel } from "@/lib/agents";
import { commandErrorText } from "@/lib/terminal-commands";

/** A change to a running agent, which ends its conversation (§4.9). */
export type AgentChange =
  | { kind: "agent"; session: TerminalSession; to: string }
  | { kind: "folder"; session: TerminalSession; to: string }
  | { kind: "restart"; session: TerminalSession }
  | { kind: "end"; session: TerminalSession };

interface ConfirmAgentDialogProps {
  change: AgentChange | null;
  /** The worker's agent limit, for the error text. */
  max?: number | null | undefined;
  onClose: () => void;
  /** Sends it; the dialog closes when it resolves and shows the error when it throws. */
  onConfirm: (change: AgentChange) => Promise<void>;
}

function Path({ children }: { children: string }) {
  return (
    <code className="rounded bg-zinc-100 px-1 py-0.5 font-mono text-[11px] text-zinc-800 [overflow-wrap:anywhere] dark:bg-zinc-800 dark:text-zinc-200">
      {children}
    </code>
  );
}

const HANDOFF = "To carry context over, ask the agent to write a handoff note first.";

function words(change: AgentChange): { title: string; body: ReactNode; action: string } {
  const agent = formatAgentLabel(change.session.agent_type);
  const dir = change.session.workspace_dir;
  const files = dir ? (
    <>
      Files in <Path>{dir}</Path>, including uncommitted changes, stay.
    </>
  ) : (
    "Its files, including uncommitted changes, stay."
  );
  switch (change.kind) {
    case "agent": {
      const to = formatAgentLabel(change.to);
      return {
        title: `Switch this tab to ${to}?`,
        body: (
          <>
            The current {agent} conversation and its terminal history end. {files} {HANDOFF}
          </>
        ),
        action: `Switch to ${to}`,
      };
    }
    case "folder":
      return {
        title: `Switch this tab to ${folderName(change.to) || change.to}?`,
        body: (
          <>
            The current {agent} conversation and its terminal history end, and {agent} starts again
            in <Path>{change.to}</Path>. {files} {HANDOFF}
          </>
        ),
        action: "Change folder",
      };
    case "restart":
      return {
        title: `Restart ${agent}?`,
        body: (
          <>
            The current {agent} conversation and its terminal history end. {files} {HANDOFF}
          </>
        ),
        action: "Restart",
      };
    case "end":
      return {
        title: `End ${agent}?`,
        body: (
          <>
            Its conversation and terminal history end.{" "}
            {dir ? (
              <>
                Files in <Path>{dir}</Path> stay.
              </>
            ) : (
              "Its files stay."
            )}
          </>
        ),
        action: "End",
      };
  }
}

/** Asks before a change that ends an agent's conversation; says what stays. */
export function ConfirmAgentDialog({ change, max, onClose, onConfirm }: ConfirmAgentDialogProps) {
  return (
    <Dialog open={change !== null} onOpenChange={(open) => !open && onClose()}>
      <DialogContent data-testid="confirm-agent-dialog">
        {change && <Confirm change={change} max={max} onClose={onClose} onConfirm={onConfirm} />}
      </DialogContent>
    </Dialog>
  );
}

function Confirm({
  change,
  max,
  onClose,
  onConfirm,
}: ConfirmAgentDialogProps & { change: AgentChange }) {
  const [sending, setSending] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const { title, body, action } = words(change);

  const confirm = async () => {
    setSending(true);
    setError(null);
    try {
      await onConfirm(change);
      onClose();
    } catch (err) {
      setError(commandErrorText(err, max));
      setSending(false);
    }
  };

  return (
    <div className="space-y-4">
      {/* Nothing sits between the header and the footer: one rule is enough. */}
      <DialogHeader className="border-b-0 pb-0">
        <DialogTitle>{title}</DialogTitle>
        <DialogDescription data-testid="confirm-agent-text" className="text-sm leading-relaxed">
          {body}
        </DialogDescription>
      </DialogHeader>
      {error && (
        <p
          role="alert"
          data-testid="confirm-agent-error"
          className="rounded-lg border border-rose-200 bg-rose-50 px-3 py-2 text-xs text-rose-700 dark:border-rose-900/60 dark:bg-rose-950/40 dark:text-rose-300"
        >
          {error}
        </p>
      )}
      <DialogFooter className="gap-2">
        <Button type="button" variant="outline" onClick={onClose} disabled={sending}>
          Cancel
        </Button>
        <Button
          type="button"
          data-testid="confirm-agent-button"
          variant={change.kind === "end" ? "destructive" : "default"}
          onClick={confirm}
          disabled={sending}
        >
          {sending ? "Sending…" : action}
        </Button>
      </DialogFooter>
    </div>
  );
}
