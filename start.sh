#!/usr/bin/env bash
# Starts the CRM with Docker and prints where to open it.
set -euo pipefail
cd "$(dirname "$0")"
if [ ! -f .env ]; then
  (umask 077; printf 'QCORE_GOOGLE_CLIENT_ID=\nQCORE_GOOGLE_CLIENT_SECRET=\n' > .env)
fi
# Tells the build which change of the code this is, for the Account screen.
# The title is that of the last change that is not a merge.
if git rev-parse HEAD >/dev/null 2>&1; then
  QCORE_VERSION_ID=$(git log -1 --format=%h)
  [ -z "$(git status --porcelain)" ] || QCORE_VERSION_ID+=" with local edits"
  QCORE_VERSION_DATE=$(git log -1 --format=%cI)
  QCORE_VERSION_TITLE=$(git log -1 --no-merges --format=%s)
  export QCORE_VERSION_ID QCORE_VERSION_DATE QCORE_VERSION_TITLE
fi
docker compose up -d --build
domain=$(sed -n 's/^CRM_DOMAIN=//p' .env)
if [ -n "$domain" ]; then echo "Open https://$domain"; else echo "Open http://localhost:${CRM_PORT:-8080}"; fi
