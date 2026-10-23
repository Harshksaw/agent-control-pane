#!/usr/bin/env bash
# Install Remote Orchestrator on one Linux host behind nginx (deploy plan
# D-014; README.md here). Code and these deploy files both come from
# RO_DEPLOY_REF of the repository (default origin/main). Run as:
#   sudo RO_HOST=cockpit.harshsaw.ca bash infra/deploy/install.sh <stage>
#
#   app        build and start the control plane, dashboard and backups
#              (no DNS needed; everything binds 127.0.0.1)
#   tls        after DNS resolves: certificate, nginx site, close port 3000
#   worker CODE  after /setup and "Add worker": join this VPS and start it
#   update     pull main, rebuild, restart (later deploys; a release or a
#              commit of main is deployed through ro-deploy, which runs
#              this: D-036, D-040)
set -euo pipefail

HOST=${RO_HOST:?set RO_HOST to the dashboard host name, e.g. cockpit.harshsaw.ca}
IP=${RO_PUBLIC_IP:-$(curl -s -4 --max-time 5 https://ifconfig.me)}
U=ubuntu
ROOT=/opt/remote-orchestrator
SRC=$ROOT/src
DEP=$ROOT/deploy          # infra/deploy from #39
ETC=/etc/remote-orchestrator
PG=remote-orchestrator-postgres-1
NODEBIN=/home/ubuntu/.nvm/versions/node/v22.23.3/bin
REPO=https://github.com/Harshksaw/agent-control-pane.git
DEPLOY_REF=${RO_DEPLOY_REF:-origin/main}
DOWNLOADS=/var/www/ro-downloads
LOCK=/run/ro-deploy.lock

[ "$(id -u)" = 0 ] || { echo "run with sudo" >&2; exit 1; }
as_u() { runuser -u "$U" -- env HOME=/home/$U PATH="$NODEBIN:/usr/local/bin:/usr/bin:/bin" "$@"; }
say() { printf '\n== %s\n' "$*"; }
# expect URL CODE [curl options…]: fail the stage unless URL answers CODE,
# retrying for up to 20 s while a service starts.
expect() {
	local url=$1 want=$2 got=000
	shift 2
	for _ in $(seq 20); do
		got=$(curl -s -o /dev/null -w '%{http_code}' "$@" "$url" || true)
		[ "$got" = "$want" ] && { echo "ok: $url -> $got"; return 0; }
		sleep 1
	done
	echo "FAIL: $url -> $got, want $want" >&2
	return 1
}

expect_worker() {
	for _ in $(seq 20); do
		systemctl is-active --quiet ro-worker && return 0
		sleep 1
	done
	systemctl --no-pager --lines=10 status ro-worker >&2 || true
	echo "FAIL: ro-worker did not become active" >&2
	return 1
}

fetch_and_build() {
	say "source: $DEPLOY_REF at $SRC"
	install -d -o $U -g $U $ROOT $ROOT/bin
	if [ ! -d $SRC/.git ]; then
		as_u git -c credential.helper='!gh auth git-credential' clone -q $REPO $SRC
		as_u git -C $SRC config credential.helper '!gh auth git-credential'
	fi
	as_u git -C $SRC fetch -q origin
	# Code and deploy files from one commit, so binaries, migrations and
	# configuration always match.
	as_u git -C $SRC checkout -q --detach "$DEPLOY_REF"
	as_u git -C $SRC log --oneline -1

	say "deploy files from $DEPLOY_REF"
	rm -rf $DEP && install -d -o $U -g $U $DEP
	as_u sh -c "git -C $SRC archive $DEPLOY_REF infra/deploy | tar -x -C $DEP --strip-components=2"

	# The version the binaries report: the release tag when the ref is
	# one, otherwise a dev version workers never follow. The control plane
	# offers workers (which update to it, D-033) the release in
	# WORKER_RELEASE instead, so a build of main keeps them on the newest
	# release it contains (D-040).
	local commit
	commit=$(as_u git -C $SRC rev-parse --short=12 HEAD)
	DEPLOY_COMMIT=$(as_u git -C $SRC rev-parse HEAD)
	DEPLOY_VERSION=$(as_u git -C $SRC describe --tags --exact-match HEAD 2>/dev/null || true)
	case $DEPLOY_VERSION in v[0-9]*.[0-9]*.[0-9]*) ;; *) DEPLOY_VERSION=0.0.0-dev+$commit ;; esac
	WORKER_RELEASE=$(offered_release)
	local vpkg=github.com/Harshksaw/agent-control-pane/go/internal/platform/version
	say "build $DEPLOY_VERSION, offering workers ${WORKER_RELEASE:-no release} (Go binaries, then the dashboard)"
	as_u bash -c "cd $SRC/go && go build -ldflags '-X $vpkg.Version=$DEPLOY_VERSION -X $vpkg.Commit=$commit -X $vpkg.WorkerRelease=$WORKER_RELEASE' -o $ROOT/bin/ ./cmd/..."
	as_u bash -c "cd $SRC && pnpm install --frozen-lockfile --silent && RO_CONTROL_PLANE_URL=http://127.0.0.1:8180 pnpm --filter web build >/dev/null"
	install -m 0755 $DEP/ro-backup.sh $ROOT/bin/ro-backup.sh
	# Root-owned: ro-deploy-request runs it as root for ro-release (D-036).
	install -m 0755 -o root -g root $DEP/ro-deploy /usr/local/sbin/ro-deploy
	ls -l $ROOT/bin
}

