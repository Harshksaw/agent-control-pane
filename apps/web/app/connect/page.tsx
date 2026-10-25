"use client";

import Link from "next/link";
import { useRouter } from "next/navigation";
import { useCallback, useEffect, useState } from "react";

import { Badge, Button, Input } from "@ro/ui";

import {
  approveConnect,
  AuthError,
  type ConnectRequest,
  denyConnect,
  getConnectRequest,
  getMe,
} from "@/lib/auth";
import { withNext } from "@/lib/next-path";
import { RunControlLockup } from "../components/run-control-icon";

// The approval page for a machine that ran the install command without a
// code (D-029). The machine's terminal shows /connect?code=XXXX-XXXX; the
// person signs in, checks the code and the machine, and approves or denies.

type State =
  | { kind: "checking" }
  | { kind: "enter" }
  | { kind: "loading"; code: string }
  | { kind: "ready"; code: string; request: ConnectRequest }
  | { kind: "approved"; request: ConnectRequest }
  | { kind: "denied" }
  | { kind: "failed"; message: string };

function codeFromLocation(): string {
  return new URLSearchParams(window.location.search).get("code")?.trim() ?? "";
}

function ago(iso: string): string {
  const s = Math.max(0, Math.round((Date.now() - new Date(iso).getTime()) / 1000));
  if (s < 60) return "just now";
  const m = Math.round(s / 60);
  return m === 1 ? "1 minute ago" : `${m} minutes ago`;
}

function explain(err: unknown): string {
  if (err instanceof AuthError) {
    if (err.status === 404) {
      return "This code is unknown or has expired (codes last 15 minutes), or it was already used. Run the install command on the machine again.";
    }
    return err.message;
  }
  return "Something went wrong. Try again.";
}

