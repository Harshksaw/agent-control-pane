#!/usr/bin/env bash
# Install a built release through install.sh from a local web server and check
# the installed binaries report the version. Used by CI before publishing.
#
#   scripts/release/smoke.sh v0.1.0 dist
set -euo pipefail

version=${1:?usage: smoke.sh <version> [out dir]}
out=$(cd "${2:-dist}" && pwd)
root=$(cd "$(dirname "$0")/../.." && pwd)
work=$(mktemp -d)
pid=
trap '[ -n "$pid" ] && kill "$pid" 2>/dev/null; rm -rf "$work"' EXIT

mkdir -p "$work/www"
cp -r "$out/$version" "$work/www/"
echo "$version" >"$work/www/LATEST"
port=$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1])')
python3 -m http.server "$port" --bind 127.0.0.1 --directory "$work/www" >/dev/null 2>&1 &
pid=$!
for _ in $(seq 50); do curl -fs "http://127.0.0.1:$port/LATEST" >/dev/null && break; sleep 0.1; done

# A signed release is installed with its signature checked (D-084); an
# unsigned build (smoke.sh run by hand) skips the check.
if [ -e "$out/$version/SHA256SUMS.sig" ]; then
	signed=1
else
	signed=
	export RO_SKIP_SIGNATURE=1
	echo "note: $version is not signed yet; installing without the signature check"
fi

RO_DOWNLOAD_URL=http://127.0.0.1:$port RO_INSTALL_DIR=$work/bin sh "$out/install.sh" --no-join >"$work/install.log"
for b in ro ro-worker; do
	got=$("$work/bin/$b" version)
	case $got in *"$version"*) echo "ok: $b version -> $got" ;; *) echo "FAIL: $b version -> $got, want $version" >&2; exit 1 ;; esac
done

# A tampered tarball must be refused.
tgz=$(ls "$work/www/$version/"*linux_"$(go env GOARCH)".tar.gz)
printf 'x' >>"$tgz"
if RO_DOWNLOAD_URL=http://127.0.0.1:$port RO_INSTALL_DIR=$work/bin2 sh "$out/install.sh" --no-join >"$work/bad.log" 2>&1; then
	echo "FAIL: install.sh accepted a tampered tarball" >&2
	exit 1
fi
grep -q "checksum mismatch" "$work/bad.log" || { echo "FAIL: tampered tarball refused for another reason:" >&2; cat "$work/bad.log" >&2; exit 1; }
echo "ok: tampered tarball refused"

# A tampered tarball with SHA256SUMS rewritten to match must be refused by
# the signature.
if [ -n "$signed" ]; then
	(cd "$work/www/$version" && sha256sum -- *.tar.gz >SHA256SUMS)
	if RO_DOWNLOAD_URL=http://127.0.0.1:$port RO_INSTALL_DIR=$work/bin3 sh "$out/install.sh" --no-join >"$work/resummed.log" 2>&1; then
		echo "FAIL: install.sh accepted SHA256SUMS that the release key did not sign" >&2
		exit 1
	fi
	grep -q "signature check failed" "$work/resummed.log" || { echo "FAIL: re-summed release refused for another reason:" >&2; cat "$work/resummed.log" >&2; exit 1; }
	echo "ok: re-summed release refused by its signature"
fi
