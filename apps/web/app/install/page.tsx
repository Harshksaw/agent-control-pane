import type { Metadata } from "next";
import { headers } from "next/headers";
import Link from "next/link";
import type { ReactNode } from "react";

import { RunControlLockup } from "../components/run-control-icon";

// The public install guide: how to add a machine as a worker, how to configure
// interactive workspaces and supervised runs, and how to host the control plane.
// It is copy, not state: it reads nothing from the control plane and works signed out.
//
// The only dynamic part is the dashboard's own address, taken from the request,
// so the join command it shows points at this deployment.

export const metadata: Metadata = {
  title: "Install and use",
  description:
    "Add a machine as a worker with one command, configure supervised runs, or run the control plane yourself. Requirements, the join command, and day-to-day use.",
};

function Code({ children }: { children: string }) {
  return (
    <pre className="mt-3 overflow-x-auto rounded-lg border border-zinc-200 bg-zinc-950 p-3 font-mono text-xs leading-relaxed text-zinc-200 dark:border-zinc-800">
      <code>{children}</code>
    </pre>
  );
}

function Panel({ children }: { children: ReactNode }) {
  return (
    <div className="min-w-0 rounded-xl border border-zinc-200 bg-white p-5 dark:border-zinc-800 dark:bg-zinc-900">
      {children}
    </div>
  );
}

function Section({
  id,
  kicker,
  title,
  children,
}: {
  id: string;
  kicker: string;
  title: string;
  children: ReactNode;
}) {
  return (
    <section id={id} className="mt-10 sm:mt-18 scroll-mt-8">
      <h2 className="text-xs font-medium uppercase tracking-wider text-zinc-400">{kicker}</h2>
      <h3 className="mt-2 text-xl sm:text-2xl font-semibold tracking-tight text-zinc-900 dark:text-zinc-100">
        {title}
      </h3>
      <div className="mt-4 sm:mt-6 space-y-4 sm:space-y-6">{children}</div>
    </section>
  );
}

const OPTIONS = [
  [
    "--code XXXX-XXXX",
    "Join with a single-use code from Add worker. Without it, the installer prints an approval link for your browser.",
  ],
  ["--no-join", "Install the binaries only without enrolling."],
  [
    "--agent claude-code|codex|opencode",
    "Which agent to run. Default: interactive menu, or the first one installed on PATH.",
  ],
  ["--name NAME", "Display name on the dashboard. Default: the host name."],
  ["--no-start", "Join, but do not configure or start the systemd service."],
  ["RO_VERSION", "Pin a specific version (e.g. v0.8.0). Default: the server's LATEST."],
  [
    "RO_INSTALL_DIR",
    "Binary destination directory. Default: ~/.local/bin (or /usr/local/bin as root).",
  ],
];

