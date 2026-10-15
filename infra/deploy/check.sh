#!/bin/sh
# Static checks for the deploy files, safe to run anywhere: the nginx site is
# tested inside a throwaway nginx configuration with a self-signed
# certificate and loopback ports (the live nginx is not touched), the
# systemd units are
# verified, and the backup script is syntax-checked.
set -eu
here=$(cd "$(dirname "$0")" && pwd)
t=$(mktemp -d)
trap 'rm -rf "$t"' EXIT
mkdir -p "$t/tmp"
openssl req -x509 -newkey rsa:2048 -nodes -subj /CN=ro.example.com \
	-keyout "$t/k.pem" -out "$t/c.pem" -days 1 2>/dev/null
sed -e "s#/etc/letsencrypt/live/ro.example.com/fullchain.pem#$t/c.pem#" \
	-e "s#/etc/letsencrypt/live/ro.example.com/privkey.pem#$t/k.pem#" \
	-e "s#listen 80;#listen 127.0.0.1:18081;#" -e "s#listen \[::\]:80;##" \
	-e "s#listen 443 ssl http2;#listen 127.0.0.1:18443 ssl http2;#" -e "s#listen \[::\]:443 ssl http2;##" \
	"$here/nginx/ro.conf" >"$t/site.conf"
cat >"$t/nginx.conf" <<CONF
pid $t/nginx.pid;
error_log $t/error.log;
events {}
http {
  access_log off;
  client_body_temp_path $t/tmp; proxy_temp_path $t/tmp; fastcgi_temp_path $t/tmp;
  uwsgi_temp_path $t/tmp; scgi_temp_path $t/tmp;
  include $t/site.conf;
}
CONF
nginx -t -p "$t" -c "$t/nginx.conf"
# A location with its own proxy_set_header drops every inherited one,
# including the X-Forwarded-For replacement.
if awk '/^[[:space:]]*location[[:space:]]/{in_loc=1} in_loc && /proxy_set_header/{bad=1} /^    }/{in_loc=0} END{exit !bad}' "$here/nginx/ro.conf"; then
	echo "nginx/ro.conf: proxy_set_header inside a location drops the server-level headers" >&2
	exit 1
fi
systemd-analyze verify "$here"/systemd/*.service "$here"/systemd/*.timer 2>&1 |
	grep -E "ro-(control-plane|web|worker|backup)" | grep -vE "is not executable|No such file|Failed to load" || true
sh -n "$here/ro-backup.sh"
echo "deploy files: ok"
