#!/usr/bin/env bash
set -euo pipefail

if [ $# -ne 1 ]; then
    echo "usage: $0 <backup-file.sql.gz>" >&2
    exit 2
fi

DUMP="$1"
if [ ! -f "$DUMP" ]; then
    echo "no such file: $DUMP" >&2
    exit 1
fi

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)"
COMPOSE_DIR="$ROOT/infrastructure/hub"
ENV_FILE="$ROOT/.env"
DC=(docker compose --env-file "$ENV_FILE" -f "$COMPOSE_DIR/compose.yaml")
[ -f "$ENV_FILE" ] && set -a && . "$ENV_FILE" && set +a
DB_USER="${ACP_DB_SUPERUSER:-acp_owner}"

echo "This will DROP and recreate the 'acp' database from:"
echo "  $DUMP"
read -r -p "Type RESTORE to continue: " confirm
if [ "$confirm" != "RESTORE" ]; then
    echo "aborted"
    exit 1
fi

"${DC[@]}" stop hub

"${DC[@]}" exec -T postgres \
    psql --username "$DB_USER" --dbname postgres \
    -c "DROP DATABASE IF EXISTS acp WITH (FORCE);" -c "CREATE DATABASE acp;"

gunzip -c "$DUMP" | "${DC[@]}" exec -T postgres \
    psql --username "$DB_USER" --dbname acp --set ON_ERROR_STOP=on

"${DC[@]}" start hub
echo "restore complete"
