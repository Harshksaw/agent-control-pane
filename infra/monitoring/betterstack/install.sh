#!/usr/bin/env bash
# Better Stack monitoring on the production VPS (D-070). Run as root from an
# up-to-date checkout of main:
#
#   sudo bash infra/monitoring/betterstack/install.sh            install or update
#   sudo bash infra/monitoring/betterstack/install.sh check      show what is on
#   sudo bash infra/monitoring/betterstack/install.sh uninstall  remove all of it
#
# It reads /etc/remote-orchestrator/betterstack.env (copy
# betterstack.env.example there, mode 0600 root, and fill in what you use).
# Each piece is installed only when its values are set:
#
#   heartbeats   ro-heartbeat + its timer, and the backup's drop-in
#   telemetry    Vector (traffic, app log, host metrics) and nginx's traffic log
#
# Error reports are not set up here: they need only RO_ERROR_DSN in the
# control plane's env file (infra/deploy/env/control-plane.env.example).
# Nothing here touches Postgres, the product's units or nginx's site file.
set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
env_file=/etc/remote-orchestrator/betterstack.env
vector_conf=/etc/vector/vector.yaml
nginx_conf=/etc/nginx/conf.d/ro-traffic.conf
dropin_dir=/etc/systemd/system/ro-backup.service.d
monitor_env=/etc/remote-orchestrator/monitor-db.env
cp_env=/etc/remote-orchestrator/control-plane.env
# The production database's container (infra/deploy/install.sh).
pg_container=${RO_POSTGRES_CONTAINER:-remote-orchestrator-postgres-1}
metrics_addr=127.0.0.1:9180

say() { printf '==> %s\n' "$*"; }
die() { printf 'error: %s\n' "$*" >&2; exit 1; }

[ "$(id -u)" = 0 ] || die "run as root (sudo)"

load_env() {
  [ -f "$env_file" ] || die "$env_file is missing: copy $here/betterstack.env.example there and fill it in"
  local mode owner
  mode=$(stat -c %a "$env_file"); owner=$(stat -c %U "$env_file")
  [ "$mode" = 600 ] && [ "$owner" = root ] || die "$env_file must be mode 600, owner root (it is $mode, $owner)"
  set -a
  # shellcheck disable=SC1090
  . "$env_file"
  set +a
}

heartbeats_set() {
  [ -n "${RO_HEARTBEAT_CONTROL_PLANE_URL:-}${RO_HEARTBEAT_DASHBOARD_URL:-}${RO_HEARTBEAT_RO_CI_URL:-}${RO_HEARTBEAT_RO_RELEASE_URL:-}${RO_HEARTBEAT_BACKUP_URL:-}" ]
}

telemetry_set() {
  local v
  for v in TRAFFIC APP METRICS; do
    local t="RO_BETTERSTACK_${v}_TOKEN" h="RO_BETTERSTACK_${v}_HOST"
    [ -n "${!t:-}" ] && [ -n "${!h:-}" ] || return 1
  done
}

check_values() {
  local name val
  for name in $(compgen -v | grep -E '^RO_HEARTBEAT_.*_URL$'); do
    val=${!name}
    [ -z "$val" ] && continue
    [[ $val =~ ^https://[A-Za-z0-9.-]+/[A-Za-z0-9/_-]+$ ]] || die "$name is not a plain https heartbeat URL"
  done
  for name in $(compgen -v | grep -E '^RO_BETTERSTACK_.*_(TOKEN|HOST)$'); do
    val=${!name}
    [ -z "$val" ] && continue
    case $name in
      *_HOST) [[ $val =~ ^[A-Za-z0-9.-]+$ ]] || die "$name must be a host name only, such as s123.eu-nbg-2.betterstackdata.com" ;;
      *_TOKEN) [[ $val =~ ^[A-Za-z0-9_-]+$ ]] || die "$name has characters a token does not" ;;
    esac
  done
}

