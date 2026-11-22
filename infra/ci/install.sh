#!/usr/bin/env bash
# Install the in-house CI on this host (D-036; design:
# docs/superpowers/specs/2026-10-18-in-house-ci-design.md). Run as root from
# a checkout of main; on the first run it reads the GitHub token on stdin:
#
#   sudo RO_HOST=cockpit.harshsaw.ca bash infra/ci/install.sh
#
# It creates the users ro-ci (holds the token, posts statuses) and ro-ci-run
# (runs a commit's code; no token), installs pinned toolchains under
# /opt/ro-ci/toolchain, starts the CI Postgres container, builds ro-ci,
# writes the one sudo rule, and starts ro-ci.service. For releases it sets
# up ro-release (the downloads, a signing key made here, ro-release.service)
# and the root path unit that deploys what ro-release asks for. Running it
# again updates the toolchains, binaries and units, and keeps the token and
# the key.
set -euo pipefail

# Pinned. A new version must not turn an unrelated commit red: bump on
# purpose, and expect to fix what the new one finds.
GO_VERSION=1.26.9
NODE_VERSION=22.23.3
UV_VERSION=0.9.28
BUF_VERSION=1.73.0
TASK_VERSION=3.54.0
GOLANGCI_VERSION=2.14.0
TOOLS=${RO_CI_TOOLS:-go node uv buf task golangci-lint}

ETC=${RO_CI_ETC:-/etc/ro-ci}
OPT=${RO_CI_OPT:-/opt/ro-ci}
STATE=${RO_CI_STATE:-/var/lib/ro-ci}
RUN_HOME=${RO_CI_RUN_HOME:-/var/lib/ro-ci-run}
UNIT_DIR=${RO_CI_UNIT_DIR:-/etc/systemd/system}
SUDOERS=${RO_CI_SUDOERS:-/etc/sudoers.d/ro-ci}
RELEASE_STATE=${RO_RELEASE_STATE:-/var/lib/ro-release}
RELEASE_ETC=${RO_RELEASE_ETC:-/etc/ro-release}
DOWNLOADS=${RO_RELEASE_DOWNLOADS:-/var/www/ro-downloads}
DEPLOY_STATE=${RO_DEPLOY_STATE:-/var/lib/ro-deploy}
DEPLOY_ETC=${RO_DEPLOY_ETC:-/etc/remote-orchestrator}
SBIN=${RO_CI_SBIN:-/usr/local/sbin}
HOST=${RO_HOST:?set RO_HOST to the dashboard host name, e.g. cockpit.harshsaw.ca}
PG=ro-ci-postgres
PG_PORT=5434
REPO=$(cd "$(dirname "$0")/../.." && pwd)
TOOLCHAIN=$OPT/toolchain

[ "$(id -u)" = 0 ] || { echo "run with sudo" >&2; exit 1; }
say() { printf '\n== %s\n' "$*"; }

case $(uname -m) in
aarch64 | arm64) goarch=arm64 nodearch=arm64 triple=aarch64-unknown-linux-gnu bufarch=aarch64 ;;
x86_64 | amd64) goarch=amd64 nodearch=x64 triple=x86_64-unknown-linux-gnu bufarch=x86_64 ;;
*) echo "unsupported architecture $(uname -m)" >&2; exit 1 ;;
esac

# fetch URL FILE SUMS_URL [NAME]: download URL to FILE and check it against
# the line for NAME (default: FILE's name) in the published SUMS_URL.
fetch() {
	local url=$1 file=$2 sums_url=$3 name=${4:-$(basename "$2")} want got
	curl -fsSL --retry 3 -o "$file" "$url"
	want=$(curl -fsSL --retry 3 "$sums_url" | awk -v n="$name" '$2 == n || $2 == "*" n || (NF == 1) { print $1; exit }')
	got=$(sha256sum "$file" | cut -d' ' -f1)
	if [ -z "$want" ] || [ "$want" != "$got" ]; then
		echo "checksum mismatch for $name: published '${want:-none}', got $got" >&2
		return 1
	fi
}

