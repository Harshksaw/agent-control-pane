"use client";

import Link from "next/link";
import { useEffect, useState } from "react";

// The public landing page: what a signed-out visitor sees at "/". It is
// deliberately honest about the split between what runs today and what the
// product is being built toward (docs/product.md: the worker and the live
// terminal kill none of the four fears yet). Copy, not state: it takes only
// whether first-run setup is still open, to choose its call to action.

const STEPS = [
  {
    icon: "⬇",
    title: "Install a worker",
    body: "Run the join command on the machine you want the agent to work on. It trades a one-time code for a long-lived credential and dials out to this control plane.",
  },
  {
    icon: "🔗",
    title: "Add the machine",
    body: "The dashboard mints the one-time code and shows the exact command. The worker appears under your account, online or offline.",
  },
  {
    icon: "⌨",
    title: "Open the terminal",
    body: "Attach to the live session from any browser. Type into it in real time, or leave it and come back to the same screen.",
  },
];

const TODAY = [
  {
    icon: "🖥",
    title: "A live terminal, anywhere",
    body: "Attach to the agent's real terminal in your browser. What you see is exactly what the agent draws — bytes are never parsed or rewritten.",
  },
  {
    icon: "🔄",
    title: "Keeps running when you close the tab",
    body: "The agent runs in a tmux session on the worker. Reopen the dashboard and you rejoin the same session, with its scrollback intact.",
  },
  {
    icon: "👥",
    title: "One account, many machines",
    body: "Add each machine with a one-time join code. Every worker shows up under your account, online or offline.",
  },
  {
    icon: "📡",
    title: "Your machines dial out",
    body: "The worker connects to this control plane and keeps a session open. You open no inbound ports and expose no public SSH.",
  },
  {
    icon: "🔒",
    title: "Your terminal stays yours",
    body: "Terminal output is never stored, and input is only counted, never recorded — the same bytes in and out, nothing kept.",
  },
  {
    icon: "🏠",
    title: "Yours to run",
    body: "The control plane and its database run on your own server. Nothing sits between you and the machines you own.",
  },
];

