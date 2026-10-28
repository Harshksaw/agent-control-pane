import type { Metadata } from "next";
import { headers } from "next/headers";
import Link from "next/link";
import type { ReactNode } from "react";

import { RunControlLockup } from "../components/run-control-icon";

// The public install guide: how to add a machine as a worker, how to run the
// control plane yourself, and how to use what comes out. It is copy, not
// state: it reads nothing from the control plane, and it works signed out.
//
// The only dynamic part is the dashboard's own address, taken from the
// request, so the join command it shows points at this deployment. nginx
// replaces Host and X-Forwarded-Proto (infra/deploy/nginx/ro.conf), so the
// command is right behind the proxy and on a plain `next dev`.

export const metadata: Metadata = {
  // The root layout's title template appends " · Run Control".
  title: "Install and use",
  description:
    "Add a machine as a worker with one command, or run the control plane yourself. Requirements, the join command, and how to use the live terminal.",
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
    // min-w-0: in a grid, a wide <pre> scrolls inside the panel instead of widening the page.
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
    <section id={id} className="mt-10 sm:mt-20 scroll-mt-8">
      <h2 className="text-xs font-medium uppercase tracking-wider text-zinc-400">{kicker}</h2>
      <h3 className="mt-2 text-xl sm:text-2xl font-semibold tracking-tight">{title}</h3>
      <div className="mt-4 sm:mt-6 space-y-4 sm:space-y-6">{children}</div>
    </section>
  );
}

