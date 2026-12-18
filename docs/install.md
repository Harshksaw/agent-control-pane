# Add a machine (install a worker)

A **worker** is a machine your coding agent runs on: a VPS, a server, a
laptop. `ro-worker` runs the agent (Claude Code, Codex or OpenCode) inside tmux and
connects out to the dashboard over a secure WebSocket. You type into the agent
from your browser. The machine needs no open port and no domain of its own.

## The short version

1. Run this on the new machine. As root on a fresh VPS is fine (see below):

   ```sh
   curl -fsSL https://cockpit.harshsaw.ca/downloads/install.sh | sh
   ```

2. It prints a link like `https://cockpit.harshsaw.ca/connect?code=K7QM-2XRA`,
   and opens it if the machine has a browser. Open it anywhere, sign in or
   sign up, check the code matches, and click **Approve**.
3. Back in the browser, the machine shows as **online**. Open its terminal.

The link works for 15 minutes.

**Or with a code:** on the dashboard, click **Add worker** and run the command
it shows (`… | sh -s -- --code XXXX-XXXX`). That suits scripts. The code works
once and expires after 15 minutes.

## Running it as root

The agent can run any command its user can, so it never runs as root. When you
run the installer as root on Linux, it:

1. creates `ro-agent`, an ordinary user without sudo (`RO_AGENT_USER=name`
   picks another name);
2. installs tmux while it still has root;
3. sets up `ro-run`, the user supervised agents will run as (below);
4. turns on linger, so the worker keeps running after you log out;
5. finishes the install as `ro-agent`: binaries in `~ro-agent/.local/bin`, the
   worker's key and the agent's sign-in all belong to that user.

The agent's CLI signs in as `ro-agent`, so a sign-in you made as root is not
reused; the installer offers to sign in. From root afterwards:

```sh
journalctl _SYSTEMD_USER_UNIT=ro-worker.service -f   # logs
systemctl --user -M ro-agent@ stop ro-worker          # stop
su - ro-agent                                          # e.g. run `claude` to sign in
```

`RO_ALLOW_ROOT=1` installs for root instead. Not advised.

**The run user.** Supervised runs, which come later, give an agent a task
and leave it working alone. That agent runs as a second user, `ro-run`, so
it cannot reach `ro-agent`'s files, keys and sign-ins, its terminals, or the
worker (D-049). As root, the installer creates:

- `ro-run`, with no password, no login shell and no sudo, and its group
  `ro-runs`, which `ro-agent` joins;
