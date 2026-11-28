"use client";

import { Suspense } from "react";

import { useSignedIn } from "@/lib/hooks/use-signed-in";
import { AppShell } from "../../components/app-shell";
import { NewRunForm } from "./new-run-form";

function Loading() {
  return (
    <main className="mx-auto flex min-h-screen max-w-6xl items-center justify-center px-4">
      <div className="flex items-center gap-2 text-sm text-zinc-500">
        <span className="inline-block h-2 w-2 motion-safe:animate-pulse rounded-full bg-zinc-400" />
        Loading…
      </div>
    </main>
  );
}

function NewRunPage() {
  const account = useSignedIn(
    typeof window === "undefined" ? "/runs/new" : window.location.pathname + window.location.search,
  );
  if (account === undefined) return <Loading />;
  if (account === null) return null;
  return (
    <AppShell account={account}>
      <NewRunForm />
    </AppShell>
  );
}

/** The New run form (Run UI design §3); ?worker= chooses the worker. */
export default function Page() {
  return (
    <Suspense fallback={<Loading />}>
      <NewRunPage />
    </Suspense>
  );
}