const DIRECTION = [
  "Budgets, in tokens and wall clock",
  "Approvals before the steps that matter",
  "A record of what actually happened",
  "A stop that always works",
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

/** Architecture flow diagram — pure CSS/SVG, no deps */
function ArchDiagram() {
  return (
    <div className="relative w-full overflow-hidden rounded-2xl border border-zinc-800/90 bg-zinc-950 p-4 sm:p-6 font-mono text-xs select-none shadow-xl shadow-zinc-950/40">
      {/* Grid bg */}
      <div
        className="pointer-events-none absolute inset-0 opacity-[0.06]"
        style={{
          backgroundImage:
            "linear-gradient(to right, #3b82f6 1px, transparent 1px), linear-gradient(to bottom, #3b82f6 1px, transparent 1px)",
          backgroundSize: "24px 24px",
        }}
      />

      <div className="relative flex flex-col gap-4 sm:flex-row sm:items-center sm:justify-between sm:gap-4">
        {/* Browser */}
        <div className="flex flex-col items-center gap-2">
          <div className="rounded-xl border border-zinc-700/80 bg-zinc-900/95 px-4 py-3 text-center shadow-lg ring-1 ring-zinc-600/30">
            <div className="mb-1.5 flex gap-1">
              <span className="h-2 w-2 rounded-full bg-rose-500/80" />
              <span className="h-2 w-2 rounded-full bg-amber-500/80" />
              <span className="h-2 w-2 rounded-full bg-emerald-500/80" />
            </div>
            <div className="text-zinc-300 text-[10px] mb-1 font-semibold">app.example.com</div>
            <div className="rounded-md bg-zinc-950 border border-zinc-800 px-2 py-1 text-left text-[10px] w-28">
              <span className="text-emerald-400 font-bold">$</span>{" "}
              <span className="text-zinc-200">claude code</span>
              <Cursor />
            </div>
          </div>
          <span className="text-zinc-400 text-[10px] text-center leading-tight font-medium">
            Your browser
            <br />
            any device
          </span>
        </div>

        {/* Arrow + label */}
        <div className="flex flex-col items-center gap-1 sm:flex-1">
          <div className="text-blue-400 font-semibold text-[10px] mb-0.5">HTTPS / WSS</div>
          <div className="flex items-center gap-1 w-full justify-center">
            <div className="h-px flex-1 bg-gradient-to-r from-transparent via-blue-500/60 to-blue-500" />
            <svg width="8" height="8" viewBox="0 0 8 8" className="text-blue-400 flex-shrink-0">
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
            <svg width="8" height="8" viewBox="0 0 8 8" className="text-blue-400 flex-shrink-0">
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
          <div className="text-zinc-400 text-[10px] mt-0.5 font-medium">live terminal stream</div>
        </div>

        {/* Control plane */}
        <div className="flex flex-col items-center gap-2">
          <div className="rounded-xl border border-blue-500/40 bg-gradient-to-b from-blue-950/60 to-indigo-950/40 px-4 py-3 text-center shadow-xl shadow-blue-500/10 ring-1 ring-blue-400/30">
            <div className="text-blue-300 font-bold mb-1 text-[11px] uppercase tracking-widest">
              Control Plane
            </div>
            <div className="space-y-0.5 text-left text-[10px]">
              <div className="flex items-center gap-1.5">
                <span className="h-1.5 w-1.5 rounded-full bg-emerald-400" />
                <span className="text-zinc-200 font-medium">Auth + Sessions</span>
              </div>
              <div className="flex items-center gap-1.5">
                <span className="h-1.5 w-1.5 rounded-full bg-blue-400" />
                <span className="text-zinc-200 font-medium">WebSocket hub</span>
              </div>
              <div className="flex items-center gap-1.5">
                <span className="h-1.5 w-1.5 rounded-full bg-indigo-400" />
                <span className="text-zinc-200 font-medium">Postgres store</span>
              </div>
            </div>
          </div>
          <span className="text-zinc-400 text-[10px] text-center leading-tight font-medium">
            Your server
            <br />
            self-hosted
          </span>
        </div>

        {/* Arrow */}
        <div className="flex flex-col items-center gap-1 sm:flex-1">
          <div className="text-sky-400 font-semibold text-[10px] mb-0.5">dial-out only</div>
          <div className="flex items-center gap-1 w-full justify-center">
            <div className="h-px flex-1 bg-gradient-to-r from-transparent via-sky-500/60 to-sky-500" />
            <svg width="8" height="8" viewBox="0 0 8 8" className="text-sky-400 flex-shrink-0">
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
            <svg width="8" height="8" viewBox="0 0 8 8" className="text-sky-400 flex-shrink-0">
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
          <div className="text-zinc-400 text-[10px] mt-0.5 font-medium">no open ports</div>
        </div>

        {/* Worker */}
        <div className="flex flex-col items-center gap-2">
          <div className="rounded-xl border border-sky-600/50 bg-gradient-to-b from-sky-950/40 to-blue-950/30 px-4 py-3 text-center shadow-xl shadow-sky-500/10 ring-1 ring-sky-400/30">
            <div className="text-sky-300 font-bold mb-1 text-[11px] uppercase tracking-widest">
              ro-worker
            </div>
            <div className="space-y-0.5 text-left text-[10px]">
              <div className="flex items-center gap-1.5">
                <span className="h-1.5 w-1.5 rounded-full bg-blue-400" />
                <span className="text-zinc-200 font-medium">tmux session</span>
              </div>
              <div className="flex items-center gap-1.5">
                <span className="h-1.5 w-1.5 rounded-full bg-blue-400" />
                <span className="text-zinc-200 font-medium">Claude Code / Codex</span>
              </div>
              <div className="flex items-center gap-1.5">
                <span className="h-1.5 w-1.5 rounded-full bg-blue-400" />
                <span className="text-zinc-200 font-medium">PTY stream</span>
              </div>
            </div>
          </div>
          <span className="text-zinc-400 text-[10px] text-center leading-tight font-medium">
            Your machines
            <br />
            no SSH needed
          </span>
        </div>
      </div>

      {/* Legend */}
      <div className="mt-4 flex flex-wrap gap-4 border-t border-zinc-800/90 pt-3">
        <span className="flex items-center gap-1.5 text-[10px] text-zinc-400 font-medium">
          <span className="h-px w-6 bg-blue-500" />
          Browser ↔ Dashboard
        </span>
        <span className="flex items-center gap-1.5 text-[10px] text-zinc-400 font-medium">
          <span className="h-px w-6 bg-sky-500" />
          Worker dials out
        </span>
        <span className="flex items-center gap-1.5 text-[10px] text-zinc-400 font-medium">
          <span className="inline-block size-1.5 rounded-full bg-emerald-400" />
          Live / online
        </span>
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
      {/* ── Nav ─────────────────────────────────────────────── */}
      <header className="flex flex-wrap items-center justify-between gap-3 sm:gap-4">
        <span className="flex items-center gap-2.5 text-sm font-semibold tracking-tight">
          <span className="inline-flex h-7 w-7 items-center justify-center rounded-lg bg-gradient-to-br from-blue-600 via-indigo-600 to-blue-500 shadow-sm shadow-blue-500/25 ring-1 ring-white/20">
            <span className="text-xs font-black text-white">RO</span>
          </span>
          <span className="font-bold tracking-tight text-zinc-900 dark:text-zinc-50">
            Remote Orchestrator
          </span>
        </span>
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

      {/* ── Hero ────────────────────────────────────────────── */}
      <section className="mt-10 sm:mt-20 max-w-3xl">
        <p className="inline-flex items-center gap-2 rounded-full border border-indigo-200 bg-indigo-50 px-3 py-1 text-xs font-medium text-indigo-700 dark:border-indigo-900/60 dark:bg-indigo-950/40 dark:text-indigo-300">
          <span className="h-1.5 w-1.5 rounded-full bg-indigo-500" />
          Self-hosted control plane for coding agents
        </p>
        <h1 className="mt-4 sm:mt-5 text-3xl font-semibold tracking-tight sm:text-5xl">
          Run Claude Code and Codex on your own machines —{" "}
          <span className="text-zinc-400">and watch them work.</span>
        </h1>
        <p className="mt-4 sm:mt-6 text-base sm:text-lg leading-relaxed text-zinc-600 dark:text-zinc-400">
          Remote Orchestrator starts the agent on a machine you own and streams its live terminal to
          your browser. Open a tab from anywhere, type into the same session, and close it without
          stopping the work.
        </p>
        <div className="mt-6 sm:mt-8 flex flex-wrap items-center gap-2.5 sm:gap-3">
          <Link
            href={primary.href}
            data-testid="landing-primary-cta"
            className="rounded-lg bg-zinc-900 px-4 sm:px-5 py-2 sm:py-2.5 text-xs sm:text-sm font-medium text-white transition hover:bg-zinc-700 dark:bg-zinc-100 dark:text-zinc-900 dark:hover:bg-zinc-200"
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
            See what runs today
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

      {/* ── Architecture diagram ─────────────────────────────── */}
      <section className="mt-20">
        <p className="text-xs font-medium uppercase tracking-wider text-zinc-400">
          How it connects
        </p>
        <p className="mt-2 text-sm text-zinc-500 max-w-xl">
          Your browser talks only to this control plane. Workers dial out — you open no inbound
          ports, expose no SSH, and the terminal stream is end-to-end between your tab and your
          machine.
        </p>
        <div className="mt-6">
          <ArchDiagram />
        </div>
      </section>

      {/* ── How it works ────────────────────────────────────── */}
      <section className="mt-24">
        <h2 className="text-xs font-medium uppercase tracking-wider text-zinc-400">How it works</h2>
        <ol className="mt-6 grid gap-4 sm:grid-cols-3">
          {STEPS.map((step, i) => (
            <li
              key={step.title}
              className="group rounded-xl border border-zinc-200 bg-white p-5 transition hover:border-zinc-300 hover:shadow-md dark:border-zinc-800 dark:bg-zinc-900 dark:hover:border-zinc-700"
            >
              <div className="flex items-center gap-2">
                <span className="flex h-7 w-7 items-center justify-center rounded-full border border-zinc-200 bg-zinc-50 text-sm dark:border-zinc-700 dark:bg-zinc-800">
                  {step.icon}
                </span>
                <span className="font-mono text-xs text-zinc-400">
                  {String(i + 1).padStart(2, "0")}
                </span>
              </div>
              <h3 className="mt-3 text-sm font-semibold tracking-tight">{step.title}</h3>
              <p className="mt-2 text-sm leading-relaxed text-zinc-600 dark:text-zinc-400">
                {step.body}
              </p>
            </li>
          ))}
        </ol>
      </section>

      {/* ── What runs today ──────────────────────────────────── */}
      <section id="today" className="mt-24 scroll-mt-8">
        <h2 className="text-xs font-medium uppercase tracking-wider text-zinc-400">
          What runs today
        </h2>
        <div className="mt-6 grid gap-4 sm:grid-cols-2 lg:grid-cols-3">
          {TODAY.map((item) => (
            <div
              key={item.title}
              className="group rounded-xl border border-zinc-200 bg-white p-5 transition hover:border-zinc-300 hover:shadow-md dark:border-zinc-800 dark:bg-zinc-900 dark:hover:border-zinc-700"
            >
              <span className="text-xl">{item.icon}</span>
              <h3 className="mt-3 text-sm font-semibold tracking-tight">{item.title}</h3>
              <p className="mt-2 text-sm leading-relaxed text-zinc-600 dark:text-zinc-400">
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
        <p className="mt-4 text-2xl font-medium leading-snug tracking-tight">
          Give an agent a real task on a real machine, walk away, and not be afraid.
        </p>
        <ul className="mt-6 grid gap-3 sm:grid-cols-2">
          {DIRECTION.map((line) => (
            <li
              key={line}
              className="flex items-start gap-3 rounded-lg border border-zinc-200 bg-zinc-50 px-4 py-3 dark:border-zinc-800 dark:bg-zinc-900"
            >
              <span className="mt-0.5 h-2 w-2 shrink-0 rounded-full bg-indigo-400" aria-hidden />
              <span className="text-sm text-zinc-600 dark:text-zinc-400">{line}</span>
            </li>
          ))}
        </ul>
        <p className="mt-6 text-xs text-zinc-400">
          Those are still being built. The worker and the live terminal are what work today.
        </p>
      </section>

      {/* ── Footer ──────────────────────────────────────────── */}
      <footer className="mt-24 border-t border-zinc-200 pt-6 text-xs text-zinc-400 dark:border-zinc-800">
        <div className="flex flex-wrap items-center justify-between gap-4">
          <span>
            Early software. The worker and the live terminal work today; supervision is in progress.
          </span>
          <Link
            href={primary.href}
            className="text-zinc-600 hover:text-zinc-900 dark:text-zinc-400 dark:hover:text-zinc-100"
          >
            {signupOpen ? "Get started →" : setupNeeded ? "Set up →" : "Sign in →"}
          </Link>
        </div>
      </footer>
    </main>
  );
}
