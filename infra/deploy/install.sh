#!/usr/bin/env bash
# Install Remote Orchestrator on one Linux host behind nginx (deploy plan
# D-014; README.md here). Code and these deploy files both come from
# RO_DEPLOY_REF of the repository (default origin/main). Run as:
#   sudo RO_HOST=cockpit.harshsaw.ca bash infra/deploy/install.sh <stage>
#
#   app        build and start the control plane, dashboard and backups
#              under their own users (no DNS needed; everything binds
#              127.0.0.1)
#   tls        after DNS resolves: certificate, nginx site, close port 3000
#   worker CODE  after /setup and "Add worker": join this VPS through the
#              worker's root installer (the agent runs as ro-agent)
#   update     pull main, rebuild, restart (later deploys; a release or a
#              commit of main is deployed through ro-deploy, which runs
#              this: D-036, D-040)
#   users      once, on a host installed before CB6: move the services from
#              ubuntu to their own users (D-061). Run by the owner; update
#              never does it
#   build-user once, after users: build production as ro-build, a user
#              without sudo, install it root-owned and run the dashboard
#              standalone (D-083), then deploy what runs now that way. Run
#              by the owner; undo: delete $ETC/build-user, run update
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
# The services' own users (CB6, D-049 Part B, D-061): system users without a
# login or a home, in none of sudo, docker or adm. ubuntu keeps sudo for the
# owner's administration and still builds (the checkout uses its GitHub
# sign-in); nothing it builds runs as ubuntu.
SERVICE_USERS="ro-control-plane ro-web ro-backup"
# Written when the services have moved to those users. Until then update
# leaves the installed units alone, so a deploy never switches users.
SERVICE_USERS_DONE=$ETC/service-users
# The build user (D-083): a system user with no login, in none of sudo,
# docker or adm, whose home holds its Go and pnpm caches. With BUILD_MARK
# present, update builds as it in a transient unit and root installs the
# output root-owned; without it, update builds as $U, as before.
BUILD_USER=ro-build
BUILD_HOME=/var/lib/ro-build
BUILD_MARK=$ETC/build-user
# The dashboard's standalone builds, one folder per commit, and current.
WEB=$ROOT/web
WEB_KEEP=3
# Corepack, which runs the pnpm package.json names, copied root-owned from
# nvm's, like node: ro-build cannot read /home/$U.
COREPACK=$ROOT/node/lib/corepack
BEFORE=$ETC/before-service-users
# The dashboard's own node, outside /home: ro-web cannot read nvm's.
NODE=$ROOT/node/bin/node
BACKUPS=/var/backups/remote-orchestrator
OLD_BACKUPS=/home/$U/backups/remote-orchestrator
# ro-backup dumps over TCP as ro_backup, with no docker (docker is root).
# pg_dump must be at least the server's major version; Ubuntu's own client
# is 16, so it comes from PostgreSQL's apt repository.
PG_MAJOR=17
PG_BIN=/usr/lib/postgresql/$PG_MAJOR/bin
PGDG_KEY=/usr/share/postgresql-common/pgdg/apt.postgresql.org.asc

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
	install -d -o $U -g $U $ROOT
	if [ -f $BUILD_MARK ]; then
		install -d -m 0755 -o root -g root $ROOT/bin
	else
		install -d -o $U -g $U $ROOT/bin
		# Back from building as ro-build: $U's go build must replace them.
		find $ROOT/bin -maxdepth 1 -type f ! -name ro-backup.sh ! -user $U -exec chown $U:$U {} +
	fi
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
	if [ -f $BUILD_MARK ]; then
		# Root-owned: root runs them, and ro-build never sees them.
		rm -rf $DEP && install -d -m 0755 -o root -g root $DEP
		as_u git -C $SRC archive "$DEPLOY_REF" infra/deploy | tar -x -C $DEP --strip-components=2 --no-same-owner
	else
		rm -rf $DEP && install -d -o $U -g $U $DEP
		as_u sh -c "git -C $SRC archive $DEPLOY_REF infra/deploy | tar -x -C $DEP --strip-components=2"
	fi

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
	local ldflags="-X $vpkg.Version=$DEPLOY_VERSION -X $vpkg.Commit=$commit -X $vpkg.WorkerRelease=$WORKER_RELEASE"
	# The browser's error-report DSN is built in (D-070): public by design,
	# read here because web.env is root-only.
	local web_dsn
	web_dsn=$(sed -n 's/^RO_WEB_ERROR_DSN=//p' $ETC/web.env 2>/dev/null | head -n 1)
	case $web_dsn in ''|https://*) ;; *) echo "FAIL: RO_WEB_ERROR_DSN in $ETC/web.env must be an https DSN" >&2; return 1 ;; esac
	install -d -m 0755 -o root -g root $ROOT/node $ROOT/node/bin
	install -m 0755 -o root -g root $NODEBIN/node $NODE
	if [ -f $BUILD_MARK ]; then
		build_as_build_user "$ldflags" "$web_dsn"
	else
		say "build $DEPLOY_VERSION, offering workers ${WORKER_RELEASE:-no release} (Go binaries, then the dashboard)"
		as_u bash -c "cd $SRC/go && go build -ldflags '$ldflags' -o $ROOT/bin/ ./cmd/..."
		as_u env NEXT_PUBLIC_RO_ERROR_DSN="$web_dsn" bash -c "cd $SRC && pnpm install --frozen-lockfile --silent && RO_CONTROL_PLANE_URL=http://127.0.0.1:8180 pnpm --filter web build >/dev/null"
	fi
	install -m 0755 $DEP/ro-backup.sh $ROOT/bin/ro-backup.sh
	# Root-owned: ro-deploy-request runs it as root for ro-release (D-036).
	install -m 0755 -o root -g root $DEP/ro-deploy /usr/local/sbin/ro-deploy
	ls -l $ROOT/bin
}

