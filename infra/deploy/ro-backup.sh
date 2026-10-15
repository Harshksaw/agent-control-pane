#!/bin/sh
# Nightly pg_dump of the Remote Orchestrator database, kept for
# RO_BACKUP_KEEP_DAYS days (default 14). Run by ro-backup.timer.
#   RO_BACKUP_DIR        where dumps go
#   RO_BACKUP_CONTAINER  the PostgreSQL container (docker exec), or empty to
#                        run pg_dump on the host with RO_DATABASE_URL
set -eu
dir=${RO_BACKUP_DIR:?set RO_BACKUP_DIR}
keep=${RO_BACKUP_KEEP_DAYS:-14}
mkdir -p "$dir"
umask 077
out="$dir/remote-orchestrator-$(date -u +%Y-%m-%dT%H-%M-%SZ).sql.gz"
if [ -n "${RO_BACKUP_CONTAINER:-}" ]; then
	docker exec "$RO_BACKUP_CONTAINER" pg_dump -U "${RO_BACKUP_DB_USER:-ro}" "${RO_BACKUP_DB_NAME:-remote_orchestrator}" | gzip >"$out.tmp"
else
	pg_dump "${RO_DATABASE_URL:?set RO_DATABASE_URL}" | gzip >"$out.tmp"
fi
mv "$out.tmp" "$out"
find "$dir" -name 'remote-orchestrator-*.sql.gz' -mtime +"$keep" -delete
echo "backup written: $out"
