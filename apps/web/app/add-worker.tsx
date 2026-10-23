"use client";

import { useEffect, useRef, useState } from "react";

import {
  Badge,
  Button,
  Check,
  Copy,
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@ro/ui";

import { AuthError, createJoinCode, type JoinCodeResponse } from "@/lib/auth";
import { withNext } from "@/lib/next-path";

interface AddWorkerProps {
  isOpen: boolean;
  onClose: () => void;
}

export function AddWorkerModal({ isOpen, onClose }: AddWorkerProps) {
  const [data, setData] = useState<JoinCodeResponse | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [remainingSeconds, setRemainingSeconds] = useState<number>(0);
  const [copied, setCopied] = useState(false);
  // There is no DialogTrigger here: the page button controls the dialog, so
  // remember what had focus and restore it when the dialog closes.
  const restoreFocusRef = useRef<HTMLElement | null>(null);
  useEffect(() => {
    if (isOpen && document.activeElement instanceof HTMLElement) {
      restoreFocusRef.current = document.activeElement;
    }
  }, [isOpen]);

  const generateCode = async () => {
    setLoading(true);
    setError(null);
    setCopied(false);
    try {
      const res = await createJoinCode();
      setData(res);
      const expiresAt = new Date(res.expires_at).getTime();
      const diff = Math.max(0, Math.floor((expiresAt - Date.now()) / 1000));
      setRemainingSeconds(diff);
    } catch (err: unknown) {
      if (
        (err instanceof AuthError && err.status === 401) ||
        (err &&
          typeof err === "object" &&
          "status" in err &&
          (err as { status: number }).status === 401)
      ) {
        // Sign-out: a full reload clears in-memory state.
        window.location.assign(
          withNext("/login", window.location.pathname + window.location.search),
        );
        return;
      }
      setError(err instanceof Error ? err.message : "Failed to generate join code.");
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    if (!isOpen || data) return;

    let active = true;
    createJoinCode()
      .then((res) => {
        if (!active) return;
        setData(res);
        const expiresAt = new Date(res.expires_at).getTime();
        const diff = Math.max(0, Math.floor((expiresAt - Date.now()) / 1000));
        setRemainingSeconds(diff);
      })
      .catch((err: unknown) => {
        if (!active) return;
        if (
          (err instanceof AuthError && err.status === 401) ||
          (err &&
            typeof err === "object" &&
            "status" in err &&
            (err as { status: number }).status === 401)
        ) {
          // Sign-out: a full reload clears in-memory state.
          window.location.assign(
            withNext("/login", window.location.pathname + window.location.search),
          );
          return;
        }
        setError(err instanceof Error ? err.message : "Failed to generate join code.");
      });

    return () => {
      active = false;
    };
  }, [isOpen, data]);

  // Countdown timer
  useEffect(() => {
    if (!data || remainingSeconds <= 0) return;

    const interval = setInterval(() => {
      const expiresAt = new Date(data.expires_at).getTime();
      const diff = Math.max(0, Math.floor((expiresAt - Date.now()) / 1000));
      setRemainingSeconds(diff);
      if (diff <= 0) {
        clearInterval(interval);
      }
    }, 1000);

    return () => clearInterval(interval);
  }, [data, remainingSeconds]);

  const formatCountdown = (seconds: number) => {
    const mins = Math.floor(seconds / 60);
    const secs = seconds % 60;
    return `${mins}:${secs.toString().padStart(2, "0")}`;
  };

  const handleCopy = async () => {
    if (!data?.command) return;
    try {
      await navigator.clipboard.writeText(data.command);
      setCopied(true);
      setTimeout(() => setCopied(false), 2000);
    } catch {
      // Fallback: nothing we can do without user gesture
    }
  };

  const isExpired = remainingSeconds <= 0 && data !== null;

  const handleOpenChange = (open: boolean) => {
    if (!open) {
      onClose();
    }
  };

  return (
    <Dialog open={isOpen} onOpenChange={handleOpenChange}>
      <DialogContent
        onCloseAutoFocus={(event) => {
          event.preventDefault();
          restoreFocusRef.current?.focus();
        }}
      >
        <DialogHeader>
          <DialogTitle>Add a Worker Machine</DialogTitle>
          <DialogDescription>
            Enroll a remote VPS or host to run coding agents under your account.
          </DialogDescription>
        </DialogHeader>

        <div className="mt-2">
          {loading && !data && (
            <div className="py-12 text-center text-sm text-zinc-500">
              <div className="mx-auto mb-3 h-4 w-4 animate-spin rounded-full border-2 border-zinc-300 border-t-zinc-900 dark:border-zinc-600 dark:border-t-zinc-100" />
              Generating one-time join code…
            </div>
          )}

          {error && (
            <div
              role="alert"
              className="rounded-lg border border-red-200 bg-red-50 p-3 text-sm text-red-800 dark:border-red-900/50 dark:bg-red-950/50 dark:text-red-200"
            >
              <p>{error}</p>
              <Button
                variant="link"
                size="sm"
                onClick={generateCode}
                className="mt-1 h-auto p-0 text-xs text-red-800 dark:text-red-200"
              >
                Try again
              </Button>
            </div>
          )}

          {!loading && !error && data && (
            <div className="space-y-4">
              <div className="flex items-center justify-between rounded-xl bg-gradient-to-r from-blue-50/70 via-indigo-50/50 to-blue-50/70 p-3 sm:p-4 border border-blue-200/90 dark:bg-gradient-to-r dark:from-blue-950/40 dark:via-indigo-950/30 dark:to-blue-950/40 dark:border-blue-900/60 shadow-xs">
                <div>
                  <span className="text-[10px] sm:text-[11px] font-semibold uppercase tracking-wider text-blue-700 dark:text-blue-300">
                    Single-use Join Code
                  </span>
                  <p className="font-mono text-xl sm:text-2xl font-black tracking-wider text-blue-950 dark:text-blue-50 mt-0.5">
                    {data.code}
                  </p>
                </div>
                <div className="text-right">
                  <span className="text-[10px] sm:text-[11px] font-semibold uppercase tracking-wider text-blue-700/80 dark:text-blue-300/80">
                    Expires in
                  </span>
                  <div className="mt-1">
                    <Badge
                      variant={
                        isExpired ? "destructive" : remainingSeconds < 120 ? "warning" : "info"
                      }
                      className="font-mono text-xs font-bold"
                    >
                      {isExpired ? "Expired" : formatCountdown(remainingSeconds)}
                    </Badge>
                  </div>
                </div>
              </div>

              {isExpired ? (
                <div className="rounded-lg border border-amber-200 bg-amber-50 p-3 text-xs text-amber-900 dark:border-amber-900/50 dark:bg-amber-950/50 dark:text-amber-200">
                  This code has expired. Join codes are valid for 15 minutes.
                  <Button variant="outline" size="sm" onClick={generateCode} className="mt-2 block">
                    Generate a new join code
                  </Button>
                </div>
              ) : (
                <div>
                  <label className="block text-xs font-semibold text-zinc-700 dark:text-zinc-200 mb-1.5 sm:mb-2">
                    Run this command on your worker machine:
                  </label>
                  <div className="relative">
                    <pre className="overflow-x-auto rounded-xl border border-blue-900/50 bg-zinc-950 p-3 pr-20 sm:pr-24 font-mono text-[11px] sm:text-xs text-blue-100 shadow-sm shadow-blue-500/5">
                      <code className="text-blue-200">{data.command}</code>
                    </pre>
                    <Button
                      variant="secondary"
                      size="sm"
                      onClick={handleCopy}
                      className="absolute right-2 top-2 h-7 px-2 sm:px-2.5 text-xs bg-blue-600 text-white hover:bg-blue-500 border-none transition-colors"
                    >
                      {copied ? (
                        <>
                          <Check className="size-3 text-white" />
                          <span>Copied</span>
                        </>
                      ) : (
                        <>
                          <Copy className="size-3 text-white" />
                          <span>Copy</span>
                        </>
                      )}
                    </Button>
                  </div>
                  <p className="mt-2 text-xs text-zinc-600 dark:text-zinc-300 leading-relaxed">
                    This trades the one-time code for a long-term worker secret saved in{" "}
                    <code className="text-blue-600 dark:text-blue-400 font-semibold font-mono">
                      RO_WORKER_STATE_DIR/credential.json
                    </code>
                    .
                  </p>
                </div>
              )}
            </div>
          )}
        </div>

        <DialogFooter>
          <Button variant="outline" size="sm" onClick={onClose}>
            Done
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
