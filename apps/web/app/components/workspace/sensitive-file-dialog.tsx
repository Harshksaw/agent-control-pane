"use client";

import { type KeyboardEvent, useEffect, useRef, useState } from "react";
import {
  Button,
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@ro/ui";

import { SENSITIVE_TEXT } from "@/lib/context-slot";
import type { KeepFocus } from "@/lib/hooks/use-keep-focus";

/** How long a question's buttons ignore clicks after it shows a new file. */
const SETTLE_MS = 400;

const noRepeat = (e: KeyboardEvent) => {
  if (e.repeat) e.preventDefault();
};

/**
 * Asks before a file whose name looks sensitive goes to the context slot
 * (D-069). The worker can ask while the owner types in the terminal, so the
 * dialog guards against keys meant for the prompt.
 */
export function SensitiveFileDialog({
  ask,
  onAnswer,
  keepFocus,
}: {
  /** The upload waiting for an answer, or null. */
  ask: { id: number; file: File } | null;
  onAnswer: (id: number, yes: boolean) => void;
  keepFocus: KeepFocus;
}) {
  // The dialog shows one file after another in place: a double click, or a
  // held key, must not answer for a file the owner has not seen yet.
  // Its buttons look disabled and ignore clicks for SETTLE_MS after each file
  // shows; aria-disabled, not disabled, so the focus stays on them.
  const askedId = ask?.id ?? null;
  const [settledId, setSettledId] = useState<number | null>(null);
  // A key pressed before it settles starts the settle again (below).
  const [settleRound, setSettleRound] = useState(0);
  useEffect(() => {
    if (askedId === null) return;
    const t = setTimeout(() => setSettledId(askedId), SETTLE_MS);
    return () => clearTimeout(t);
  }, [askedId, settleRound]);
  const settled = askedId !== null && settledId === askedId;
  // Each new file is asked with the focus on Don't add, the safe answer, so a
  // key pressed for the last file cannot add this one.
  const declineRef = useRef<HTMLButtonElement>(null);
  useEffect(() => {
    if (askedId === null) return;
    const t = setTimeout(() => declineRef.current?.focus(), 0);
    return () => clearTimeout(t);
  }, [askedId]);
  // Keys that arrive before the dialog settles were meant for the prompt:
  // each starts the settle again, so it counts from the last key, and Tab
  // cannot carry the focus to Add anyway, where a later Space would answer
  // yes. Heard on the document, for as long as the dialog is open: a click
  // outside, or on the dialog's text, takes the focus off its answers, and
  // the next key, settled or not, is held, puts the focus back on Don't add
  // and starts the settle again.
  const confirmRef = useRef<HTMLButtonElement>(null);
  useEffect(() => {
    if (askedId === null) return;
    const onKey = (e: globalThis.KeyboardEvent) => {
      const a = document.activeElement;
      const onAnswer = a !== null && (a === declineRef.current || a === confirmRef.current);
      if (onAnswer && settled) return;
      setSettleRound((r) => r + 1);
      if (!onAnswer || e.key === "Tab") {
        e.preventDefault();
        e.stopPropagation();
      }
      if (!onAnswer) {
        setSettledId(null);
        declineRef.current?.focus();
      }
    };
    document.addEventListener("keydown", onKey, true);
    return () => document.removeEventListener("keydown", onKey, true);
  }, [askedId, settled]);
  const answer = (yes: boolean) => {
    if (!ask || !settled) return;
    onAnswer(ask.id, yes);
  };

  return (
    <Dialog open={ask !== null} onOpenChange={(open) => !open && ask && onAnswer(ask.id, false)}>
      <DialogContent
        data-testid="context-sensitive-dialog"
        hideCloseButton
        {...keepFocus}
        // Escape and a click outside wait out the settle too.
        onEscapeKeyDown={(e) => {
          if (!settled) e.preventDefault();
        }}
        onPointerDownOutside={(e) => {
          if (!settled) e.preventDefault();
        }}
      >
        {/* A new file shown in place is said, not only seen. */}
        <p data-testid="context-sensitive-live" aria-live="assertive" className="sr-only">
          {ask ? `Add ${ask.file.name}?` : ""}
        </p>
        <DialogHeader>
          <DialogTitle>
            Add <bdi>{ask?.file.name}</bdi>?
          </DialogTitle>
          <DialogDescription>{SENSITIVE_TEXT}</DialogDescription>
        </DialogHeader>
        <DialogFooter className="mt-4 gap-2">
          <Button
            ref={declineRef}
            type="button"
            variant="outline"
            data-testid="context-sensitive-cancel"
            onKeyDown={noRepeat}
            aria-disabled={!settled}
            className={settled ? undefined : "opacity-50"}
            onClick={() => answer(false)}
          >
            Don&apos;t add
          </Button>
          <Button
            ref={confirmRef}
            type="button"
            data-testid="context-sensitive-confirm"
            onKeyDown={noRepeat}
            aria-disabled={!settled}
            className={settled ? undefined : "opacity-50"}
            onClick={() => answer(true)}
          >
            Add anyway
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
