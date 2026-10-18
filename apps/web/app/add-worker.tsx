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
              <div className="flex items-center justify-between rounded-xl bg-zinc-50 p-3.5 border border-zinc-200/80 dark:bg-zinc-950 dark:border-zinc-800">
                <div>
                  <span className="text-[11px] font-medium uppercase tracking-wider text-zinc-400">
                    Single-use Join Code
                  </span>
                  <p className="font-mono text-xl font-bold tracking-wider text-zinc-900 dark:text-zinc-100">
                    {data.code}
                  </p>
                </div>
                <div className="text-right">
                  <span className="text-[11px] font-medium uppercase tracking-wider text-zinc-400">
                    Expires in
                  </span>
                  <div className="mt-0.5">
                    <Badge
                      variant={
                        isExpired ? "destructive" : remainingSeconds < 120 ? "warning" : "success"
                      }
                      className="font-mono text-sm font-semibold"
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
                  <label className="block text-xs font-medium text-zinc-500 mb-1.5">
                    Run this command on your worker machine:
                  </label>
                  <div className="relative">
                    <pre className="overflow-x-auto rounded-lg border border-zinc-200 bg-zinc-950 p-3 pr-24 font-mono text-xs text-zinc-200 dark:border-zinc-800">
                      <code>{data.command}</code>
                    </pre>
                    <Button
                      variant="secondary"
                      size="sm"
                      onClick={handleCopy}
                      className="absolute right-2 top-2 h-7 px-2.5 text-xs bg-zinc-800 text-white hover:bg-zinc-700 dark:bg-zinc-800 dark:text-white dark:hover:bg-zinc-700 border-none"
                    >
                      {copied ? (
                        <>
                          <Check className="size-3 text-emerald-400" />
                          <span>Copied</span>
                        </>
                      ) : (
                        <>
                          <Copy className="size-3" />
                          <span>Copy</span>
                        </>
                      )}
                    </Button>
                  </div>
                  <p className="mt-2 text-xs text-zinc-400 leading-relaxed">
                    This trades the one-time code for a long-term worker secret saved in{" "}
                    <code>RO_WORKER_STATE_DIR/credential.json</code>.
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
