"use client";

import { Suspense, useEffect, useState } from "react";

import { type Account, checkSetup, getMe } from "@/lib/auth";

import { AppShell } from "./components/app-shell";
import { FleetDashboard } from "./fleet-dashboard";
import { Landing } from "./landing";

export default function HomePage() {
  const [account, setAccount] = useState<Account | null>(null);
  const [setupNeeded, setSetupNeeded] = useState(false);
  const [signupOpen, setSignupOpen] = useState(false);
  const [checking, setChecking] = useState(true);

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
        // The control plane is unreachable; show the landing page.
        if (active) setChecking(false);
      });

    return () => {
      active = false;
    };
  }, []);

  if (checking) {
    return (
      <main className="mx-auto flex min-h-screen max-w-6xl items-center justify-center px-4">
        <div className="flex items-center gap-2 text-sm text-zinc-500">
          <span className="inline-block h-2 w-2 motion-safe:animate-pulse rounded-full bg-zinc-400" />
          Loading control plane…
        </div>
      </main>
    );
  }

  if (account === null) {
    return <Landing setupNeeded={setupNeeded} signupOpen={signupOpen} />;
  }

  return (
    <AppShell account={account}>
      {/* The fleet reads ?tag= (useSearchParams needs a boundary to prerender). */}
      <Suspense>
        <FleetDashboard />
      </Suspense>
    </AppShell>
  );
}
