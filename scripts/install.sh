#!/bin/sh
# Install a Remote Orchestrator worker: one command sets the machine up,
# joins it and starts it.
#
#   curl -fsSL __RO_DOWNLOAD_URL__/install.sh | sh
#   curl -fsSL __RO_DOWNLOAD_URL__/install.sh | sh -s -- --code XXXX-XXXX
#
# Steps: download ro and ro-worker (checked against SHA256SUMS); install
# tmux if it is missing; choose the agent (Claude Code, Codex or OpenCode),
# install its CLI if needed and check its sign-in; join, by approving this
# machine in the browser (it prints a link) or with the code from the
# dashboard's "Add worker"; start a systemd user service; wait until the
# worker has registered.
# Questions are read from the terminal and skipped when there is none. Once
# ro-worker is installed, they are drawn as menus by `ro-worker ui`; with an
# older ro-worker, or TERM=dumb, they are plain prompts.
#
# Options (after `sh -s --`):
#   --code XXXX-XXXX  the code from "Add worker". Without it, the installer
#                     prints a link to approve this machine in the browser.
#   --no-join         install the binaries only
#   --agent NAME      claude-code, codex or opencode. Without it, a terminal
#                     shows a menu; with none, the first one installed is
#                     used (claude-code, then codex, then opencode)
#   --name NAME       the worker's display name (default: the host name)
#   --no-start        join, but do not install or start the service
#   --yes             answer yes to the install questions (tmux, the agent's
#                     CLI; Claude Code when no agent is installed or named)
#                     for unattended installs; the agent's sign-in is not
#                     run and may still be needed later
#
# Run as root on Linux, the installer sets up an ordinary user for the agent
# (RO_AGENT_USER, default ro-agent, no sudo), installs tmux, keeps that user's
# services running after logout, and finishes the install as that user: the
# agent never runs as root. RO_ALLOW_ROOT=1 installs for root instead. It
# also creates the user supervised agents run as, ro-run, with
# `ro-worker setup-run-user` (D-049); installed otherwise, run that later
# with sudo.
#
# Settings (environment):
#   RO_VERSION      a version such as v0.1.0 (default: the server's LATEST)
#   RO_INSTALL_DIR  where the binaries go (default: /usr/local/bin as root,
#                   ~/.local/bin otherwise)
#   RO_SERVER       the dashboard URL to join (default: this server)
#   RO_AGENT_USER   the user to set up when run as root (default: ro-agent)
#   RO_ALLOW_ROOT   set to 1 to run the agent as root anyway (not advised)
#   RO_SKIP_SIGNATURE  set to 1 to skip the signature check (releases before
#                   v0.4.0 have none)
#
# Before anything is installed, the release's SHA256SUMS is checked against
# its signature (SHA256SUMS.sig) and the release keys below, with OpenSSL 3
# (D-084), and the tarball against SHA256SUMS. A bad or missing signature
# stops the install. Without OpenSSL 3 (macOS ships LibreSSL) the signature
# can't be checked: run as a user, the install warns and relies on the
# checksum; run as root, it stops.
# This script comes from the same server as the release, so it guards a
# script taken from GitHub at the release's tag, or a mirror, not a
# compromised server; docs/install.md shows a verified install.
set -eu

# The base64 ed25519 public keys whose signature on a release is accepted,
# separated by spaces. They must equal go/internal/worker/update/keys.go's
# (a Go test checks).
release_keys="RTcvpj1c1pKuFi6EanZ4y1cbpRrYYjmCkUBvy7WM6ws="

base=${RO_DOWNLOAD_URL:-__RO_DOWNLOAD_URL__}
server=${RO_SERVER:-${base%/downloads}}

# Colour only on a terminal that has it, and not under NO_COLOR.
if [ -t 1 ] && [ -z "${NO_COLOR:-}" ] && [ "${TERM:-dumb}" != dumb ]; then
	c_bold=$(printf '\033[1m') c_green=$(printf '\033[32m') c_yellow=$(printf '\033[33m')
	c_cyan=$(printf '\033[36m') c_off=$(printf '\033[0m')
else
	c_bold= c_green= c_yellow= c_cyan= c_off=
fi
say() { printf '%s\n' "$*"; }
step() { printf '\n%s==>%s %s%s%s\n' "$c_cyan" "$c_off" "$c_bold" "$*" "$c_off"; }
ok() { printf '    %sok:%s %s\n' "$c_green" "$c_off" "$*"; }
warn() { printf '    %s!%s  %s\n' "$c_yellow" "$c_off" "$*"; }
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
case $agent in "" | claude-code | codex | opencode) ;; *) fail "--agent must be claude-code, codex or opencode, got $agent" ;; esac
if [ -n "$code" ] && [ -z "$join" ]; then
	fail "--code and --no-join do not go together"