export default function ConnectPage() {
  const router = useRouter();
  const [state, setState] = useState<State>({ kind: "checking" });
  const [typed, setTyped] = useState("");
  const [busy, setBusy] = useState(false);
  const [actionError, setActionError] = useState<string | null>(null);

  const load = useCallback(
    async (code: string) => {
      setState({ kind: "loading", code });
      setActionError(null);
      try {
        const request = await getConnectRequest(code);
        setState({ kind: "ready", code, request });
      } catch (err) {
        if (err instanceof AuthError && err.status === 401) {
          router.replace(withNext("/login", window.location.pathname + window.location.search));
          return;
        }
        setState({ kind: "failed", message: explain(err) });
      }
    },
    [router],
  );

  useEffect(() => {
    let active = true;
    getMe()
      .catch(() => null)
      .then((me) => {
        if (!active) return;
        if (me === null) {
          // Sign in (or up), then come straight back here.
          router.replace(withNext("/login", window.location.pathname + window.location.search));
          return;
        }
        const code = codeFromLocation();
        if (code) void load(code);
        else setState({ kind: "enter" });
      });
    return () => {
      active = false;
    };
  }, [router, load]);

  const submitTyped = (e: React.FormEvent) => {
    e.preventDefault();
    const code = typed.trim();
    if (!code) return;
    // Keep the code in the address, so a reload shows the same request.
    window.history.replaceState(null, "", `/connect?code=${encodeURIComponent(code)}`);
    void load(code);
  };

  const decide = async (approve: boolean) => {
    if (state.kind !== "ready" || busy) return;
    setBusy(true);
    setActionError(null);
    try {
      if (approve) {
        await approveConnect(state.code);
        setState({ kind: "approved", request: state.request });
      } else {
        await denyConnect(state.code);
        setState({ kind: "denied" });
      }
    } catch (err) {
      if (err instanceof AuthError && err.status === 401) {
        router.replace(withNext("/login", window.location.pathname + window.location.search));
        return;
      }
      if (err instanceof AuthError && err.status === 404) {
        setState({ kind: "failed", message: explain(err) });
      } else {
        setActionError(explain(err));
      }
    } finally {
      setBusy(false);
    }
  };

  return (
    <main className="flex min-h-screen items-center justify-center p-3 sm:p-4">
      <div className="w-full max-w-md rounded-2xl border border-zinc-200 bg-white p-5 sm:p-8 shadow-sm dark:border-zinc-800 dark:bg-zinc-900">
        <RunControlLockup size={24} className="mb-6 text-sm" />
        <h1 className="text-2xl font-semibold tracking-tight">Connect a machine</h1>

        {(state.kind === "checking" || state.kind === "loading") && (
          <p className="mt-4 text-sm text-zinc-500">
            {state.kind === "checking" ? "Checking session…" : "Looking up the code…"}
          </p>
        )}

        {state.kind === "enter" && (
          <form onSubmit={submitTyped} className="mt-6 space-y-4">
            <p className="text-sm text-zinc-500">
              Enter the code shown in the terminal of the machine you are connecting.
            </p>
            <div>
              <label
                htmlFor="code"
                className="block text-xs font-medium uppercase tracking-wider text-zinc-500"
              >
                Code
              </label>
              <Input
                id="code"
                name="code"
                autoComplete="off"
                autoCapitalize="characters"
                spellCheck={false}
                placeholder="XXXX-XXXX"
                value={typed}
                onChange={(e) => setTyped(e.target.value)}
                className="mt-1.5 font-mono tracking-widest"
              />
            </div>
            <Button type="submit" className="w-full" disabled={!typed.trim()}>
              Continue
            </Button>
          </form>
        )}

        {state.kind === "ready" && (
          <div className="mt-6 space-y-5">
            <div className="rounded-lg border border-zinc-200 bg-zinc-50 p-4 text-center dark:border-zinc-800 dark:bg-zinc-950">
              <p className="text-xs font-medium uppercase tracking-wider text-zinc-500">Code</p>
              <p className="mt-1 font-mono text-3xl font-semibold tracking-[0.2em]">
                {state.request.user_code}
              </p>
              <p className="mt-2 text-xs text-zinc-500">
                Check this matches the code in your terminal.
              </p>
            </div>

            <dl className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-2 text-sm">
              <dt className="text-zinc-500">Machine</dt>
              <dd className="font-medium [overflow-wrap:anywhere]">
                {state.request.display_name || "(no name)"}
              </dd>
              <dt className="text-zinc-500">Platform</dt>
              <dd>
                <Badge variant="secondary">
                  {state.request.os}/{state.request.architecture}
                </Badge>
              </dd>
              <dt className="text-zinc-500">From</dt>
              <dd className="font-mono [overflow-wrap:anywhere]">{state.request.ip}</dd>
              <dt className="text-zinc-500">Asked</dt>
              <dd>{ago(state.request.created_at)}</dd>
            </dl>

            {state.request.replaces && (
              <div
                role="alert"
                className="rounded-lg border border-amber-300 bg-amber-50 p-3 text-sm text-amber-900 dark:border-amber-900/50 dark:bg-amber-950/50 dark:text-amber-200"
              >
                This gives your machine{" "}
                <strong className="[overflow-wrap:anywhere]">
                  {state.request.replaces.display_name || state.request.replaces.worker_id}
                </strong>{" "}
                a new key and disconnects whatever is using the old one. Approve only if you are
                reconnecting that machine.
              </div>
            )}

            {actionError && (
              <div
                role="alert"
                className="rounded-lg border border-red-200 bg-red-50 p-3 text-sm text-red-800 dark:border-red-900/50 dark:bg-red-950/50 dark:text-red-200"
              >
                {actionError}
              </div>
            )}

            <div className="flex gap-3">
              <Button className="flex-1" disabled={busy} onClick={() => void decide(true)}>
                {state.request.replaces ? "Replace key and connect" : "Approve"}
              </Button>
              <Button variant="secondary" disabled={busy} onClick={() => void decide(false)}>
                Deny
              </Button>
            </div>
            <p className="text-xs text-zinc-500">
              Only approve a command you ran yourself just now. Approving lets this machine run your
              agent sessions.
            </p>
          </div>
        )}

        {state.kind === "approved" && (
          <div className="mt-6 space-y-4">
            <div
              role="status"
              className="rounded-lg border border-emerald-200 bg-emerald-50 p-3 text-sm text-emerald-900 dark:border-emerald-900/50 dark:bg-emerald-950/50 dark:text-emerald-200"
            >
              Connected. Go back to your terminal: the worker on{" "}
              <strong className="[overflow-wrap:anywhere]">
                {state.request.display_name || "that machine"}
              </strong>{" "}
              is starting.
            </div>
            <Button asChild className="w-full">
              <Link href="/">Go to the dashboard</Link>
            </Button>
          </div>
        )}

        {state.kind === "denied" && (
          <div className="mt-6 space-y-4">
            <div
              role="status"
              className="rounded-lg border border-zinc-200 bg-zinc-50 p-3 text-sm dark:border-zinc-800 dark:bg-zinc-950"
            >
              Denied. The command on that machine has stopped.
            </div>
            <Button asChild variant="secondary" className="w-full">
              <Link href="/">Go to the dashboard</Link>
            </Button>
          </div>
        )}

        {state.kind === "failed" && (
          <div className="mt-6 space-y-4">
            <div
              role="alert"
              className="rounded-lg border border-red-200 bg-red-50 p-3 text-sm text-red-800 dark:border-red-900/50 dark:bg-red-950/50 dark:text-red-200"
            >
              {state.message}
            </div>
            <Button
              variant="secondary"
              className="w-full"
              onClick={() => {
                window.history.replaceState(null, "", "/connect");
                setTyped("");
                setState({ kind: "enter" });
              }}
            >
              Enter a different code
            </Button>
          </div>
        )}
      </div>
    </main>
  );
}