# install_tool NAME VERSION: unpack into $TOOLCHAIN/NAME-VERSION once, then
# point $TOOLCHAIN/bin at its programs.
install_tool() {
	local name=$1 version=$2 dest=$TOOLCHAIN/$1-$2 tmp
	if [ ! -d "$dest" ]; then
		say "toolchain: $name $version"
		tmp=$(mktemp -d)
		mkdir -p "$tmp/out"
		case $name in
		go)
			# go.dev publishes each file's sha256 in its JSON index.
			curl -fsSL --retry 3 -o "$tmp/go.tgz" "https://go.dev/dl/go$version.linux-$goarch.tar.gz"
			local want
			want=$(curl -fsSL --retry 3 "https://go.dev/dl/?mode=json&include=all" |
				python3 -c 'import json,sys; f=sys.argv[1]; print(next(x["sha256"] for r in json.load(sys.stdin) for x in r["files"] if x["filename"]==f))' \
					"go$version.linux-$goarch.tar.gz")
			[ "$want" = "$(sha256sum "$tmp/go.tgz" | cut -d' ' -f1)" ] || { echo "checksum mismatch for go" >&2; return 1; }
			tar -xzf "$tmp/go.tgz" -C "$tmp/out" --strip-components=1
			;;
		node)
			fetch "https://nodejs.org/dist/v$version/node-v$version-linux-$nodearch.tar.xz" "$tmp/node-v$version-linux-$nodearch.tar.xz" \
				"https://nodejs.org/dist/v$version/SHASUMS256.txt"
			tar -xJf "$tmp/node-v$version-linux-$nodearch.tar.xz" -C "$tmp/out" --strip-components=1
			;;
		uv)
			fetch "https://github.com/astral-sh/uv/releases/download/$version/uv-$triple.tar.gz" "$tmp/uv-$triple.tar.gz" \
				"https://github.com/astral-sh/uv/releases/download/$version/uv-$triple.tar.gz.sha256"
			mkdir -p "$tmp/out/bin"
			tar -xzf "$tmp/uv-$triple.tar.gz" -C "$tmp/out/bin" --strip-components=1
			;;
		buf)
			fetch "https://github.com/bufbuild/buf/releases/download/v$version/buf-Linux-$bufarch" "$tmp/buf-Linux-$bufarch" \
				"https://github.com/bufbuild/buf/releases/download/v$version/sha256.txt"
			install -D -m 0755 "$tmp/buf-Linux-$bufarch" "$tmp/out/bin/buf"
			;;
		task)
			fetch "https://github.com/go-task/task/releases/download/v$version/task_linux_$goarch.tar.gz" "$tmp/task_linux_$goarch.tar.gz" \
				"https://github.com/go-task/task/releases/download/v$version/task_checksums.txt"
			mkdir -p "$tmp/out/bin"
			tar -xzf "$tmp/task_linux_$goarch.tar.gz" -C "$tmp/out/bin" task
			;;
		golangci-lint)
			fetch "https://github.com/golangci/golangci-lint/releases/download/v$version/golangci-lint-$version-linux-$goarch.tar.gz" \
				"$tmp/golangci-lint-$version-linux-$goarch.tar.gz" \
				"https://github.com/golangci/golangci-lint/releases/download/v$version/golangci-lint-$version-checksums.txt"
			mkdir -p "$tmp/out/bin"
			tar -xzf "$tmp/golangci-lint-$version-linux-$goarch.tar.gz" -C "$tmp/out/bin" --strip-components=1 \
				"golangci-lint-$version-linux-$goarch/golangci-lint"
			;;
		esac
		chown -R root:root "$tmp/out"
		chmod -R go-w "$tmp/out"
		mkdir -p "$TOOLCHAIN"
		mv "$tmp/out" "$dest"
		rm -rf "$tmp"
	fi
	mkdir -p "$TOOLCHAIN/bin"
	local program
	for program in "$dest"/bin/*; do
		ln -sfn "$program" "$TOOLCHAIN/bin/$(basename "$program")"
	done
}

say "users ro-ci and ro-ci-run (no password, not in sudo, docker or adm)"
getent group ro-gh >/dev/null || groupadd --system ro-gh
for u in ro-ci ro-ci-run; do
	home=$STATE
	[ "$u" = ro-ci-run ] && home=$RUN_HOME
	id "$u" >/dev/null 2>&1 || useradd --system --user-group --home-dir "$home" --shell /usr/sbin/nologin "$u"
	passwd -l "$u" >/dev/null
done
# ro-ci reads the token (ro-gh) and shares the mirror with ro-ci-run.
usermod -a -G ro-gh,ro-ci-run ro-ci
# The mirror and logs: setgid, so what ro-ci writes stays readable by
# ro-ci-run, which only reads it.
install -d -m 2750 -o ro-ci -g ro-ci-run "$STATE"
install -d -m 0750 -o ro-ci -g ro-ci "$STATE/logs"
install -d -m 0750 -o ro-ci-run -g ro-ci-run "$RUN_HOME"
# ro-ci-check clones ro-ci's mirror as ro-ci-run, and git refuses a
# repository someone else owns. For a local clone git drops `git -c`
# settings before it starts upload-pack, so the mirror is trusted in
# ro-ci-run's own git config instead. Added once; other settings are kept.
gitconfig=$RUN_HOME/.gitconfig
trusted=$(git config --file "$gitconfig" --get-all safe.directory 2>/dev/null || true)
grep -qxF "$STATE/repo.git" <<<"$trusted" || git config --file "$gitconfig" --add safe.directory "$STATE/repo.git"
chown ro-ci-run:ro-ci-run "$gitconfig"

for tool in $TOOLS; do
	case $tool in
	go) install_tool go "$GO_VERSION" ;;
	node)
		install_tool node "$NODE_VERSION"
		# pnpm through corepack: the version is the one package.json names,
		# fetched into ro-ci-run's cache on first use.
		PATH="$TOOLCHAIN/bin:$PATH" "$TOOLCHAIN/bin/corepack" enable --install-directory "$TOOLCHAIN/bin" pnpm
		;;
	uv) install_tool uv "$UV_VERSION" ;;
	buf) install_tool buf "$BUF_VERSION" ;;
	task) install_tool task "$TASK_VERSION" ;;
	golangci-lint) install_tool golangci-lint "$GOLANGCI_VERSION" ;;
	*) echo "unknown tool $tool" >&2; exit 1 ;;
	esac
done

say "ro-ci, ro-ci-check and ro-release-build"
install -d -m 0755 "$OPT/bin"
build=$(mktemp -d)
trap 'rm -rf "$build"' EXIT
# Built with the pinned Go, as root, from this checkout; nothing is cached.
# go build stamps the commit by running git, and root's git refuses a
# checkout someone else owns. sudo's SUDO_UID would vouch for it, but env -i
# drops that, so the checkout is trusted here, for this build only.
for cmd in ro-ci ro-release-sign; do
	(cd "$REPO/go" && env -i PATH="$TOOLCHAIN/bin:/usr/bin:/bin" HOME="$build" GOCACHE="$build/cache" \
		GOPATH="$build/gopath" GOTOOLCHAIN=local CGO_ENABLED=0 \
		GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0=safe.directory GIT_CONFIG_VALUE_0="$REPO" \
		"$TOOLCHAIN/bin/go" build -trimpath -o "$build/$cmd" "./cmd/$cmd")
done
install -m 0755 -o root -g root "$build/ro-ci" "$OPT/bin/ro-ci"
install -m 0755 -o root -g root "$REPO/infra/ci/ro-ci-check" "$OPT/bin/ro-ci-check"
install -m 0755 -o root -g root "$REPO/infra/ci/ro-release-build" "$OPT/bin/ro-release-build"

say "the GitHub token"
install -d -m 0750 -o root -g ro-gh "$ETC"
if [ ! -s "$ETC/github-token" ]; then
	echo "Paste a fine-grained GitHub token for this repository only (Commit statuses: read and write;" >&2
	echo "Contents, Pull requests, Metadata: read), then press Enter:" >&2
	IFS= read -r token
	token=${token//[[:space:]]/}
	[ -n "$token" ] || { echo "no token given" >&2; exit 1; }
	umask 027
	printf '%s\n' "$token" >"$ETC/github-token"
	unset token
fi
chown root:ro-gh "$ETC/github-token"
chmod 0640 "$ETC/github-token"

say "CI Postgres: $PG on 127.0.0.1:$PG_PORT, data on tmpfs (never the ro_prod container)"
install -d -m 0755 "$OPT/postgres-init"
install -m 0644 "$REPO/infra/environments/local/postgres/init/01-test-database.sql" "$OPT/postgres-init/"
if ! docker inspect "$PG" >/dev/null 2>&1; then
	docker run -d --name "$PG" --restart unless-stopped --label org.remote-orchestrator.role=ci-postgres \
		-p "127.0.0.1:$PG_PORT:5432" --tmpfs /var/lib/postgresql/data \
		-e POSTGRES_USER=ro -e POSTGRES_PASSWORD=ro_dev_password -e POSTGRES_DB=remote_orchestrator \
		-v "$OPT/postgres-init:/docker-entrypoint-initdb.d:ro" \
		postgres:17-alpine >/dev/null
fi
for _ in $(seq 60); do
	docker exec "$PG" pg_isready -q -U ro -d remote_orchestrator_test && break
	sleep 1
done
docker exec "$PG" pg_isready -q -U ro -d remote_orchestrator_test || { echo "FAIL: $PG is not ready" >&2; exit 1; }

say "sudo: ro-ci may run ro-ci-check as ro-ci-run, and nothing else"
tmp=$(mktemp)
printf 'ro-ci ALL=(ro-ci-run) NOPASSWD: %s\n' "$OPT/bin/ro-ci-check" >"$tmp"
visudo -cqf "$tmp"
install -m 0440 -o root -g root "$tmp" "$SUDOERS"
rm -f "$tmp"

say "ro-ci.service"
install -m 0644 "$REPO/infra/ci/ro-ci.service" "$UNIT_DIR/ro-ci.service"
systemctl daemon-reload
systemctl enable --quiet ro-ci
systemctl restart ro-ci

say "releases: ro-release (owns the downloads; holds the signing key; no sudo)"
id ro-release >/dev/null 2>&1 || useradd --system --user-group --home-dir "$RELEASE_STATE" --shell /usr/sbin/nologin ro-release
usermod -a -G ro-gh ro-release
install -d -m 0750 -o ro-release -g ro-release "$RELEASE_STATE" "$RELEASE_STATE/logs"
install -d -m 0755 -o ro-release -g ro-release "$DOWNLOADS"
# Root's answers to ro-release. Made afresh: a folder left by D-033's
# retired ro-deploy user (or anything else) is not trusted, and a symlink
# here is removed, not followed.
rm -rf -- "$DEPLOY_STATE"
install -d -m 0755 -o root -g root "$DEPLOY_STATE"
install -d -m 0750 -o root -g ro-release "$RELEASE_ETC"
printf 'RO_RELEASE_DOWNLOAD_URL=https://%s/downloads\n' "$HOST" >"$RELEASE_ETC/release.env"
chmod 0644 "$RELEASE_ETC/release.env"
if [ ! -s "$RELEASE_ETC/signing.key" ]; then
	say "a new release signing key (made here; the GitHub one cannot be read back)"
	keys=$("$build/ro-release-sign" keygen)
	umask 027
	sed -n 's/^private[^:]*: *//p' <<<"$keys" >"$RELEASE_ETC/signing.key"
	sed -n 's/^public[^:]*: *//p' <<<"$keys" >"$RELEASE_ETC/signing.pub"
	unset keys
	[ -s "$RELEASE_ETC/signing.key" ] && [ -s "$RELEASE_ETC/signing.pub" ] || { echo "FAIL: keygen gave no key" >&2; exit 1; }