install_heartbeats() {
  say "heartbeats: ro-heartbeat, its timer, the backup drop-in"
  # The timer's own user (see ro-heartbeat.service): no home, no shell, no groups.
  if ! id ro-heartbeat >/dev/null 2>&1; then
    useradd --system --user-group --no-create-home --home-dir /nonexistent \
      --shell /usr/sbin/nologin --comment "Remote Orchestrator heartbeats" ro-heartbeat
  fi
  install -m 0755 "$here/ro-heartbeat" /usr/local/bin/ro-heartbeat
  install -m 0644 "$here/ro-heartbeat.service" /etc/systemd/system/ro-heartbeat.service
  install -m 0644 "$here/ro-heartbeat.timer" /etc/systemd/system/ro-heartbeat.timer
  if [ -f /etc/systemd/system/ro-backup.service ] || systemctl cat ro-backup.service >/dev/null 2>&1; then
    install -d -m 0755 "$dropin_dir"
    install -m 0644 "$here/ro-backup-betterstack.conf" "$dropin_dir/betterstack.conf"
  fi
  systemctl daemon-reload
  systemctl enable --now ro-heartbeat.timer
  systemctl start ro-heartbeat.service || true
  say "heartbeats sent once now; Better Stack should show them up within a minute"
}

# ensure_monitor_role: ro_monitor, for Vector's Postgres metrics. It has
# pg_monitor (the statistics views) and CONNECT on ro_prod, nothing else: it
# cannot read a table. Its password is made once and kept, root-only, in
# monitor-db.env, so a failed run never leaves Vector with a stale one.
ensure_monitor_role() {
  local pw
  if [ -f "$monitor_env" ]; then
    pw=$(sed -n 's#^RO_MONITOR_DATABASE_URL=postgres://ro_monitor:\([0-9a-f]*\)@.*#\1#p' "$monitor_env")
  fi
  [ -n "${pw:-}" ] || pw=$(openssl rand -hex 24)
  say "database role ro_monitor (pg_monitor only, read only)"
  # On stdin, so the password never appears in a process list.
  docker exec -i "$pg_container" psql -v ON_ERROR_STOP=1 -U ro -d postgres -q <<SQL
SET client_min_messages = warning;
DO \$\$ BEGIN
  IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'ro_monitor') THEN CREATE ROLE ro_monitor; END IF;
END \$\$;
ALTER ROLE ro_monitor LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS
  CONNECTION LIMIT 3 PASSWORD '$pw';
ALTER ROLE ro_monitor SET default_transaction_read_only = on;
GRANT pg_monitor TO ro_monitor;
GRANT CONNECT ON DATABASE ro_prod TO ro_monitor;
SQL
  ( umask 077
    printf 'RO_MONITOR_DATABASE_URL=postgres://ro_monitor:%s@127.0.0.1:5432/ro_prod?sslmode=disable\n' "$pw" >"$monitor_env.new" )
  mv -f "$monitor_env.new" "$monitor_env"
  RO_MONITOR_DATABASE_URL=$(sed -n 's/^RO_MONITOR_DATABASE_URL=//p' "$monitor_env")
  unset pw
}

# ensure_metrics_addr: the control plane serves /metrics only when
# RO_METRICS_ADDR is set (loopback only). Added if missing; the control
# plane picks it up at its next restart.
ensure_metrics_addr() {
  [ -f "$cp_env" ] || { say "control plane env not found ($cp_env); /metrics left off"; return 0; }
  if grep -qs '^RO_METRICS_ADDR=' "$cp_env"; then
    return 0
  fi
  printf '# Metrics for Vector (D-070), loopback only.\nRO_METRICS_ADDR=%s\n' "$metrics_addr" >>"$cp_env"
  say "added RO_METRICS_ADDR=$metrics_addr to $cp_env: run 'sudo systemctl restart ro-control-plane' when convenient"
}

