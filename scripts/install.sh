#!/bin/sh
# Install a Remote Orchestrator worker: one command sets the machine up,
# joins it and starts it.
#
#   curl -fsSL __RO_DOWNLOAD_URL__/install.sh | sh
#   curl -fsSL __RO_DOWNLOAD_URL__/install.sh | sh -s -- --code XXXX-XXXX
#
# Steps: download ro and ro-worker (checked against SHA256SUMS); install
# tmux if it is missing; check the agent's CLI (offer to install Claude Code)
# and its sign-in; join, by approving this machine in the browser (it prints
# a link) or with the code from the dashboard's "Add worker"; start a
# systemd user service; wait until the worker has registered.
# Questions are read from the terminal and skipped when there is none.
#
# Options (after `sh -s --`):
#   --code XXXX-XXXX  the code from "Add worker". Without it, the installer
#                     prints a link to approve this machine in the browser.
#   --no-join         install the binaries only
#   --agent NAME      claude-code or codex (default: whichever is installed,
#                     claude-code first)
#   --name NAME       the worker's display name (default: the host name)
#   --no-start        join, but do not install or start the service
#   --yes             answer yes to the install questions (tmux, Claude Code)
#                     for unattended installs; the agent's sign-in is not
#                     run and may still be needed later
#
# Run as root on Linux, the installer sets up an ordinary user for the agent
# (RO_AGENT_USER, default ro-agent, no sudo), installs tmux, keeps that user's
# services running after logout, and finishes the install as that user: the
# agent never runs as root. RO_ALLOW_ROOT=1 installs for root instead.
#
# Settings (environment):
#   RO_VERSION      a version such as v0.1.0 (default: the server's LATEST)
#   RO_INSTALL_DIR  where the binaries go (default: /usr/local/bin as root,
#                   ~/.local/bin otherwise)
#   RO_SERVER       the dashboard URL to join (default: this server)
#   RO_AGENT_USER   the user to set up when run as root (default: ro-agent)
#   RO_ALLOW_ROOT   set to 1 to run the agent as root anyway (not advised)
#
# The tarball is checked against the release's SHA256SUMS before anything is
# installed. Both come from the same server, so this catches a broken or
# altered download in transit, not a compromised server.
set -eu

base=${RO_DOWNLOAD_URL:-__RO_DOWNLOAD_URL__}
server=${RO_SERVER:-${base%/downloads}}

say() { printf '%s\n' "$*"; }
step() { printf '\n==> %s\n' "$*"; }
ok() { printf '    ok: %s\n' "$*"; }
warn() { printf '    !  %s\n' "$*"; }
fail() { printf 'install: %s\n' "$*" >&2; exit 1; }
need() { command -v "$1" >/dev/null 2>&1 || fail "needs $1"; }
has() { command -v "$1" >/dev/null 2>&1; }

code= agent= name= start=1 yes= join=1
while [ $# -gt 0 ]; do
	case $1 in
	--code) [ $# -ge 2 ] || fail "--code needs a value"; code=$2; shift 2 ;;
	--code=*) code=${1#*=}; shift ;;
	--agent) [ $# -ge 2 ] || fail "--agent needs a value"; agent=$2; shift 2 ;;
	--agent=*) agent=${1#*=}; shift ;;
	--name) [ $# -ge 2 ] || fail "--name needs a value"; name=$2; shift 2 ;;
	--name=*) name=${1#*=}; shift ;;
	--no-start) start=; shift ;;
	--no-join) join=; shift ;;
	--yes | -y) yes=1; shift ;;
	*) fail "unknown option $1 (see the top of install.sh)" ;;
	esac
done
case $agent in "" | claude-code | codex) ;; *) fail "--agent must be claude-code or codex, got $agent" ;; esac
if [ -n "$code" ] && [ -z "$join" ]; then
	fail "--code and --no-join do not go together"
fi