fi
chown root:ro-release "$RELEASE_ETC/signing.key"
chmod 0640 "$RELEASE_ETC/signing.key"
chmod 0644 "$RELEASE_ETC/signing.pub"
# Automatic releases (D-085): ro-release pushes the next patch tag with
# this deploy key, which the owner adds on GitHub with write access. Made
# once and kept.
if [ ! -s "$RELEASE_ETC/deploy-key" ]; then
	say "a new deploy key for automatic release tags"
	rm -f "$RELEASE_ETC/deploy-key" "$RELEASE_ETC/deploy-key.pub"
	ssh-keygen -q -t ed25519 -N '' -C "ro-release@$HOST" -f "$RELEASE_ETC/deploy-key"
fi
[ -s "$RELEASE_ETC/deploy-key.pub" ] || ssh-keygen -y -f "$RELEASE_ETC/deploy-key" >"$RELEASE_ETC/deploy-key.pub"
# root-owned and group-readable: ssh accepts a key its user does not own.
chown root:ro-release "$RELEASE_ETC/deploy-key"
chmod 0640 "$RELEASE_ETC/deploy-key"
chmod 0644 "$RELEASE_ETC/deploy-key.pub"
# GitHub's ssh host keys, from its API over HTTPS, so the push checks the
# host strictly. Kept as they were when GitHub cannot be reached.
known=$(mktemp)
if curl -fsSL --retry 3 https://api.github.com/meta |
	python3 -c 'import json,sys; [print("github.com " + k) for k in json.load(sys.stdin)["ssh_keys"]]' >"$known" &&
	[ -s "$known" ]; then
	install -m 0644 -o root -g root "$known" "$RELEASE_ETC/github_known_hosts"