fi

# The script itself arrives on stdin (curl | sh), so questions go to the
# terminal. With no terminal, the default answer is taken.
tty=
if (: </dev/tty) 2>/dev/null; then tty=1; fi
# Set once ro-worker is installed and can draw menus on this terminal.
ui=
# ask QUESTION DEFAULT(y|n): succeeds on yes.
ask() {
	if [ -n "$yes" ]; then return 0; fi
	if [ -z "$tty" ]; then [ "$2" = y ]; return; fi
	if [ -n "$ui" ]; then
		if [ "$2" = y ]; then d=yes; else d=no; fi
		rc=0
		"$dir/ro-worker" ui confirm --default "$d" "$1" </dev/null || rc=$?
		[ $rc != 130 ] || fail "cancelled"
		return $rc
	fi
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

# verify_signature DIR: check DIR/SHA256SUMS.sig, the base64 ed25519
# signature over "ro-release-v1\n<version>\n" and the exact bytes of
# DIR/SHA256SUMS (release.Verify's message), against release_keys. Returns
# 0 when a key verifies it, 1 when none does, and 2 when it can't be checked
# here (no OpenSSL 3).
verify_signature() {
	has openssl || return 2
	case $(openssl version 2>/dev/null) in "OpenSSL "[3-9]*) ;; *) return 2 ;; esac
	{ printf 'ro-release-v1\n%s\n' "$version" && cat "$1/SHA256SUMS"; } >"$1/signed" || return 1
	openssl base64 -d -A -in "$1/SHA256SUMS.sig" -out "$1/sig.bin" 2>/dev/null || return 1
	for k in $release_keys; do
		# A PEM public key is a fixed 12-byte header and the 32-byte key; the
		# header is a whole number of base64 groups, so its base64 is a prefix.
		printf -- '-----BEGIN PUBLIC KEY-----\nMCowBQYDK2VwAyEA%s\n-----END PUBLIC KEY-----\n' "$k" >"$1/key.pem"
		if openssl pkeyutl -verify -pubin -inkey "$1/key.pem" -rawin -in "$1/signed" -sigfile "$1/sig.bin" >/dev/null 2>&1; then
			return 0
		fi
	done
	return 1
}

# fetch_release DIR: download this release into DIR, check SHA256SUMS
# against its signature and the tarball against SHA256SUMS, and unpack it.
# Sets version and pkg; the binaries are then in DIR/$pkg.
fetch_release() {
	version=${RO_VERSION:-$(curl -fsSL "$base/LATEST")} || fail "cannot read $base/LATEST"
	case $version in v[0-9]*) ;; *) fail "unexpected version '$version'" ;; esac
	pkg=remote-orchestrator_${version}_${os}_${arch}
	curl -fsSL -o "$1/$pkg.tar.gz" "$base/$version/$pkg.tar.gz" || fail "download failed: $base/$version/$pkg.tar.gz"
	curl -fsSL -o "$1/SHA256SUMS" "$base/$version/SHA256SUMS" || fail "cannot read SHA256SUMS"
	if [ "${RO_SKIP_SIGNATURE:-}" = 1 ]; then
		warn "RO_SKIP_SIGNATURE=1: the release's signature is not checked"
	else
		curl -fsSL -o "$1/SHA256SUMS.sig" "$base/$version/SHA256SUMS.sig" ||
			fail "cannot read $version's signature (SHA256SUMS.sig); RO_SKIP_SIGNATURE=1 installs without it"
		rc=0
		verify_signature "$1" || rc=$?
		case $rc in
		0) ;;
		2)
			[ "$(id -u)" != 0 ] || fail "cannot check the release's signature: it needs OpenSSL 3, and as root the install stops without it (RO_SKIP_SIGNATURE=1 overrides)"
			warn "cannot check the release's signature (it needs OpenSSL 3); relying on the checksum alone"
			;;
		*) fail "signature check failed: $version's SHA256SUMS is not signed by a release key" ;;
		esac
	fi
	want=$(awk -v f="$pkg.tar.gz" '$2 == f { print $1 }' "$1/SHA256SUMS")
	[ -n "$want" ] || fail "$pkg.tar.gz is not in SHA256SUMS"
	if has sha256sum; then
		got=$(sha256sum "$1/$pkg.tar.gz" | awk '{print $1}')
	else
		got=$(shasum -a 256 "$1/$pkg.tar.gz" | awk '{print $1}')
	fi
	[ "$got" = "$want" ] || fail "checksum mismatch for $pkg.tar.gz"
	tar -xzf "$1/$pkg.tar.gz" -C "$1"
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
	# Supervised agents run as another user, ro-run, which only root can
	# create (D-049). Before linger starts the user's service manager, so the
	# worker starts in the run group. ro-worker does it, from a copy root
	# downloaded and checked: never one the user could have replaced.
	step "Setting up the user supervised agents run as"
	has sudo || pkg_install sudo >/dev/null 2>&1 || true
	rtmp=$(mktemp -d)
	fetch_release "$rtmp"
	rc=0
	out=$("$rtmp/$pkg/ro-worker" setup-run-user --worker-user "$user" 2>&1) || rc=$?
	rm -rf "$rtmp"
	if [ $rc = 0 ]; then
		[ -z "$out" ] || say "$out" | sed 's/^/  /'
		ok "supervised agents run as ro-run, apart from $user's files and sign-ins"
	else
		case $out in
		*"unknown command"*) warn "this release cannot set up the run user yet" ;;
		*) say "$out" | sed 's/^/    /' ;;
		esac
		warn "the worker works without it; supervised runs wait until: sudo ro-worker setup-run-user --worker-user $user"
	fi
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