- `/var/lib/remote-orchestrator/runs`, where runs keep their copies of a
  repository (`ro-agent`'s, group `ro-runs`, mode `2770`);
- `/etc/sudoers.d/ro-run-ro-agent`, which lets `ro-agent` run commands as
  `ro-run`, and never as root.

Installed as your own user instead, set it up later with
`sudo ro-worker setup-run-user`. It names what it changes, refuses rather
than weaken anything already there (a `ro-run` in `sudo` or `docker`, for
example), and is safe to run again. If the worker was already running, it
joins `ro-runs` only when its session starts again: reboot, or restart its
user manager as the command says, which ends the agents in its tabs.
Interactive tabs and the Home tab still run as the worker's user, as before.

**What the run user keeps out, and what it does not.** A run cannot read
`ro-agent`'s home, the worker's key, your git, SSH or `gh` credentials, or
your terminals, and it cannot escape a stop. It can still use the network
(and so send its own provider token anywhere), read files any user can
read, and read other runs on the same worker. Your interactive tabs and
the Home tab are not behind it at all: an agent there can do whatever
`ro-agent` can, the worker's key included. Without the run user (on macOS,
or installed without root and never set up), the machine gets no
supervised runs of real agents. The full list is in
[What this does not protect you from](architecture/failure-model.md#what-this-does-not-protect-you-from).

Running the command again on a machine that already has a worker is fine: it
stops the worker, joins again, and starts it.

## What you need

| | |
|---|---|
| OS | Linux (any distribution with systemd) or macOS, amd64 or arm64 |
| User | Your normal user, or root. Run as root on Linux, the installer creates an ordinary user, `ro-agent` (no sudo), and runs the agent as that user, never as root |
| Network | Outbound HTTPS to `cockpit.harshsaw.ca`. No inbound ports |
| tmux | Installed for you if it is missing (asks for `sudo`) |
| An agent | Claude Code, Codex or OpenCode, signed in. The installer lets you choose one, installs it if it is missing, and walks you through signing in |

## What the command does

You see each step as it runs:

```text
==> Installing ro and ro-worker
    ok: v0.1.0 (linux/amd64) in /home/you/.local/bin
==> Checking what the worker needs
    ok: tmux 3.4
┃ Which agent should this worker run?
┃ > Claude Code  installed, signed in
┃   Codex        not installed (needs npm)
┃   OpenCode     not installed: installs now
    ok: agent: claude-code (/home/you/.local/bin/claude)
    ok: claude is signed in
==> Joining https://cockpit.harshsaw.ca
    ok: joined as a claude-code worker (key in ~/.config/remote-orchestrator/worker, mode 0600)
==> Starting the worker
    ok: connected to https://cockpit.harshsaw.ca

Remote Orchestrator worker is ready.
  Worker:     my-vps (claude-code, linux/amd64, v0.1.0)
  Dashboard:  https://cockpit.harshsaw.ca  -> sign in -> Workers -> open its terminal
```

1. **Download.** It fetches `ro` and `ro-worker` for your OS and CPU,
   checks the release's signature and then the SHA256 checksums (see
   [Checking what you install](#checking-what-you-install)), and installs
   them into `~/.local/bin`.
2. **Set up the machine.**
   - It installs `tmux` if it is missing.
   - It asks which agent to run, in a menu that shows which ones are
     installed and signed in (arrow keys and Enter; Ctrl-C cancels). The
     first installed one is preselected. Choosing one that is missing
     installs it: Claude Code with Anthropic's installer, OpenCode with
     OpenCode's, Codex with `npm` into `~/.local`. With no terminal (or
     `--yes`) there is no menu: it takes `--agent`, or the first one
     installed (Claude Code, then Codex, then OpenCode).
   - It checks the agent is signed in. If not, it offers to sign in now.
3. **Join.** Once you approve the machine in the browser (or with
   `--code`), it trades a one-time code for this worker's own key.
   - The key is stored in `~/.config/remote-orchestrator/worker/credential.json`
     (readable only by you).
   - The settings are in `~/.config/remote-orchestrator/worker.env`.
4. **Start.**
   - **Linux with systemd:** it installs and starts a systemd user service,
     `ro-worker`. The service restarts on failure, and the agent's tmux
     session survives worker restarts. The installer waits until the worker
     has registered with the dashboard (the handshake) before saying
     "connected".
   - **macOS, or Linux without a systemd user session:** it joins, prints
     the command that starts the worker, and stops. Start it in the
     background so it keeps running after you close the terminal (not inside
     tmux: the worker runs its own tmux session for the agent):

     ```sh
     nohup sh -c 'set -a; . ~/.config/remote-orchestrator/worker.env; set +a; exec ~/.local/bin/ro-worker' >~/ro-worker.log 2>&1 &
     ```

## Checking what you install

Before it installs anything, the installer checks the release (D-084):

- **The signature.** The release's `SHA256SUMS` is signed with the
  release key. The installer checks that signature with OpenSSL 3 against
  the keys written in it, the same keys a worker checks before it updates
  itself. A bad or missing signature stops the install.
- **The checksums.** The downloaded tarball must match `SHA256SUMS`.

Without OpenSSL 3 (macOS ships LibreSSL), the signature can't be checked.
Run as your own user, the installer then warns and relies on the
checksum. Run as root, it stops, since a bad binary costs most there.
`RO_SKIP_SIGNATURE=1` skips the check; releases before v0.4.0 have no
signature and need it.

**What this does and does not protect.** `curl … | sh` downloads the
installer from the same server as the release. Someone who could change
the release on that server could change the installer too, and a changed
installer can skip any check. So the check guards against a copy served
from elsewhere, and makes a verified install possible. For the default
command, you are trusting the server and its HTTPS certificate.

**A verified install** checks the installer itself before running it. From
v0.8.0, each release lists its own `install.sh` in its signed
`SHA256SUMS`. You need the release key from somewhere other than the
download server, for example this page or your operator. Today's key is
`RTcvpj1c1pKuFi6EanZ4y1cbpRrYYjmCkUBvy7WM6ws=`. Needs OpenSSL 3.

```sh
key=RTcvpj1c1pKuFi6EanZ4y1cbpRrYYjmCkUBvy7WM6ws=
base=https://cockpit.harshsaw.ca/downloads
v=$(curl -fsSL $base/LATEST)
mkdir ro-verify && cd ro-verify
curl -fsSL -O $base/$v/install.sh -O $base/$v/SHA256SUMS -O $base/$v/SHA256SUMS.sig
printf -- '-----BEGIN PUBLIC KEY-----\nMCowBQYDK2VwAyEA%s\n-----END PUBLIC KEY-----\n' "$key" >key.pem
{ printf 'ro-release-v1\n%s\n' "$v"; cat SHA256SUMS; } >signed
openssl base64 -d -A -in SHA256SUMS.sig -out sig.bin
openssl pkeyutl -verify -pubin -inkey key.pem -rawin -in signed -sigfile sig.bin   # Signature Verified Successfully
grep ' install.sh$' SHA256SUMS | sha256sum -c -                                    # install.sh: OK
RO_VERSION=$v sh install.sh
```

Stop if either check fails. On macOS, use `shasum -a 256 -c -` and a
Homebrew `openssl@3`.

## Signing in: two separate logins

| What | Where | When |
|---|---|---|
| **You** sign in to the dashboard | Your browser, at https://cockpit.harshsaw.ca | Each time your session ends |
| **The agent** signs in to its provider (Anthropic, OpenAI, or OpenCode's providers) | Once, on the worker machine | When the installer asks, or later |

The worker itself never needs a browser. It proves who it is with the key
it got from the code.

**Signing the agent in.** When the installer offers, answer yes:
- **Claude Code** starts in your terminal. Choose a login method (a Claude
  subscription or an API key), open the link it prints in any browser, paste
  the code back if it asks, then type `/exit`.
- **Codex** runs `codex login` the same way.
- **OpenCode** runs `opencode auth login`: pick a provider and follow its
  prompts. OpenCode also runs without one, on its free models.

If you skip it, run `claude` (or `codex login`, or `opencode auth login`) on
the machine later. Or open
the worker's terminal in the dashboard: it shows the agent's login prompt
there, and you can finish signing in from the browser.

## Options

Pass options after `sh -s --`:

| Option | Meaning |
|---|---|
| `--code XXXX-XXXX` | The code from Add worker. Without it, the installer prints a link to approve the machine in the browser |
| `--no-join` | Install the binaries only |
| `--agent claude-code`, `codex` or `opencode` | Which agent to run, without the menu. If it is missing, the installer offers to install it |
| `--name NAME` | The name shown on the dashboard (default: the host name) |
| `--no-start` | Join, but do not install or start the service |
| `--yes` | Answer yes to the install questions (tmux, the agent's CLI; Claude Code when none is installed or named), for unattended installs. It does not run the agent's sign-in: sign in later on the machine or from the dashboard terminal |

## Everyday commands

On Linux with systemd:

```sh
journalctl --user -u ro-worker -f        # follow the worker's log
systemctl --user restart ro-worker       # restart (the agent's tmux session stays)
systemctl --user stop ro-worker          # stop
tmux attach -t ro-main                   # look at the main agent's session locally
tmux ls                                  # every agent's session (ro-main, ro-xxxx)
```

**Keep it running after you log out.** systemd stops user services at logout
unless lingering is on. The installer reminds you when it is off:

```sh
sudo loginctl enable-linger $USER
```

## Updating a worker

A worker keeps itself up to date. When it connects, the control plane tells it
which release it offers (the version it runs). A newer, signed release is
downloaded, checked, put in place and the worker restarts; tmux and the
agents keep running. It never goes back to an older version, never updates a
development build, and waits while a supervised run is active.

**From the dashboard**, the workspace's side panel (and the **Details** tab on
small screens) has **Worker control**. It shows the worker's version and the
one on offer, and what it is doing:

| State | Meaning | What you can do |
|---|---|---|
| Up to date | Running the offered release or newer | Nothing |
| Update pending | A newer release will install on its own | Wait, or **Update now** |
| Update available | Auto-update is off (the switch, or `RO_AUTO_UPDATE=off` on the machine) | **Update now** installs it, once |
| Waiting for a run | A supervised run is active | It installs when the run ends |
| Updating… / Restarting… | In progress | Wait; the worker reconnects on the new version |
| Cannot self-update | The worker cannot replace its own program (a root install) | Run the install command again on the machine |
| Failed here before | That release started badly on this machine and was rolled back | Run the install command again on the machine |
| Development build, No release key | This build never updates | Install a release build |
| Update failed | The last attempt did not work; the reason says how | **Update now** tries again |
| Update on the machine | The worker is older than this feature | Run the install command once; after that it can be updated from the dashboard |

**Check for update** asks the worker to look at the offered release now.
**Update now** is the same, and installs a newer release even when
auto-update is off. Neither sends anything but the request: the worker
downloads the release itself and verifies its signature, so the dashboard
cannot make it run anything else. Each request is recorded in the ledger
(`worker.update_checked`, `worker.update_requested`).

**Auto-update on or off.** The **Auto-update** switch in the same panel
turns the worker's own automatic updates on or off, for example to hold one
worker on its version while you try a release on another. The setting is kept
on the worker (a file `auto-update` in its state directory), so it survives
restarts and updates; the control plane stores nothing. Turning it on also
makes the worker look at the offered release at once, so a newer one starts
to install. With it off, **Update now** still installs the offered release
when you choose it. The switch reads:

| The switch says | Meaning |
|---|---|
| On / Off | The worker's setting; flip it to change it |
| Saving… | The worker is writing the new setting; other update requests wait |
| Off — set on the machine | `RO_AUTO_UPDATE=off` is set in the worker's environment (usually `~/.config/remote-orchestrator/worker.env`). That always wins, so the switch is locked; remove the line and restart the worker to use the switch again |
| Disabled, "update this worker first" | The worker is older than the switch; update it once (Update now or the install command) |
| downloading, beside it | A release is downloading. Turning auto-update off does not stop a download already running: it installs and the worker restarts |

If the worker cannot write the file, the panel says "could not save the
setting" and nothing changes; the worker's log says why. If the file is there
but cannot be read, the worker treats auto-update as off, so a choice of
"off" is never lost, and the panel shows the worker's reason; flip the switch
to write it again. The ledger records each request
(`worker.auto_update_requested`) and the worker's answer
(`worker.auto_update_changed`).

A new release reaches workers only after it is published: push a tag
`vX.Y.Z` on a green `main` (see "For operators"). Until then the offered
release is the one already published.

## Controlling a worker

The **Worker control** panel also has two buttons for the whole worker. Both
ask first, both are for the worker's owner only, and neither sends anything
to the machine but the request.

**Restart worker** restarts the `ro-worker` program, for example when it
seems stuck reporting a state. It runs its own binary again, the one already
on disk; nothing is downloaded. The panel says *Restarting…* until the
worker reconnects, then *Restarted*, usually within a few seconds. If it is
not back after 60 seconds the panel says so: a worker that does not come back
needs a look on the machine (`journalctl --user -u ro-worker -n 50`).

- **What survives.** Every agent runs in its own tmux session, which a
  restart does not touch: the new process finds each `ro-*` session again,
  and open terminals in the browser reconnect, as after an update. Folders
  and files are not touched.
- **When it says no.** The worker refuses while a supervised run is active
  ("a run is active") or while it installs an update ("an update is being
  installed"); try again when that is done. A worker restarts at most once a
  minute; the panel says how long to wait.
- **Where it works.** Linux and macOS workers on a release with the button.
  An older worker shows "update this worker first". A Windows worker is
  restarted by its service manager, so restart it on the machine.
- **What it cannot do.** It cannot restart a worker that does not answer;
  that is the machine's job (for example `systemctl --user restart
  ro-worker`).

**End all agents (N)** ends every agent running on the worker, N of them,
the main tab included, as ending each tab from its menu would. It asks
"End N agents on *worker*? Their terminals close; the folders are not
touched." Each agent's conversation and terminal history end; its folder,
uncommitted changes included, stays as it is. The main tab starts again with
**Start again** or after the worker restarts.

- The button is disabled while the worker is offline or no agent runs.
- A tab with a request still waiting (one being restarted or ended from its
  menu) is skipped, not failed; the panel lists each skipped tab and why ("a request
  for it is still waiting", "it had already ended", "the worker went away").
- Each end is recorded in the ledger (`terminal_session.end_requested`),
  and the whole request too (`worker.end_all_requested`).

To change or restart one agent, use its tab's menu (see "Running several
agents").

## Browsing files

The workspace has an **Explorer** beside the terminal: a read-only view of
the worker's project folders, so you can look at what an agent changed
without typing `ls` and `cat`. Below 1024 px, the **Files** button opens it as
a drawer. It needs a worker on a release with the file browser; an older one
shows "Update this worker to browse files" (see "Updating a worker").

- **What it shows.** Folders and files under the worker's projects folder
  (`RO_PROJECTS_DIR`, the home directory by default) and its workspace
  (`RO_WORKSPACE_DIR`), starting at the selected agent's folder. The path bar
  goes up to the projects root, never above it. In a git repository you see
  the branch, ahead and behind when there is an upstream, and a badge per
  file (M modified, A added, U untracked, R renamed, ! conflicted); folders
  with changes inside get a dot. Ignored files are dimmed. `.git` is never
  listed.
- **Preview.** Choose a file to see its first 512 KiB as text, with line
  numbers and colours for common languages. A larger file says "Truncated at
  512 KiB"; one with a NUL byte near the start says "Binary file, not
  shown". The terminal stays connected underneath, and Esc closes the
  preview. **Copy path** and **Copy contents** are there too.
- **Start agent here.** A folder's menu starts a new agent in it, or says why
  it cannot (the machine is full, or an agent already has that folder, one
  inside it, or one containing it).
- **Refresh.** The button, returning to the browser tab, and an agent going
  idle refresh it. Nothing polls.
- **Symlinks.** One whose target is inside the projects folder or the
  workspace is shown as what it points to. Others are shown with a link icon
  and cannot be opened.
- **Limits.** 2,000 entries per folder ("Showing the first 2,000 entries"),
  and the worker gives up on a read after 8 seconds. A folder on a hung
  network mount shows a "stuck" notice; browsing resumes when the reads end,
  or after restarting the worker.
- **Privacy.** Names and contents travel through the control plane to your
  browser and are never stored, never logged and never cached.

**What the sensitive-name check does not do.** Files named `.env`, `.env.*`,
`*.pem`, `*.key`, `*.p12`, `*.pfx`, `id_rsa*`, `id_ecdsa*`, `id_ed25519*`,
`.netrc`, `.npmrc`, `.pypirc`, `.git-credentials`, `credentials`,
`credentials.json` and `hosts.yml` ask "This file may hold passwords or
keys. Show it anyway?" before the preview. That stops you showing a secret
by accident, for example while sharing your screen. It is **not protection**:
the agent and the terminal can read the same file, a secret in a file with
another name is shown without asking, and the list lives in
`go/internal/worker/files`, so a change to it is a code change. Treat what is
on the screen as readable by anyone who can see it.

## Giving an agent a file

In an agent's workspace, open **Files** and use **Add** in **Context files**.
You can select several files, drop files onto the Explorer or terminal, or
paste a file or screenshot into the terminal. Text paste continues to work as
before. On a phone, open the Files drawer first to use Add.

Files are saved in `.ro-context/` inside the selected agent's project folder.
After a file appears in the list, choose **Insert** to put its relative path
in the terminal, then write your prompt and press Enter yourself. Insert never
submits the prompt. **Copy path** copies the absolute path; **Delete** asks
for confirmation. The Home tab has no context folder.

Each file can be at most 50 MiB; a folder can hold at most 100 files and
200 MiB, with at least 1 GiB of free disk left after an upload. Existing files
are not overwritten: a duplicate name gets a suffix. Uploads run one at a
time per worker. If the worker is offline or too old, reconnect or update it
(see **Updating a worker**). A cancelled or interrupted upload can be retried
from the start. On very slow worker connections, uploads can delay terminal
input or disconnect the worker.

The folder is ignored by Git, but it lives on the worker: `git clean -fdx`
can remove it. Every agent in that project folder can read its files, and
anything an agent reads may be sent to its model provider. Only add what you
would be comfortable pasting into a prompt. A file can also contain instructions
aimed at the agent; Run Control does not inspect it for those instructions.
The sensitive-name confirmation helps prevent accidents based on the name,
not on the contents. Supervised runs use a separate clone and cannot use this
folder.

## AI usage in the dashboard

The fleet cards, the header and the worker's **AI Usage** section show each
agent's cost and tokens today, and how much of its plan's windows (5-hour,
weekly) is used. The worker reads these itself (D-058): nothing to install.

- **Where the figures come from.** Claude Code's and Codex's from the session
  files they write (`~/.claude/projects`, `~/.codex/sessions`, and
  `CLAUDE_CONFIG_DIR` or `CODEX_HOME` when set); OpenCode's from
  `opencode stats`, with OpenCode's own cost. Today means today on the
  worker's clock, from local midnight.
- **The cost** is what the same calls would cost at the API's prices, not a
  bill. Claude Code and Codex are priced from a table in the worker, updated
  at each release. A model the table does not know still counts its calls and
  tokens, but not its cost, and the figures say "cost incomplete".
- **Plan windows.** Codex's come from its own session files, so they are as
  of Codex's last call, and the dashboard says when that was. Claude Code's
  need [CodeBurn](https://www.npmjs.com/package/codeburn), which is optional;
  when it is installed the worker asks it for every agent's windows, read
  live. On a terminal, the installer offers to install it (default no) when
  `npm` is already there; or run this as the user that runs the worker's
  agents, with no restart needed. The worker looks again within five minutes:

  ```sh
  npm install -g codeburn@0.9.29
  ```

  `install.sh --yes` does not install it, and the installer never installs
  Node. The worker uses CodeBurn 0.9.x only; with another version it reads
  the windows as if CodeBurn were not there.
- **What it sends.** Numbers only: today's cost, calls, sessions, tokens,
  cache hit rate, each plan window's percent used and when it resets, and the
  plan's name. No project, path, session or model name, and no message, ever
  leaves the machine; the worker never opens the agents' sign-in files. The
  control plane keeps the latest report in memory (never in the database), so
  a restart clears it until the next report.
- **What CodeBurn does on that machine.** Only `codeburn --version` and
  `codeburn quota` run. CodeBurn uses the agent's own sign-in to ask its
  provider how much of the plan is used, as the user that already holds
  those sign-ins.
- **Settings**, in `~/.config/remote-orchestrator/worker.env`; restart the
  worker after changing one:
  - `RO_USAGE=off`: the worker reads nothing and the dashboard says "Usage
    off".
  - `RO_USAGE_QUOTA=off`: today's figures, without the plan windows.
  - `RO_USAGE_READER`: `auto` (the default, as above); `native`, which never
    runs CodeBurn, so Claude Code has no plan windows; or `codeburn`, which
    reads everything with CodeBurn as workers before D-058 did (without it the
    dashboard says "Usage needs CodeBurn on this machine").
- **Not covered.** History over days, usage per terminal session, and runs
  Run Control starts (D-053).

## Running several agents

A worker can run several agents at once, each in its own folder and its own
tab on the worker's page (D-035). The agent the installer set up runs in
`~/ro-workspace` as the main tab; start more with **+ Agent**: choose the
agent and the project folder. Running it in the project's folder gives it
that project's `AGENTS.md` or `CLAUDE.md`, files and git history.

- **One agent per folder.** A folder where an agent runs, or a folder inside
  or around it, is refused. Two agents on one project (each on its own git
  branch) is a later step.
- **Which folders.** Any folder under `RO_PROJECTS_DIR`, by default the home
  directory of the user running the worker (set it to a projects folder if
  you use the Home tab, below), and `RO_WORKSPACE_DIR`. The
  page lists folders two levels down, git repositories first; you can also
  type a path such as `~/projects/shop-api`.
- **How many.** `RO_MAX_TERMINALS`, 4 by default, the main tab included.
  Every agent uses memory and its provider's quota.
- **Change or restart an agent** from its tab's menu. The agent's
  conversation and terminal history end; the files stay, uncommitted
  changes too. To carry context over, ask the agent to write a handoff note
  first. **End** stops it and leaves its folder as it was.
- **Restarts.** Restarting `ro-worker` (from the dashboard, on the machine,
  or by an automatic update) reconnects to every running agent. After a reboot only the main tab starts again,
  with the agent and folder last chosen for it in the dashboard.
- **Changing `RO_AGENT` by hand** applies to the next start of the main tab;
  the agent running now keeps running. Re-running the installer with
  another `--agent` is safe for the same reason. To switch at once, use the
  tab's menu.

Each agent runs in its own tmux session: `tmux ls` shows `ro-main` and
`ro-xxxx` sessions, and `tmux attach -t ro-xxxx` looks at one locally. These
need a worker and control plane that support it (feature
`parallel_terminals`); an older worker shows "Update this worker to run
agents in parallel".

To set the options, add them to `~/.config/remote-orchestrator/worker.env`
and restart the worker:

```sh
RO_PROJECTS_DIR=/home/ro-agent/projects
RO_MAX_TERMINALS=3
```

## The Home agent

The **Home tab** runs your agent (Claude Code, Codex or OpenCode) in the
worker's projects root, the folder that holds every project, with a few Run
Control tools (D-046). Ask it what is going on across your projects, and
let it open agents where work is needed. It reads; it does not edit project
files itself.

- **Start it** with **Start Home**, beside **+ Agent** on the worker's page,
  and choose the agent. The Home tab sits first, with a house icon, as
  "Home · Codex". There is one per worker, and it counts towards
  `RO_MAX_TERMINALS` like any agent. Its menu changes the agent, restarts it
  or ends it; its folder is always the projects root. It never starts by
  itself: it survives a worker restart, not a reboot, and after a reboot you
  start it again. Locally, `tmux attach -t ro-home` looks at it.
- **What it can do.** Its tools are an MCP server named `run_control`:
  - `list_projects`: the project folders **+ Agent** lists (two levels
    below the projects root, at most 200), each with its git branch,
    uncommitted changes, commits ahead and behind, last commit, and the
    agent running there;
  - `list_agents`: the agents running on the worker, and their tabs;
  - `open_agent`: opens an agent in a project folder. A new tab appears,
    labelled **by Home**, with nothing typed into it. The rules of **+ Agent**
    apply: the limit, one agent per folder, an installed agent;
  - `end_agent`: asks you to end an agent (below);
  - `request_status`: what became of an open or an end.

  Your own MCP servers and settings stay loaded beside these.
- **Ending an agent always asks you.** A banner on the worker's page says
  "Home wants to end Codex · shop-api", with Home's reason, and **End it** or
  **Keep**. If you do not answer within 5 minutes the request expires and
  nothing ends. Home is told what you chose. Your answer is recorded in the
  ledger (`terminal_session.end_confirmed` or `end_declined`); an expiry is
  not.
- **What it cannot do.** Type into another tab or read its screen: Run
  Control never passes it an agent's output. Edit files through Run Control:
  it has its agent's own file tools, and its brief tells it to open an agent
  in the project instead. Start supervised runs, which come later. It may
  open or end at most 10 agents a minute, one open and one end request at a
  time.
- **"by Home"** on tabs and Activity lines comes from the requests your
  browser saw Home make, kept in that browser. Another browser, or a page
  opened after the agent started, shows the agent as yours. The ledger
  records who asked (`terminal_session.start_requested` with
  `requested_by: home`).

**Set `RO_PROJECTS_DIR` to a projects folder** before you start Home, for
example `~/projects`, not the home directory (the default). Home starts in
that folder and can read everything under it, so it should not start among
`~/.ssh` and other dotfiles. Set it in
`~/.config/remote-orchestrator/worker.env` and restart the worker (see
"Running several agents").

**The first start in a new folder.** Claude Code and Codex ask whether you
trust a folder the first time they run in it. In the Home tab, answer that
prompt and the tools load.

**How each agent runs there.** Codex's Home tab runs in embedded mode, a
Codex process of its own rather than the shared background server, and says
so when it starts. OpenCode's runs on a private server (`opencode
--standalone`). Each takes its own memory, like any other tab.

**Where it works.** Linux workers on a release with the Home tab; macOS is a
later step. Elsewhere, and on an older worker, the page shows no **Start
Home**. To get it, update the worker (see "Updating a worker").

**What the tools' checks do not stop.** The tools answer only a process
inside the Home tab, of the worker's user, with the token the worker renews
each time Home starts. That keeps other tabs' agents and supervised runs
from using them by accident. It does not stop a determined program running
as the same user, which can type into the `ro-home` tmux session as you
can. The real boundary between agents of one user, a separate user for the
agents, comes later.

## Supervised runs (preview, API only)

A supervised run gives an agent one task in its own copy of a repository,
with a hard time limit, a record of what it did, and a stop you can trust.
The dashboard's pages for runs are not built yet; until they are, the API
below is the way in. It is a preview: a worker refuses runs unless you turn
them on.

**Approvals.** The worker answers every request to use a tool by the run's
policy. Under `ask` (the default) it allows reads, searches and edits inside
the run's copy, judged after following symlinks, and asks you about the
rest: commands, deletes, network fetches, anything outside the copy, and a
read that names no path. A request waits for your answer in the run's
`approvals` for 30 minutes, whether or not the worker can reach the control
plane, and is then denied; a dropped connection never denies anything. Your
answer allows or denies that one call only. `read-only` denies edits and
commands; `trusted` allows everything the agent asks about. Approvals are
advisory: the agent decides what it asks about.

A repository's own agent settings could allow commands without asking.
Claude Code's (`.claude/settings.json`, `settings.local.json`) are not
loaded for a run. Codex cannot be told to ignore its project settings, so a
Codex run in a repository whose base ref has a `.codex/` folder is refused
(`agent_settings`).

**Turn it on for a worker.** Supervised runs are off until you turn them
on, one worker at a time (D-080). On the worker, as the worker's user, run:

```sh
ro-worker runs on
```

It sets `RO_MANAGED_RUNS=on` in the worker's env file
(`~/.config/remote-orchestrator/worker.env`, which `install.sh` wrote),
changing only that line, and restarts the worker's user service
(`systemctl --user restart ro-worker`) so it reads it. A restart stops any
supervised run in progress. Without a running service it prints the command
to restart the worker yourself. It then says what a run still needs, as
`ro-worker runs status` does:

```text
supervised runs: on (RO_MANAGED_RUNS=on in /home/ana/.config/remote-orchestrator/worker.env)
run user: ready (ro-run, runs folder /var/lib/remote-orchestrator/runs)
sign-in claude-code: setup_token (stored with `ro-worker sign-in claude-code`)
sign-in codex: none: no sign-in on this worker: ...
```

It names only where a sign-in would come from, never a token or another
line of the file. `ro-worker runs off` turns them off the same way. From
root, for an install as `ro-agent`: `su - ro-agent -c 'ro-worker runs on'`
(the user service may not be reachable from `su`; then run the restart
command it prints from a login as that user). If the worker reads another
env file, pass it with `--env-file`. Editing `worker.env` by hand and
restarting the worker does the same.

A real agent also needs the run user (see
[Running it as root](#running-it-as-root), or
`sudo ro-worker setup-run-user`); without it only the test agent, `mock`,
runs. The worker's page in the API says what it offers:
`GET /api/v1/workers/<worker id>` has `supervised_runs`, null while it is
offline, else `available` (it takes runs) and `run_user`.

**Sign-in for supervised runs.** A run's agent signs in to its provider
with what the worker has, found when the run arrives, first found wins
(D-077):

1. An API key or token in the worker's environment (`worker.env`):
   `ANTHROPIC_API_KEY`, `ANTHROPIC_AUTH_TOKEN` (a gateway's) or
   `CLAUDE_CODE_OAUTH_TOKEN` for Claude Code, or `CLAUDE_CODE_USE_BEDROCK`,
   `CLAUDE_CODE_USE_VERTEX` or `CLAUDE_CODE_USE_FOUNDRY` set to `1`;
   `OPENAI_API_KEY` or `CODEX_API_KEY` for Codex. The run gets it as it is.
   Give a cloud's credentials as variables too (`AWS_*`, `ANTHROPIC_*`):
   the run user cannot read a credentials file in the worker user's home.
2. For Claude Code, recommended: a long-lived token from
   `claude setup-token`, stored once on the worker. Run `claude setup-token`
   as the worker's user, then run `ro-worker sign-in claude-code` and paste
   the token it printed at its prompt, which does not echo it. Don't put the
   token in a shell variable or on a command line, where your shell's
   history keeps it. It is kept in the worker's state directory, readable by
   you only, and given to each run as `CLAUDE_CODE_OAUTH_TOKEN`. No restart
   is needed. `ro-worker sign-in claude-code --remove` deletes it from the
   worker, but the token itself works for about a year until you revoke it
   in your claude.ai account settings.
   Run `ro-worker sign-in` as the worker's user, as the worker reads the token
   from that user's state directory: from root,
   `su - ro-agent -c 'ro-worker sign-in claude-code'`. It refuses any other
   user's folder. It finds the state directory the installer set up
   (`~/.config/remote-orchestrator/worker`, macOS included); if you moved
   it, pass `--state-dir` with the `RO_WORKER_STATE_DIR` from the worker's
   `worker.env`.
3. Otherwise a cut-down copy of the worker user's own sign-in
   (`~/.claude/.credentials.json`, `~/.codex/auth.json`, or under
   `$CLAUDE_CONFIG_DIR`, `$CODEX_HOME`): the provider's access token only,
   never a refresh token, and nothing else from those folders (no MCP or
   plugin tokens). Codex signed in with an API key gets that key alone. A
   copied token cannot refresh, so the worker refuses a run whose time limit
   plus 15 minutes outlasts it (the run's setup, and Claude Code treats a
   token as expired a few minutes early). Claude Code's interactive token
   lasts a few hours at most, which is why the setup-token is better; Codex's
   lasts days. On macOS Claude Code keeps its sign-in in the Keychain, so
   there is no copy: use a setup-token or an API key.

A worker with none of these for the agent, or only a copy that expires too
soon, refuses the run before anything starts (`sign_in_unavailable`), and
the refusal says when the copy expires and what to do. Claude Code runs
never load your account's claude.ai connectors. The worker deletes the
copied sign-in file it wrote, where it wrote it, when the run ends, even
when it keeps the run's folder. An agent that moved the file elsewhere
could as well have sent the token anywhere.

**The Runs API.** With your session (the dashboard's cookie, or
`Authorization: Bearer` as the CLI sends it); a state-changing request from
a browser must come from the dashboard's origin. The full contract is
`protocol/openapi/public/v1/openapi.yaml`.

| Request | What it does |
|---|---|
| `POST /api/v1/runs` | Start a run: `worker_id`, `agent_type`, `repo_path` (absolute, on the worker), `base_ref`, `task`; optional `wall_clock_seconds` (default 1800, at most 86400), `token_limit`, `policy` (`read-only`, `ask` (default), `trusted`). Answers 201 with the run, queued |
| `GET /api/v1/runs` | Your runs, newest first; `?state=`, `?worker_id=`, `?limit=` (50, at most 200), and `?cursor=` with the last page's `next_cursor` |
| `GET /api/v1/runs/<run id>` | One run: its state, outcome and stop reason, isolation and its label, its execution (branch, termination, usage, diff summary, whether the worker was heard from lately) and its approval requests |
| `GET /api/v1/runs/<run id>/events` | Its timeline, oldest first, a page at a time (`?cursor=`, `?limit=`). A `gap` stands for events the worker had to drop; `unknown` is an event of a kind this control plane does not know |
| `GET /api/v1/runs/<run id>/diff` | Once it has ended: what it changed, as a unified diff (`text/x-diff`), fetched from the worker when you ask and never stored on the control plane. Only what the agent committed is in it: work it left uncommitted is not kept, and the agent is told so at the end of its task. Binary files and files over 1 MiB are marked, not shown; a diff over 20 MiB is cut (`X-RO-Diff-Truncated: true`). The `X-RO-Diff-*` headers carry its summary. If the branch changed since the run ended (or the worker's git was upgraded, which can change the bytes) it answers `409 diff_changed`; add `?allow_changed=true` to see it as it is now. An offline worker answers `409 worker_offline`: the diff lives on the worker. Too many diffs at once (two per worker, two per account) answer `503 busy` |
| `POST /api/v1/runs/<run id>/cancel` | Ask it to stop. Safe to repeat. The run shows `stopping` until the worker reports the end |
| `POST /api/v1/approvals/<approval id>` | `{"decision": "allow_once"}` or `{"decision": "deny"}` for a pending request in the run's `approvals`. The worker applies it only if the request is still pending; its answer is what the run records. If the worker is offline it gets your answer when it is back. Only your first answer counts: a different one afterwards is refused (`409 already_decided`). An answer that reaches the worker after the expiry shows as `too_late` in the timeline |

For example, from a shell with your session token in `$TOKEN`:

```sh
curl -s https://ro.example.com/api/v1/runs -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"worker_id":"worker_…","agent_type":"claude-code","repo_path":"/home/you/web","base_ref":"main","task":"Fix the failing date test"}'
```

A run on another account, or on a worker that is not yours, answers 404,
the same as one that does not exist. Creating a run is refused with a code
when the worker is offline (`worker_offline`), does not take runs
(`not_supported`: turn `RO_MANAGED_RUNS` on), or has no run user for a
real agent (`isolation_unavailable`). Not yet there: idempotent create (a
retried POST makes a second run) and a list of pending approvals across
runs.

## When something fails

| Message | Cause | Fix |
|---|---|---|
| `download failed` | The download server is unreachable, or no release is published | Check `curl -I https://cockpit.harshsaw.ca/downloads/LATEST` |
| `checksum mismatch` | The download was corrupted or altered | Run the command again; nothing was installed |
| `signature check failed` | The release's `SHA256SUMS` is not signed by a release key: altered, or from somewhere else | Don't override it. Check `RO_DOWNLOAD_URL` and tell the operator; nothing was installed |
| `cannot read …'s signature` | The release has no `SHA256SUMS.sig` (releases before v0.4.0), or it could not be downloaded | Install a newer release, or set `RO_SKIP_SIGNATURE=1` if you trust this one |
| `cannot check the release's signature` | No OpenSSL 3. As root this stops the install; as a user it is a warning | Install OpenSSL 3 (`apt install openssl`), or run as your own user |
| `do not run this as root on macOS` | You ran it with `sudo` on a Mac | Run it as your own user |
| `tmux is needed` | tmux could not be installed (no sudo) | `sudo apt install tmux` (or your distribution's equivalent), then rerun |
| `install an agent CLI first` | No `claude`, `codex` or `opencode`, and no terminal to choose one on | Rerun on a terminal, or pass `--agent NAME --yes` to install one |
| `join failed` | The link was denied or expired (15 minutes); or the code was used, expired, or mistyped, or too many attempts | Run the command again. With a code, get a new one from Add worker. After many failed attempts, wait 15 minutes |
| `the worker stopped` | It could not start or was refused | `journalctl --user -u ro-worker -n 50` |
| The worker shows offline after a while | You logged out without lingering on, or the network dropped | `sudo loginctl enable-linger $USER`; it reconnects by itself |
| The terminal shows the agent's login prompt | The agent is not signed in yet | Sign in there, or run `claude` on the machine |
| The worker stopped with exit status 3 | It was revoked or removed in the dashboard | Run the install command again with a new code |

## Remove a worker

Removing a worker takes it off your fleet. It works only while the worker
is offline, so stop it first: uninstall it on the machine, as below, or
revoke it on the dashboard, which disconnects it.

Then, on the worker's page, open **Details** and choose **Remove this
worker**. The worker leaves the fleet and can no longer connect. Its
history (its sessions and what they did) is kept. If you join the same
machine again, it comes back with its name, icon, tags, notes and history.
A worker with a run that has not ended cannot be removed yet.

To uninstall it from the machine:

```sh
systemctl --user disable --now ro-worker
rm ~/.config/systemd/user/ro-worker.service ~/.local/bin/ro ~/.local/bin/ro-worker
rm -r ~/.config/remote-orchestrator          # its key and settings
```

If the installer set up the run user, remove it as root too (with
`ro-agent`, or the worker's user, as `<user>`):

```sh
rm /etc/sudoers.d/ro-run-<user>
rm -r /var/lib/remote-orchestrator/runs
userdel ro-run && groupdel ro-runs
```

Without the dashboard's button, the API does the same:
`DELETE /api/v1/workers/<worker id>` with your session.

## For operators

Publishing a release, and the server side of the download URL
(`RO_DOWNLOAD_URL`), are in `infra/deploy/README.md`.
