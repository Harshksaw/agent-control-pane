"use client";

import Link from "next/link";
import { useEffect, useState } from "react";

import { PRODUCT_NAME, PRODUCT_TAGLINE } from "@/lib/brand";

import { RunControlLockup } from "./components/run-control-icon";

// The public landing page: what a signed-out visitor sees at "/".
// It presents what runs today in Run Control:
// 1. Interactive workspaces (live terminal, tmux resilience, tabs, file browser, context slot)
// 2. Supervised runs (isolated execution, approvals, git diff review, token & wall-clock tracking)
// And where the product is headed (container isolation, durable queues).

const STEPS = [
  {
    step: "01",
    title: "Install a worker",
    body: "Run the single-line install command on any Linux or macOS machine you own. It checks release signatures, verifies tmux and your agent, and configures the worker.",
  },
  {
    step: "02",
    title: "Approve the machine",
    body: "The installer gives you a one-time approval link or code. Approve it in your browser to exchange it for a long-lived machine credential. The worker dials out securely.",
  },
  {
    step: "03",
    title: "Work or supervise",
    body: "Type directly into interactive multi-agent tabs from any device, or dispatch autonomous supervised runs and review outcomes and git diffs in seconds.",
  },
];

const WHAT_RUNS_TODAY = [
  {
    category: "Interactive Workspaces",
    title: "Live terminal with tmux persistence",
    description:
      "Connect to Claude Code, Codex, OpenCode, or a plain shell in full raw terminal sessions. Bytes pass through unchanged without parsing. Reopen the tab anytime with scrollback intact.",
    icon: (
      <svg
        className="size-5 text-emerald-500"
        fill="none"
        viewBox="0 0 24 24"
        stroke="currentColor"
      >
        <path
          strokeLinecap="round"
          strokeLinejoin="round"
          strokeWidth={1.5}
          d="M8 9l3 3-3 3m5 0h3M5 20h14a2 2 0 002-2V6a2 2 0 00-2-2H5a2 2 0 00-2 2v12a2 2 0 002 2z"
        />
      </svg>
    ),
  },
  {
    category: "Interactive Workspaces",
    title: "Multi-agent tabs & file explorer",
    description:
      "Run multiple agents side-by-side in named tabs across any directory. Browse files read-only and preview Markdown documentation directly beside the terminal.",
    icon: (
      <svg
        className="size-5 text-emerald-500"
        fill="none"
        viewBox="0 0 24 24"
        stroke="currentColor"
      >
        <path
          strokeLinecap="round"
          strokeLinejoin="round"
          strokeWidth={1.5}
          d="M19 11H5m14 0a2 2 0 012 2v6a2 2 0 01-2 2H5a2 2 0 01-2-2v-6a2 2 0 012-2m14 0V9a2 2 0 00-2-2M5 11V9a2 2 0 012-2m0 0V5a2 2 0 012-2h6a2 2 0 012 2v2M7 7h10"
        />
      </svg>
    ),
  },
  {
    category: "Interactive Workspaces",
    title: "Context slot & clipboard sharing",
    description:
      "Drag and drop documents or paste clipboard content directly into the agent's .ro-context/ folder, making reference docs and specs instantly accessible to the agent.",
    icon: (
      <svg
        className="size-5 text-emerald-500"
        fill="none"
        viewBox="0 0 24 24"
        stroke="currentColor"
      >
        <path
          strokeLinecap="round"
          strokeLinejoin="round"
          strokeWidth={1.5}
          d="M9 12h6m-6 4h6m2 5H7a2 2 0 01-2-2V5a2 2 0 012-2h5.586a1 1 0 01.707.293l5.414 5.414a1 1 0 01.293.707V19a2 2 0 01-2 2z"
        />
      </svg>
    ),
  },
  {
    category: "Supervised Runs",
    title: "Isolated execution & credential boundaries",
    description:
      "Supervised runs execute in temporary git worktrees under a dedicated ro-run system user with systemd scope limits, protecting the worker's own keys and host credentials.",
    icon: (
      <svg className="size-5 text-blue-500" fill="none" viewBox="0 0 24 24" stroke="currentColor">
        <path
          strokeLinecap="round"
          strokeLinejoin="round"
          strokeWidth={1.5}
          d="M9 12l2 2 4-4m5.618-4.016A11.955 11.955 0 0112 2.944a11.955 11.955 0 01-8.618 3.04A12.02 12.02 0 003 9c0 5.591 3.824 10.29 9 11.622 5.176-1.332 9-6.03 9-11.622 0-1.042-.133-2.052-.382-3.016z"
        />
      </svg>
    ),
  },
  {
    category: "Supervised Runs",
    title: "Human-in-the-loop approvals",
    description:
      "Sensitive tool calls trigger interactive approval prompts with countdown timers. Review and allow or deny operations per run or manage them from the global Approvals Inbox.",
    icon: (
      <svg className="size-5 text-blue-500" fill="none" viewBox="0 0 24 24" stroke="currentColor">
        <path
          strokeLinecap="round"
          strokeLinejoin="round"
          strokeWidth={1.5}
          d="M15 17h5l-1.405-1.405A2.032 2.032 0 0118 14.158V11a6.002 6.002 0 00-4-5.659V5a2 2 0 10-4 0v.341C7.67 6.165 6 8.388 6 11v3.159c0 .538-.214 1.055-.595 1.436L4 17h5m6 0v1a3 3 0 11-6 0v-1m6 0H9"
        />
      </svg>
    ),
  },
  {
    category: "Supervised Runs",
    title: "Five-second review & on-demand diffs",
    description:
      "Understand finished runs instantly: outcome, stop reason, event timeline, token usage, and wall clock. Inspect live git diffs streamed on demand without storing code on the server.",
    icon: (
      <svg className="size-5 text-blue-500" fill="none" viewBox="0 0 24 24" stroke="currentColor">
        <path
          strokeLinecap="round"
          strokeLinejoin="round"
          strokeWidth={1.5}
          d="M9 5H7a2 2 0 00-2 2v12a2 2 0 002 2h10a2 2 0 002-2V7a2 2 0 00-2-2h-2M9 5a2 2 0 002 2h2a2 2 0 002-2M9 5a2 2 0 012-2h2a2 2 0 012 2m-6 9l2 2 4-4"
        />
      </svg>
    ),
  },
];

