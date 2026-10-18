"use client";

import { useRouter } from "next/navigation";
import { useEffect, useState } from "react";

import { Badge, Button } from "@ro/ui";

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

      <SessionTerminal onAddWorker={() => setShowAddWorker(true)} />

      <AddWorkerModal isOpen={showAddWorker} onClose={() => setShowAddWorker(false)} />
    </main>
  );
}
