"use client";

import Link from "next/link";

import { PRODUCT_NAME, PRODUCT_TAGLINE } from "@/lib/brand";

import { RunControlLockup } from "./components/run-control-icon";

const STEPS = [
  {
    step: "01",
    title: "Install a worker",
    body: "Run the single-line install command on any Linux or macOS machine you own. It verifies release signatures, checks tmux and your agent, and configures the worker.",
  },
  {
    step: "02",
    title: "Approve the machine",
    body: "Open the one-time approval link or enter the join code in your browser to issue a long-lived machine credential. The worker dials out over HTTPS/WSS.",
  },
  {
    step: "03",
    title: "Work or supervise",
    body: "Attach to interactive multi-agent tabs from any device, or dispatch autonomous supervised runs and review outcomes, approvals, and git diffs in seconds.",
  },
];

const INTERACTIVE_FEATURES = [
  {
    title: "Live terminal with tmux persistence",
    description:
      "Connect to Claude Code, Codex, OpenCode, or a plain shell. Bytes travel unchanged from PTY to browser without parsing, and scrollback stays intact when you reopen a tab.",
  },
  {
    title: "Multi-agent tabs and file explorer",
    description:
      "Run multiple agents side-by-side in named tabs across any directory. Browse files read-only and preview Markdown documentation beside the terminal.",
  },
  {
    title: "Context slot and clipboard sharing",
    description:
      "Drop documents or paste clipboard content into the agent's .ro-context/ folder so reference specs are immediately available on the worker.",
  },
];

const SUPERVISED_FEATURES = [
  {
    title: "Isolated execution and credential boundaries",
    description:
      "Supervised runs execute in temporary git worktrees under a dedicated ro-run system user with systemd scope limits, protecting host keys and credentials.",
  },
  {
    title: "Human-in-the-loop approvals",
    description:
      "Sensitive tool calls trigger interactive approval prompts with countdown timers. Allow or deny operations per run or from the global Approvals Inbox.",
  },
  {
    title: "Five-second review and on-demand diffs",
    description:
      "Inspect outcome, stop reason, event timeline, token usage, and wall clock immediately. Live git diffs stream on demand without storing code on the server.",
  },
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
    title: "Signed self-updates and install",
    body: "Installers and self-updating workers verify cryptographic release signatures using OpenSSL before running updated binaries.",
  },
  {
    title: "Self-hosted sovereignty",
    body: "The control plane and Postgres run on your own server. No third-party SaaS sits between you and your compute machines.",
  },
];

const SPEC_SHEET = [
  { label: "Agents", value: "Claude Code, Codex, OpenCode, Shell" },
  { label: "Isolation", value: "Git worktree, ro-run user, systemd scope" },
  { label: "Network", value: "Outbound WSS only, zero inbound ports" },
  { label: "Persistence", value: "Terminal and diff bytes never stored" },
];

const WHERE_THIS_IS_GOING = [
  "Hard container isolation per execution (Moby / Docker runtime mount boundary)",
  "Token budgets with automatic cancellation on threshold breach",
  "Durable asynchronous dispatch with automatic retry and fencing",
  "Multi-worker project reconciliation loops and orchestration pipelines",
];

function TopologyDiagram() {
  return (
    <div className="rounded-xl border border-[var(--ro-border)] bg-[var(--ro-surface)] p-5 sm:p-6">
      <div className="grid gap-4 md:grid-cols-5 md:items-center text-sm">
        <div className="rounded-lg border border-[var(--ro-border)] bg-[var(--ro-inset)] p-4 space-y-1.5">
          <div className="font-semibold text-zinc-900 dark:text-zinc-50">Browser</div>
          <div className="font-mono text-xs text-emerald-700 dark:text-emerald-400">
            $ claude code
          </div>
          <div className="text-xs text-zinc-600 dark:text-zinc-300">
            xterm.js and Approvals
          </div>
        </div>

        <div className="text-center text-xs font-medium text-blue-700 dark:text-blue-400">
          HTTPS / WSS relay
        </div>

        <div className="rounded-lg border-2 border-blue-600 bg-[var(--ro-inset)] p-4 space-y-1.5 dark:border-blue-500">
          <div className="font-semibold text-blue-700 dark:text-blue-400">Control plane</div>
          <div className="text-xs text-zinc-800 dark:text-zinc-200">Session hub and routing</div>
          <div className="text-xs text-zinc-800 dark:text-zinc-200">Postgres ledger and state</div>
        </div>

        <div className="text-center text-xs font-medium text-emerald-700 dark:text-emerald-400">
          Dial-out only
        </div>

        <div className="rounded-lg border border-[var(--ro-border)] bg-[var(--ro-inset)] p-4 space-y-1.5">
          <div className="font-semibold text-zinc-900 dark:text-zinc-50">ro-worker</div>
          <div className="text-xs text-zinc-800 dark:text-zinc-200">tmux PTY sessions</div>
          <div className="text-xs text-zinc-800 dark:text-zinc-200">ro-run worktree scopes</div>
        </div>
      </div>

      <div className="mt-4 flex flex-wrap items-center justify-between gap-3 border-t border-[var(--ro-border)] pt-3 text-xs text-zinc-600 dark:text-zinc-400">
        <span>No open inbound ports and no public SSH required.</span>
        <span>Bytes relayed unchanged, never stored</span>
      </div>
    </div>
  );
}