const OPTIONS = [
  [
    "--code XXXX-XXXX",
    "Join with a code from Add worker. Without it, the installer prints a link and waits for you to approve the machine in the browser.",
  ],
  ["--no-join", "Install the binaries only."],
  [
    "--agent claude-code|codex|opencode",
    "Which agent to run. Default: a menu in a terminal, otherwise the first one installed (Claude Code, Codex, then OpenCode).",
  ],
  ["--name NAME", "The worker's display name on the dashboard. Default: the host name."],
  ["--no-start", "Join, but do not install or start the service."],
  ["RO_VERSION", "A version such as v0.1.0. Default: the server's LATEST."],
  ["RO_INSTALL_DIR", "Where the binaries go. Default: ~/.local/bin (or /usr/local/bin as root)."],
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
      <header className="flex flex-wrap items-center justify-between gap-3 sm:gap-4">
        <Link href="/" className="text-sm transition-opacity hover:opacity-90">
          <RunControlLockup size={24} />
        </Link>
        <Link
          href="/"
          className="rounded-lg border border-zinc-300 bg-white px-3 py-1.5 text-xs font-medium text-zinc-700 shadow-2xs transition hover:bg-zinc-50 dark:border-zinc-700 dark:bg-zinc-800 dark:text-zinc-200 dark:hover:bg-zinc-700"
        >
          Open the dashboard
        </Link>
      </header>

      <div className="mt-8 sm:mt-16 max-w-2xl">
        <p className="text-xs font-medium uppercase tracking-wider text-zinc-400">
          Install and use
        </p>
        <h1 className="mt-3 text-3xl sm:text-4xl font-semibold tracking-tight">
          Add a machine, then watch the agent work.
        </h1>
        <p className="mt-4 sm:mt-6 text-base sm:text-lg leading-relaxed text-zinc-600 dark:text-zinc-400">
          There are two jobs here: <strong className="font-semibold">the control plane</strong>,
          which holds your state and serves this dashboard, and{" "}
          <strong className="font-semibold">a worker</strong>, which runs the agent on a machine you
          own. Most people run the control plane once and add workers as they go. Start with the
          machine.
        </p>
      </div>

      <Section id="requirements" kicker="Before you start" title="What you need">
        <Panel>
          <ul className="space-y-3 text-sm text-zinc-600 dark:text-zinc-400">
            <li className="flex gap-3">
              <span aria-hidden className="mt-2 h-1 w-1 shrink-0 rounded-full bg-zinc-400" />
              <span>
                <strong className="font-medium text-zinc-900 dark:text-zinc-100">
                  A machine you own
                </strong>{" "}
                — Linux or macOS, on amd64 or arm64. The agent runs as the user you install under,
                so pick that user with care; the installer refuses to join as root.
              </span>
            </li>
            <li className="flex gap-3">
              <span aria-hidden className="mt-2 h-1 w-1 shrink-0 rounded-full bg-zinc-400" />
              <span>
                <strong className="font-medium text-zinc-900 dark:text-zinc-100">tmux</strong> — the
                agent runs in a tmux session, so it survives a closed browser tab.
              </span>
            </li>
            {/* The dashboard's "Not installed on this machine" links here. */}
            <li id="agents" className="flex scroll-mt-8 gap-3">
              <span aria-hidden className="mt-2 h-1 w-1 shrink-0 rounded-full bg-zinc-400" />
              <span>
                <strong className="font-medium text-zinc-900 dark:text-zinc-100">
                  Claude Code, Codex or OpenCode
                </strong>{" "}
                — installed and <em>signed in</em> on that machine. The worker starts the agent; it
                does not log it in for you. Install it as the user the worker runs as. The worker
                looks for installed agents when it connects, so restart it after installing another;
                running agents keep running.
                <span className="mt-2 block space-y-1">
                  <span className="block">
                    Installed as your own user (Linux):{" "}
                    <code className="font-mono text-xs [overflow-wrap:anywhere]">
                      systemctl --user restart ro-worker
                    </code>
                  </span>
                  <span className="block">
                    Installed as root, with its own{" "}
                    <code className="font-mono text-xs">ro-agent</code> user: install the agent
                    after <code className="font-mono text-xs">su - ro-agent</code>, then, as root,{" "}
                    <code className="font-mono text-xs [overflow-wrap:anywhere]">
                      systemctl --user -M ro-agent@ restart ro-worker
                    </code>
                  </span>
                  <span className="block">
                    macOS, or Linux without systemd: stop the{" "}
                    <code className="font-mono text-xs">ro-worker</code> process and start it again
                    with the command the installer printed.
                  </span>
                </span>
              </span>
            </li>
          </ul>
        </Panel>
      </Section>

      <Section id="worker" kicker="The common path" title="Add a machine as a worker">
        <Panel>
          <ol className="space-y-8">
            <li>
              <p className="text-sm font-semibold tracking-tight">
                1. Run the installer on that machine
              </p>
              <p className="mt-2 text-sm leading-relaxed text-zinc-600 dark:text-zinc-400">
                Run this on the new machine. As root on a fresh VPS is fine (creates a dedicated{" "}
                <code className="font-mono text-xs">ro-agent</code> user):
              </p>
              <Code>{`curl -fsSL ${origin}/downloads/install.sh | sh`}</Code>
            </li>

            <li>
              <p className="text-sm font-semibold tracking-tight">
                2. Approve the machine in your browser
              </p>
              <p className="mt-2 text-sm leading-relaxed text-zinc-600 dark:text-zinc-400">
                The command prints a link like{" "}
                <code className="font-mono text-xs">{origin}/connect?code=K7QM-2XRA</code>, and
                opens it if the machine has a browser. Open it anywhere, sign in or sign up, check
                that the code matches, and click <strong className="font-medium">Approve</strong>.
                The link is valid for 15 minutes.
              </p>
            </li>

            <li>
              <p className="text-sm font-semibold tracking-tight">3. What the installer does</p>
              <ul className="mt-3 space-y-2 text-sm text-zinc-600 dark:text-zinc-400">
                <li className="flex gap-3">
                  <span aria-hidden className="mt-2 h-1 w-1 shrink-0 rounded-full bg-zinc-400" />
                  Checks the download against the release&apos;s published SHA256 before installing
                  anything.
                </li>
                <li className="flex gap-3">
                  <span aria-hidden className="mt-2 h-1 w-1 shrink-0 rounded-full bg-zinc-400" />
                  <span className="min-w-0 break-words">
                    Installs <code className="font-mono text-xs">ro</code> and{" "}
                    <code className="font-mono text-xs">ro-worker</code> into{" "}
                    <code className="font-mono text-xs">~/.local/bin</code>.
                  </span>
                </li>
                <li className="flex gap-3">
                  <span aria-hidden className="mt-2 h-1 w-1 shrink-0 rounded-full bg-zinc-400" />
                  <span className="min-w-0 break-words">
                    Writes{" "}
                    <code className="font-mono text-xs">
                      ~/.config/remote-orchestrator/worker.env
                    </code>
                    , so the join and the service read the same settings.
                  </span>
                </li>
                <li className="flex gap-3">
                  <span aria-hidden className="mt-2 h-1 w-1 shrink-0 rounded-full bg-zinc-400" />
                  Trades the approval for a long-lived credential and dials out to the control plane
                  — no inbound port is opened.
                </li>
                <li className="flex gap-3">
                  <span aria-hidden className="mt-2 h-1 w-1 shrink-0 rounded-full bg-zinc-400" />
                  <span className="min-w-0 break-words">
                    Starts it as a <em>systemd user service</em>. It comes back after a reboot when
                    the user has linger enabled; run as root, the installer turns that on for you.
                  </span>
                </li>
              </ul>
            </li>

            <li>
              <p className="text-sm font-semibold tracking-tight">4. Open its terminal</p>
              <p className="mt-2 text-sm leading-relaxed text-zinc-600 dark:text-zinc-400">
                The machine appears on the dashboard as{" "}
                <strong className="font-medium text-emerald-600 dark:text-emerald-400">
                  online
                </strong>
                . Attach to its terminal to type into the live session from the browser.
              </p>
            </li>

            <li className="border-t border-zinc-100 pt-6 dark:border-zinc-800">
              <p className="text-sm font-semibold tracking-tight">Or with a code from Add worker</p>
              <p className="mt-2 text-sm leading-relaxed text-zinc-600 dark:text-zinc-400">
                On the dashboard, click <strong className="font-medium">Add worker</strong> and run
                the command it shows. That suits scripts and headless automation:
              </p>
              <Code>{`curl -fsSL ${origin}/downloads/install.sh \\\n  | sh -s -- --code XXXX-XXXX`}</Code>
              <p className="mt-3 text-xs leading-relaxed text-zinc-400">
                The code is single-use and expires after 15 minutes.
              </p>
            </li>
          </ol>
        </Panel>

        <div>
          <h4 className="text-xs font-medium uppercase tracking-wider text-zinc-400">
            Installer options
          </h4>
          <div className="mt-4 overflow-x-auto rounded-xl border border-zinc-200 dark:border-zinc-800">
            <table className="w-full text-left text-sm">
              <tbody>
                {OPTIONS.map(([flag, meaning], i) => (
                  <tr
                    key={flag}
                    className={
                      i % 2 === 0 ? "bg-white dark:bg-zinc-900" : "bg-zinc-50 dark:bg-zinc-950"
                    }
                  >
                    <td className="whitespace-nowrap border-b border-zinc-200 px-4 py-3 align-top font-mono text-xs text-zinc-900 dark:border-zinc-800 dark:text-zinc-100">
                      {flag}
                    </td>
                    <td className="border-b border-zinc-200 px-4 py-3 align-top text-zinc-600 last:border-b-0 dark:border-zinc-800 dark:text-zinc-400">
                      {meaning}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>
      </Section>

      <Section
        id="control-plane"
        kicker="If you are hosting it"
        title="Run the control plane yourself"
      >
        <Panel>
          <p className="text-sm leading-relaxed text-zinc-600 dark:text-zinc-400">
            The control plane owns all durable state and is the only component that talks to the
            database. On a Linux host, from the repository, in three stages:
          </p>
          <Code>{`export RO_HOST=your-dashboard.example.com

sudo -E bash infra/deploy/install.sh app     # build, database, services, backups (no DNS yet)
sudo -E bash infra/deploy/install.sh tls     # once DNS points here: certificate + nginx site
sudo -E bash infra/deploy/install.sh update  # later: pull, rebuild, migrate, restart`}</Code>
          <ul className="mt-4 space-y-2 text-sm text-zinc-600 dark:text-zinc-400">
            <li className="flex gap-3">
              <span aria-hidden className="mt-2 h-1 w-1 shrink-0 rounded-full bg-zinc-400" />
              The dashboard, the API and the database all bind to loopback; only nginx listens
              publicly.
            </li>
            <li className="flex gap-3">
              <span aria-hidden className="mt-2 h-1 w-1 shrink-0 rounded-full bg-zinc-400" />A
              nightly backup runs as its own service, and a failed or tiny dump is never kept.
            </li>
            <li className="flex gap-3">
              <span aria-hidden className="mt-2 h-1 w-1 shrink-0 rounded-full bg-zinc-400" />
              <span className="min-w-0 break-words">
                The first visit goes to <code className="font-mono text-xs">/setup</code>, which
                asks for a one-time token the control plane prints to its journal at first start.
              </span>
            </li>
          </ul>
        </Panel>
      </Section>

      <Section id="use" kicker="Day to day" title="Using it">
        <div className="grid grid-cols-1 gap-6 sm:grid-cols-2">
          <Panel>
            <h4 className="text-sm font-semibold tracking-tight">The live terminal</h4>
            <p className="mt-2 text-sm leading-relaxed text-zinc-600 dark:text-zinc-400">
              What you see is exactly what the agent draws: the bytes pass through unchanged and are
              never parsed or rewritten. Close the tab and the work continues; reopen it and you
              rejoin the same session, scrollback intact.
            </p>
          </Panel>

          <Panel>
            <h4 className="text-sm font-semibold tracking-tight">Nothing is kept</h4>
            <p className="mt-2 text-sm leading-relaxed text-zinc-600 dark:text-zinc-400">
              Terminal output is never stored, and input is only counted, never recorded. The
              dashboard holds the session, not its contents.
            </p>
          </Panel>

          <Panel>
            <h4 className="text-sm font-semibold tracking-tight">On the worker machine</h4>
            <Code>{`ro worker status                       # is it enrolled and running?
journalctl --user -u ro-worker -f      # its log
systemctl --user stop ro-worker        # stop it (tmux keeps running)
tmux kill-session -t ro-main           # end the agent itself`}</Code>
          </Panel>

          <Panel>
            <h4 className="text-sm font-semibold tracking-tight">If a worker stops</h4>
            <p className="mt-2 text-sm leading-relaxed text-zinc-600 dark:text-zinc-400">
              A worker whose secret the control plane has revoked exits 3 and systemd does not
              restart it — a restart cannot help. Mint a new code and join again. Enabling linger
              keeps a healthy worker running after you log out.
            </p>
          </Panel>
        </div>
      </Section>

      <footer className="mt-24 border-t border-zinc-200 pt-6 text-xs leading-relaxed text-zinc-400 dark:border-zinc-800">
        Early software. The worker and the live terminal work today; supervision — budgets,
        approvals, a record of what happened — is in progress.{" "}
        <Link href="/" className="underline hover:text-zinc-600 dark:hover:text-zinc-300">
          Back to the dashboard
        </Link>
        .
      </footer>
    </main>
  );
}