# The script itself arrives on stdin (curl | sh), so questions go to the
# terminal. With no terminal, the default answer is taken.
tty=
if (: </dev/tty) 2>/dev/null; then tty=1; fi
# ask QUESTION DEFAULT(y|n): succeeds on yes.
ask() {
	if [ -n "$yes" ]; then return 0; fi
	if [ -z "$tty" ]; then [ "$2" = y ]; return; fi
	if [ "$2" = y ]; then hint="Y/n"; else hint="y/N"; fi
	printf '    ?  %s [%s] ' "$1" "$hint" >/dev/tty
	# End of input (Ctrl-D) is not consent: only an empty line takes the default.
	read -r answer </dev/tty || return 1
	case ${answer:-$2} in [yY]*) return 0 ;; *) return 1 ;; esac
}

need curl
need tar

case $(uname -s) in
Linux) os=linux ;;
Darwin) os=darwin ;;
*) fail "unsupported OS $(uname -s); Linux and macOS are supported" ;;
esac
case $(uname -m) in
x86_64 | amd64) arch=amd64 ;;
aarch64 | arm64) arch=arm64 ;;
*) fail "unsupported CPU $(uname -m); amd64 and arm64 are supported" ;;
esac

# pkg_install NAME: install a system package with whatever this machine has.
pkg_install() {
	# Homebrew installs as the current user and refuses to run as root.
	if has brew && ! has apt-get && ! has dnf && ! has yum; then
		brew install "$1"
		return
	fi
	sudo=
	if [ "$(id -u)" != 0 ]; then
		if ! has sudo; then return 1; fi
		# sudo asks for a password on the terminal; without one it must not.
		if [ -z "$tty" ] && ! sudo -n true 2>/dev/null; then return 1; fi
		sudo=sudo
	fi
	if has apt-get; then
		$sudo apt-get update -qq && $sudo apt-get install -y -qq "$1"
	elif has dnf; then
		$sudo dnf install -y -q "$1"
	elif has yum; then
		$sudo yum install -y -q "$1"
	elif has apk; then
		$sudo apk add -q "$1"
	elif has pacman; then
		$sudo pacman -S --noconfirm --needed "$1"
	elif has zypper; then
		$sudo zypper -n -q install "$1"
	else
		return 1
	fi
}

# ---- 0. as root: hand over to an ordinary user ---------------------------------

# The agent runs as the worker's user, so that user must not be root: one bad
# command, or an instruction hidden in a repository, would own the machine.
# Run as root (on Linux), the installer creates an ordinary user without sudo,
# installs tmux while it still can, keeps the user's services running after
# logout (linger), and runs itself again as that user, with the same options
# and the same terminal.
if [ -n "$join" ] && [ "$(id -u)" = 0 ] && [ -z "${RO_ALLOW_ROOT:-}" ]; then
	[ "$os" = linux ] || fail "do not run this as root on macOS; run it as your own user (RO_ALLOW_ROOT=1 overrides)"
	user=${RO_AGENT_USER:-ro-agent}
	case $user in root | "" | -* | *[!a-z0-9_-]*) fail "RO_AGENT_USER must be a plain user name such as ro-agent, got '$user'" ;; esac
	step "Running as root: setting up the user '$user' for the agent"
	if id "$user" >/dev/null 2>&1; then
		[ "$(id -u "$user")" != 0 ] || fail "$user is root; choose another RO_AGENT_USER"
		ok "user $user exists"
	else
		useradd --create-home --shell /bin/bash "$user" >/dev/null 2>&1 || fail "could not create the user $user"
		ok "created $user (no sudo): the agent runs as this user, not root"
	fi
	if ! has tmux; then
		{ pkg_install tmux >/dev/null 2>&1 && has tmux; } || fail "tmux is needed: install it (e.g. apt install tmux) and run this command again"
	fi
	ok "tmux $(tmux -V 2>/dev/null | awk '{print $2}')"
	home=$(getent passwd "$user" | cut -d: -f6)
	uid=$(id -u "$user")
	if has loginctl && loginctl enable-linger "$user" >/dev/null 2>&1; then
		# Linger starts the user's service manager; wait for its bus.
		i=0
		while [ ! -S "/run/user/$uid/bus" ] && [ $i -lt 20 ]; do
			sleep 0.5
			i=$((i + 1))
		done
		ok "$user's worker keeps running after you log out"
	fi
	script=$home/.ro-install.sh
	curl -fsSL -o "$script" "$base/install.sh" || fail "cannot download $base/install.sh"
	chown "$user" "$script"
	chmod 0700 "$script"
	set --
	if [ -n "$code" ]; then set -- "$@" --code "$code"; fi
	if [ -n "$agent" ]; then set -- "$@" --agent "$agent"; fi
	if [ -n "$name" ]; then set -- "$@" --name "$name"; fi
	if [ -z "$start" ]; then set -- "$@" --no-start; fi
	if [ -n "$yes" ]; then set -- "$@" --yes; fi
	say "    continuing as $user"
	rc=0
	cd "$home"
	# A clean environment for the user: its own home and service bus, and only
	# the settings this run was given. Root's PATH, keys and agent sign-in
	# stay with root.
	env -i HOME="$home" USER="$user" LOGNAME="$user" SHELL=/bin/bash TERM="${TERM:-dumb}" \
		PATH=/usr/local/bin:/usr/bin:/bin XDG_RUNTIME_DIR="/run/user/$uid" \
		DBUS_SESSION_BUS_ADDRESS="unix:path=/run/user/$uid/bus" \
		${RO_DOWNLOAD_URL:+RO_DOWNLOAD_URL="$RO_DOWNLOAD_URL"} ${RO_SERVER:+RO_SERVER="$RO_SERVER"} \
		${RO_VERSION:+RO_VERSION="$RO_VERSION"} \
		setpriv --reuid="$uid" --regid="$(id -g "$user")" --init-groups -- sh "$script" "$@" || rc=$?
	rm -f "$script"
	if [ $rc = 0 ] && [ -n "$start" ]; then
		say
		say "The agent runs as $user, not root. From root:"
		say "  Logs:     journalctl _SYSTEMD_USER_UNIT=ro-worker.service -f"
		say "  Stop:     systemctl --user -M $user@ stop ro-worker"
		say "  Be $user: su - $user   (e.g. to sign in to the agent's CLI)"
	fi
	exit $rc
