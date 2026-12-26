#!/usr/bin/env bash
# Makes a key for a program or AI agent: ./keygen.sh you@example.com "my agent"
set -euo pipefail
cd "$(dirname "$0")"
[ $# -ge 1 ] || { echo 'usage: ./keygen.sh you@example.com ["name"]'; exit 1; }
exec docker compose exec crm /qcore keygen -datadir /data "$@"
