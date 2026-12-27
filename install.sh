#!/usr/bin/env bash
# Installs the CRM. It asks for what it needs, or takes it on the command line:
#   ./install.sh                                 asks
#   ./install.sh you@example.com                 this computer only
#   ./install.sh you@example.com crm.example.com on a server with that address
set -euo pipefail
cd "$(dirname "$0")"

docker compose version >/dev/null 2>&1 || { echo "Install Docker with Compose first: https://docs.docker.com/get-docker/"; exit 1; }
docker info >/dev/null 2>&1 || { echo "Docker is installed but not running. Start it, then run this again."; exit 1; }

email="${1:-}"
domain="${2:-}"
if [ -z "$email" ]; then
  read -rp "Your email: " email
  read -rp "Web address, such as crm.example.com (leave empty to use it on this computer only): " domain
fi
[[ "$email" == *@*.* ]] || { echo "That is not an email address: $email"; exit 1; }
domain="${domain#http://}"
domain="${domain#https://}"
domain="${domain%/}"
[[ -z "$domain" || "$domain" =~ ^[A-Za-z0-9.-]+$ ]] || { echo "Give only the name, such as crm.example.com"; exit 1; }

[ -f .env ] || (umask 077; printf 'QCORE_GOOGLE_CLIENT_ID=\nQCORE_GOOGLE_CLIENT_SECRET=\n' > .env)
chmod 600 .env
# Puts .env back without the address lines, so the account is made before the address is on.
forget_address() { (umask 077; grep -vE '^(CRM_DOMAIN|COMPOSE_FILE)=' .env > .env.new || true); mv .env.new .env; }
[ -z "$domain" ] || forget_address

# Docker's progress is shown only if something goes wrong.
start() { local log; log=$(./start.sh 2>&1) || { echo "$log"; exit 1; }; }

echo "Starting. The first time takes a few minutes."
start

answer=""
for _ in $(seq 30); do
  if answer=$(docker compose exec -T crm /qcore create-account "$email" 2>&1); then break; fi
  [[ "$answer" == *"not running"* ]] || break
  sleep 1
done
case "$answer" in
  *"Account made."*) echo "$answer" | sed 's/^[0-9/]* [0-9:]* //' ;;
  *"already has its account"*) echo "This CRM already has its account. Forgot the password: ./reset-password.sh $email" ;;
  *) echo "$answer"; exit 1 ;;
esac

if [ -n "$domain" ]; then
  printf 'CRM_DOMAIN=%s\nCOMPOSE_FILE=compose.yaml:compose.host.yaml\n' "$domain" >> .env
  start
  echo
  echo "Open https://$domain"
  echo "$domain must point at this server, with ports 80 and 443 open. The certificate then arrives by itself."
else
  echo
  echo "Open http://localhost:${CRM_PORT:-8080}"
fi
echo "Connect an AI agent: ./keygen.sh $email, then see docs/agents.md"

# Looks for newer versions in the background, so Account can show an Update button.
# It updates by itself only when the owner turns that on there. Without systemd, updating is ./update.sh by hand.
if command -v systemctl >/dev/null 2>&1; then
  ./update.sh checker on || true
else
  echo "Update later with: ./update.sh"
fi