export default async function InstallPage() {
  const h = await headers();
  const host = h.get("host") ?? "your-dashboard";
  const forwarded = h.get("x-forwarded-proto")?.split(",")[0]?.trim();
  const local =
    host.startsWith("127.0.0.1") || host.startsWith("localhost") || host.startsWith("[::1]");
  const origin = `${forwarded ?? (local ? "http" : "https")}://${host}`;

  return (
    <main className="mx-auto max-w-3xl px-4 py-8 sm:py-16">
      {/* ── Header ───────────────────────────────────────────── */}
      <header className="flex flex-wrap items-center justify-between gap-3 sm:gap-4">
        <Link href="/" className="text-sm transition-opacity hover:opacity-90">
          <RunControlLockup size={24} />
        </Link>
        <Link
          href="/"
          className="rounded-lg border border-zinc-300 bg-white px-3 py-1.5 text-xs font-medium text-zinc-700 shadow-xs transition hover:bg-zinc-50 dark:border-zinc-700 dark:bg-zinc-800 dark:text-zinc-200 dark:hover:bg-zinc-700"
        >
          Open the dashboard
        </Link>
      </header>

      {/* ── Intro ────────────────────────────────────────────── */}
      <div className="mt-8 sm:mt-16 max-w-2xl">
        <p className="text-xs font-medium uppercase tracking-wider text-zinc-400">
          Install and use
        </p>
        <h1 className="mt-3 text-3xl sm:text-4xl font-semibold tracking-tight text-zinc-900 dark:text-zinc-50">
          Add a machine, then watch the agent work.
        </h1>
        <p className="mt-4 sm:mt-6 text-base sm:text-lg leading-relaxed text-zinc-600 dark:text-zinc-400">
          Run Control has two sides:{" "}
          <strong className="font-semibold text-zinc-900 dark:text-zinc-100">
            the control plane
          </strong>
          , which manages your accounts, runs, approvals, and sessions, and{" "}
          <strong className="font-semibold text-zinc-900 dark:text-zinc-100">workers</strong>, which
          run on your compute machines. Connect once, and use interactive workspaces or dispatch
          supervised runs from any device.
        </p>
      </div>

      {/* ── Requirements ─────────────────────────────────────── */}
      <Section id="requirements" kicker="Before you start" title="What you need">
        <Panel>
          <ul className="space-y-4 text-sm text-zinc-600 dark:text-zinc-400">
            <li className="flex gap-3">
              <span aria-hidden className="mt-2 h-1 w-1 shrink-0 rounded-full bg-zinc-400" />
              <span>
                <strong className="font-medium text-zinc-900 dark:text-zinc-100">
                  A machine you own
                </strong>{" "}
                — Linux (any distribution with systemd) or macOS, on amd64 or arm64. The worker
                daemon runs under an unprivileged user, never as root.
              </span>
            </li>
            <li className="flex gap-3">
              <span aria-hidden className="mt-2 h-1 w-1 shrink-0 rounded-full bg-zinc-400" />
              <span>
                <strong className="font-medium text-zinc-900 dark:text-zinc-100">tmux</strong> —
                used for interactive sessions, ensuring agents survive browser disconnections and
                tab closures. The installer installs tmux automatically if it is missing.
              </span>
            </li>
            <li id="agents" className="flex scroll-mt-8 gap-3">
              <span aria-hidden className="mt-2 h-1 w-1 shrink-0 rounded-full bg-zinc-400" />
              <span>
                <strong className="font-medium text-zinc-900 dark:text-zinc-100">
                  Claude Code, Codex, OpenCode, or a plain shell
                </strong>{" "}
                — installed and signed in on that machine. The worker attaches to installed agents.
                When you install a new agent later, restart the worker daemon to detect it:
                <span className="mt-2 block space-y-1.5 font-mono text-xs text-zinc-800 dark:text-zinc-200">
                  <span className="block">
                    User service (Linux):{" "}
                    <code className="bg-zinc-100 dark:bg-zinc-800 px-1.5 py-0.5 rounded">
                      systemctl --user restart ro-worker
                    </code>
                  </span>
                  <span className="block">
                    Dedicated ro-agent user:{" "}
                    <code className="bg-zinc-100 dark:bg-zinc-800 px-1.5 py-0.5 rounded">
                      sudo systemctl --user -M ro-agent@ restart ro-worker
                    </code>
                  </span>
                  <span className="block">
                    macOS: restart the{" "}
                    <code className="bg-zinc-100 dark:bg-zinc-800 px-1.5 py-0.5 rounded">
                      ro-worker
                    </code>{" "}
                    process using your launch command.
                  </span>
                </span>
              </span>
            </li>
          </ul>
        </Panel>
      </Section>

      {/* ── Worker Installation ──────────────────────────────── */}
      <Section id="worker" kicker="The common path" title="Add a machine as a worker">
        <Panel>
          <ol className="space-y-6">
            <li>
              <p className="text-sm font-semibold tracking-tight text-zinc-900 dark:text-zinc-100">
                1. Run the installer on that machine
              </p>
              <p className="mt-2 text-sm leading-relaxed text-zinc-600 dark:text-zinc-400">
                Run this on the worker machine. Running as root on a fresh VPS creates a dedicated
                unprivileged <code className="font-mono text-xs">ro-agent</code> service user:
              </p>
              <Code>{`curl -fsSL ${origin}/downloads/install.sh | sh`}</Code>
            </li>

            <li>
              <p className="text-sm font-semibold tracking-tight text-zinc-900 dark:text-zinc-100">
                2. Approve the machine in your browser
              </p>
              <p className="mt-2 text-sm leading-relaxed text-zinc-600 dark:text-zinc-400">
                The installer displays an approval URL (e.g.{" "}
                <code className="font-mono text-xs">{origin}/connect?code=K7QM-2XRA</code>). Open it
                in any browser, verify the code, and click{" "}
                <strong className="font-medium text-zinc-900 dark:text-zinc-100">Approve</strong>.
                The code is single-use and expires after 15 minutes.
              </p>
            </li>

            <li>
              <p className="text-sm font-semibold tracking-tight text-zinc-900 dark:text-zinc-100">
                3. What the installer verifies and does
              </p>
              <ul className="mt-2.5 space-y-1.5 text-xs sm:text-sm text-zinc-600 dark:text-zinc-400">
                <li className="flex gap-2">
                  <span aria-hidden className="mt-1.5 h-1 w-1 shrink-0 rounded-full bg-zinc-400" />
                  <span>
                    Checks release cryptographic signatures using OpenSSL 3 before extracting
                    binaries.
                  </span>
                </li>
                <li className="flex gap-2">
                  <span aria-hidden className="mt-1.5 h-1 w-1 shrink-0 rounded-full bg-zinc-400" />
                  <span>
                    Installs <code className="font-mono text-xs">ro</code> and{" "}
                    <code className="font-mono text-xs">ro-worker</code> into{" "}
                    <code className="font-mono text-xs">~/.local/bin</code>.
                  </span>
                </li>
                <li className="flex gap-2">
                  <span aria-hidden className="mt-1.5 h-1 w-1 shrink-0 rounded-full bg-zinc-400" />
                  <span>
                    Writes configuration to{" "}
                    <code className="font-mono text-xs">
                      ~/.config/remote-orchestrator/worker.env
                    </code>
                    .
                  </span>
                </li>
                <li className="flex gap-2">
                  <span aria-hidden className="mt-1.5 h-1 w-1 shrink-0 rounded-full bg-zinc-400" />
                  <span>
                    Starts <code className="font-mono text-xs">ro-worker</code> as a systemd user
                    service with linger enabled so it restarts across boots.
                  </span>
                </li>
                <li className="flex gap-2">
                  <span aria-hidden className="mt-1.5 h-1 w-1 shrink-0 rounded-full bg-zinc-400" />
                  <span>Dials out over outbound TLS WebSockets—no firewall ports are opened.</span>
                </li>
              </ul>
            </li>

            <li className="border-t border-zinc-100 pt-5 dark:border-zinc-800">
              <p className="text-sm font-semibold tracking-tight text-zinc-900 dark:text-zinc-100">
                Automated enrollment via Add Worker
              </p>
              <p className="mt-2 text-sm leading-relaxed text-zinc-600 dark:text-zinc-400">
                For headless scripts, click{" "}
                <strong className="font-medium text-zinc-900 dark:text-zinc-100">Add worker</strong>{" "}
                on the dashboard to generate a pre-approved join command:
              </p>
              <Code>{`curl -fsSL ${origin}/downloads/install.sh \\\n  | sh -s -- --code XXXX-XXXX`}</Code>
            </li>
          </ol>
        </Panel>

        <div>
          <h4 className="text-xs font-medium uppercase tracking-wider text-zinc-400">
            Installer options
          </h4>
          <div className="mt-3 overflow-x-auto rounded-xl border border-zinc-200 dark:border-zinc-800">
            <table className="w-full text-left text-sm">
              <tbody>
                {OPTIONS.map(([flag, meaning], i) => (
                  <tr
                    key={flag}
                    className={
                      i % 2 === 0 ? "bg-white dark:bg-zinc-900" : "bg-zinc-50 dark:bg-zinc-950"
                    }
                  >
                    <td className="whitespace-nowrap border-b border-zinc-200 px-4 py-2.5 align-top font-mono text-xs text-zinc-900 dark:border-zinc-800 dark:text-zinc-100">
                      {flag}
                    </td>
                    <td className="border-b border-zinc-200 px-4 py-2.5 align-top text-xs sm:text-sm text-zinc-600 last:border-b-0 dark:border-zinc-800 dark:text-zinc-400">
                      {meaning}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>
      </Section>

      {/* ── Supervised Runs Setup ────────────────────────────── */}
      <Section
        id="supervised-runs"
        kicker="Autonomous execution"
        title="Configuring Supervised Runs"
      >
        <Panel>
          <p className="text-sm leading-relaxed text-zinc-600 dark:text-zinc-400">
            Supervised runs execute tasks in isolated Git worktrees under a separate system user,
            <code className="font-mono text-xs"> ro-run</code>. Because it executes unattended, it
            is turned on per worker with explicit security boundaries:
          </p>

          <ol className="mt-4 space-y-4 text-sm text-zinc-600 dark:text-zinc-400">
            <li>
              <strong className="font-medium text-zinc-900 dark:text-zinc-100">
                1. Set up the ro-run execution user
              </strong>
              <p className="mt-1 text-xs sm:text-sm leading-relaxed">
                If the worker was installed as your normal user, set up the dedicated run user:
              </p>
              <Code>{`sudo ro-worker setup-run-user`}</Code>
            </li>

            <li>
              <strong className="font-medium text-zinc-900 dark:text-zinc-100">
                2. Sign in the agent for supervised runs
              </strong>
              <p className="mt-1 text-xs sm:text-sm leading-relaxed">
                For Claude Code, generate an authentication token and provide it to the worker:
              </p>
              <Code>{`claude setup-token\nro-worker sign-in claude-code`}</Code>
            </li>

            <li>
              <strong className="font-medium text-zinc-900 dark:text-zinc-100">
                3. Enable supervised runs on the worker
              </strong>
              <p className="mt-1 text-xs sm:text-sm leading-relaxed">
                Turn on supervised runs and check that all prerequisites are satisfied:
              </p>
              <Code>{`ro-worker runs on\nro-worker runs status`}</Code>
            </li>

            <li>
              <strong className="font-medium text-zinc-900 dark:text-zinc-100">
                4. Start runs and review outcomes
              </strong>
              <p className="mt-1 text-xs sm:text-sm leading-relaxed">
                On the dashboard, click{" "}
                <strong className="font-medium text-zinc-900 dark:text-zinc-100">
                  Runs → New run
                </strong>
                . Specify a repository and task. When the run finishes, review what changed in the
                unified diff viewer, check the event timeline, and answer pending approvals from the
                navbar.
              </p>
            </li>
          </ol>
        </Panel>
      </Section>

      {/* ── Workspace & Terminal ─────────────────────────────── */}
      <Section id="workspace" kicker="Interactive features" title="The Interactive Workspace">
        <Panel>
          <ul className="space-y-4 text-sm text-zinc-600 dark:text-zinc-400">
            <li className="flex gap-3">
              <span aria-hidden className="mt-2 h-1 w-1 shrink-0 rounded-full bg-zinc-400" />
              <div>
                <strong className="font-medium text-zinc-900 dark:text-zinc-100">
                  Multi-agent tabs & naming
                </strong>
                <p className="mt-1 text-xs sm:text-sm leading-relaxed">
                  Open multiple agent tabs in different directories. Double-click or click Rename to
                  give each tab a custom title (e.g. &ldquo;API Refactor&rdquo;). Tab names and your
                  last selected tab are remembered across devices.
                </p>
              </div>
            </li>
            <li className="flex gap-3">
              <span aria-hidden className="mt-2 h-1 w-1 shrink-0 rounded-full bg-zinc-400" />
              <div>
                <strong className="font-medium text-zinc-900 dark:text-zinc-100">
                  File explorer & Markdown preview
                </strong>
                <p className="mt-1 text-xs sm:text-sm leading-relaxed">
                  Open the Files pane beside your terminal to browse repository files read-only.
                  Clicking Markdown files opens a live preview pane without interrupting your
                  terminal.
                </p>
              </div>
            </li>
            <li className="flex gap-3">
              <span aria-hidden className="mt-2 h-1 w-1 shrink-0 rounded-full bg-zinc-400" />
              <div>
                <strong className="font-medium text-zinc-900 dark:text-zinc-100">
                  Context slot (.ro-context/)
                </strong>
                <p className="mt-1 text-xs sm:text-sm leading-relaxed">
                  Drag and drop documents, logs, or PDFs onto the terminal or paste text directly to
                  put files into the agent&apos;s workspace at{" "}
                  <code className="font-mono text-xs">.ro-context/</code>.
                </p>
              </div>
            </li>
            <li className="flex gap-3">
              <span aria-hidden className="mt-2 h-1 w-1 shrink-0 rounded-full bg-zinc-400" />
              <div>
                <strong className="font-medium text-zinc-900 dark:text-zinc-100">
                  Native usage reader
                </strong>
                <p className="mt-1 text-xs sm:text-sm leading-relaxed">
                  Workers parse native agent logs directly to track input/output tokens and cost
                  estimates for Claude Code, Codex, and OpenCode without requiring third-party
                  monitoring plugins.
                </p>
              </div>
            </li>
          </ul>
        </Panel>
      </Section>

      {/* ── Hosting the Control Plane ────────────────────────── */}
      <Section id="control-plane" kicker="Self-hosting" title="Run the control plane yourself">
        <Panel>
          <p className="text-sm leading-relaxed text-zinc-600 dark:text-zinc-400">
            The control plane owns all durable state and is the only component that touches
            PostgreSQL. Production builds are isolated under the unprivileged{" "}
            <code className="font-mono text-xs">ro-build</code> user:
          </p>
          <Code>{`export RO_HOST=your-dashboard.example.com

# 1. Install system services, Postgres, and initial build
sudo -E bash infra/deploy/install.sh app

# 2. Configure SSL with Let's Encrypt and nginx
sudo -E bash infra/deploy/install.sh tls

# 3. Enable isolated ro-build user for hardened builds
sudo bash infra/deploy/install.sh build-user

# 4. Routine updates: pulls, rebuilds as ro-build, migrates, restarts
sudo -E bash infra/deploy/install.sh update`}</Code>
          <ul className="mt-3 space-y-1.5 text-xs sm:text-sm text-zinc-600 dark:text-zinc-400">
            <li className="flex gap-2">
              <span aria-hidden className="mt-1.5 h-1 w-1 shrink-0 rounded-full bg-zinc-400" />
              <span>
                Control plane, web, and Postgres listen only on loopback; only nginx listens
                publicly.
              </span>
            </li>
            <li className="flex gap-2">
              <span aria-hidden className="mt-1.5 h-1 w-1 shrink-0 rounded-full bg-zinc-400" />
              <span>
                Nightly Postgres backups run via systemd timer to{" "}
                <code className="font-mono text-xs">/var/backups/remote-orchestrator</code>.
              </span>
            </li>
            <li className="flex gap-2">
              <span aria-hidden className="mt-1.5 h-1 w-1 shrink-0 rounded-full bg-zinc-400" />
              <span>
                First visit opens <code className="font-mono text-xs">/setup</code>, requiring the
                one-time token from the system journal.
              </span>
            </li>
          </ul>
        </Panel>
      </Section>

      {/* ── Day-to-Day Operations ────────────────────────────── */}
      <Section id="use" kicker="Operations" title="Day-to-day commands">
        <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
          <Panel>
            <h4 className="text-sm font-semibold tracking-tight text-zinc-900 dark:text-zinc-100">
              Worker management
            </h4>
            <Code>{`ro worker status                  # check worker connection
journalctl --user -u ro-worker -f # view worker logs
ro-worker update                  # check for and apply updates
systemctl --user restart ro-worker # restart worker daemon`}</Code>
          </Panel>

          <Panel>
            <h4 className="text-sm font-semibold tracking-tight text-zinc-900 dark:text-zinc-100">
              Session management
            </h4>
            <Code>{`tmux ls                           # list running agent sessions
tmux attach -d -t ro-main         # view main agent terminal
tmux kill-session -t ro-main      # force stop an agent session`}</Code>
          </Panel>

          <Panel>
            <h4 className="text-sm font-semibold tracking-tight text-zinc-900 dark:text-zinc-100">
              Zero storage guarantee
            </h4>
            <p className="mt-2 text-xs sm:text-sm leading-relaxed text-zinc-600 dark:text-zinc-400">
              Terminal output is never recorded in PostgreSQL; keystrokes are counted, never saved.
              Diffs are streamed on demand from the worker and never stored on the server.
            </p>
          </Panel>

          <Panel>
            <h4 className="text-sm font-semibold tracking-tight text-zinc-900 dark:text-zinc-100">
              Tags and notes
            </h4>
            <p className="mt-2 text-xs sm:text-sm leading-relaxed text-zinc-600 dark:text-zinc-400">
              Tag workers (e.g. <code className="font-mono text-xs">gpu</code>,{" "}
              <code className="font-mono text-xs">production</code>) and filter the fleet with{" "}
              <code className="font-mono text-xs">?tag=gpu</code>. Add operator notes in the
              workspace side rail.
            </p>
          </Panel>
        </div>
      </Section>

      {/* ── Footer ───────────────────────────────────────────── */}
      <footer className="mt-24 border-t border-zinc-200 pt-6 text-xs leading-relaxed text-zinc-400 dark:border-zinc-800">
        Run Control is early software. Interactive workspaces and supervised runs work today; fleet
        controls, approval workflows, and hardened builds are live on main.{" "}
        <Link href="/" className="underline hover:text-zinc-600 dark:hover:text-zinc-300">
          Back to the dashboard
        </Link>
        .
      </footer>
    </main>
  );
}
