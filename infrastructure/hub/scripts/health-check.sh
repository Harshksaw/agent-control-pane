#!/usr/bin/env bash
set -uo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)"
COMPOSE_DIR="$ROOT/infrastructure/hub"
ENV_FILE="$ROOT/.env"
[ -f "$ENV_FILE" ] && set -a && . "$ENV_FILE" && set +a
DC=(docker compose --env-file "$ENV_FILE" -f "$COMPOSE_DIR/compose.yaml")
BASE_URL="${ACP_HEALTH_URL:-http://127.0.0.1:8080}"
FAILED=0

check() {
    local label="$1"
    shift
    if "$@" >/dev/null 2>&1; then
        printf '  ok    %s\n' "$label"
    else
        printf '  FAIL  %s\n' "$label"
        FAILED=1
    fi
}

echo "containers:"
"${DC[@]}" ps --format '  {{.Service}}\t{{.State}}\t{{.Status}}'

echo "checks:"
check "postgres accepting connections" \
    "${DC[@]}" exec -T postgres pg_isready -U "${ACP_DB_SUPERUSER:-acp_owner}" -d acp
check "hub /health reachable" curl -fsS --max-time 5 "$BASE_URL/api/v1/health"

STATUS="$(curl -fsS --max-time 5 "$BASE_URL/api/v1/health" 2>/dev/null || echo '{}')"
echo "health payload: $STATUS"
echo "$STATUS" | grep -q '"database":"ok"' || { echo '  FAIL  hub database connection'; FAILED=1; }

if [ "$FAILED" -ne 0 ]; then
    echo "RESULT: unhealthy"
    exit 1
fi
echo "RESULT: healthy"