else
	echo "WARN: could not read GitHub's ssh host keys; automatic release tags need $RELEASE_ETC/github_known_hosts" >&2
fi
rm -f "$known"
install -m 0755 -o root -g root "$REPO/infra/deploy/ro-deploy" "$SBIN/ro-deploy"
install -m 0755 -o root -g root "$REPO/infra/ci/ro-deploy-request" "$SBIN/ro-deploy-request"
# Shared with the deploy installer, which makes it root:root 0750 (CB6;
# root:ubuntu before): never change an existing one.
[ -d "$DEPLOY_ETC" ] || install -d -m 0750 -o root -g root "$DEPLOY_ETC"
[ -s "$DEPLOY_ETC/deploy.env" ] || printf 'RO_HOST=%s\n' "$HOST" >"$DEPLOY_ETC/deploy.env"
# The switch for deploying each green commit of main (D-040): on unless it
# says off. Added once, so it is there to find; an owner's value is kept.
if ! grep -q '^RO_DEPLOY_MAIN=' "$DEPLOY_ETC/deploy.env"; then
	# On a line of its own, even when the file does not end in a newline.
	[ -z "$(tail -c 1 "$DEPLOY_ETC/deploy.env")" ] || printf '\n' >>"$DEPLOY_ETC/deploy.env"
	printf 'RO_DEPLOY_MAIN=on\n' >>"$DEPLOY_ETC/deploy.env"
