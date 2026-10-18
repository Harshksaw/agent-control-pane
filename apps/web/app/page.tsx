"use client";

import { useRouter } from "next/navigation";
import { useEffect, useState } from "react";

import type { Worker } from "@ro/api-client";
import { Badge, Button, Check, Copy } from "@ro/ui";

import { api } from "@/lib/api";
import { type Account, checkSetup, getMe, logout } from "@/lib/auth";

import { AddWorkerModal } from "./add-worker";
import { Landing } from "./landing";
import { SessionTerminal } from "./session-terminal";
import { SystemStatusPanel } from "./system-status";

export default function HomePage() {
  const router = useRouter();
  const [account, setAccount] = useState<Account | null>(null);
  const [setupNeeded, setSetupNeeded] = useState(false);
  const [signupOpen, setSignupOpen] = useState(false);
  const [checking, setChecking] = useState(true);
  const [showAddWorker, setShowAddWorker] = useState(false);
  const [signingOut, setSigningOut] = useState(false);
  const [workers, setWorkers] = useState<Worker[] | null>(null);
  const [copied, setCopied] = useState(false);
  const origin = typeof window !== "undefined" ? window.location.origin : "";

  useEffect(() => {
    let active = true;
    getMe()
      .then(async (me) => {
        if (!active) return;
        setAccount(me);
        if (me === null) {
          // Signed out: show the public landing page instead of bouncing to
          // the auth pages. Only /setup and /login redirect.
          const status = await checkSetup().catch(() => ({ needed: false, signup: false }));
          if (!active) return;
          setSetupNeeded(status.needed);
          setSignupOpen(status.signup);
        }
        setChecking(false);
      })
      .catch(() => {
        // The control plane is unreachable; show the landing page, whose call
        // to action is the visitor's way back in.
        if (active) setChecking(false);
      });

    return () => {
      active = false;
    };
  }, []);

  useEffect(() => {
    if (!account) return;
    let active = true;
    let timer: ReturnType<typeof setInterval> | null = null;

    const poll = async () => {
      try {
        const list = await api.listWorkers();
        if (!active) return;
        setWorkers(list);
        if (list.length > 0 && timer) {
          clearInterval(timer);
          timer = null;
        }
      } catch (err: unknown) {
        if (
          err &&
          typeof err === "object" &&
          "status" in err &&
          (err as { status: number }).status === 401
        ) {
          // Sign-out: a full reload clears in-memory state.
          // eslint-disable-next-line @next/next/no-location-assign-relative-destination
          window.location.assign("/login");
        }
      }
    };

    void poll();
    timer = setInterval(poll, 3000);

    return () => {
      active = false;
      if (timer) clearInterval(timer);
    };
  }, [account]);

  const handleSignOut = async () => {
    setSigningOut(true);
    try {
      await logout();
      router.push("/login");
    } catch {
      router.push("/login");
    }
  };

  if (checking) {
    return (
      <main className="mx-auto flex min-h-screen max-w-6xl items-center justify-center px-4">
        <div className="flex items-center gap-2 text-sm text-zinc-500">
          <span className="inline-block h-2 w-2 animate-pulse rounded-full bg-zinc-400" />
          Loading control plane…
        </div>
      </main>
    );
  }

  if (account === null) {
    return <Landing setupNeeded={setupNeeded} signupOpen={signupOpen} />;
  }

  return (
    <main className="mx-auto max-w-6xl px-4 py-12">
      <header className="flex flex-wrap items-center justify-between gap-4 border-b border-zinc-200 pb-6 dark:border-zinc-800">
        <div>
          <h1 className="text-2xl font-semibold tracking-tight">Remote Orchestrator</h1>
          <p className="mt-1 text-sm text-zinc-500">Durable control plane for AI-executed work</p>
        </div>

        <div className="flex items-center gap-3">
          <Button
            type="button"
            variant="secondary"
            size="sm"
            data-testid="header-add-worker-button"
            onClick={() => setShowAddWorker(true)}
          >
            + Add Worker
          </Button>

          {account && (
            <Badge variant="secondary" className="font-mono text-xs px-3 py-1.5 gap-2">
              <span className="h-2 w-2 rounded-full bg-emerald-500" />
              {account.email}
            </Badge>
          )}

          <Button
            type="button"
            variant="ghost"
            size="sm"
            onClick={handleSignOut}
            disabled={signingOut}
          >
            {signingOut ? "Signing out…" : "Sign out"}
          </Button>
        </div>
      </header>

      <section className="mt-8 max-w-md">
        <p className="text-xs font-medium uppercase tracking-wider text-zinc-400">System status</p>
        <SystemStatusPanel />
      </section>

      {workers !== null && workers.length === 0 ? (
        <section className="mt-10">
          <div className="rounded-xl border border-zinc-200 bg-white p-6 shadow-sm dark:border-zinc-800 dark:bg-zinc-900">
            <h2 className="text-lg font-semibold tracking-tight">Connect your first machine</h2>
            <p className="mt-2 text-sm text-zinc-600 dark:text-zinc-400">
              Run it as your normal user on the machine. It prints a link to approve here.
            </p>
            <div className="mt-4 flex items-center gap-2">
              <pre className="flex-1 overflow-x-auto rounded-lg border border-zinc-200 bg-zinc-950 p-3 font-mono text-xs text-zinc-200 dark:border-zinc-800">
                <code>{`curl -fsSL ${origin || "https://..."}/downloads/install.sh | sh`}</code>
              </pre>
              <Button
                type="button"
                variant="outline"
                size="sm"
                onClick={async () => {
                  if (!origin) return;
                  await navigator.clipboard.writeText(
                    `curl -fsSL ${origin}/downloads/install.sh | sh`,
                  );
                  setCopied(true);
                  setTimeout(() => setCopied(false), 2000);
                }}
                className="shrink-0 gap-1.5"
              >
                {copied ? (
                  <Check className="h-4 w-4 text-emerald-500" />
                ) : (
                  <Copy className="h-4 w-4" />
                )}
                {copied ? "Copied" : "Copy"}
              </Button>
            </div>
            <div className="mt-4 flex items-center justify-between border-t border-zinc-100 pt-4 dark:border-zinc-800">
              <p className="text-xs text-zinc-400">
                The installer verifies SHA256 checksums, sets up tmux, and runs the worker service.
              </p>
              <Button
                type="button"
                variant="ghost"
                size="sm"
                data-testid="terminal-add-worker-button"
                onClick={() => setShowAddWorker(true)}
                className="text-xs text-zinc-600 hover:text-zinc-900 dark:text-zinc-400 dark:hover:text-zinc-100"
              >
                Or use a one-time code →
              </Button>
            </div>
          </div>
        </section>
      ) : (
        <SessionTerminal onAddWorker={() => setShowAddWorker(true)} />
      )}

      <AddWorkerModal isOpen={showAddWorker} onClose={() => setShowAddWorker(false)} />
    </main>
  );
}
