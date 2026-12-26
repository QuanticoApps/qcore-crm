#!/usr/bin/env bash
# Copies all CRM data into backups/<time>. The CRM stops for a few seconds.
# The copy holds your data, password scramble and Gmail access: keep it private.
set -euo pipefail
cd "$(dirname "$0")"
umask 077
to="backups/$(date +%Y%m%d-%H%M%S)"
mkdir -p backups
docker compose stop crm
trap 'docker compose start crm' EXIT
docker compose cp crm:/data "$to"
echo "Saved $to"
