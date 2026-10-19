#!/usr/bin/env bash
# Install the in-house CI on this host (D-036; design:
# docs/superpowers/specs/2026-10-18-in-house-ci-design.md). Run as root from
# a checkout of main; on the first run it reads the GitHub token on stdin:
#
#   sudo bash infra/ci/install.sh
#
# It creates the users ro-ci (holds the token, posts statuses) and ro-ci-run
# (runs a commit's code; no token), installs pinned toolchains under
# /opt/ro-ci/toolchain, starts the CI Postgres container, builds ro-ci,
# writes the one sudo rule, and starts ro-ci.service. Running it again
# updates the toolchains, the binary and the unit, and keeps the token.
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

say "ro-ci and ro-ci-check"
install -d -m 0755 "$OPT/bin"
build=$(mktemp -d)
# Built with the pinned Go, as root, from this checkout; nothing is cached.
(cd "$REPO/go" && env -i PATH="$TOOLCHAIN/bin:/usr/bin:/bin" HOME="$build" GOCACHE="$build/cache" \
	GOPATH="$build/gopath" GOTOOLCHAIN=local CGO_ENABLED=0 \
	"$TOOLCHAIN/bin/go" build -trimpath -o "$build/ro-ci" ./cmd/ro-ci)
install -m 0755 -o root -g root "$build/ro-ci" "$OPT/bin/ro-ci"
install -m 0755 -o root -g root "$REPO/infra/ci/ro-ci-check" "$OPT/bin/ro-ci-check"
rm -rf "$build"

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
	docker run -d --name "$PG" --restart unless-stopped \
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
for _ in $(seq 10); do systemctl is-active --quiet ro-ci && break; sleep 1; done
systemctl is-active --quiet ro-ci || { systemctl --no-pager --lines=20 status ro-ci >&2 || true; echo "FAIL: ro-ci is not running" >&2; exit 1; }
say "done: ro-ci is checking. Follow it with: journalctl -fu ro-ci"
