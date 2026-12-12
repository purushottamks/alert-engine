#!/bin/sh
# Runs on the server as root: feeds eval ticks, kills the engine with -9 and
# checks that rules survive and no alert repeats. Uses a temporary token.
set -eu
env=/etc/alertengine.env
cp -p $env $env.bak
trap 'mv $env.bak $env; systemctl restart alertengine' EXIT
token=$(head -c 24 /dev/urandom | od -An -tx1 | tr -d ' \n')
sed -i '/^EVAL_TOKEN=/d' $env
echo "EVAL_TOKEN=$token" >> $env

api=http://127.0.0.1:8080
sym=EVAL:CRASH$$
user=crash$$
up() { for _ in $(seq 50); do curl -sf $api/openapi.json >/dev/null && return; sleep 0.2; done; echo "engine did not come up"; exit 1; }
tick() { curl -s -H "Authorization: Bearer $token" -d "{\"ticks\":[{\"symbol\":\"$sym\",\"price\":$1,\"timestamp\":\"2026-12-12T15:00:$2Z\"}]}" $api/eval/ticks; echo; }
count() { curl -s $api/users/$user/alerts | grep -o '"alert_id"' | wc -l; }

systemctl restart alertengine; up
curl -s -d "{\"name\":\"crash\",\"symbols\":[\"$sym\"],\"condition\":{\"left\":{\"price\":{}},\"op\":\"gt\",\"right\":{\"value\":10}}}" $api/users/$user/rules; echo
tick 11 01
echo "alerts before kill: $(count)"
systemctl kill -s KILL alertengine; sleep 2; up
tick 12 02
echo "alerts after kill -9, still true (want 1): $(count)"
tick 9 03; tick 11 04
echo "alerts after false then true (want 2): $(count)"
