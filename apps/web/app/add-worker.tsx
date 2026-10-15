"use client";

import { useEffect, useState } from "react";

import { createJoinCode, type JoinCodeResponse } from "@/lib/auth";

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

  if (!isOpen) return null;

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
      // Fallback
    }
  };

  const isExpired = remainingSeconds <= 0 && data !== null;

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/60 p-4 backdrop-blur-xs">
      <div className="w-full max-w-lg rounded-2xl border border-zinc-200 bg-white p-6 shadow-xl dark:border-zinc-800 dark:bg-zinc-900">
        <div className="flex items-center justify-between pb-3 border-b border-zinc-100 dark:border-zinc-800">
          <div>
            <h2 className="text-lg font-semibold tracking-tight">Add a Worker Machine</h2>
            <p className="text-xs text-zinc-500 mt-0.5">
              Enroll a remote VPS or host to run coding agents under your account.
            </p>
          </div>
          <button
            onClick={onClose}
            type="button"
            className="rounded-lg p-1.5 text-zinc-400 hover:bg-zinc-100 hover:text-zinc-700 dark:hover:bg-zinc-800 dark:hover:text-zinc-200"
            aria-label="Close"
          >
            ✕
          </button>
        </div>

        <div className="mt-4">
          {loading && !data && (
            <div className="py-12 text-center text-sm text-zinc-500">
              Generating one-time join code…
            </div>
          )}

          {error && (
            <div
              role="alert"
              className="rounded-lg border border-red-200 bg-red-50 p-3 text-sm text-red-800 dark:border-red-900/50 dark:bg-red-950/50 dark:text-red-200"
            >
              <p>{error}</p>
              <button
                type="button"
                onClick={generateCode}
                className="mt-2 text-xs font-semibold underline"
              >
                Try again
              </button>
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
                  <p
                    className={`font-mono text-sm font-semibold ${
                      isExpired
                        ? "text-red-500"
                        : remainingSeconds < 120
                          ? "text-amber-500"
                          : "text-emerald-600 dark:text-emerald-400"
                    }`}
                  >
                    {isExpired ? "Expired" : formatCountdown(remainingSeconds)}
                  </p>
                </div>
              </div>

              {isExpired ? (
                <div className="rounded-lg border border-amber-200 bg-amber-50 p-3 text-xs text-amber-900 dark:border-amber-900/50 dark:bg-amber-950/50 dark:text-amber-200">
                  This code has expired. Join codes are valid for 15 minutes.
                  <button
                    type="button"
                    onClick={generateCode}
                    className="mt-2 block font-semibold underline"
                  >
                    Generate a new join code
                  </button>
                </div>
              ) : (
                <div>
                  <label className="block text-xs font-medium text-zinc-500 mb-1.5">
                    Run this command on your worker machine:
                  </label>
                  <div className="relative">
                    <pre className="overflow-x-auto rounded-lg border border-zinc-200 bg-zinc-950 p-3 pr-20 font-mono text-xs text-zinc-200 dark:border-zinc-800">
                      <code>{data.command}</code>
                    </pre>
                    <button
                      type="button"
                      onClick={handleCopy}
                      className="absolute right-2 top-2 rounded-md bg-zinc-800 px-2.5 py-1 text-xs font-medium text-white transition hover:bg-zinc-700 active:scale-95"
                    >
                      {copied ? "✓ Copied" : "Copy"}
                    </button>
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

        <div className="mt-6 flex justify-end gap-2 border-t border-zinc-100 pt-3 dark:border-zinc-800">
          <button
            type="button"
            onClick={onClose}
            className="rounded-lg border border-zinc-300 px-4 py-2 text-xs font-medium text-zinc-700 hover:bg-zinc-50 dark:border-zinc-700 dark:text-zinc-300 dark:hover:bg-zinc-800"
          >
            Done
          </button>
        </div>
      </div>
    </div>
  );
}
