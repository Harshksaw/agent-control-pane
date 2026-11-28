"use client";

import { Suspense } from "react";

import { useSignedIn } from "@/lib/hooks/use-signed-in";
import { AppShell } from "../components/app-shell";
import { RunsList } from "./runs-list";

function Loading({ what }: { what: string }) {
  return (
    <main className="mx-auto flex min-h-screen max-w-6xl items-center justify-center px-4">
      <div className="flex items-center gap-2 text-sm text-zinc-500">
        <span className="inline-block h-2 w-2 motion-safe:animate-pulse rounded-full bg-zinc-400" />
        {what}
      </div>
    </main>
  );
}

function RunsPage() {
  const account = useSignedIn(
    typeof window === "undefined" ? "/runs" : window.location.pathname + window.location.search,
  );
  if (account === undefined) return <Loading what="Loading runs…" />;
  if (account === null) return null;
  return (
    <AppShell account={account}>
      <RunsList />
    </AppShell>
  );
}

/** The supervised runs list (Run UI design §2). */
export default function Page() {
  // useSearchParams needs a boundary to prerender this route.
  return (
    <Suspense fallback={<Loading what="Loading runs…" />}>
      <RunsPage />
    </Suspense>
  );
}
