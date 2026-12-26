#!/usr/bin/env bash
# Gives an account a temporary password: ./reset-password.sh you@example.com
set -euo pipefail
cd "$(dirname "$0")"
[ $# -eq 1 ] || { echo "usage: ./reset-password.sh you@example.com"; exit 1; }
exec docker compose exec crm /qcore reset-password -datadir /data "$1"