if [ -n "${RO_INSTALL_DIR:-}" ]; then
	dir=$RO_INSTALL_DIR
elif [ "$(id -u)" = 0 ]; then
	dir=/usr/local/bin
else
	dir=$HOME/.local/bin
fi

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
fetch_release "$tmp"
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
if [ -n "$tty" ] && [ -z "$yes" ] && "$dir/ro-worker" ui check </dev/null >/dev/null 2>&1; then
	ui=1
fi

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

# ---- the agent ----

# Where the agents' own installers put their CLIs; on PATH here and in
# worker.env, so the service finds them too.
add_agent_paths() {
	for d in "$HOME/.local/bin" "$HOME/.opencode/bin"; do
		[ -d "$d" ] || continue
		case ":$PATH:" in *":$d:"*) ;; *) PATH=$d:$PATH ;; esac
	done
}
add_agent_paths

agent_cli() {
	case $1 in
	claude-code) echo claude ;;
	codex) echo codex ;;
	opencode) echo opencode ;;
	esac
}
agent_title() {
	case $1 in
	claude-code) echo "Claude Code" ;;
	codex) echo "Codex" ;;
	opencode) echo "OpenCode" ;;
	esac
}
agent_installer() {
	case $1 in
	claude-code) echo "Anthropic's installer (claude.ai/install.sh)" ;;
	codex) echo "npm (@openai/codex)" ;;
	opencode) echo "OpenCode's installer (opencode.ai/install)" ;;
	esac
}

# The agent's own sign-in happens once on this machine; the dashboard then
# opens straight into a working agent. Credentials stay with the agent. Only
# stored credentials count: a key exported in this shell does not reach the
# service, which starts the agent with worker.env's environment.
signed_in() {
	case $1 in
	claude-code) [ -s "$HOME/.claude/.credentials.json" ] ||
		grep -q '"oauthAccount"' "$HOME/.claude.json" 2>/dev/null ;;
	codex) [ -s "${CODEX_HOME:-$HOME/.codex}/auth.json" ] ;;
	# Each stored provider has a "type" (api, oauth). OpenCode also runs
	# with none, on its free models.
	opencode) grep -q '"type"' "${XDG_DATA_HOME:-$HOME/.local/share}/opencode/auth.json" 2>/dev/null ;;
	esac
}

# agent_status NAME: one line for the menu.
agent_status() {
	if has "$(agent_cli "$1")"; then
		if signed_in "$1"; then
			printf '%s✓ installed, signed in%s' "$c_green" "$c_off"
		else
			printf '%s! installed, not signed in%s' "$c_yellow" "$c_off"
		fi
	elif [ "$1" = codex ] && ! has npm; then
		printf '%s! not installed (needs npm)%s' "$c_yellow" "$c_off"
	else
		printf '%s↓ not installed: installs now%s' "$c_cyan" "$c_off"
	fi
}