fi

# ---- 1. binaries -------------------------------------------------------------

step "Installing ro and ro-worker"
version=${RO_VERSION:-$(curl -fsSL "$base/LATEST")} || fail "cannot read $base/LATEST"
case $version in v[0-9]*) ;; *) fail "unexpected version '$version'" ;; esac

if [ -n "${RO_INSTALL_DIR:-}" ]; then
	dir=$RO_INSTALL_DIR
elif [ "$(id -u)" = 0 ]; then
	dir=/usr/local/bin
else
	dir=$HOME/.local/bin
fi

pkg=remote-orchestrator_${version}_${os}_${arch}
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

curl -fsSL -o "$tmp/$pkg.tar.gz" "$base/$version/$pkg.tar.gz" || fail "download failed: $base/$version/$pkg.tar.gz"
curl -fsSL -o "$tmp/SHA256SUMS" "$base/$version/SHA256SUMS" || fail "cannot read SHA256SUMS"

want=$(awk -v f="$pkg.tar.gz" '$2 == f { print $1 }' "$tmp/SHA256SUMS")
[ -n "$want" ] || fail "$pkg.tar.gz is not in SHA256SUMS"
if has sha256sum; then
	got=$(sha256sum "$tmp/$pkg.tar.gz" | awk '{print $1}')
else
	got=$(shasum -a 256 "$tmp/$pkg.tar.gz" | awk '{print $1}')
fi
[ "$got" = "$want" ] || fail "checksum mismatch for $pkg.tar.gz"

tar -xzf "$tmp/$pkg.tar.gz" -C "$tmp"
mkdir -p "$dir"
for b in ro ro-worker; do
	# Install beside the old binary, then rename: a running ro-worker keeps
	# its file and picks up the new one on restart.
	cp "$tmp/$pkg/$b" "$dir/.$b.new"
	chmod 0755 "$dir/.$b.new"
	mv -f "$dir/.$b.new" "$dir/$b"
done
ok "$version ($os/$arch) in $dir"
case ":$PATH:" in *":$dir:"*) ;; *) warn "$dir is not on your PATH; add it to use ro and ro-worker directly" ;; esac

if [ -z "$join" ]; then
	say
	say "Next: run this again without --no-join to connect this machine:"
	say "  curl -fsSL $base/install.sh | sh"
	exit 0
fi