const WHERE_THIS_IS_GOING = [
  "Hard container isolation per execution (Moby / Docker runtime mount boundary)",
  "Token budgets with automatic cancellation on threshold breach",
  "Durable asynchronous dispatch with automatic retry and fencing",
  "Multi-worker project reconciliation loops and orchestration pipelines",
];

const SECURITY_PILLARS = [
  {
    title: "Outbound dials only",
    body: "Workers dial out to the control plane over secure WebSockets. You open no inbound ports and expose no public SSH.",
  },
  {
    title: "Zero output persistence",
    body: "Terminal output streams live and is never stored in the database. Input keystrokes are counted, never recorded.",
  },
  {
    title: "Signed self-updates & install",
    body: "Installers and self-updating workers verify cryptographic release signatures using OpenSSL before running updated binaries.",
  },
  {
    title: "Self-hosted sovereignty",
    body: "Control plane and Postgres run on your own server. No third-party SaaS sits between you and your compute machines.",
  },
];

/** Animated blinking cursor */
function Cursor() {
  const [on, setOn] = useState(true);
  useEffect(() => {
    const t = setInterval(() => setOn((v) => !v), 530);
    return () => clearInterval(t);
  }, []);
  return (
    <span
      className={`inline-block w-2 h-4 align-middle bg-emerald-400 ml-0.5 transition-opacity duration-100 ${on ? "opacity-100" : "opacity-0"}`}
    />
  );
}

