#!/bin/sh
# Install ro and ro-worker from this deployment's download server and,
# given a join code, join this machine as a worker and start it.
#
#   curl -fsSL __RO_DOWNLOAD_URL__/install.sh | sh
#   curl -fsSL __RO_DOWNLOAD_URL__/install.sh | sh -s -- --code XXXX-XXXX
#
# Options (after `sh -s --`):
#   --code XXXX-XXXX  the code from the dashboard's "Add worker": join and
#                     start the worker. Without it, only the binaries are
#                     installed.
#   --agent NAME      claude-code or codex (default: whichever is installed,
#                     claude-code first)
#   --name NAME       the worker's display name (default: the host name)
#   --no-start        join, but do not install or start the service
#
# Settings (environment):
#   RO_VERSION      a version such as v0.1.0 (default: the server's LATEST)
#   RO_INSTALL_DIR  where the binaries go (default: /usr/local/bin as root,
#                   ~/.local/bin otherwise)
#   RO_SERVER       the dashboard URL to join (default: this server)
#
# The tarball is checked against the release's SHA256SUMS before anything is
# installed. Both come from the same server, so this catches a broken or
# altered download in transit, not a compromised server.
set -eu

base=${RO_DOWNLOAD_URL:-__RO_DOWNLOAD_URL__}
server=${RO_SERVER:-${base%/downloads}}

fail() { echo "install: $*" >&2; exit 1; }
need() { command -v "$1" >/dev/null 2>&1 || fail "needs $1"; }

code= agent= name= start=1
while [ $# -gt 0 ]; do
	case $1 in
	--code) [ $# -ge 2 ] || fail "--code needs a value"; code=$2; shift 2 ;;
	--code=*) code=${1#*=}; shift ;;
	--agent) [ $# -ge 2 ] || fail "--agent needs a value"; agent=$2; shift 2 ;;
	--agent=*) agent=${1#*=}; shift ;;
	--name) [ $# -ge 2 ] || fail "--name needs a value"; name=$2; shift 2 ;;
	--name=*) name=${1#*=}; shift ;;
	--no-start) start=; shift ;;
	*) fail "unknown option $1 (see the top of install.sh)" ;;
	esac
done
case $agent in "" | claude-code | codex) ;; *) fail "--agent must be claude-code or codex, got $agent" ;; esac
if [ -n "$code" ] && [ "$(id -u)" = 0 ] && [ -z "${RO_ALLOW_ROOT:-}" ]; then
	# The agent runs as the worker's user: as root, a prompt could do anything.
	fail "do not join as root; run this as the user the agent should run as (RO_ALLOW_ROOT=1 overrides)"
fi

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

echo "Downloading $pkg"
curl -fsSL -o "$tmp/$pkg.tar.gz" "$base/$version/$pkg.tar.gz" || fail "download failed: $base/$version/$pkg.tar.gz"
curl -fsSL -o "$tmp/SHA256SUMS" "$base/$version/SHA256SUMS" || fail "cannot read SHA256SUMS"

want=$(awk -v f="$pkg.tar.gz" '$2 == f { print $1 }' "$tmp/SHA256SUMS")
[ -n "$want" ] || fail "$pkg.tar.gz is not in SHA256SUMS"
if command -v sha256sum >/dev/null 2>&1; then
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

echo "Installed ro and ro-worker $version in $dir"
case ":$PATH:" in *":$dir:"*) ;; *) echo "Add $dir to your PATH." ;; esac
command -v tmux >/dev/null 2>&1 || echo "ro-worker runs the agent in tmux: install tmux too (e.g. sudo apt install tmux)."

if [ -z "$code" ]; then
	echo
	echo "Next: on the dashboard, Add worker, then run:"
	echo "  curl -fsSL $base/install.sh | sh -s -- --code XXXX-XXXX"
	exit 0
fi

# ---- join ------------------------------------------------------------------

if [ -z "$agent" ]; then
	if command -v claude >/dev/null 2>&1; then
		agent=claude-code
	elif command -v codex >/dev/null 2>&1; then
		agent=codex
	else
		agent=claude-code
		echo "Neither claude nor codex is on PATH: install one and sign in before using the terminal."
	fi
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

echo "Joining $server as a $agent worker"
(set -a && . "$env_file" && set +a && RO_LOG_LEVEL=warn "$dir/ro-worker" join --server "$server" --code "$code" >/dev/null) ||
	fail "join failed (a code works once and expires; get a new one from Add worker)"

# ---- start -----------------------------------------------------------------

run_cmd="set -a; . $env_file; set +a; $dir/ro-worker"
if [ -z "$start" ]; then
	echo "Joined. Start the worker with: $run_cmd"
	exit 0
fi
if [ "$os" != linux ] || ! systemctl --user show-environment >/dev/null 2>&1; then
	echo "Joined. No systemd user session here, so start the worker yourself, e.g. in tmux:"
	echo "  $run_cmd"
	exit 0
fi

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
systemctl --user daemon-reload
systemctl --user enable --now ro-worker.service
sleep 2
if systemctl --user is-active --quiet ro-worker.service; then
	echo "The worker is running. Open the dashboard to see it: $server"
else
	echo "The worker did not stay up. See: journalctl --user -u ro-worker -n 50"
fi
echo "Logs: journalctl --user -u ro-worker -f    Stop: systemctl --user stop ro-worker"
if [ "$(loginctl show-user "$(id -un)" -p Linger --value 2>/dev/null)" != yes ]; then
	echo "To keep it running after you log out: sudo loginctl enable-linger $(id -un)"
fi