fi
chmod 0644 "$DEPLOY_ETC/deploy.env"
for unit in ro-release.service ro-deploy-request.path ro-deploy-request.service; do
	install -m 0644 "$REPO/infra/ci/$unit" "$UNIT_DIR/$unit"
done
systemctl daemon-reload
systemctl enable --quiet ro-release ro-deploy-request.path
systemctl restart ro-release ro-deploy-request.path

say "checks"
# The separation the design rests on: ro-ci can read the token and run a
# check as ro-ci-run; ro-ci-run cannot read the token.
runuser -u ro-ci -- test -r "$ETC/github-token" || { echo "FAIL: ro-ci cannot read the token" >&2; exit 1; }
if runuser -u ro-ci-run -- test -r "$ETC/github-token"; then
	echo "FAIL: ro-ci-run can read the token" >&2
	exit 1
fi
rc=0
runuser -u ro-ci -- sudo -n -u ro-ci-run "$OPT/bin/ro-ci-check" >/dev/null 2>&1 || rc=$?
[ "$rc" = 2 ] || { echo "FAIL: ro-ci cannot run ro-ci-check as ro-ci-run (exit $rc, want its usage exit 2)" >&2; exit 1; }
for key in signing.key deploy-key; do
	runuser -u ro-release -- test -r "$RELEASE_ETC/$key" || { echo "FAIL: ro-release cannot read $key" >&2; exit 1; }
	for u in ro-ci ro-ci-run; do
		if runuser -u "$u" -- test -r "$RELEASE_ETC/$key"; then
			echo "FAIL: $u can read $key" >&2
			exit 1
		fi
	done
done
for unit in ro-ci ro-release ro-deploy-request.path; do
	for _ in $(seq 10); do systemctl is-active --quiet "$unit" && break; sleep 1; done
	systemctl is-active --quiet "$unit" || { systemctl --no-pager --lines=20 status "$unit" >&2 || true; echo "FAIL: $unit is not running" >&2; exit 1; }
done
say "done: ro-ci is checking, and ro-release releases tags and deploys main once green (RO_DEPLOY_MAIN in $DEPLOY_ETC/deploy.env). Follow them with: journalctl -fu ro-ci -u ro-release"
cat <<EOF

The release signing key's public half (put it in go/internal/worker/update/keys.go
before the first release cut here; the GitHub key's private half is gone):

  $(cat "$RELEASE_ETC/signing.pub")

Copy $RELEASE_ETC/signing.key somewhere offline once: if this host is lost, a new
key means every worker needs one manual re-run.

Automatic releases (D-085): add this deploy key on GitHub once, under the
repository's Settings, Deploy keys, Add deploy key, with "Allow write access"
ticked. Until then, tags pushed by hand still release.

  $(cat "$RELEASE_ETC/deploy-key.pub")
EOF
