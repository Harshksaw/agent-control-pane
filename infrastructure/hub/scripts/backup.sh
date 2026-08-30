#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)"
COMPOSE_DIR="$ROOT/infrastructure/hub"
ENV_FILE="$ROOT/.env"
DC=(docker compose --env-file "$ENV_FILE" -f "$COMPOSE_DIR/compose.yaml")
[ -f "$ENV_FILE" ] && set -a && . "$ENV_FILE" && set +a
BACKUP_DIR="${ACP_BACKUP_DIR:-$ROOT/backups}"
RETENTION_DAYS="${ACP_BACKUP_RETENTION_DAYS:-14}"
STAMP="$(date -u +%Y-%m-%dT%H-%M-%SZ)"
TARGET="$BACKUP_DIR/acp-$STAMP.sql.gz"

mkdir -p "$BACKUP_DIR"

DB_USER="${ACP_DB_SUPERUSER:-acp_owner}"

"${DC[@]}" exec -T postgres \
    pg_dump --username "$DB_USER" --dbname acp --format plain --no-owner \
    | gzip -9 > "$TARGET.partial"

mv "$TARGET.partial" "$TARGET"
echo "backup written: $TARGET ($(du -h "$TARGET" | cut -f1))"

if gzip -t "$TARGET"; then
    echo "integrity check passed"
else
    echo "integrity check FAILED" >&2
    exit 1
fi

find "$BACKUP_DIR" -name 'acp-*.sql.gz' -type f -mtime "+$RETENTION_DAYS" -print -delete