# install_agent NAME: run the agent's own installer. Each is downloaded in
# full before it runs, never piped: a truncated download must not run half
# a script.
install_agent() {
	log=$tmp/agent-install.log
	say "    installing $(agent_title "$1") with $(agent_installer "$1") ..."
	rc=0
	case $1 in
	claude-code)
		curl -fsSL -o "$tmp/agent-install.sh" https://claude.ai/install.sh >"$log" 2>&1 &&
			bash "$tmp/agent-install.sh" >>"$log" 2>&1 || rc=1 ;;
	opencode)
		curl -fsSL -o "$tmp/agent-install.sh" https://opencode.ai/install >"$log" 2>&1 &&
			bash "$tmp/agent-install.sh" >>"$log" 2>&1 || rc=1 ;;
	codex)
		if ! has npm; then
			echo "npm is not installed" >"$log"
			rc=1
		else
			# Into ~/.local, which needs no sudo.
			npm install -g --prefix "$HOME/.local" @openai/codex >"$log" 2>&1 || rc=1
		fi ;;
	esac
	add_agent_paths
	if [ $rc = 0 ] && has "$(agent_cli "$1")"; then
		ok "$(agent_title "$1") installed"
		return 0
	fi
	warn "installing $(agent_title "$1") failed:"
	tail -n 5 "$log" 2>/dev/null | sed 's/^/       /'
	return 1
}

# pick_agent DEFAULT: ask which agent to run; prints its name.
pick_agent() {
	if [ -n "$ui" ]; then
		rc=0
		"$dir/ro-worker" ui choose --title "Which agent should this worker run?" --default "$1" \
			"claude-code=$(printf '%-12s %s' "Claude Code" "$(agent_status claude-code)")" \
			"codex=$(printf '%-12s %s' "Codex" "$(agent_status codex)")" \
			"opencode=$(printf '%-12s %s' "OpenCode" "$(agent_status opencode)")" </dev/null || rc=$?
		[ $rc != 130 ] || fail "cancelled"
		# Anything else the menu could not do, the plain prompt below asks.
		[ $rc != 0 ] || return 0
	fi
	{
		printf '    ?  Which agent should this worker run?\n'
		i=1
		for a in claude-code codex opencode; do
			printf '       %s) %-12s %s\n' $i "$(agent_title $a)" "$(agent_status $a)"
			i=$((i + 1))
		done
	} >/dev/tty
	case $1 in claude-code) n=1 ;; codex) n=2 ;; opencode) n=3 ;; esac
	while :; do
		printf '       Choose [%s]: ' "$n" >/dev/tty
		read -r answer </dev/tty || fail "cancelled"
		case ${answer:-$n} in
		1) echo claude-code; return ;;
		2) echo codex; return ;;
		3) echo opencode; return ;;
		esac
	done
}

detected=
for a in claude-code codex opencode; do
	if has "$(agent_cli $a)"; then detected=$a; break; fi
done
picked=
if [ -z "$agent" ] && [ -n "$tty" ] && [ -z "$yes" ]; then
	# pick_agent runs in a subshell: its fail has already said why.
	agent=$(pick_agent "${detected:-claude-code}") || exit 1
	picked=1
elif [ -z "$agent" ]; then
	agent=$detected
	if [ -z "$agent" ] && [ -n "$yes" ]; then agent=claude-code; fi
fi
[ -n "$agent" ] || fail "install an agent CLI first: Claude Code (https://claude.ai/install.sh), Codex (npm i -g @openai/codex) or OpenCode (https://opencode.ai/install), then run this command again; or run it on a terminal to choose one"
cli=$(agent_cli "$agent")
if ! has "$cli"; then
	# Installing software nobody asked for needs a yes: choosing it in the
	# menu, answering the question, or --yes.
	warn "$(agent_title "$agent") is not installed ($cli is not on PATH)"
	if [ -n "$picked" ] || { { [ -n "$tty" ] || [ -n "$yes" ]; } &&
		ask "Install $(agent_title "$agent") now, with $(agent_installer "$agent")?" y; }; then
		install_agent "$agent" || fail "install $(agent_title "$agent") yourself, then run this command again"
	else
		fail "--agent $agent needs the $cli command on PATH"
	fi
fi
ok "agent: $agent ($(command -v "$cli"))"

if signed_in "$agent"; then
	ok "$cli is signed in"
