#!/bin/sh
# Nightly dump of the Remote Orchestrator database, kept for
# RO_BACKUP_KEEP_DAYS days (default 14). Run by ro-backup.timer.
#   RO_BACKUP_DIR        where dumps go
#   RO_BACKUP_CONTAINER  the PostgreSQL container (docker exec), or empty to
#                        run pg_dump on the host with RO_DATABASE_URL
# Dumps use pg_dump's custom format (already compressed; restore with
# pg_restore). There is no pipe, so a failing pg_dump fails the script:
# POSIX sh has no pipefail, and gzip's success would otherwise hide it.
set -eu
dir=${RO_BACKUP_DIR:?set RO_BACKUP_DIR}
keep=${RO_BACKUP_KEEP_DAYS:-14}
mkdir -p "$dir"
umask 077
out="$dir/remote-orchestrator-$(date -u +%Y-%m-%dT%H-%M-%SZ).dump"
trap 'rm -f "$out.tmp"' EXIT
if [ -n "${RO_BACKUP_CONTAINER:-}" ]; then
	docker exec "$RO_BACKUP_CONTAINER" pg_dump -Fc -U "${RO_BACKUP_DB_USER:-ro}" "${RO_BACKUP_DB_NAME:-remote_orchestrator}" >"$out.tmp"
else
	pg_dump -Fc "${RO_DATABASE_URL:?set RO_DATABASE_URL}" >"$out.tmp"
fi
# A dump this small is a failure that exited 0; never keep it as a backup.
if [ "$(wc -c <"$out.tmp")" -lt 1024 ]; then
	echo "backup too small, not kept: $out.tmp" >&2
	exit 1
fi
mv "$out.tmp" "$out"
# Only after a good dump: old ones are removed.
# -mtime +N matches ages of N+1 full days or more, so N = keep - 1 removes
# dumps once they are keep days old.
find "$dir" -name 'remote-orchestrator-*.dump' -mtime +"$((keep - 1))" -delete
echo "backup written: $out"
