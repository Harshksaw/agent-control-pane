"use client";

import Link from "next/link";
import { useRouter } from "next/navigation";
import { useEffect, useState } from "react";

import { checkSetup, getMe, signup } from "@/lib/auth";
import { nextFromLocation, withNext } from "@/lib/next-path";
import { RunControlLockup } from "../components/run-control-icon";

// Open sign-up (D-029): an email and a password, nothing else. Where sign-up
// is closed (a private install), this page says so and points to sign-in.

const inputClass =
  "mt-1.5 block w-full rounded-lg border border-zinc-300 px-3 py-2 text-sm focus:border-zinc-900 focus:outline-none dark:border-zinc-700 dark:bg-zinc-800 dark:text-zinc-100 dark:focus:border-zinc-400";
const labelClass = "block text-xs font-medium uppercase tracking-wider text-zinc-500";

export default function SignupPage() {
  const router = useRouter();
  const [checking, setChecking] = useState(true);
  const [open, setOpen] = useState(true);
  // Where to go after signing up (?next=), e.g. back to /connect.
  const [next, setNext] = useState("/");

  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [confirm, setConfirm] = useState("");

  const [error, setError] = useState<string | null>(null);
  const [submitting, setSubmitting] = useState(false);

  useEffect(() => {
    let active = true;
    Promise.all([getMe().catch(() => null), checkSetup().catch(() => null)])
      .then(([me, status]) => {
        if (!active) return;
        const target = nextFromLocation();
        if (me !== null) {
          router.replace(target);
          return;
        }
        setNext(target);
        setOpen(status?.signup ?? false);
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
    if (!email.trim() || !email.includes("@")) {
      setError("Please enter a valid email address.");
      return;
    }
    if (password.length < 12) {
      setError("Password must be at least 12 characters long.");
      return;
    }
    if (password !== confirm) {
      setError("Passwords do not match.");
      return;
    }
    setSubmitting(true);
    try {
      await signup({ email: email.trim(), password });
      router.push(next);
    } catch (err: unknown) {
      setError(err instanceof Error ? err.message : "Sign-up failed. Try again.");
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
    <main className="flex min-h-screen items-center justify-center p-3 sm:p-4">
      <div className="w-full max-w-sm rounded-2xl border border-zinc-200 bg-white p-5 sm:p-8 shadow-sm dark:border-zinc-800 dark:bg-zinc-900">
        <RunControlLockup size={24} className="mb-6 text-sm" />
        <h1 className="text-2xl font-semibold tracking-tight">Create your account</h1>

        {!open ? (
          <>
            <p className="mt-4 text-sm text-zinc-500">
              Sign-up is closed on this server. Ask its owner for an account.
            </p>
            <Link
              href={withNext("/login", next)}
              className="mt-6 inline-block w-full rounded-lg bg-zinc-900 py-2.5 text-center text-sm font-medium text-white transition hover:bg-zinc-800 dark:bg-zinc-100 dark:text-zinc-900 dark:hover:bg-zinc-200"
            >
              Sign in
            </Link>
          </>
        ) : (
          <>
            <p className="mt-1 text-sm text-zinc-500">An email and a password is all it takes.</p>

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
                <label htmlFor="email" className={labelClass}>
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
                  placeholder="you@example.com"
                  className={inputClass}
                />
              </div>
              <div>
                <label htmlFor="password" className={labelClass}>
                  Password
                </label>
                <input
                  id="password"
                  name="password"
                  type="password"
                  required
                  autoComplete="new-password"
                  value={password}
                  onChange={(e) => setPassword(e.target.value)}
                  className={inputClass}
                />
                <p className="mt-1 text-xs text-zinc-500">At least 12 characters.</p>
              </div>
              <div>
                <label htmlFor="confirm" className={labelClass}>
                  Confirm password
                </label>
                <input
                  id="confirm"
                  name="confirm"
                  type="password"
                  required
                  autoComplete="new-password"
                  value={confirm}
                  onChange={(e) => setConfirm(e.target.value)}
                  className={inputClass}
                />
              </div>
              <button
                type="submit"
                disabled={submitting}
                className="w-full rounded-lg bg-zinc-900 py-2.5 text-sm font-medium text-white transition hover:bg-zinc-800 disabled:opacity-50 dark:bg-zinc-100 dark:text-zinc-900 dark:hover:bg-zinc-200"
              >
                {submitting ? "Creating account…" : "Create account"}
              </button>
            </form>
          </>
        )}

        <p className="mt-6 text-center text-xs text-zinc-500">
          Already have an account?{" "}
          <Link
            href={withNext("/login", next)}
            className="font-medium text-zinc-900 underline dark:text-zinc-100"
          >
            Sign in
          </Link>
        </p>
      </div>
    </main>
  );
}