else
	warn "$cli has not been signed in on this machine yet"
	if [ -n "$tty" ] && [ -z "$yes" ] && ask "Sign in to $cli now? (it opens here; follow its login link, then exit it)" y; then
		case $agent in
		claude-code) say "    Starting claude: choose a login method, open the link it shows, then type /exit." ; claude </dev/tty >/dev/tty 2>&1 || true ;;
		codex) codex login </dev/tty >/dev/tty 2>&1 || true ;;
		opencode) opencode auth login </dev/tty >/dev/tty 2>&1 || true ;;
		esac
		if signed_in "$agent"; then ok "$cli is signed in"; else warn "still not signed in; the dashboard terminal will show $cli's login prompt instead"; fi
	else
		case $agent in opencode) how="opencode auth login" ;; *) how=$cli ;; esac
		warn "sign in later by running '$how' once on this machine, or from the dashboard terminal"
	fi
fi

# ---- AI usage (D-053, D-058) ---------------------------------------------------

# The worker reads each agent's usage today from the files the agent writes,
# and Codex's plan limits from its own files, as numbers only. CodeBurn adds
# Claude Code's plan limits (5-hour, weekly). It is optional, and installing
# software nobody asked for needs a yes: only a terminal answer installs it
# (not --yes), and only where npm already is. install.sh never installs Node.
codeburn_version=0.9.27
if has codeburn; then
	ok "AI usage: CodeBurn is installed; the dashboard shows Claude Code's plan limits too"
elif [ -n "$tty" ] && [ -z "$yes" ] && has npm &&
	ask "Show Claude Code's plan limits (5-hour, weekly) in the dashboard? This installs CodeBurn $codeburn_version with npm" n; then
	log=$tmp/codeburn-install.log
	# Into ~/.local, which needs no sudo.
	if npm install -g --prefix "$HOME/.local" "codeburn@$codeburn_version" >"$log" 2>&1; then
		add_agent_paths
		ok "CodeBurn $codeburn_version installed"
	else
		warn "installing CodeBurn failed (usage still shows, without Claude Code's plan limits):"
		tail -n 5 "$log" 2>/dev/null | sed 's/^/       /'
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
# An agent already running in ro-main keeps running (D-035): tmux records
# which agent it is, and the worker announces that. The agent chosen here
# applies the next time ro-main starts.
running_agent=
if has tmux && tmux has-session -t '=ro-main' 2>/dev/null; then
	running_agent=$(tmux show-options -t '=ro-main:' -qv @ro_agent 2>/dev/null || true)
	[ -n "$running_agent" ] || running_agent="the agent it was started with"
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
	# The worker updates itself from here (D-033); RO_AUTO_UPDATE=off stops it.
	echo "RO_DOWNLOAD_URL=$base"
	echo "RO_AGENT=$agent"
	echo "RO_TMUX_SESSION=ro-main"
	echo "RO_WORKSPACE_DIR=$HOME/ro-workspace"
	# More agents can be started from the dashboard, each in a folder under
	# this root, one agent per folder (D-035).
	echo "# RO_PROJECTS_DIR=$HOME"
	echo "# RO_MAX_TERMINALS=4"
	# AI usage is read from the agents' own files; CodeBurn (npm install -g
	# codeburn@0.9.27) adds Claude Code's plan limits. RO_USAGE=off reads
	# nothing, RO_USAGE_QUOTA=off skips the plan limits, RO_USAGE_READER=codeburn
	# reads it all with CodeBurn as before and =native never runs CodeBurn.
	echo "# RO_USAGE=off"
	echo "# RO_USAGE_QUOTA=off"
	echo "# RO_USAGE_READER=auto"
	[ -n "$name" ] && echo "RO_WORKER_DISPLAY_NAME=$name"
	case ":$PATH:" in *":$dir:"*) echo "PATH=$PATH" ;; *) echo "PATH=$dir:$PATH" ;; esac
} >"$env_file"
umask 022
# Installing by hand is a fresh start: versions that failed to start before
# may be tried again.
rm -f "$cfg/worker/update.json"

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
if [ -n "$running_agent" ] && [ "$running_agent" != "$agent" ]; then
	say "  Agent:      the running terminal keeps $running_agent; $agent starts next time."
	say "              To switch now: dashboard -> the worker -> its tab's menu -> Change agent"
fi
say "  Dashboard:  $server  -> sign in -> Workers -> open its terminal"
say "  More:       start more agents from the worker's page (+ Agent), each in its own folder"
say "  Logs:       journalctl --user -u ro-worker -f"
say "  Stop:       systemctl --user stop ro-worker"
if [ "$linger" != yes ]; then
	say
	say "  It stops when you log out. To keep it running:  sudo loginctl enable-linger $(id -un)"
fi
