#!/usr/bin/env bash
# Install CodeBurn's dashboard and its Netdata feed as user units of the
# current user (D-052). No root needed; the user must have lingering on
# (`loginctl show-user "$USER" -p Linger`). Re-running it is safe.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
version=0.9.27

command -v codeburn >/dev/null && [ "$(codeburn --version)" = "$version" ] \
	|| npm install -g "codeburn@$version"

mkdir -p "$HOME/.local/bin" "$HOME/.config/systemd/user"
install -m 0755 "$here/codeburn-statsd" "$HOME/.local/bin/codeburn-statsd"
# The units name the folder that holds node and codeburn (nvm puts it
# under a versioned path).
bin=$(dirname "$(command -v codeburn)")
for unit in codeburn-web.service codeburn-statsd.service; do
	sed "s#@NODE_BIN@#$bin#g" "$here/$unit" >"$HOME/.config/systemd/user/$unit"
done
install -m 0644 "$here/codeburn-statsd.timer" "$HOME/.config/systemd/user/"
systemctl --user daemon-reload
systemctl --user enable --now codeburn-web.service codeburn-statsd.timer
systemctl --user start codeburn-statsd.service
systemctl --user --no-pager status codeburn-web.service | head -3