# lock_deploys: one deploy at a time (D-040, D-041). An update by hand waits
# for a deploy ro-deploy is running, and the reverse. Every ro-deploy, D-033's
# included, holds the lock on fd 9 and runs this with that fd open: a fd 9
# that is the lock file and holds its lock (taking it again on the same open
# file succeeds) is the parent's, so this goes on. Anyone else holding the
# lock makes this wait.
lock_deploys() {
	if [ /proc/self/fd/9 -ef "$LOCK" ] && flock -n 9; then
		return 0
	fi
	exec 8>"$LOCK"
	flock -w "${RO_DEPLOY_LOCK_WAIT:-600}" 8 || { echo "another deploy is running (it holds $LOCK); try again later" >&2; exit 1; }
}

# offered_release: the release workers are offered (D-033, D-040): the
# newest final release that is part of the commit being built, is published
# here, and is not newer than LATEST. Nothing when there is none, so a
# worker is never sent to a release it cannot download or that is newer
# than the control plane.
offered_release() {
	local latest tag
	latest=$(head -n 1 "$DOWNLOADS/LATEST" 2>/dev/null || true)
	[[ $latest =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || return 0
	while read -r tag; do
		[[ $tag =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || continue
		[ -s "$DOWNLOADS/$tag/SHA256SUMS" ] || continue
		[ "$(printf '%s\n%s\n' "$tag" "$latest" | sort -V | tail -n 1)" = "$latest" ] || continue
		echo "$tag"
		return 0
	done < <(as_u git -C $SRC tag --merged HEAD --list 'v*' --sort=-version:refname)
}

# record_deployed: after a healthy deploy, note what runs. DEPLOYED is the
# ref ro-deploy redeploys if the next deploy fails: the release tag when
# that was the ref, otherwise the full commit. DEPLOYED_INFO says the rest.
record_deployed() {
	local ref=$DEPLOY_COMMIT
	[[ $DEPLOY_REF =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] && ref=$DEPLOY_REF
	printf '%s\n' "$ref" >$ROOT/DEPLOYED.new && mv -f $ROOT/DEPLOYED.new $ROOT/DEPLOYED
	printf 'ref=%s\ncommit=%s\nversion=%s\nworker_release=%s\ndeployed_at=%s\n' \
		"$ref" "$DEPLOY_COMMIT" "$DEPLOY_VERSION" "${WORKER_RELEASE:-}" "$(date -u +%Y-%m-%dT%H:%M:%SZ)" \
		>$ROOT/DEPLOYED_INFO.new && mv -f $ROOT/DEPLOYED_INFO.new $ROOT/DEPLOYED_INFO
}

migrate() {
	say "database migrations"
	( set -a; . $ETC/control-plane.env; set +a; $ROOT/bin/control-plane migrate up )
}

stage_app() {
	lock_deploys
	fetch_and_build

	say "database: restart policy, role and database ro_prod"
	docker update --restart unless-stopped $PG >/dev/null
	install -d -m 0750 -o root -g $U $ETC
	if [ ! -f $ETC/control-plane.env ]; then
		pw=$(openssl rand -hex 24)
		# On stdin, so the password never appears in a process list.
		docker exec -i $PG psql -v ON_ERROR_STOP=1 -U ro -d postgres -q <<SQL
CREATE ROLE ro_prod LOGIN PASSWORD '$pw';
CREATE DATABASE ro_prod OWNER ro_prod;
REVOKE ALL ON DATABASE ro_prod FROM PUBLIC;
SQL
		( umask 077; cat >$ETC/control-plane.env <<EOF
RO_ENV=production
RO_CONTROL_PLANE_ADDR=127.0.0.1:8180
RO_DATABASE_URL=postgres://ro_prod:$pw@127.0.0.1:5432/ro_prod?sslmode=disable
RO_DATABASE_AUTO_MIGRATE=false
RO_WEB_ORIGINS=$HOST
RO_COOKIE_SECURE=true
RO_LOG_FORMAT=json
EOF
		)
		unset pw
		echo "wrote $ETC/control-plane.env (0600 root; holds the database password)"
	else
		echo "$ETC/control-plane.env exists; keeping it"
	fi
	# No secrets in these three; the services and `ro-worker join` read them as $U.
	for f in web worker backup; do
		[ -f $ETC/$f.env ] || install -m 0640 -o root -g $U $DEP/env/$f.env.example $ETC/$f.env
	done
	sed -i -e 's/^RO_BACKUP_DB_USER=.*/RO_BACKUP_DB_USER=ro_prod/' -e 's/^RO_BACKUP_DB_NAME=.*/RO_BACKUP_DB_NAME=ro_prod/' $ETC/backup.env
	install -d -o $U -g $U /home/$U/ro-workspace

	migrate

	say "systemd units"
	install -m 0644 $DEP/systemd/*.service $DEP/systemd/*.timer /etc/systemd/system/
	systemctl daemon-reload
	systemctl enable --now ro-control-plane ro-web ro-backup.timer
	sleep 3
	systemctl --no-pager --lines=0 status ro-control-plane ro-web | grep -E "●|Active:" || true
	expect http://127.0.0.1:8180/api/v1/workers 401
	expect http://127.0.0.1:3000/login 200
	record_deployed

	say "first backup"
	systemctl start ro-backup.service # a failed or tiny dump fails the unit, and so this stage
	ls -lt /home/$U/backups/remote-orchestrator/ | sed -n 2p

	say "done. Next: DNS A record $HOST -> $IP, then: sudo bash $0 tls"
}

stage_tls() {
	say "DNS"
	# Ask the zone's own name server: resolvers may hold an old answer for
	# a TTL, and Let's Encrypt asks the authoritative servers.
	zone=$HOST
	ns=
	while [ -n "$zone" ]; do
		ns=$(dig +short NS "$zone" | head -1)
		[ -z "$ns" ] || break
		[ "$zone" != "${zone#*.}" ] || break
		zone=${zone#*.}
	done
	[ -n "$ns" ] || { echo "cannot find authoritative name servers for $HOST" >&2; return 1; }
	got=$(dig +short A $HOST @$ns | head -1 || true)
	[ -z "$(dig +short AAAA $HOST @$ns)" ] || { echo "$HOST has an AAAA record; this host serves IPv4 only, delete it" >&2; exit 1; }
	[ "$got" = "$IP" ] || { echo "$HOST resolves to '${got:-nothing}', want $IP; wait for DNS" >&2; exit 1; }
	echo "$HOST -> $got"

	say "certificate (before the site exists, so nginx -t stays green)"
	[ -d /etc/letsencrypt/live/$HOST ] || certbot certonly --nginx -n -d $HOST

	say "nginx site"
	local site=/etc/nginx/sites-available/$HOST enabled=/etc/nginx/sites-enabled/$HOST
	local backup had_site=0 had_enabled=0
	backup=$(mktemp -d)
	if [ -e "$site" ] || [ -L "$site" ]; then
		cp -a "$site" "$backup/site"
		had_site=1
	fi
	if [ -e "$enabled" ] || [ -L "$enabled" ]; then
		cp -a "$enabled" "$backup/enabled"
		had_enabled=1
	fi
	sed "s/ro\.example\.com/$HOST/g" "$DEP/nginx/ro.conf" >"$backup/new-site"
	chmod 0644 "$backup/new-site"
	mv -f "$backup/new-site" "$site"
	ln -sfn "$site" "$enabled"
	if ! nginx -t; then
		# An old nginx process can still pass HTTP probes. Restore the files
		# too, so the next restart cannot pick up the rejected configuration.
		rm -f "$site" "$enabled"
		if [ "$had_site" = 1 ]; then cp -a "$backup/site" "$site"; fi
		if [ "$had_enabled" = 1 ]; then cp -a "$backup/enabled" "$enabled"; fi
		rm -rf "$backup"
		echo "FAIL: nginx validation failed; previous site restored" >&2
		return 1
	fi
	rm -rf "$backup"
	systemctl reload nginx
	sleep 1
	# Pinned to this host: the local resolver may still cache an old address.
	pin="--resolve $HOST:443:$IP"
	expect https://$HOST/login 200 $pin
	expect https://$HOST/api/v1/workers 401 $pin
	curl -sI $pin https://$HOST/api/v1/workers | grep -qi '^cache-control: no-store' || { echo "FAIL: /api/ lacks Cache-Control: no-store" >&2; exit 1; }

	say "firewall: close port 3000 (P6), live and in rules.v4"
	iptables -D INPUT -p tcp -m tcp --dport 3000 -j ACCEPT 2>/dev/null || true
	sed -i '/^-A INPUT -p tcp -m tcp --dport 3000 -j ACCEPT$/d' /etc/iptables/rules.v4
	iptables -S INPUT | grep -c 'dport 3000' | sed 's/^/rules left for 3000: /' || true

	say "setup token (one time; paste it at https://$HOST/setup)"
	journalctl -u ro-control-plane --no-pager -o cat | grep -iE 'setup|token' | tail -3 || true
	say "done. Open https://$HOST, set up your account, Add worker, then: sudo bash $0 worker <CODE>"
}

stage_worker() {
	code=${1:?usage: worker XXXX-XXXX}
	say "join (as $U, with the service's environment)"
	runuser -u $U -- bash -c "set -a; . $ETC/worker.env; set +a; $ROOT/bin/ro-worker join --server https://$HOST --code '$code'"
	systemctl enable --now ro-worker
	sleep 3
	expect_worker
	systemctl --no-pager --lines=5 status ro-worker | grep -vE "^\s*$" || true
	runuser -u $U -- tmux ls || true
	say "done. The worker and its terminal should now show on the dashboard."
}

stage_update() {
	lock_deploys
	fetch_and_build
	migrate
	install -m 0644 $DEP/systemd/*.service $DEP/systemd/*.timer /etc/systemd/system/
	systemctl daemon-reload
	systemctl restart ro-control-plane ro-web
	if systemctl is-active --quiet ro-worker; then
		systemctl restart ro-worker
		sleep 3
		expect_worker
	fi
	systemctl --no-pager --lines=0 status ro-control-plane ro-web | grep -E "●|Active:" || true
	expect http://127.0.0.1:8180/api/v1/workers 401
	expect http://127.0.0.1:3000/login 200
	record_deployed
}

case "${1:-}" in
app) stage_app ;;
tls) stage_tls ;;
worker) shift; stage_worker "$@" ;;
update) stage_update ;;
*) sed -n '2,12p' "$0"; exit 1 ;;
esac