/** Architecture flow diagram — pure CSS/SVG, no external dependencies */
function ArchDiagram() {
  return (
    <div className="relative w-full overflow-hidden rounded-2xl border border-zinc-800/90 bg-zinc-950 p-4 sm:p-6 font-mono text-xs select-none shadow-xl shadow-zinc-950/40">
      {/* Subtle grid background */}
      <div
        className="pointer-events-none absolute inset-0 opacity-[0.06]"
        style={{
          backgroundImage:
            "linear-gradient(to right, #3b82f6 1px, transparent 1px), linear-gradient(to bottom, #3b82f6 1px, transparent 1px)",
          backgroundSize: "24px 24px",
        }}
      />

      <div className="relative flex flex-col gap-6 sm:flex-row sm:items-center sm:justify-between sm:gap-4">
        {/* Browser */}
        <div className="flex flex-col items-center gap-2">
          <div className="rounded-xl border border-zinc-700/80 bg-zinc-900/95 px-4 py-3 text-center shadow-lg ring-1 ring-zinc-600/30 w-full sm:w-auto">
            <div className="mb-1.5 flex gap-1">
              <span className="h-2 w-2 rounded-full bg-rose-500/80" />
              <span className="h-2 w-2 rounded-full bg-amber-500/80" />
              <span className="h-2 w-2 rounded-full bg-emerald-500/80" />
            </div>
            <div className="text-zinc-300 text-[10px] mb-1 font-semibold">Your Browser</div>
            <div className="rounded-md bg-zinc-950 border border-zinc-800 px-2.5 py-1.5 text-left text-[10px] min-w-[130px]">
              <div className="text-emerald-400 font-bold">
                $ claude code
                <Cursor />
              </div>
              <div className="mt-1 text-[9px] text-zinc-500 flex justify-between">
                <span>Runs / Approvals</span>
                <span className="text-emerald-400">● Live</span>
              </div>
            </div>
          </div>
          <span className="text-zinc-400 text-[10px] text-center leading-tight font-medium">
            Any device
            <br />
            desktop or mobile
          </span>
        </div>

        {/* Browser <-> Control Plane */}
        <div className="flex flex-col items-center gap-1 sm:flex-1">
          <div className="text-blue-400 font-semibold text-[10px] mb-0.5">HTTPS / WSS</div>
          <div className="flex items-center gap-1 w-full justify-center">
            <div className="h-px flex-1 bg-gradient-to-r from-transparent via-blue-500/60 to-blue-500" />
            <svg width="8" height="8" viewBox="0 0 8 8" className="text-blue-400 shrink-0">
              <path
                d="M0 4 L8 4 M4 0 L8 4 L4 8"
                stroke="currentColor"
                strokeWidth="1.5"
                fill="none"
                strokeLinecap="round"
                strokeLinejoin="round"
              />
            </svg>
          </div>
          <div className="flex items-center gap-1 w-full justify-center">
            <svg width="8" height="8" viewBox="0 0 8 8" className="text-blue-400 shrink-0">
              <path
                d="M8 4 L0 4 M4 0 L0 4 L4 8"
                stroke="currentColor"
                strokeWidth="1.5"
                fill="none"
                strokeLinecap="round"
                strokeLinejoin="round"
              />
            </svg>
            <div className="h-px flex-1 bg-gradient-to-l from-transparent via-blue-500/60 to-blue-500" />
          </div>
          <div className="text-zinc-400 text-[10px] mt-0.5 font-medium">relay & dashboard</div>
        </div>

        {/* Control Plane */}
        <div className="flex flex-col items-center gap-2">
          <div className="rounded-xl border border-blue-500/40 bg-gradient-to-b from-blue-950/60 to-indigo-950/40 px-4 py-3 text-center shadow-xl shadow-blue-500/10 ring-1 ring-blue-400/30 w-full sm:w-auto">
            <div className="text-blue-300 font-bold mb-1.5 text-[11px] uppercase tracking-widest">
              Control Plane
            </div>
            <div className="space-y-1 text-left text-[10px]">
              <div className="flex items-center gap-1.5">
                <span className="h-1.5 w-1.5 rounded-full bg-emerald-400" />
                <span className="text-zinc-200 font-medium">Session Hub & Routing</span>
              </div>
              <div className="flex items-center gap-1.5">
                <span className="h-1.5 w-1.5 rounded-full bg-blue-400" />
                <span className="text-zinc-200 font-medium">Runs & Approvals Service</span>
              </div>
              <div className="flex items-center gap-1.5">
                <span className="h-1.5 w-1.5 rounded-full bg-indigo-400" />
                <span className="text-zinc-200 font-medium">Postgres Ledger & State</span>
              </div>
            </div>
          </div>
          <span className="text-zinc-400 text-[10px] text-center leading-tight font-medium">
            Your server
            <br />
            hardened & isolated
          </span>
        </div>

        {/* Control Plane <-> Worker */}
        <div className="flex flex-col items-center gap-1 sm:flex-1">
          <div className="text-sky-400 font-semibold text-[10px] mb-0.5">dial-out only</div>
          <div className="flex items-center gap-1 w-full justify-center">
            <div className="h-px flex-1 bg-gradient-to-r from-transparent via-sky-500/60 to-sky-500" />
            <svg width="8" height="8" viewBox="0 0 8 8" className="text-sky-400 shrink-0">
              <path
                d="M0 4 L8 4 M4 0 L8 4 L4 8"
                stroke="currentColor"
                strokeWidth="1.5"
                fill="none"
                strokeLinecap="round"
                strokeLinejoin="round"
              />
            </svg>
          </div>
          <div className="flex items-center gap-1 w-full justify-center">
            <svg width="8" height="8" viewBox="0 0 8 8" className="text-sky-400 shrink-0">
              <path
                d="M8 4 L0 4 M4 0 L0 4 L4 8"
                stroke="currentColor"
                strokeWidth="1.5"
                fill="none"
                strokeLinecap="round"
                strokeLinejoin="round"
              />
            </svg>
            <div className="h-px flex-1 bg-gradient-to-l from-transparent via-sky-500/60 to-sky-500" />
          </div>
          <div className="text-zinc-400 text-[10px] mt-0.5 font-medium">no open inbound ports</div>
        </div>

        {/* Worker */}
        <div className="flex flex-col items-center gap-2">
          <div className="rounded-xl border border-sky-600/50 bg-gradient-to-b from-sky-950/40 to-blue-950/30 px-4 py-3 text-center shadow-xl shadow-sky-500/10 ring-1 ring-sky-400/30 w-full sm:w-auto">
            <div className="text-sky-300 font-bold mb-1.5 text-[11px] uppercase tracking-widest">
              ro-worker
            </div>
            <div className="space-y-1 text-left text-[10px]">
              <div className="flex items-center gap-1.5">
                <span className="h-1.5 w-1.5 rounded-full bg-emerald-400" />
                <span className="text-zinc-200 font-medium">tmux sessions (interactive)</span>
              </div>
              <div className="flex items-center gap-1.5">
                <span className="h-1.5 w-1.5 rounded-full bg-sky-400" />
                <span className="text-zinc-200 font-medium">ro-run scopes (supervised)</span>
              </div>
              <div className="flex items-center gap-1.5">
                <span className="h-1.5 w-1.5 rounded-full bg-blue-400" />
                <span className="text-zinc-200 font-medium">Claude Code · Codex · OpenCode</span>
              </div>
            </div>
          </div>
          <span className="text-zinc-400 text-[10px] text-center leading-tight font-medium">
            Your compute
            <br />
            VPS, laptop, server
          </span>
        </div>
      </div>

      {/* Legend */}
      <div className="mt-5 flex flex-wrap items-center justify-between gap-3 border-t border-zinc-800/90 pt-3 text-[10px] text-zinc-400 font-medium">
        <div className="flex flex-wrap gap-4">
          <span className="flex items-center gap-1.5">
            <span className="h-px w-5 bg-blue-500" />
            Browser ↔ Dashboard
          </span>
          <span className="flex items-center gap-1.5">
            <span className="h-px w-5 bg-sky-500" />
            Worker dials out
          </span>
          <span className="flex items-center gap-1.5">
            <span className="inline-block size-1.5 rounded-full bg-emerald-400" />
            Real-time status
          </span>
        </div>
        <span className="text-zinc-500">Bytes relayed unchanged · Never stored</span>
      </div>
    </div>
  );
}

