"use client";

import Link from "next/link";
import { useRouter } from "next/navigation";
import { useEffect, useState } from "react";

import { checkSetup, getMe, login } from "@/lib/auth";
import { nextFromLocation, withNext } from "@/lib/next-path";

export default function LoginPage() {
  const router = useRouter();
  const [checking, setChecking] = useState(true);
  const [setupNeeded, setSetupNeeded] = useState(false);
  const [signupOpen, setSignupOpen] = useState(false);
  // Where to go after signing in (?next=), e.g. back to /connect.
  const [next, setNext] = useState("/");

  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");

  const [error, setError] = useState<string | null>(null);
  const [submitting, setSubmitting] = useState(false);

  useEffect(() => {
    let active = true;
    Promise.all([
      getMe().catch(() => null),
      checkSetup().catch(() => ({ needed: false, signup: false })),
    ])
      .then(([me, setupStatus]) => {
        if (!active) return;
        const target = nextFromLocation();
        if (me !== null) {
          router.replace(target);
          return;
        }
        setNext(target);
        if (setupStatus.needed) {
          setSetupNeeded(true);
        }
        setSignupOpen(setupStatus.signup);
      })
      .finally(() => {
        if (active) setChecking(false);
      });

    return () => {
      active = false;
    };
  }, [router]);

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    setError(null);

    if (!email.trim() || !password) {
      setError("Please enter your email and password.");
      return;
    }

    setSubmitting(true);
    try {
      await login({ email: email.trim(), password });
      router.push(next);
    } catch (err: unknown) {
      const msg = err instanceof Error ? err.message : "Invalid email or password.";
      setError(msg);
    } finally {
      setSubmitting(false);
    }
  };

  if (checking) {
    return (
      <main className="flex min-h-screen items-center justify-center p-4">
        <p className="text-sm text-zinc-500">Checking session…</p>
      </main>
    );
  }

  return (
    <main className="flex min-h-screen items-center justify-center p-4">
      <div className="w-full max-w-sm rounded-2xl border border-zinc-200 bg-white p-8 shadow-sm dark:border-zinc-800 dark:bg-zinc-900">
        <div>
          <h1 className="text-2xl font-semibold tracking-tight">Sign In</h1>
          <p className="mt-1 text-sm text-zinc-500">Sign in to access your remote control plane.</p>
        </div>

        {setupNeeded && (
          <div
            role="status"
            className="mt-4 rounded-lg border border-amber-200 bg-amber-50 p-3 text-xs text-amber-900 dark:border-amber-900/50 dark:bg-amber-950/50 dark:text-amber-200"
          >
            System is uninitialized.{" "}
            <Link href={withNext("/setup", next)} className="font-semibold underline">
              Run initial setup
            </Link>{" "}
            to create the first account.
          </div>
        )}

        {error && (
          <div
            role="alert"
            className="mt-4 rounded-lg border border-red-200 bg-red-50 p-3 text-sm text-red-800 dark:border-red-900/50 dark:bg-red-950/50 dark:text-red-200"
          >
            {error}
          </div>
        )}

        <form onSubmit={handleSubmit} className="mt-6 space-y-4">
          <div>
            <label
              htmlFor="email"
              className="block text-xs font-medium uppercase tracking-wider text-zinc-500"
            >
              Email
            </label>
            <input
              id="email"
              name="email"
              type="email"
              required
              autoComplete="email"
              value={email}
              onChange={(e) => setEmail(e.target.value)}
              placeholder="user@example.com"
              className="mt-1.5 block w-full rounded-lg border border-zinc-300 px-3 py-2 text-sm focus:border-zinc-900 focus:outline-none dark:border-zinc-700 dark:bg-zinc-800 dark:text-zinc-100 dark:focus:border-zinc-400"
            />
          </div>

          <div>
            <label
              htmlFor="password"
              className="block text-xs font-medium uppercase tracking-wider text-zinc-500"
            >
              Password
            </label>
            <input
              id="password"
              name="password"
              type="password"
              required
              autoComplete="current-password"
              value={password}
              onChange={(e) => setPassword(e.target.value)}
              placeholder="••••••••••••"
              className="mt-1.5 block w-full rounded-lg border border-zinc-300 px-3 py-2 text-sm focus:border-zinc-900 focus:outline-none dark:border-zinc-700 dark:bg-zinc-800 dark:text-zinc-100 dark:focus:border-zinc-400"
            />
          </div>

          <button
            type="submit"
            disabled={submitting}
            className="w-full rounded-lg bg-zinc-900 py-2.5 text-sm font-medium text-white transition hover:bg-zinc-800 disabled:opacity-50 dark:bg-zinc-100 dark:text-zinc-900 dark:hover:bg-zinc-200"
          >
            {submitting ? "Signing in…" : "Sign In"}
          </button>
        </form>

        {signupOpen && (
          <p className="mt-6 text-center text-xs text-zinc-500">
            No account?{" "}
            <Link
              href={withNext("/signup", next)}
              className="font-medium text-zinc-900 underline dark:text-zinc-100"
            >
              Sign up
            </Link>
          </p>
        )}

        {setupNeeded && (
          <p className="mt-6 text-center text-xs text-zinc-500">
            First time?{" "}
            <Link
              href={withNext("/setup", next)}
              className="font-medium text-zinc-900 underline dark:text-zinc-100"
            >
              Set up control plane
            </Link>
          </p>
        )}
      </div>
    </main>
  );
}
