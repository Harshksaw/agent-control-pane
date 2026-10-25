"use client";

import Link from "next/link";
import { useRouter } from "next/navigation";
import { useEffect, useState } from "react";

import { checkSetup, setup } from "@/lib/auth";
import { nextFromLocation, withNext } from "@/lib/next-path";
import { RunControlLockup } from "../components/run-control-icon";

export default function SetupPage() {
  const router = useRouter();
  const [checking, setChecking] = useState(true);
  const [setupNeeded, setSetupNeeded] = useState<boolean | null>(null);

  const [setupToken, setSetupToken] = useState("");
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [confirmPassword, setConfirmPassword] = useState("");

  const [error, setError] = useState<string | null>(null);
  const [submitting, setSubmitting] = useState(false);

  useEffect(() => {
    let active = true;
    checkSetup()
      .then((status) => {
        if (!active) return;
        setSetupNeeded(status.needed);
        if (status.signup) {
          // Open sign-up has no first-run setup: just an email and a password.
          router.replace(withNext("/signup", nextFromLocation()));
        } else if (!status.needed) {
          router.replace(withNext("/login", nextFromLocation()));
        }
      })
      .catch(() => {
        if (!active) return;
        setSetupNeeded(true);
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

    if (!setupToken.trim()) {
      setError("Setup token is required.");
      return;
    }
    if (!email.trim() || !email.includes("@")) {
      setError("Please enter a valid email address.");
      return;
    }
    if (password.length < 12) {
      setError("Password must be at least 12 characters long.");
      return;
    }
    if (password !== confirmPassword) {
      setError("Passwords do not match.");
      return;
    }

    setSubmitting(true);
    try {
      await setup({
        setupToken: setupToken.trim(),
        email: email.trim(),
        password,
      });
      router.push(nextFromLocation());
    } catch (err: unknown) {
      const msg = err instanceof Error ? err.message : "Setup failed. Check token and try again.";
      setError(msg);
    } finally {
      setSubmitting(false);
    }
  };

  if (checking) {
    return (
      <main className="flex min-h-screen items-center justify-center p-4">
        <p className="text-sm text-zinc-500">Checking system setup status…</p>
      </main>
    );
  }

  if (setupNeeded === false) {
    return (
      <main className="flex min-h-screen items-center justify-center p-4">
        <div className="w-full max-w-sm rounded-xl border border-zinc-200 bg-white p-6 shadow-sm dark:border-zinc-800 dark:bg-zinc-900 text-center">
          <RunControlLockup size={24} className="mb-6 justify-center text-sm" />
          <h1 className="text-lg font-semibold tracking-tight">System Already Initialized</h1>
          <p className="mt-2 text-sm text-zinc-500">First-run setup has already been completed.</p>
          <Link
            href="/login"
            className="mt-6 inline-block w-full rounded-lg bg-zinc-900 py-2.5 text-center text-sm font-medium text-white transition hover:bg-zinc-800 dark:bg-zinc-100 dark:text-zinc-900 dark:hover:bg-zinc-200"
          >
            Sign in
          </Link>
        </div>
      </main>
    );
  }

  return (
    <main className="flex min-h-screen items-center justify-center p-3 sm:p-4">
      <div className="w-full max-w-md rounded-2xl border border-zinc-200 bg-white p-5 sm:p-8 shadow-sm dark:border-zinc-800 dark:bg-zinc-900">
        <RunControlLockup size={24} className="mb-6 text-sm" />
        <div>
          <h1 className="text-2xl font-semibold tracking-tight">Initial Setup</h1>
          <p className="mt-1 text-sm text-zinc-500">
            Create the primary administrator account for this control plane.
          </p>
        </div>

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
              htmlFor="setupToken"
              className="block text-xs font-medium uppercase tracking-wider text-zinc-500"
            >
              Setup Token
            </label>
            <input
              id="setupToken"
              name="setupToken"
              type="text"
              required
              value={setupToken}
              onChange={(e) => setSetupToken(e.target.value)}
              placeholder="32 hex characters, e.g. 4a1f0b2c3d4e5f6a7b8c9d0e1f2a3b4c"
              className="mt-1.5 block w-full rounded-lg border border-zinc-300 px-3 py-2 text-sm focus:border-zinc-900 focus:outline-none dark:border-zinc-700 dark:bg-zinc-800 dark:text-zinc-100 dark:focus:border-zinc-400"
            />
            <p className="mt-1 text-xs text-zinc-400">
              Printed in the control plane server logs on startup.
            </p>
          </div>

          <div>
            <label
              htmlFor="email"
              className="block text-xs font-medium uppercase tracking-wider text-zinc-500"
            >
              Administrator Email
            </label>
            <input
              id="email"
              name="email"
              type="email"
              required
              value={email}
              onChange={(e) => setEmail(e.target.value)}
              placeholder="admin@example.com"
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
              minLength={12}
              value={password}
              onChange={(e) => setPassword(e.target.value)}
              placeholder="At least 12 characters"
              className="mt-1.5 block w-full rounded-lg border border-zinc-300 px-3 py-2 text-sm focus:border-zinc-900 focus:outline-none dark:border-zinc-700 dark:bg-zinc-800 dark:text-zinc-100 dark:focus:border-zinc-400"
            />
            <p className="mt-1 text-xs text-zinc-400">Must be at least 12 characters.</p>
          </div>

          <div>
            <label
              htmlFor="confirmPassword"
              className="block text-xs font-medium uppercase tracking-wider text-zinc-500"
            >
              Confirm Password
            </label>
            <input
              id="confirmPassword"
              name="confirmPassword"
              type="password"
              required
              minLength={12}
              value={confirmPassword}
              onChange={(e) => setConfirmPassword(e.target.value)}
              placeholder="Re-enter password"
              className="mt-1.5 block w-full rounded-lg border border-zinc-300 px-3 py-2 text-sm focus:border-zinc-900 focus:outline-none dark:border-zinc-700 dark:bg-zinc-800 dark:text-zinc-100 dark:focus:border-zinc-400"
            />
          </div>

          <button
            type="submit"
            disabled={submitting}
            className="w-full rounded-lg bg-zinc-900 py-2.5 text-sm font-medium text-white transition hover:bg-zinc-800 disabled:opacity-50 dark:bg-zinc-100 dark:text-zinc-900 dark:hover:bg-zinc-200"
          >
            {submitting ? "Creating account…" : "Complete Setup & Sign In"}
          </button>
        </form>

        <p className="mt-6 text-center text-xs text-zinc-500">
          Already set up?{" "}
          <Link href="/login" className="font-medium text-zinc-900 underline dark:text-zinc-100">
            Sign in
          </Link>
        </p>
      </div>
    </main>
  );
}
