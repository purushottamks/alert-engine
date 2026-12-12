#!/bin/sh
# Builds for Linux and installs on the server, including .env if it exists.
# Usage: deploy/deploy.sh <public-host-name> [ssh-user]
set -eu
host=$1
user=${2:-azureuser}
cd "$(dirname "$0")/.."

CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o bin/alertengine-linux .
ssh "$user@$host" 'mkdir -p -m 700 deploy'
scp -q bin/alertengine-linux deploy/setup.sh deploy/alertengine.service "$user@$host:deploy/"
[ -f .env ] && scp -q .env "$user@$host:deploy/alertengine.env"
ssh "$user@$host" "sudo sh deploy/setup.sh $host"
