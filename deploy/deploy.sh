#!/bin/bash
# Roll out a published image to this host: pull, migrate, restart the API,
# check /healthz reports the new release, and fall back to the previous release
# if it does not. Lives in /opt/apparens/deploy. CI calls it over SSH through a
# key restricted to this command (authorized_keys: command="…/deploy.sh").
#
#   deploy.sh <12-character commit sha>
#
# Migrations only move forward (see AGENTS.md: steps compatible with the old
# app), so the fallback restarts the old API against the migrated database.
set -euo pipefail

# With a forced command sshd passes the client's argument in SSH_ORIGINAL_COMMAND.
sha="${1:-${SSH_ORIGINAL_COMMAND:-}}"
if ! [[ "$sha" =~ ^[0-9a-f]{12}$ ]]; then
  echo "usage: deploy.sh <12-character lowercase hex sha>" >&2
  exit 2
fi

cd "$(dirname "$(readlink -f "$0")")"
exec 9>.deploy.lock
flock -n 9 || { echo "another deploy is running" >&2; exit 3; }

env_value() { grep -E "^$1=" .env | head -n1 | cut -d= -f2-; }
set_release() { sed -i "s|^PAYRENT_RELEASE=.*|PAYRENT_RELEASE=$1|" .env; }

previous=$(env_value PAYRENT_RELEASE)
domain=$(env_value API_DOMAIN)
[ -n "$domain" ] || { echo "API_DOMAIN is missing in .env" >&2; exit 1; }

rollback() {
  echo "deploy of $sha failed, restoring $previous" >&2
  set_release "$previous"
  docker compose up -d --no-deps api || true
  exit 1
}

echo "deploying $sha (was $previous)"
set_release "$sha"
docker compose pull migrate api || rollback
docker compose run --rm --no-deps migrate || rollback
docker compose up -d --no-deps api || rollback

for _ in $(seq 1 30); do
  body=$(curl -fsS --max-time 5 "https://${domain}/healthz" 2>/dev/null || true)
  if printf '%s' "$body" | grep -q "\"release\":\"${sha}\""; then
    echo "healthy: $body"
    docker image prune -f >/dev/null
    exit 0
  fi
  sleep 2
done
rollback