# ---- 2. what the machine needs -------------------------------------------------

step "Checking what the worker needs"
if has tmux; then
	ok "tmux $(tmux -V 2>/dev/null | awk '{print $2}')"
elif ask "tmux is missing (the agent runs inside it). Install it now?" y && pkg_install tmux >/dev/null 2>&1 && has tmux; then
	ok "tmux installed"
else
	fail "tmux is needed: install it (e.g. sudo apt install tmux) and run this command again"
fi

if [ -z "$agent" ]; then
	if has claude; then
		agent=claude-code
	elif has codex; then
		agent=codex
	fi
fi
if [ -z "$agent" ]; then
	warn "no agent CLI found (claude or codex)"
	# Installing software nobody asked for needs a yes: on a terminal, or --yes.
	# The installer is downloaded in full before it runs, never piped: a
	# truncated download must not run half a script.
	if { [ -n "$tty" ] || [ -n "$yes" ]; } &&
		ask "Install Claude Code now, with Anthropic's installer (claude.ai/install.sh)?" y &&
		curl -fsSL -o "$tmp/claude-install.sh" https://claude.ai/install.sh &&
		bash "$tmp/claude-install.sh" >/dev/null 2>&1; then
		PATH=$HOME/.local/bin:$PATH
		has claude && agent=claude-code
	fi
	[ -n "$agent" ] || fail "install an agent CLI first: Claude Code (https://claude.ai/install.sh) or Codex (npm i -g @openai/codex), then run this command again"
fi
case $agent in
claude-code) cli=claude ;;
codex) cli=codex ;;
esac
has "$cli" || fail "--agent $agent needs the $cli command on PATH"
ok "agent: $agent ($(command -v "$cli"))"

# The agent's own sign-in happens once on this machine; the dashboard then
# opens straight into a working agent. Credentials stay with the agent. Only
# stored credentials count: a key exported in this shell does not reach the
# service, which starts the agent with worker.env's environment.
signed_in() {
	case $agent in
	claude-code) [ -s "$HOME/.claude/.credentials.json" ] ||
		grep -q '"oauthAccount"' "$HOME/.claude.json" 2>/dev/null ;;
	codex) [ -s "${CODEX_HOME:-$HOME/.codex}/auth.json" ] ;;
	esac
}
if signed_in; then
	ok "$cli is signed in"
else
	warn "$cli has not been signed in on this machine yet"
	if [ -n "$tty" ] && [ -z "$yes" ] && ask "Sign in to $cli now? (it opens here; follow its login link, then exit it)" y; then
		case $agent in
		claude-code) say "    Starting claude: choose a login method, open the link it shows, then type /exit." ; claude </dev/tty >/dev/tty 2>&1 || true ;;
		codex) codex login </dev/tty >/dev/tty 2>&1 || true ;;
		esac
		if signed_in; then ok "$cli is signed in"; else warn "still not signed in; the dashboard terminal will show $cli's login prompt instead"; fi
	else
		warn "sign in later by running '$cli' once on this machine, or from the dashboard terminal"
	fi
fi

# ---- 3. join -------------------------------------------------------------------

step "Joining $server"
# A worker that is already running holds the state directory, and joining
# needs it: stop the service first. It is started again below (or, with
# --no-start, by whoever runs it).
if has systemctl && systemctl --user is-active --quiet ro-worker.service 2>/dev/null; then
	systemctl --user stop ro-worker.service
	ok "stopped the running worker to join again"
fi
cfg=${XDG_CONFIG_HOME:-$HOME/.config}/remote-orchestrator
env_file=$cfg/worker.env
mkdir -p "$cfg" "$HOME/ro-workspace"
# One file for join and the service, so join writes the credential where the
# service reads it. PATH is kept so the service finds the agent's CLI.
umask 077
{
	echo "# Written by install.sh. The worker service reads this file."
	echo "RO_WORKER_STATE_DIR=$cfg/worker"
	echo "RO_AGENT=$agent"
	echo "RO_TMUX_SESSION=ro-main"
	echo "RO_WORKSPACE_DIR=$HOME/ro-workspace"
	[ -n "$name" ] && echo "RO_WORKER_DISPLAY_NAME=$name"
	echo "PATH=$dir:$PATH"
} >"$env_file"
umask 022