install_telemetry() {
  ensure_monitor_role
  ensure_metrics_addr
  command -v vector >/dev/null || die "Vector is not installed. Install it from its apt repository (https://vector.dev/docs/setup/installation/package-managers/apt/), then run this again"

  say "nginx: the ro_traffic log (no query strings)"
  install -m 0644 "$here/nginx-ro-traffic.conf" "$nginx_conf"
  if ! nginx -t 2>/dev/null; then
    rm -f "$nginx_conf"
    nginx -t || true
    die "nginx refused the traffic log; it was removed again and nginx was not reloaded"
  fi
  systemctl reload nginx

  say "vector: rendering $vector_conf"
  local tmp
  install -d -m 0755 /etc/vector
  tmp=$(mktemp /etc/vector/.vector.yaml.XXXXXX)
  chmod 0600 "$tmp"
  local v line
  cp "$here/vector.yaml" "$tmp"
  for v in RO_BETTERSTACK_TRAFFIC_TOKEN RO_BETTERSTACK_TRAFFIC_HOST RO_BETTERSTACK_APP_TOKEN \
    RO_BETTERSTACK_APP_HOST RO_BETTERSTACK_METRICS_TOKEN RO_BETTERSTACK_METRICS_HOST RO_MONITOR_DATABASE_URL; do
    # Values were checked to hold no sed metacharacter.
    sed -i "s|@@$v@@|${!v}|g" "$tmp"
  done
  if line=$(grep -n '@@' "$tmp"); then
    rm -f "$tmp"; die "unfilled placeholder in vector.yaml: $line"
  fi
  if id vector >/dev/null 2>&1; then
    chgrp vector "$tmp"; chmod 0640 "$tmp"
    # The traffic log is root:adm and the journal needs systemd-journal.
    usermod -a -G adm,systemd-journal vector
  fi
  if ! vector validate --no-environment "$tmp"; then
    rm -f "$tmp"; die "vector refused the rendered config; the running one is unchanged"
  fi
  mv -f "$tmp" "$vector_conf"
  systemctl enable vector
  systemctl restart vector
  sleep 3
  systemctl is-active --quiet vector || { journalctl -u vector -n 30 --no-pager; die "vector did not stay up"; }
  say "vector is shipping traffic, the app log and host metrics"
}

do_install() {
  load_env
  check_values
  local did=0
  if heartbeats_set; then install_heartbeats; did=1; else say "heartbeats: no URLs set, skipped"; fi
  if telemetry_set; then install_telemetry; did=1; else say "telemetry: tokens or hosts missing, skipped"; fi
  [ "$did" = 1 ] || die "nothing to install: fill in $env_file"
  if ! grep -qs '^RO_ERROR_DSN=.\+' /etc/remote-orchestrator/control-plane.env; then
    say "error reports: RO_ERROR_DSN is not set in /etc/remote-orchestrator/control-plane.env (see docs)"
  fi
}

do_check() {
  printf 'ro-heartbeat.timer: %s\n' "$(systemctl is-active ro-heartbeat.timer 2>/dev/null || echo absent)"
  printf 'backup drop-in:     %s\n' "$([ -f "$dropin_dir/betterstack.conf" ] && echo present || echo absent)"
  printf 'nginx traffic log:  %s\n' "$([ -f "$nginx_conf" ] && echo present || echo absent)"
  printf 'vector:             %s\n' "$(systemctl is-active vector 2>/dev/null || echo absent)"
  printf 'ro_monitor role:    %s\n' "$([ -f "$monitor_env" ] && echo present || echo absent)"
  printf 'control /metrics:   %s\n' "$(curl -fs -o /dev/null -m 3 "http://$metrics_addr/metrics" && echo serving || echo off)"
  printf 'error reports:      %s\n' "$(grep -qs '^RO_ERROR_DSN=.\+' /etc/remote-orchestrator/control-plane.env && echo configured || echo off)"
}

do_uninstall() {
  say "removing heartbeats, the backup drop-in, the traffic log and Vector's config"
  systemctl disable --now ro-heartbeat.timer 2>/dev/null || true
  rm -f /etc/systemd/system/ro-heartbeat.service /etc/systemd/system/ro-heartbeat.timer \
    /usr/local/bin/ro-heartbeat "$dropin_dir/betterstack.conf"
  if id ro-heartbeat >/dev/null 2>&1; then userdel ro-heartbeat 2>/dev/null || true; fi
  rmdir "$dropin_dir" 2>/dev/null || true
  systemctl daemon-reload
  if [ -f "$nginx_conf" ]; then
    rm -f "$nginx_conf"
    nginx -t && systemctl reload nginx
  fi
  if [ -f "$vector_conf" ] && grep -qs 'D-070' "$vector_conf"; then
    systemctl disable --now vector 2>/dev/null || true
    rm -f "$vector_conf"
  fi
  if [ -f "$monitor_env" ]; then
    docker exec -i "$pg_container" psql -v ON_ERROR_STOP=1 -U ro -d postgres -q <<'SQL' || true
DROP ROLE IF EXISTS ro_monitor;
SQL
    rm -f "$monitor_env"
  fi
  say "done. $env_file, RO_ERROR_DSN and RO_METRICS_ADDR are left for you to remove; the Vector package stays installed"
}

case ${1:-install} in
  install) do_install ;;
  check) do_check ;;
  uninstall) do_uninstall ;;
  *) die "usage: $0 [install | check | uninstall]" ;;
esac