export function Landing({
  setupNeeded,
  signupOpen = false,
}: {
  setupNeeded: boolean;
  signupOpen?: boolean;
}) {
  const primary = signupOpen
    ? { href: "/signup", label: "Get started" }
    : setupNeeded
      ? { href: "/setup", label: "Create the first account" }
      : { href: "/login", label: "Open the dashboard" };

  return (
    <main className="mx-auto max-w-6xl px-4 py-8 sm:py-16">
      {/* ── Header / Navigation ──────────────────────────────── */}
      <header className="flex flex-wrap items-center justify-between gap-3 sm:gap-4">
        <RunControlLockup className="gap-2.5 text-sm font-semibold tracking-tight" />
        <div className="flex items-center gap-2 sm:gap-3">
          <Link
            href="/install"
            data-testid="landing-install-link"
            className="rounded-lg border border-zinc-300 bg-white px-2.5 sm:px-3 py-1.5 text-xs font-medium text-zinc-700 shadow-sm transition hover:bg-zinc-50 dark:border-zinc-700 dark:bg-zinc-800 dark:text-zinc-200 dark:hover:bg-zinc-700"
          >
            Install and use
          </Link>
          <Link
            href={setupNeeded ? "/setup" : "/login"}
            className="rounded-lg border border-zinc-300 bg-white px-2.5 sm:px-3 py-1.5 text-xs font-medium text-zinc-700 shadow-sm transition hover:bg-zinc-50 dark:border-zinc-700 dark:bg-zinc-800 dark:text-zinc-200 dark:hover:bg-zinc-700"
          >
            {setupNeeded ? "Set up this control plane" : "Sign in"}
          </Link>
        </div>
      </header>

      {/* ── Hero Section ─────────────────────────────────────── */}
      <section className="mt-10 sm:mt-18 max-w-3xl">
        <p className="inline-flex items-center gap-2 rounded-full border border-indigo-200 bg-indigo-50 px-3 py-1 text-xs font-medium text-indigo-700 dark:border-indigo-900/60 dark:bg-indigo-950/40 dark:text-indigo-300">
          <span className="h-1.5 w-1.5 rounded-full bg-indigo-500 animate-pulse" />
          Self-hosted control plane for coding agents
        </p>
        <h1 className="mt-4 sm:mt-5 text-3xl font-semibold tracking-tight sm:text-5xl text-zinc-900 dark:text-zinc-50">
          {PRODUCT_TAGLINE}
        </h1>
        <p className="mt-4 sm:mt-6 text-base sm:text-lg leading-relaxed text-zinc-600 dark:text-zinc-400">
          {PRODUCT_NAME} runs autonomous coding agents like Claude Code, Codex, and OpenCode across
          machines you own. Connect to live interactive terminals with tmux persistence, or dispatch
          supervised runs in isolated worktrees and review outcomes, approvals, and git diffs in
          seconds.
        </p>
        <div className="mt-6 sm:mt-8 flex flex-wrap items-center gap-2.5 sm:gap-3">
          <Link
            href={primary.href}
            data-testid="landing-primary-cta"
            className="rounded-lg bg-zinc-900 px-4 sm:px-5 py-2 sm:py-2.5 text-xs sm:text-sm font-medium text-white shadow-sm transition hover:bg-zinc-700 dark:bg-zinc-100 dark:text-zinc-900 dark:hover:bg-zinc-200"
          >
            {primary.label} →
          </Link>
          <Link
            href="/install"
            className="rounded-lg border border-zinc-300 px-4 sm:px-5 py-2 sm:py-2.5 text-xs sm:text-sm font-medium text-zinc-700 transition hover:bg-zinc-50 dark:border-zinc-700 dark:text-zinc-200 dark:hover:bg-zinc-800"
          >
            Install and use
          </Link>
          <a
            href="#today"
            className="rounded-lg px-4 sm:px-5 py-2 sm:py-2.5 text-xs sm:text-sm font-medium text-zinc-500 transition hover:text-zinc-900 dark:hover:text-zinc-100"
          >
            What runs today
          </a>
        </div>
        <p className="mt-4 text-xs text-zinc-400">
          {signupOpen
            ? "Free to start: an email and a password. Already have an account? Sign in above."
            : setupNeeded
              ? "This instance has no account yet. The first one is created with a setup token."
              : "Sign in with the account that owns these machines."}
        </p>
      </section>

      {/* ── Architecture Diagram ─────────────────────────────── */}
      <section className="mt-16 sm:mt-20">
        <p className="text-xs font-medium uppercase tracking-wider text-zinc-400">
          How it connects
        </p>
        <p className="mt-2 text-sm text-zinc-500 max-w-xl">
          Your browser communicates with the control plane over HTTPS/WSS. Workers dial out—no open
          inbound ports and no public SSH required. Terminal bytes and diffs are relayed without
          permanent storage.
        </p>
        <div className="mt-6">
          <ArchDiagram />
        </div>
      </section>

      {/* ── What Runs Today ──────────────────────────────────── */}
      <section id="today" className="mt-24 scroll-mt-8">
        <div className="flex flex-col sm:flex-row sm:items-end justify-between gap-4">
          <div>
            <h2 className="text-xs font-medium uppercase tracking-wider text-zinc-400">
              What runs today
            </h2>
            <h3 className="mt-2 text-2xl sm:text-3xl font-semibold tracking-tight text-zinc-900 dark:text-zinc-100">
              Two ways to run agents, one unified plane
            </h3>
          </div>
          <p className="text-xs sm:text-sm text-zinc-500 max-w-md">
            Jump into real-time interactive terminals when you want to collaborate directly, or set
            limits and dispatch autonomous runs when you need tasks solved in the background.
          </p>
        </div>

        <div className="mt-8 grid gap-4 sm:grid-cols-2 lg:grid-cols-3">
          {WHAT_RUNS_TODAY.map((cap) => (
            <div
              key={cap.title}
              className="group flex flex-col justify-between rounded-xl border border-zinc-200 bg-white p-5 transition hover:border-zinc-300 hover:shadow-md dark:border-zinc-800 dark:bg-zinc-900 dark:hover:border-zinc-700"
            >
              <div>
                <div className="flex items-center justify-between">
                  <div className="rounded-lg border border-zinc-200 bg-zinc-50 p-2 dark:border-zinc-700 dark:bg-zinc-800">
                    {cap.icon}
                  </div>
                  <span className="text-[10px] font-medium uppercase tracking-wider text-zinc-400">
                    {cap.category}
                  </span>
                </div>
                <h4 className="mt-4 text-sm font-semibold tracking-tight text-zinc-900 dark:text-zinc-100">
                  {cap.title}
                </h4>
                <p className="mt-2 text-xs sm:text-sm leading-relaxed text-zinc-600 dark:text-zinc-400">
                  {cap.description}
                </p>
              </div>
            </div>
          ))}
        </div>
      </section>

      {/* ── How It Works (3 Steps) ───────────────────────────── */}
      <section className="mt-24">
        <h2 className="text-xs font-medium uppercase tracking-wider text-zinc-400">Get Started</h2>
        <h3 className="mt-2 text-2xl sm:text-3xl font-semibold tracking-tight text-zinc-900 dark:text-zinc-100">
          Up and running in three steps
        </h3>
        <ol className="mt-8 grid gap-4 sm:grid-cols-3">
          {STEPS.map((step) => (
            <li
              key={step.title}
              className="rounded-xl border border-zinc-200 bg-white p-5 dark:border-zinc-800 dark:bg-zinc-900"
            >
              <div className="font-mono text-xs font-bold text-zinc-400">{step.step}</div>
              <h4 className="mt-3 text-sm font-semibold tracking-tight text-zinc-900 dark:text-zinc-100">
                {step.title}
              </h4>
              <p className="mt-2 text-xs sm:text-sm leading-relaxed text-zinc-600 dark:text-zinc-400">
                {step.body}
              </p>
            </li>
          ))}
        </ol>
      </section>

      {/* ── Security & Sovereignty ───────────────────────────── */}
      <section className="mt-24">
        <h2 className="text-xs font-medium uppercase tracking-wider text-zinc-400">
          Security & Boundaries
        </h2>
        <h3 className="mt-2 text-2xl sm:text-3xl font-semibold tracking-tight text-zinc-900 dark:text-zinc-100">
          Designed with clear failure boundaries
        </h3>
        <p className="mt-3 text-sm text-zinc-600 dark:text-zinc-400 max-w-2xl">
          We don&apos;t make magical sandbox claims. Real machines run real code. Run Control
          enforces practical boundaries so you always know what can and cannot happen.
        </p>

        <div className="mt-6 grid gap-4 sm:grid-cols-2">
          {SECURITY_PILLARS.map((item) => (
            <div
              key={item.title}
              className="rounded-lg border border-zinc-200 bg-zinc-50 p-4 dark:border-zinc-800 dark:bg-zinc-900/60"
            >
              <h4 className="text-sm font-medium text-zinc-900 dark:text-zinc-100">{item.title}</h4>
              <p className="mt-1.5 text-xs sm:text-sm text-zinc-600 dark:text-zinc-400 leading-relaxed">
                {item.body}
              </p>
            </div>
          ))}
        </div>
      </section>

      {/* ── Where this is going ──────────────────────────────── */}
      <section className="mt-24 max-w-3xl">
        <h2 className="text-xs font-medium uppercase tracking-wider text-zinc-400">
          Where this is going
        </h2>
        <p className="mt-4 text-2xl font-medium leading-snug tracking-tight text-zinc-900 dark:text-zinc-100">
          Durable dispatch, container isolation, and hard budget limits.
        </p>
        <ul className="mt-6 grid gap-3 sm:grid-cols-2">
          {WHERE_THIS_IS_GOING.map((line) => (
            <li
              key={line}
              className="flex items-start gap-3 rounded-lg border border-zinc-200 bg-zinc-50 px-4 py-3 dark:border-zinc-800 dark:bg-zinc-900"
            >
              <span
                className="mt-1.5 h-1.5 w-1.5 shrink-0 rounded-full bg-indigo-500"
                aria-hidden
              />
              <span className="text-xs sm:text-sm text-zinc-600 dark:text-zinc-400">{line}</span>
            </li>
          ))}
        </ul>
        <p className="mt-6 text-xs text-zinc-400">
          Interactive workspaces, supervised runs, live diff reviews, and approvals are live today.
        </p>
      </section>

      {/* ── Footer ───────────────────────────────────────────── */}
      <footer className="mt-24 border-t border-zinc-200 pt-6 text-xs text-zinc-400 dark:border-zinc-800">
        <div className="flex flex-wrap items-center justify-between gap-4">
          <span>
            {PRODUCT_NAME} · Self-hosted control plane for interactive and autonomous coding agents.
          </span>
          <div className="flex items-center gap-4">
            <Link
              href="/install"
              className="text-zinc-600 hover:text-zinc-900 dark:text-zinc-400 dark:hover:text-zinc-100"
            >
              Install guide
            </Link>
            <Link
              href={primary.href}
              className="text-zinc-600 hover:text-zinc-900 dark:text-zinc-400 dark:hover:text-zinc-100"
            >
              {signupOpen ? "Get started →" : setupNeeded ? "Set up →" : "Sign in →"}
            </Link>
          </div>
        </div>
      </footer>
    </main>
  );
}
