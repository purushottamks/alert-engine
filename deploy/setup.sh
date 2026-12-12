#!/bin/sh
# Runs on the server as root. Safe to run again: it installs or updates.
# Usage: setup.sh <public-host-name>   (files are expected next to the script)
set -eu
host=$1
cd "$(dirname "$0")"

if ! command -v caddy >/dev/null; then
  export DEBIAN_FRONTEND=noninteractive
  apt-get update -qq
  apt-get install -y -qq caddy >/dev/null
fi

id alertengine >/dev/null 2>&1 || useradd --system --home /var/lib/alertengine alertengine
install -d -o alertengine -g alertengine -m 750 /var/lib/alertengine
[ -f alertengine.env ] && install -o root -g alertengine -m 640 alertengine.env /etc/alertengine.env
[ -f /etc/alertengine.env ] || install -o root -g alertengine -m 640 /dev/null /etc/alertengine.env
rm -f alertengine.env

install -m 755 alertengine-linux /usr/local/bin/alertengine.new
mv /usr/local/bin/alertengine.new /usr/local/bin/alertengine
install -m 644 alertengine.service /etc/systemd/system/alertengine.service
printf '%s {\n\treverse_proxy localhost:8080 {\n\t\tlb_try_duration 10s\n\t}\n}\n' "$host" > /etc/caddy/Caddyfile

systemctl daemon-reload
systemctl enable -q alertengine caddy
systemctl restart alertengine
systemctl reload-or-restart caddy
