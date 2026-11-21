#!/usr/bin/env bash
# Build the release files for one version into <out>/<version>/:
#
#   remote-orchestrator_<version>_<os>_<arch>.tar.gz   ro, ro-worker (+ control-plane on linux)
#   install.sh                                         the installer, download URL filled in
#   SHA256SUMS                                         sha256 of every tarball and install.sh
#
# and a copy of the installer as <out>/install.sh, which is published as the
# latest. SHA256SUMS lists the installer so that its signature covers it: a
# verified install checks install.sh before running it (D-084).
# Runs the same on the VPS (infra/ci/ro-release-build, D-036) and on a laptop.
#
#   scripts/release/build.sh v0.1.0 https://cockpit.harshsaw.ca/downloads dist
set -euo pipefail

version=${1:?usage: build.sh <version, e.g. v0.1.0> <download url> [out dir]}
url=${2:?usage: build.sh <version> <download url, e.g. https://cockpit.harshsaw.ca/downloads> [out dir]}
out=${3:-dist}
case $version in v[0-9]*.[0-9]*.[0-9]*) ;; *) echo "version must look like v1.2.3 or v1.2.3-rc1, got $version" >&2; exit 1 ;; esac
case $url in https://*) ;; *) echo "download url must be https, got $url" >&2; exit 1 ;; esac

root=$(cd "$(dirname "$0")/../.." && pwd)
commit=$(git -C "$root" rev-parse --short=12 HEAD)
pkg=github.com/Harshksaw/agent-control-pane/go/internal/platform/version
# A control plane from a release offers its workers that release (D-040).
ldflags="-s -w -X $pkg.Version=$version -X $pkg.Commit=$commit -X $pkg.WorkerRelease=$version"
rel=$out/$version
rm -rf "$rel" && mkdir -p "$rel"
rel=$(cd "$rel" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

# The control plane needs PostgreSQL and runs on the server: Linux only.
targets="linux/amd64 linux/arm64 darwin/amd64 darwin/arm64"
for t in $targets; do
	os=${t%/*} arch=${t#*/}
	cmds="ro ro-worker"
	[ "$os" = linux ] && cmds="$cmds control-plane"
	dir=$work/remote-orchestrator_${version}_${os}_${arch}
	mkdir -p "$dir"
	for c in $cmds; do
		(cd "$root/go" && CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath -ldflags "$ldflags" -o "$dir/$c" "./cmd/$c")
	done
	# Reproducible archive: fixed order, owner and time.
	tar -C "$work" --sort=name --owner=0 --group=0 --numeric-owner --mtime=@0 \
		-czf "$rel/$(basename "$dir").tar.gz" "$(basename "$dir")"
	echo "built $(basename "$dir").tar.gz: $cmds"
done

sed "s#__RO_DOWNLOAD_URL__#$url#" "$root/scripts/install.sh" >"$rel/install.sh"
(cd "$rel" && sha256sum -- *.tar.gz install.sh >SHA256SUMS)
cp "$rel/install.sh" "$out/install.sh"
chmod 0644 "$rel/install.sh" "$out/install.sh"
echo "release files in $rel; installer in $out/install.sh"