if [ -n "$code" ]; then
	(set -a && . "$env_file" && set +a && RO_LOG_LEVEL=warn "$dir/ro-worker" join --server "$server" --code "$code" >/dev/null) ||
		fail "join failed (a code works once and expires after 15 minutes; get a new one from Add worker)"
else
	# ro-worker prints the approval link and waits until it is approved in
	# the browser, denied, or expired (15 minutes).
	(set -a && . "$env_file" && set +a && RO_LOG_LEVEL=warn "$dir/ro-worker" join --server "$server") ||
		fail "join failed (see above); run this command again, or use a code from Add worker with --code"
fi
ok "joined as a $agent worker (key in $cfg/worker, mode 0600)"

# ---- 4. start ------------------------------------------------------------------

run_cmd="set -a; . $env_file; set +a; $dir/ro-worker"
bg_cmd="nohup sh -c 'set -a; . $env_file; set +a; exec $dir/ro-worker' >\$HOME/ro-worker.log 2>&1 &"
if [ -z "$start" ]; then
	say
	say "Joined. Start the worker with: $run_cmd"
	exit 0
fi
if [ "$os" != linux ] || ! systemctl --user show-environment >/dev/null 2>&1; then
	say
	say "Joined. There is no systemd user session here, so start the worker in the background yourself:"
	say "  $bg_cmd"
	say "(Not inside tmux: the worker runs its own tmux session for the agent.)"
	exit 0
fi

step "Starting the worker"
unit_dir=${XDG_CONFIG_HOME:-$HOME/.config}/systemd/user
mkdir -p "$unit_dir"
cat >"$unit_dir/ro-worker.service" <<EOF
[Unit]
Description=Remote Orchestrator worker
After=network-online.target

[Service]
EnvironmentFile=$env_file
ExecStart=$dir/ro-worker
Restart=on-failure
RestartSec=5
# Exit status 3: the control plane refused this worker's secret (revoked).
# Restarting cannot help; join again.
RestartPreventExitStatus=3
# tmux, and the agent inside it, outlive the worker: a restart re-attaches.
KillMode=process

[Install]
WantedBy=default.target
EOF
since=$(date '+%Y-%m-%d %H:%M:%S')
systemctl --user daemon-reload
systemctl --user enable ro-worker.service >/dev/null 2>&1 ||
	fail "could not enable the ro-worker user service (it would not start at the next login); see: systemctl --user status ro-worker"
systemctl --user restart ro-worker.service || fail "could not start the ro-worker user service; see: systemctl --user status ro-worker"

# Registered means the handshake finished: key accepted, hello answered.
registered=
i=0
while [ $i -lt 20 ]; do
	if journalctl --user -u ro-worker --since "$since" -o cat 2>/dev/null | grep -q 'registered with control plane'; then
		registered=1
		break
	fi
	systemctl --user is-active --quiet ro-worker.service || break
	sleep 1
	i=$((i + 1))
done
if [ -n "$registered" ]; then
	ok "connected to $server"
elif systemctl --user is-active --quiet ro-worker.service; then
	warn "the service is running but has not confirmed the connection yet; check: journalctl --user -u ro-worker -n 30"
else
	fail "the worker stopped; see: journalctl --user -u ro-worker -n 50"
fi
linger=$(loginctl show-user "$(id -un)" -p Linger --value 2>/dev/null || true)

# ---- done ----------------------------------------------------------------------

say
if [ -n "$registered" ]; then
	say "Remote Orchestrator worker is ready."
else
	say "Remote Orchestrator worker is installed and running; its connection is not confirmed yet."
	say "  Check the dashboard in a minute, or: journalctl --user -u ro-worker -n 30"
fi
say "  Worker:     ${name:-$(hostname)} ($agent, $os/$arch, $version)"
say "  Dashboard:  $server  -> sign in -> Workers -> open its terminal"
say "  Logs:       journalctl --user -u ro-worker -f"
say "  Stop:       systemctl --user stop ro-worker"
if [ "$linger" != yes ]; then
	say
	say "  It stops when you log out. To keep it running:  sudo loginctl enable-linger $(id -un)"
fi
