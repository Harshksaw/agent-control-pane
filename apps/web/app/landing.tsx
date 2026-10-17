import Link from "next/link";

// The public landing page: what a signed-out visitor sees at "/". It is
// deliberately honest about the split between what runs today and what the
// product is being built toward (docs/product.md: the worker and the live
// terminal kill none of the four fears yet). Copy, not state: it takes only
// whether first-run setup is still open, to choose its call to action.

const STEPS = [
  {
    title: "Install a worker",
    body: "Run the join command on the machine you want the agent to work on. It trades a one-time code for a long-lived credential and dials out to this control plane.",
  },
  {
    title: "Add the machine",
    body: "The dashboard mints the one-time code and shows the exact command. The worker appears under your account, online or offline.",
  },
  {
    title: "Open the terminal",
    body: "Attach to the live session from any browser. Type into it in real time, or leave it and come back to the same screen.",
  },
];

const TODAY = [
  {
    title: "A live terminal, anywhere",
    body: "Attach to the agent's real terminal in your browser. What you see is exactly what the agent draws — bytes are never parsed or rewritten.",
  },
  {
    title: "Keeps running when you close the tab",
    body: "The agent runs in a tmux session on the worker. Reopen the dashboard and you rejoin the same session, with its scrollback intact.",
  },
  {
    title: "One account, many machines",
    body: "Add each machine with a one-time join code. Every worker shows up under your account, online or offline.",
  },
  {
    title: "Your machines dial out",
    body: "The worker connects to this control plane and keeps a session open. You open no inbound ports and expose no public SSH.",
  },
  {
    title: "Your terminal stays yours",
    body: "Terminal output is never stored, and input is only counted, never recorded — the same bytes in and out, nothing kept.",
  },
  {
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

export function Landing({ setupNeeded }: { setupNeeded: boolean }) {
  const primary = setupNeeded
    ? { href: "/setup", label: "Create the first account" }
    : { href: "/login", label: "Open the dashboard" };

  return (
    <main className="mx-auto max-w-6xl px-4 py-16">
      <header className="flex flex-wrap items-center justify-between gap-4">
        <span className="text-sm font-semibold tracking-tight">Remote Orchestrator</span>
        <Link
          href={setupNeeded ? "/setup" : "/login"}
          className="rounded-lg border border-zinc-300 bg-white px-3 py-1.5 text-xs font-medium text-zinc-700 shadow-2xs transition hover:bg-zinc-50 dark:border-zinc-700 dark:bg-zinc-800 dark:text-zinc-200 dark:hover:bg-zinc-700"
        >
          {setupNeeded ? "Set up this control plane" : "Sign in"}
        </Link>
      </header>

      <section className="mt-20 max-w-3xl">
        <p className="text-xs font-medium uppercase tracking-wider text-zinc-400">
          Self-hosted control plane for coding agents
        </p>
        <h1 className="mt-4 text-4xl font-semibold tracking-tight sm:text-5xl">
          Run Claude Code and Codex on your own machines — and watch them work.
        </h1>
        <p className="mt-6 text-lg leading-relaxed text-zinc-600 dark:text-zinc-400">
          Remote Orchestrator starts the agent on a machine you own and streams its live terminal to
          your browser. Open a tab from anywhere, type into the same session, and close it without
          stopping the work.
        </p>
        <div className="mt-8 flex flex-wrap items-center gap-3">
          <Link
            href={primary.href}
            data-testid="landing-primary-cta"
            className="rounded-lg bg-zinc-900 px-4 py-2.5 text-sm font-medium text-white transition hover:bg-zinc-800 dark:bg-zinc-100 dark:text-zinc-900 dark:hover:bg-zinc-200"
          >
            {primary.label}
          </Link>
          <Link
            href="/install"
            data-testid="landing-install-link"
            className="rounded-lg border border-zinc-300 px-4 py-2.5 text-sm font-medium text-zinc-700 transition hover:bg-zinc-50 dark:border-zinc-700 dark:text-zinc-200 dark:hover:bg-zinc-800"
          >
            Install and use
          </Link>
          <a
            href="#today"
            className="rounded-lg px-4 py-2.5 text-sm font-medium text-zinc-500 transition hover:text-zinc-900 dark:hover:text-zinc-100"
          >
            See what runs today
          </a>
        </div>
        <p className="mt-4 text-xs text-zinc-400">
          {setupNeeded
            ? "This instance has no account yet. The first one is created with a setup token."
            : "Sign in with the account that owns these machines."}
        </p>
      </section>

      <section className="mt-24">
        <h2 className="text-xs font-medium uppercase tracking-wider text-zinc-400">How it works</h2>
        <ol className="mt-6 grid gap-6 sm:grid-cols-3">
          {STEPS.map((step, i) => (
            <li
              key={step.title}
              className="rounded-xl border border-zinc-200 bg-white p-5 dark:border-zinc-800 dark:bg-zinc-900"
            >
              <span className="font-mono text-xs text-zinc-400">
                {String(i + 1).padStart(2, "0")}
              </span>
              <h3 className="mt-3 text-sm font-semibold tracking-tight">{step.title}</h3>
              <p className="mt-2 text-sm leading-relaxed text-zinc-600 dark:text-zinc-400">
                {step.body}
              </p>
            </li>
          ))}
        </ol>
        <p className="mt-6 text-sm text-zinc-500 dark:text-zinc-400">
          The exact commands, and every installer option, are in the{" "}
          <Link href="/install" className="font-medium underline">
            install guide
          </Link>
          .
        </p>
      </section>

      <section id="today" className="mt-24 scroll-mt-8">
        <h2 className="text-xs font-medium uppercase tracking-wider text-zinc-400">
          What runs today
        </h2>
        <div className="mt-6 grid gap-6 sm:grid-cols-2 lg:grid-cols-3">
          {TODAY.map((item) => (
            <div
              key={item.title}
              className="rounded-xl border border-zinc-200 bg-white p-5 dark:border-zinc-800 dark:bg-zinc-900"
            >
              <h3 className="text-sm font-semibold tracking-tight">{item.title}</h3>
              <p className="mt-2 text-sm leading-relaxed text-zinc-600 dark:text-zinc-400">
                {item.body}
              </p>
            </div>
          ))}
        </div>
      </section>

      <section className="mt-24 max-w-3xl">
        <h2 className="text-xs font-medium uppercase tracking-wider text-zinc-400">
          Where this is going
        </h2>
        <p className="mt-4 text-2xl font-medium leading-snug tracking-tight">
          Give an agent a real task on a real machine, walk away, and not be afraid.
        </p>
        <ul className="mt-6 space-y-2 text-sm text-zinc-600 dark:text-zinc-400">
          {DIRECTION.map((line) => (
            <li key={line} className="flex gap-3">
              <span aria-hidden className="mt-2 h-1 w-1 shrink-0 rounded-full bg-zinc-400" />
              {line}
            </li>
          ))}
        </ul>
        <p className="mt-6 text-xs text-zinc-400">
          Those are still being built. The worker and the live terminal are what work today.
        </p>
      </section>

      <footer className="mt-24 border-t border-zinc-200 pt-6 text-xs text-zinc-400 dark:border-zinc-800">
        Early software. The worker and the live terminal work today; supervision is in progress.{" "}
        <Link href="/install" className="underline hover:text-zinc-600 dark:hover:text-zinc-300">
          Install and use →
        </Link>
      </footer>
    </main>
  );
}
