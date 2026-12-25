#!/bin/bash
# Daily compressed pg_dump, 7 days retention. Backups stay on this host:
# copy them off-box separately, a lost server loses them too.
set -euo pipefail
DIR=${BACKUP_DIR:-/opt/apparens/backups}
TS=$(date -u +%Y%m%dT%H%M%SZ)
install -d -m 700 "$DIR"
umask 077
docker exec apparens-postgres-1 pg_dump -U payrent -d payrent --no-owner | gzip -9 > "$DIR/payrent-$TS.sql.gz.tmp"
gzip -t "$DIR/payrent-$TS.sql.gz.tmp"
mv "$DIR/payrent-$TS.sql.gz.tmp" "$DIR/payrent-$TS.sql.gz"
find "$DIR" -name 'payrent-*.sql.gz' -mtime +7 -delete
find "$DIR" -name '*.tmp' -mmin +60 -delete
