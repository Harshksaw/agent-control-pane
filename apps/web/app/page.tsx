"use client";

import { useRouter } from "next/navigation";
import { useEffect, useState } from "react";

import { type Account, getMe, logout, resolveEntryRoute } from "@/lib/auth";

import { AddWorkerModal } from "./add-worker";
import { SessionTerminal } from "./session-terminal";
import { SystemStatusPanel } from "./system-status";

export default function HomePage() {
  const router = useRouter();
  const [account, setAccount] = useState<Account | null>(null);
  const [checking, setChecking] = useState(true);
  const [showAddWorker, setShowAddWorker] = useState(false);
  const [signingOut, setSigningOut] = useState(false);

  useEffect(() => {
    let active = true;
    getMe()
      .then(async (me) => {
        if (!active) return;
        if (me === null) {
          const target = await resolveEntryRoute();
          router.replace(target);
          return;
        }
        setAccount(me);
        setChecking(false);
      })
      .catch(async () => {
        if (!active) return;
        const target = await resolveEntryRoute();
        router.replace(target);
      });

    return () => {
      active = false;
    };
  }, [router]);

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
        <p className="text-sm text-zinc-500">Loading control plane…</p>
      </main>
    );
  }

  return (
    <main className="mx-auto max-w-6xl px-4 py-12">
      <header className="flex flex-wrap items-center justify-between gap-4 border-b border-zinc-200 pb-6 dark:border-zinc-800">
        <div>
          <h1 className="text-2xl font-semibold tracking-tight">Remote Orchestrator</h1>
          <p className="mt-1 text-sm text-zinc-500">Durable control plane for AI-executed work</p>
        </div>

        <div className="flex items-center gap-3">
          <button
            type="button"
            data-testid="header-add-worker-button"
            onClick={() => setShowAddWorker(true)}
            className="rounded-lg border border-zinc-300 bg-white px-3 py-1.5 text-xs font-medium text-zinc-700 shadow-2xs transition hover:bg-zinc-50 dark:border-zinc-700 dark:bg-zinc-800 dark:text-zinc-200 dark:hover:bg-zinc-700"
          >
            + Add Worker
          </button>

          {account && (
            <div className="flex items-center gap-2 rounded-lg bg-zinc-100 px-3 py-1.5 text-xs text-zinc-700 dark:bg-zinc-800 dark:text-zinc-300">
              <span className="h-2 w-2 rounded-full bg-emerald-500" />
              <span className="font-mono">{account.email}</span>
            </div>
          )}

          <button
            type="button"
            onClick={handleSignOut}
            disabled={signingOut}
            className="rounded-lg px-3 py-1.5 text-xs font-medium text-zinc-500 hover:text-zinc-900 dark:text-zinc-400 dark:hover:text-zinc-100"
          >
            {signingOut ? "Signing out…" : "Sign out"}
          </button>
        </div>
      </header>

      <section className="mt-8 max-w-md">
        <p className="text-xs font-medium uppercase tracking-wider text-zinc-400">System status</p>
        <SystemStatusPanel />
      </section>

      <SessionTerminal onAddWorker={() => setShowAddWorker(true)} />

      <AddWorkerModal isOpen={showAddWorker} onClose={() => setShowAddWorker(false)} />
    </main>
  );
}