function WorkbenchPreview() {
  return (
    <div
      aria-label="Run review preview"
      className="rounded-xl border border-[var(--ro-border-strong)] bg-[var(--ro-surface)] p-5 space-y-4"
    >
      <div className="flex items-center justify-between border-b border-[var(--ro-border)] pb-3">
        <div className="flex items-center gap-2.5">
          <span className="rounded-md border border-emerald-600/30 bg-emerald-500/15 px-2.5 py-0.5 text-xs font-semibold text-emerald-800 dark:text-emerald-300">
            Completed
          </span>
          <span className="font-mono text-sm text-zinc-900 dark:text-zinc-100">arun_01j9x</span>
        </div>
        <span className="font-mono text-xs text-zinc-600 dark:text-zinc-300">wrk_homelab_01</span>
      </div>

      <p className="text-sm sm:text-base font-medium text-zinc-900 dark:text-zinc-50">
        Add rate-limit middleware to /api/v1/runs and verify tests
      </p>

      <div className="grid grid-cols-3 gap-3 rounded-lg border border-[var(--ro-border)] bg-[var(--ro-inset)] p-3 text-xs">
        <div>
          <div className="text-zinc-600 dark:text-zinc-400">Wall clock</div>
          <div className="mt-0.5 font-mono text-sm font-semibold text-zinc-900 dark:text-zinc-50">
            2m 14s / 10m
          </div>
        </div>
        <div>
          <div className="text-zinc-600 dark:text-zinc-400">Stop reason</div>
          <div className="mt-0.5 font-mono text-sm font-semibold text-zinc-900 dark:text-zinc-50">
            end_turn
          </div>
        </div>
        <div>
          <div className="text-zinc-600 dark:text-zinc-400">Diff</div>
          <div className="mt-0.5 font-mono text-sm font-semibold text-emerald-700 dark:text-emerald-400">
            +48 / -6
          </div>
        </div>
      </div>

      <div className="rounded-lg border border-[var(--ro-border)] bg-[var(--ro-inset)] p-3 font-mono text-xs space-y-1">
        <div className="text-emerald-700 dark:text-emerald-400">
          + func RateLimit(next http.Handler) http.Handler &#123;
        </div>
        <div className="text-emerald-700 dark:text-emerald-400">
          +   return limiter.Wrap(next)
        </div>
        <div className="text-rose-700 dark:text-rose-400">
          - // TODO: enforce per-account burst
        </div>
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
    ? { href: "/signup", label: "Create account" }
    : setupNeeded
      ? { href: "/setup", label: "Create the first account" }
      : { href: "/login", label: "Open the dashboard" };

  return (
    <main className="mx-auto max-w-6xl px-4 sm:px-6 py-8 sm:py-12 space-y-24">
      {/* Header */}
      <header className="flex flex-wrap items-center justify-between gap-4 border-b border-[var(--ro-border)] pb-5">
        <RunControlLockup className="gap-2.5 text-base font-semibold tracking-tight" />
        <div className="flex items-center gap-3">
          <Link
            href="/install"
            data-testid="landing-install-link"
            className="rounded-lg border border-[var(--ro-border-strong)] bg-[var(--ro-surface)] px-3.5 py-2 text-sm font-medium text-zinc-800 transition-colors hover:bg-[var(--ro-inset)] dark:text-zinc-100"
          >
            Install and use
          </Link>
          <Link
            href={setupNeeded ? "/setup" : "/login"}
            className="rounded-lg border border-[var(--ro-border-strong)] bg-[var(--ro-surface)] px-3.5 py-2 text-sm font-medium text-zinc-800 transition-colors hover:bg-[var(--ro-inset)] dark:text-zinc-100"
          >
            {setupNeeded ? "Set up this control plane" : "Sign in"}
          </Link>
        </div>
      </header>

      {/* Hero: Workbench */}
      <section className="grid gap-10 lg:grid-cols-12 lg:items-center">
        <div className="lg:col-span-5 space-y-5">
          <h1 className="text-3xl sm:text-4xl lg:text-5xl font-semibold tracking-tight text-zinc-950 dark:text-zinc-50 leading-[1.12] [text-wrap:balance]">
            {PRODUCT_TAGLINE}
          </h1>
          <p className="text-base sm:text-lg leading-relaxed text-zinc-700 dark:text-zinc-300 max-w-prose">
            Live tmux terminals and isolated supervised runs, reviewed in five seconds.
          </p>
          <div className="flex flex-wrap items-center gap-3 pt-1">
            <Link
              href={primary.href}
              data-testid="landing-primary-cta"
              className="rounded-lg bg-blue-600 px-5 py-2.5 text-sm font-semibold text-white transition-colors hover:bg-blue-700 dark:bg-blue-500 dark:hover:bg-blue-400 dark:text-zinc-950"
            >
              {primary.label}
            </Link>
            <a
              href="#today"
              className="rounded-lg border border-[var(--ro-border-strong)] bg-[var(--ro-surface)] px-5 py-2.5 text-sm font-medium text-zinc-800 transition-colors hover:bg-[var(--ro-inset)] dark:text-zinc-100"
            >
              What runs today
            </a>
          </div>
          <p className="text-sm text-zinc-600 dark:text-zinc-400">
            {signupOpen
              ? "Free to start with an email and password."
              : setupNeeded
                ? "This instance has no account yet. The first one uses a setup token."
                : "Sign in with the account that owns these machines."}
          </p>
        </div>

        <div className="lg:col-span-7">
          <WorkbenchPreview />
        </div>
      </section>

      {/* Spec Sheet */}
      <section className="border-y border-[var(--ro-border)] py-8">
        <div className="grid gap-6 sm:grid-cols-2 lg:grid-cols-4 text-sm">
          {SPEC_SHEET.map((item) => (
            <div key={item.label} className="space-y-1">
              <div className="text-zinc-600 dark:text-zinc-400 font-medium">{item.label}</div>
              <div className="font-medium text-zinc-950 dark:text-zinc-50">{item.value}</div>
            </div>
          ))}
        </div>
      </section>

      {/* Two Modes: Interactive vs Supervised */}
      <section id="today" className="scroll-mt-8 space-y-10">
        <div className="max-w-2xl space-y-2">
          <h2 className="text-2xl sm:text-3xl font-semibold tracking-tight text-zinc-950 dark:text-zinc-50">
            Two ways to run agents, one unified plane
          </h2>
          <p className="text-base text-zinc-700 dark:text-zinc-300 leading-relaxed">
            Collaborate directly inside live terminals or dispatch isolated supervised runs with
            wall-clock ceilings and approval gates.
          </p>
        </div>

        <div className="grid gap-8 lg:grid-cols-2">
          <div className="rounded-xl border border-[var(--ro-border)] bg-[var(--ro-surface)] p-6 space-y-5">
            <h3 className="text-lg font-semibold text-emerald-700 dark:text-emerald-400">
              Interactive Workspaces
            </h3>
            <div className="space-y-4">
              {INTERACTIVE_FEATURES.map((item) => (
                <div key={item.title} className="border-t border-[var(--ro-border)] pt-4 space-y-1">
                  <h4 className="text-sm sm:text-base font-semibold text-zinc-950 dark:text-zinc-50">
                    {item.title}
                  </h4>
                  <p className="text-sm leading-relaxed text-zinc-700 dark:text-zinc-300">
                    {item.description}
                  </p>
                </div>
              ))}
            </div>
          </div>

          <div className="rounded-xl border border-[var(--ro-border)] bg-[var(--ro-surface)] p-6 space-y-5">
            <h3 className="text-lg font-semibold text-blue-700 dark:text-blue-400">
              Supervised Runs
            </h3>
            <div className="space-y-4">
              {SUPERVISED_FEATURES.map((item) => (
                <div key={item.title} className="border-t border-[var(--ro-border)] pt-4 space-y-1">
                  <h4 className="text-sm sm:text-base font-semibold text-zinc-950 dark:text-zinc-50">
                    {item.title}
                  </h4>
                  <p className="text-sm leading-relaxed text-zinc-700 dark:text-zinc-300">
                    {item.description}
                  </p>
                </div>
              ))}
            </div>
          </div>
        </div>
      </section>

      {/* Topology */}
      <section className="space-y-6">
        <div className="max-w-2xl space-y-2">
          <h2 className="text-2xl sm:text-3xl font-semibold tracking-tight text-zinc-950 dark:text-zinc-50">
            Zero-inbound worker topology
          </h2>
          <p className="text-base text-zinc-700 dark:text-zinc-300 leading-relaxed">
            Your browser talks to the control plane over HTTPS/WSS. Workers dial out, so you open
            no inbound ports and expose no SSH.
          </p>
        </div>
        <TopologyDiagram />
      </section>

      {/* Three Steps */}
      <section className="space-y-6">
        <h2 className="text-2xl sm:text-3xl font-semibold tracking-tight text-zinc-950 dark:text-zinc-50">
          Up and running in three steps
        </h2>
        <ol className="grid gap-4 sm:grid-cols-3">
          {STEPS.map((step) => (
            <li
              key={step.title}
              className="rounded-xl border border-[var(--ro-border)] bg-[var(--ro-surface)] p-5 space-y-2.5"
            >
              <h3 className="text-base font-semibold text-zinc-950 dark:text-zinc-50">
                <span className="font-mono text-sm text-blue-700 dark:text-blue-400 mr-2">
                  {step.step}
                </span>
                {step.title}
              </h3>
              <p className="text-sm leading-relaxed text-zinc-700 dark:text-zinc-300">
                {step.body}
              </p>
            </li>
          ))}
        </ol>
      </section>

      {/* Security & Boundaries */}
      <section className="space-y-6">
        <div className="max-w-2xl space-y-2">
          <h2 className="text-2xl sm:text-3xl font-semibold tracking-tight text-zinc-950 dark:text-zinc-50">
            Designed with clear failure boundaries
          </h2>
          <p className="text-base text-zinc-700 dark:text-zinc-300 leading-relaxed">
            Real machines run real code. {PRODUCT_NAME} enforces practical boundaries so you always
            know what can and cannot happen.
          </p>
        </div>

        <div className="grid gap-4 sm:grid-cols-2">
          {SECURITY_PILLARS.map((item) => (
            <div
              key={item.title}
              className="rounded-xl border border-[var(--ro-border)] bg-[var(--ro-surface)] p-5 space-y-1.5"
            >
              <h3 className="text-base font-semibold text-zinc-950 dark:text-zinc-50">
                {item.title}
              </h3>
              <p className="text-sm leading-relaxed text-zinc-700 dark:text-zinc-300">
                {item.body}
              </p>
            </div>
          ))}
        </div>
      </section>

      {/* Roadmap */}
      <section className="max-w-4xl space-y-5">
        <h2 className="text-2xl sm:text-3xl font-semibold tracking-tight text-zinc-950 dark:text-zinc-50">
          Where this is going
        </h2>
        <p className="text-base text-zinc-700 dark:text-zinc-300">
          Durable dispatch, container isolation, and hard budget limits.
        </p>
        <ul className="grid gap-3 sm:grid-cols-2">
          {WHERE_THIS_IS_GOING.map((line) => (
            <li
              key={line}
              className="rounded-lg border border-[var(--ro-border)] bg-[var(--ro-surface)] px-4 py-3 text-sm text-zinc-800 dark:text-zinc-200"
            >
              {line}
            </li>
          ))}
        </ul>
      </section>

      {/* Footer */}
      <footer className="border-t border-[var(--ro-border)] pt-6 text-sm text-zinc-600 dark:text-zinc-400">
        <div className="flex flex-wrap items-center justify-between gap-4">
          <span>
            {PRODUCT_NAME}: self-hosted control plane for interactive and autonomous coding agents.
          </span>
          <div className="flex items-center gap-5">
            <Link
              href="/install"
              className="font-medium text-zinc-800 hover:text-zinc-950 dark:text-zinc-200 dark:hover:text-zinc-50"
            >
              Install guide
            </Link>
            <Link
              href={primary.href}
              className="font-medium text-zinc-800 hover:text-zinc-950 dark:text-zinc-200 dark:hover:text-zinc-50"
            >
              {signupOpen ? "Create account" : setupNeeded ? "Set up" : "Sign in"}
            </Link>
          </div>
        </div>
      </footer>
    </main>
  );
}