# as_build CMD…: CMD as $BUILD_USER, in a transient unit (D-083). It cannot
# gain privileges, sees the system read only but for its home, has its own
# /tmp, and no process it started outlives it: by the time root copies the
# output, nothing of the build is running.
as_build() {
	systemd-run --quiet --pipe --wait --collect --service-type=exec \
		--uid=$BUILD_USER --gid=$BUILD_USER \
		-p WorkingDirectory=$BUILD_HOME -p NoNewPrivileges=yes -p ProtectSystem=strict \
		-p ReadWritePaths=$BUILD_HOME -p ProtectHome=yes -p PrivateTmp=yes -p PrivateDevices=yes \
		-p ProtectKernelTunables=yes -p ProtectKernelModules=yes -p ProtectControlGroups=yes \
		-p RestrictSUIDSGID=yes -p UMask=0022 \
		--setenv=HOME=$BUILD_HOME --setenv=PATH=$BUILD_HOME/bin:$(dirname $NODE):/usr/local/bin:/usr/bin:/bin \
		--setenv=NEXT_TELEMETRY_DISABLED=1 --setenv=COREPACK_ENABLE_DOWNLOAD_PROMPT=0 \
		-- "$@"
}

# build_as_build_user LDFLAGS WEB_DSN: the commit as files in ro-build's
# work folder, built there by ro-build, and installed by root: binaries
# root-owned into $ROOT/bin, the dashboard as a standalone server in
# $WEB/<commit> (D-083). Nothing ro-build can write is run by a service.
build_as_build_user() {
	local ldflags=$1 web_dsn=$2 work=$BUILD_HOME/work/$DEPLOY_COMMIT f
	unprivileged $BUILD_USER
	say "build $DEPLOY_VERSION as $BUILD_USER in $work, offering workers ${WORKER_RELEASE:-no release}"
	# pnpm through corepack (package.json's packageManager), root-owned.
	install -d -m 0755 -o root -g root $(dirname $COREPACK)
	rm -rf $COREPACK.new && cp -R "$(dirname $NODEBIN)/lib/node_modules/corepack" $COREPACK.new
	chown -R root:root $COREPACK.new && chmod -R u=rwX,go=rX $COREPACK.new
	rm -rf $COREPACK && mv -T $COREPACK.new $COREPACK
	ln -sfn ../lib/corepack/dist/pnpm.js $ROOT/node/bin/pnpm
	rm -rf $BUILD_HOME/work
	install -d -m 0750 -o $BUILD_USER -g $BUILD_USER $BUILD_HOME/work $work
	# $U reads its checkout (a fetch runs no code); ro-build writes the files.
	as_u git -C $SRC archive --format=tar "$DEPLOY_COMMIT" | as_build tar -x -C $work
	as_build bash -c "cd $work/go && go build -ldflags '$ldflags' -o $work/out/bin/ ./cmd/..."
	as_build env NEXT_PUBLIC_RO_ERROR_DSN="$web_dsn" RO_WEB_STANDALONE=1 \
		bash -c "cd $work && pnpm install --frozen-lockfile --silent && RO_CONTROL_PLANE_URL=http://127.0.0.1:8180 pnpm --filter web build >/dev/null"

	say "install the build root-owned"
	# Belt and braces: the unit ended, so should every ro-build process.
	pkill -KILL -u $BUILD_USER 2>/dev/null || true
	for f in $work/out/bin/*; do
		[ -f "$f" ] && [ ! -L "$f" ] || { echo "FAIL: $f is not a plain file" >&2; return 1; }
		install -m 0755 -o root -g root "$f" $ROOT/bin/
	done
	# Earlier builds' files were $U's.
	chown -R root:root $ROOT/bin
	install_web $work/apps/web
	rm -rf $work
	ls -l $ROOT/bin
}

# install_web SRC: SRC's standalone build, root-owned, as $WEB/<commit>;
# $WEB/current points at it, and the newest $WEB_KEEP builds are kept, so
# going back is a symlink (and a restart).
install_web() {
	local src=$1 dst=$WEB/$DEPLOY_COMMIT bad d n=0
	[ -f $src/.next/standalone/apps/web/server.js ] || { echo "FAIL: no standalone server in $src/.next/standalone" >&2; return 1; }
	install -d -m 0755 -o root -g root $WEB
	rm -rf $dst.new && mkdir -m 0755 $dst.new
	cp -R $src/.next/standalone/. $dst.new/
	cp -R $src/.next/static $dst.new/apps/web/.next/static
	[ ! -d $src/public ] || cp -R $src/public $dst.new/apps/web/public
	chown -R root:root $dst.new
	chmod -R u=rwX,go=rX $dst.new
	# Symlinks (pnpm's node_modules) must stay inside the build.
	bad=$(find $dst.new -type l -exec sh -c 'for l; do t=$(realpath -m "$l"); case $t in "$0"/*) ;; *) echo "$l -> $t" ;; esac; done' "$dst.new" {} +)
	[ -z "$bad" ] || { printf 'FAIL: links out of the dashboard build:\n%s\n' "$bad" >&2; rm -rf $dst.new; return 1; }
	rm -rf $dst && mv -T $dst.new $dst
	ln -sfn $DEPLOY_COMMIT $WEB/current.new && mv -T $WEB/current.new $WEB/current
	echo "dashboard: $dst (current)"
	for d in $(ls -1t $WEB); do
		case $d in current | *.new) continue ;; esac
		n=$((n + 1))
		[ $n -le $WEB_KEEP ] || [ "$d" = "$DEPLOY_COMMIT" ] || { rm -rf "${WEB:?}/$d" && echo "removed the old dashboard build $d"; }
	done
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

# migrate: as ro-control-plane once production is built by ro-build
# (D-083), so a bad binary holds only the database role it has anyway.
migrate() {
	say "database migrations"
	if [ -f $BUILD_MARK ]; then
		( set -a; . $ETC/control-plane.env; set +a; runuser -u ro-control-plane -- $ROOT/bin/control-plane migrate up )
	else
		( set -a; . $ETC/control-plane.env; set +a; $ROOT/bin/control-plane migrate up )
	fi
}

stage_app() {
	lock_deploys
	fetch_and_build

	say "database: restart policy, role and database ro_prod"
	docker update --restart unless-stopped $PG >/dev/null
	install -d -m 0750 -o root -g root $ETC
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
	# systemd reads it for the dashboard; no secrets in it.
	[ -f $ETC/web.env ] || install -m 0600 -o root -g root $DEP/env/web.env.example $ETC/web.env

	migrate

	# The users, the backup role and backup.env, the units, a first backup.
	service_users
	record_deployed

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

# stage_worker: a worker on this host is installed like any other, by the
# worker's installer run as root (CB6): the agent runs as ro-agent, a user
# service, with ro-run for supervised runs; never as $U, who has sudo.
stage_worker() {
	code=${1:?usage: worker XXXX-XXXX}
	say "worker: the installer from https://$HOST/downloads, as root (the agent runs as ro-agent)"
	local t
	t=$(mktemp)
	curl -fsSL -o "$t" "https://$HOST/downloads/install.sh" || { rm -f "$t"; echo "FAIL: could not download the worker installer" >&2; return 1; }
	sh "$t" --code "$code" || { rm -f "$t"; echo "FAIL: the worker installer failed" >&2; return 1; }
	rm -f "$t"
	say "done. The worker and its terminal should now show on the dashboard."
}

stage_update() {
	lock_deploys
	update
}

update() {
	fetch_and_build
	migrate
	install_units
	systemctl restart ro-control-plane ro-web
	# A worker from before CB6, as $U under a system unit (none in this
	# repository now): restarted on the new binary if it runs.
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

# install_units: the units in systemd/, once the services have their own
# users. Before the users stage has run, the units already installed (all
# as $U) stay as they are: switching users is the owner's step, not a
# deploy's.
install_units() {
	if [ ! -f $SERVICE_USERS_DONE ]; then
		echo "the services still run as $U; units unchanged (to move them: sudo RO_HOST=$HOST bash $DEP/install.sh users)"
		return 0
	fi
	install -m 0644 $DEP/systemd/*.service $DEP/systemd/*.timer /etc/systemd/system/
	# Built by ro-build, the dashboard runs standalone from $WEB/current.
	if [ -f $BUILD_MARK ]; then
		install -d -m 0755 /etc/systemd/system/ro-web.service.d
		install -m 0644 $DEP/systemd/ro-web-standalone.conf /etc/systemd/system/ro-web.service.d/standalone.conf
	else
		rm -f /etc/systemd/system/ro-web.service.d/standalone.conf
	fi
	systemctl daemon-reload
}

# unprivileged USER: fail unless USER is a plain system user in none of
# the groups that reach root.
unprivileged() {
	local g
	[ "$(id -u "$1")" != 0 ] || { echo "FAIL: $1 is root" >&2; return 1; }
	for g in $(id -nG "$1"); do
		case $g in sudo | admin | wheel | docker | adm | lxd | root | "$U")
			echo "FAIL: $1 is in the group $g; take it out (gpasswd -d $1 $g)" >&2
			return 1
			;;
		esac
	done
}

# pg_client: pg_dump $PG_MAJOR, from PostgreSQL's apt repository.
pg_client() {
	[ -x $PG_BIN/pg_dump ] && return 0
	say "PostgreSQL $PG_MAJOR client (pg_dump for ro-backup) from apt.postgresql.org"
	local codename
	codename=$(. /etc/os-release && echo "$VERSION_CODENAME")
	install -d -m 0755 "$(dirname $PGDG_KEY)"
	curl -fsSL -o $PGDG_KEY https://www.postgresql.org/media/keys/ACCC4CF8.asc
	echo "deb [signed-by=$PGDG_KEY] https://apt.postgresql.org/pub/repos/apt $codename-pgdg main" >/etc/apt/sources.list.d/pgdg.list
	apt-get update -q
	DEBIAN_FRONTEND=noninteractive apt-get install -y -q postgresql-client-$PG_MAJOR
	[ -x $PG_BIN/pg_dump ] || { echo "FAIL: no $PG_BIN/pg_dump after installing postgresql-client-$PG_MAJOR" >&2; return 1; }
}

# psql_super DB: SQL on stdin as the cluster's superuser, through docker
# exec (a local socket inside the container: no password).
psql_super() { docker exec -i $PG psql -v ON_ERROR_STOP=1 -U ro -d "$1" -q; }

# rotate_superuser: the cluster's superuser, ro, has the password the
# container was created with, from the compose project's .env, which every
# user on this host can read. Nothing logs in as ro with a password
# (psql_super uses a local socket), so it gets a random one, kept only
# here, root-only. Once: a later run keeps it.
rotate_superuser() {
	local f=$ETC/postgres-superuser.env pw
	if [ -f $f ]; then
		echo "superuser password: already rotated ($f)"
		return 0
	fi
	pw=$(openssl rand -hex 24)
	( umask 077; printf 'RO_POSTGRES_SUPERUSER=ro\nRO_POSTGRES_SUPERUSER_PASSWORD=%s\n' "$pw" >$f.new )
	# On stdin, so the password never appears in a process list.
	if ! psql_super postgres <<SQL
ALTER ROLE ro PASSWORD '$pw';
SQL
	then
		rm -f $f.new
		echo "FAIL: could not change the superuser's password" >&2
		return 1
	fi
	mv -f $f.new $f
	echo "superuser password: rotated; it is in $f (0600 root)"
}

# backup_role: ro_backup may read ro_prod and nothing else: CONNECT, SELECT
# on its tables and sequences, and the same on those later migrations add.
# Its sessions are read only. A new password on every run, written to
# backup.env with the rest of the backup's settings.
backup_role() {
	local dbhost keep pw
	dbhost=$(sed -n 's#^RO_DATABASE_URL=postgres://[^@]*@\([^/?]*\)/.*#\1#p' $ETC/control-plane.env)
	[ -n "$dbhost" ] || { echo "FAIL: no database address in $ETC/control-plane.env" >&2; return 1; }
	keep=$(sed -n 's/^RO_BACKUP_KEEP_DAYS=//p' $ETC/backup.env 2>/dev/null | head -n 1)
	pw=$(openssl rand -hex 24)
	say "database role ro_backup (read only, ro_prod only), dumping from $dbhost"
	psql_super ro_prod <<SQL
DO \$\$ BEGIN
	IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'ro_backup') THEN CREATE ROLE ro_backup; END IF;
END \$\$;
ALTER ROLE ro_backup LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS PASSWORD '$pw';
ALTER ROLE ro_backup SET default_transaction_read_only = on;
GRANT CONNECT ON DATABASE ro_prod TO ro_backup;
GRANT USAGE ON SCHEMA public TO ro_backup;
GRANT SELECT ON ALL TABLES IN SCHEMA public TO ro_backup;
GRANT SELECT ON ALL SEQUENCES IN SCHEMA public TO ro_backup;
ALTER DEFAULT PRIVILEGES FOR ROLE ro_prod IN SCHEMA public GRANT SELECT ON TABLES TO ro_backup;
ALTER DEFAULT PRIVILEGES FOR ROLE ro_prod IN SCHEMA public GRANT SELECT ON SEQUENCES TO ro_backup;
SQL
	( umask 077; cat >$ETC/backup.env.new <<EOF
RO_BACKUP_DIR=$BACKUPS
RO_BACKUP_KEEP_DAYS=${keep:-14}
RO_DATABASE_URL=postgres://ro_backup:$pw@$dbhost/ro_prod?sslmode=disable
PATH=$PG_BIN:/usr/bin:/bin
EOF
	)
	mv -f $ETC/backup.env.new $ETC/backup.env
	unset pw
}

# save_before: what the users stage changes, kept to put back if the
# services do not come up as their users. The first run's copy is kept.
save_before() {
	[ -d $BEFORE ] && return 0
	install -d -m 0700 -o root -g root $BEFORE.new
	local f
	for f in /etc/systemd/system/ro-control-plane.service /etc/systemd/system/ro-web.service \
		/etc/systemd/system/ro-backup.service /etc/systemd/system/ro-backup.timer \
		$ETC/web.env $ETC/backup.env; do
		[ -f "$f" ] && cp -p "$f" $BEFORE.new/
	done
	mv $BEFORE.new $BEFORE
}

# undo_service_users: back to the units and settings save_before kept, and
# the services as $U again.
undo_service_users() {
	echo "putting the services back as they were (from $BEFORE)" >&2
	rm -f $SERVICE_USERS_DONE
	local f
	for f in ro-control-plane.service ro-web.service ro-backup.service ro-backup.timer; do
		[ -f $BEFORE/$f ] && cp -p $BEFORE/$f /etc/systemd/system/$f
	done
	for f in web.env backup.env; do
		[ -f $BEFORE/$f ] && cp -p $BEFORE/$f $ETC/$f
	done
	systemctl daemon-reload
	systemctl restart ro-control-plane ro-web || true
}

# start_services: the units for the service users, started and checked,
# with a backup written by ro-backup. Each step returns on failure, so the
# caller can undo (errexit does not apply inside a function called with ||).
start_services() {
	touch $SERVICE_USERS_DONE || return 1
	install_units || return 1
	systemctl enable ro-control-plane ro-web ro-backup.timer || return 1
	systemctl restart ro-control-plane ro-web || return 1
	systemctl start ro-backup.timer || return 1
	expect http://127.0.0.1:8180/api/v1/workers 401 || return 1
	expect http://127.0.0.1:3000/login 200 || return 1
	say "a backup as ro-backup" # a failed or tiny dump fails the unit
	systemctl start ro-backup.service || return 1
	ls -lt $BACKUPS/ | sed -n 2p
}

# service_users: the services' users, the backup's role and directory, the
# environment files root-only, then the units. The app stage runs it on a
# new host; the users stage on one installed before CB6.
service_users() {
	say "service users: $SERVICE_USERS (no login, no home, not in sudo, docker or adm)"
	local u
	for u in $SERVICE_USERS; do
		getent passwd $u >/dev/null ||
			useradd --system --user-group --no-create-home --home-dir /nonexistent --shell /usr/sbin/nologin $u
		unprivileged $u
		echo "$u: $(id $u)"
	done

	pg_client
	say "database superuser"
	rotate_superuser
	save_before
	backup_role

	say "backups in $BACKUPS (0700 ro-backup)"
	install -d -m 0700 -o ro-backup -g ro-backup $BACKUPS
	if [ -d $OLD_BACKUPS ] && [ -z "$(ls -A $BACKUPS)" ]; then
		# Copied, mtimes kept, so retention counts their age; the old ones
		# stay where they are until the owner removes them.
		find $OLD_BACKUPS -maxdepth 1 -name 'remote-orchestrator-*.dump' -exec cp -p {} $BACKUPS/ \;
		chown ro-backup:ro-backup $BACKUPS/* 2>/dev/null || true
		echo "copied $(ls $BACKUPS | wc -l) dumps from $OLD_BACKUPS (left there; remove them when you are happy)"
	fi

	say "environment files: root only (systemd reads them for the services)"
	chown root:root $ETC
	chmod 0750 $ETC
	local f
	for f in control-plane web backup worker; do
		[ -f $ETC/$f.env ] || continue
		chown root:root $ETC/$f.env
		chmod 0600 $ETC/$f.env
	done
	# The dashboard's node is $NODE now; nvm's, under /home/$U, is out of reach.
	sed -i "s#^PATH=.*#PATH=$(dirname $NODE):/usr/bin:/bin#" $ETC/web.env
	grep -q '^NEXT_TELEMETRY_DISABLED=' $ETC/web.env || echo 'NEXT_TELEMETRY_DISABLED=1' >>$ETC/web.env

	say "units: the services as their users"
	if ! start_services; then
		systemctl --no-pager --lines=10 status ro-control-plane ro-web ro-backup.service >&2 || true
		# A host installed before CB6 goes back to what ran; a new one has
		# nothing to go back to.
		if [ -f $BEFORE/ro-control-plane.service ]; then
			undo_service_users
			echo "FAIL: the services did not come up as their own users; they run as $U again" >&2
		else
			echo "FAIL: the services did not come up" >&2
		fi
		return 1
	fi

	# The system unit that ran a worker as $U is gone from this repository;
	# a stopped one is removed, a running one is left for the owner.
	if [ -f /etc/systemd/system/ro-worker.service ]; then
		if systemctl is-active --quiet ro-worker; then
			echo "ro-worker.service (a worker as $U) is running; left alone. Move it: sudo bash $0 worker CODE, then disable it" >&2
		else
			systemctl disable ro-worker 2>/dev/null || true
			rm -f /etc/systemd/system/ro-worker.service
			systemctl daemon-reload
			echo "removed the stopped ro-worker.service (a worker as $U)"
		fi
	fi

	say "who runs what"
	local unit pid
	for unit in ro-control-plane ro-web; do
		pid=$(systemctl show -p MainPID --value $unit)
		echo "$unit: $(ps -o user= -p "$pid" 2>/dev/null || echo '?')"
	done
}

stage_users() {
	lock_deploys
	[ -f $ETC/control-plane.env ] || { echo "no $ETC/control-plane.env; this host has no install to move (use the app stage)" >&2; exit 1; }
	[ -x $NODE ] || { echo "no $NODE yet: deploy a commit with CB6 first" >&2; exit 1; }
	service_users
	say "done. The control plane, dashboard and backups run as their own users. If anything is wrong: sudo bash $0 users-undo"
}

stage_users_undo() {
	lock_deploys
	[ -d $BEFORE ] || { echo "nothing to undo: no $BEFORE" >&2; exit 1; }
	undo_service_users
	expect http://127.0.0.1:8180/api/v1/workers 401
	expect http://127.0.0.1:3000/login 200
	say "done. The services run as $U again; the users, ro_backup and $BACKUPS stay"
}

# build_user_failed: the EXIT trap while build-user deploys. On failure,
# build as $U again and deploy that, still under the deploy lock.
build_user_failed() {
	local rc=$?
	[ $rc != 0 ] || return 0
	trap - EXIT
	rm -f $BUILD_MARK
	echo "FAIL: the deploy built by $BUILD_USER failed; building as $U and deploying again" >&2
	update
	exit $rc
}

# build-user: production built by ro-build from now on (D-083). It
# deploys what runs now (DEPLOYED) that way, and goes back to building as
# $U, and deploys again, if that fails.
stage_build_user() {
	lock_deploys
	[ -f $SERVICE_USERS_DONE ] || { echo "the services still run as $U: run the users stage first" >&2; exit 1; }
	DEPLOY_REF=${RO_DEPLOY_REF:-$(head -n 1 $ROOT/DEPLOYED 2>/dev/null || echo origin/main)}
	say "build user $BUILD_USER (no login, home $BUILD_HOME, not in sudo, docker or adm)"
	getent passwd $BUILD_USER >/dev/null ||
		useradd --system --user-group --home-dir $BUILD_HOME --no-create-home --shell /usr/sbin/nologin $BUILD_USER
	unprivileged $BUILD_USER
	echo "$BUILD_USER: $(id $BUILD_USER)"
	install -d -m 0750 -o $BUILD_USER -g $BUILD_USER $BUILD_HOME
	touch $BUILD_MARK
	say "deploy $DEPLOY_REF built by $BUILD_USER"
	# A trap, not `if ! update`: that would turn set -e off inside it.
	trap build_user_failed EXIT
	update
	trap - EXIT
	say "done. $BUILD_USER builds production, installed root-owned; the dashboard runs from $WEB/current. To go back: sudo rm $BUILD_MARK, then update"
}

case "${1:-}" in
app) stage_app ;;
tls) stage_tls ;;
worker) shift; stage_worker "$@" ;;
update) stage_update ;;
users) stage_users ;;
users-undo) stage_users_undo ;;
build-user) stage_build_user ;;
*) sed -n '2,20p' "$0"; exit 1 ;;
esac
