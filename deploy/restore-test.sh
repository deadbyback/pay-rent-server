#!/bin/bash
# Restore check: pull the newest off-site backup, load it into a throwaway
# PostgreSQL container with no network, and print what came back.
# Run on the server: sudo bash restore-test.sh   (monthly is enough)
set -euo pipefail
ENVF=${RESTIC_ENV:-/opt/apparens/restic.env}
[ -f "$ENVF" ] || { echo "no $ENVF: off-site backup is not set up" >&2; exit 1; }
set -a; . "$ENVF"; set +a

WORK=$(mktemp -d)
C="apparens-restore-test-$$"
trap 'docker rm -f "$C" >/dev/null 2>&1 || true; rm -rf "$WORK"' EXIT

restic restore latest --host apparens --tag payrent --target "$WORK" >/dev/null
F=$(find "$WORK" -name 'payrent-*.sql.gz' | sort | tail -1)
[ -n "$F" ] || { echo "no dump in the latest snapshot" >&2; exit 1; }
gzip -t "$F"
echo "restored: $(basename "$F")"

docker run -d --rm --name "$C" --network none \
  -e POSTGRES_USER=payrent -e POSTGRES_PASSWORD=restore -e POSTGRES_DB=payrent \
  postgres:18-alpine >/dev/null
# The image starts a temporary server for init, then restarts: wait for the second start.
for _ in $(seq 1 60); do
  [ "$(docker logs "$C" 2>&1 | grep -c 'ready to accept connections')" -ge 2 ] && break
  sleep 1
done
gunzip -c "$F" | docker exec -i "$C" psql -U payrent -d payrent -v ON_ERROR_STOP=1 -q >/dev/null
docker exec "$C" psql -U payrent -d payrent -Atc "analyze"
echo "tables and approximate row counts:"
docker exec "$C" psql -U payrent -d payrent -Atc \
  "select relname || ' ' || n_live_tup from pg_stat_user_tables order by relname"
echo "RESTORE OK"
