"use client";

import Link from "next/link";
import type { ReactNode } from "react";
import { Button } from "@ro/ui";

const BACK_LINK =
  "inline-flex items-center gap-1 text-xs font-medium text-zinc-800 dark:text-zinc-200 underline hover:text-zinc-600 dark:hover:text-zinc-400";

/** Before the account and the first answer are in. */
export function WorkspaceLoading() {
  return (
    <main className="mx-auto flex min-h-screen max-w-6xl items-center justify-center px-4">
      <div className="flex items-center gap-2 text-sm text-zinc-500">
        <span className="inline-block h-2 w-2 motion-safe:animate-pulse rounded-full bg-zinc-400" />
        Loading machine workspace…
      </div>
    </main>
  );
}

function Card({ testId, children }: { testId?: string; children: ReactNode }) {
  return (
    <div className="mx-auto max-w-lg py-16 text-center">
      <div
        data-testid={testId}
        className="rounded-xl border border-zinc-200 bg-white p-8 shadow-sm dark:border-zinc-800 dark:bg-zinc-900"
      >
        {children}
      </div>
    </div>
  );
}

/** The control plane answered 404 (§5.4). */
export function WorkerNotFound() {
  return (
    <Card>
      <h2 className="text-lg font-semibold text-zinc-900 dark:text-zinc-100">Worker Not Found</h2>
      <p className="mt-2 text-sm text-zinc-500 dark:text-zinc-400">
        This worker does not exist or is not yours.
      </p>
      <div className="mt-6">
        <Link href="/" className={BACK_LINK}>
          ← Return to fleet dashboard
        </Link>
      </div>
    </Card>
  );
}

/** Any other failure before the first load: the worker may well exist. */
export function WorkerLoadError({
  loadFailed,
  onRetry,
}: {
  loadFailed: boolean;
  onRetry: () => void;
}) {
  return (
    <Card testId="worker-load-error">
      <h2 className="text-lg font-semibold text-zinc-900 dark:text-zinc-100">
        Could not load this worker
      </h2>
      <p className="mt-2 text-sm text-zinc-500 dark:text-zinc-400">
        {loadFailed
          ? "The control plane did not answer. This page keeps retrying."
          : "Waiting for the control plane."}
      </p>
      <div className="mt-6 flex items-center justify-center gap-4">
        <Button type="button" variant="secondary" size="sm" onClick={onRetry}>
          Retry now
        </Button>
        <Link href="/" className={BACK_LINK}>
          ← Return to fleet dashboard
        </Link>
      </div>
    </Card>
  );
}
