#!/bin/bash
# Daily compressed pg_dump (7 days kept locally) and, when /opt/apparens/restic.env
# exists, an encrypted copy in off-site S3-compatible storage via restic.
# Set the off-site side up once with restic-setup.sh; check it with restore-test.sh.
set -euo pipefail
DIR=${BACKUP_DIR:-/opt/apparens/backups}
OFFSITE_ENV=${RESTIC_ENV:-/opt/apparens/restic.env}
TS=$(date -u +%Y%m%dT%H%M%SZ)
install -d -m 700 "$DIR"
umask 077
docker exec apparens-postgres-1 pg_dump -U payrent -d payrent --no-owner | gzip -9 > "$DIR/payrent-$TS.sql.gz.tmp"
gzip -t "$DIR/payrent-$TS.sql.gz.tmp"
mv "$DIR/payrent-$TS.sql.gz.tmp" "$DIR/payrent-$TS.sql.gz"
find "$DIR" -name 'payrent-*.sql.gz' -mtime +7 -delete
find "$DIR" -name '*.tmp' -mmin +60 -delete

# The local copy is already safe here: a failure below fails the unit (visible in
# systemctl) but never costs the local dump.
if [ -f "$OFFSITE_ENV" ]; then
  set -a; . "$OFFSITE_ENV"; set +a
  # systemd gives the unit no $HOME, and restic wants a cache directory.
  export RESTIC_CACHE_DIR=${RESTIC_CACHE_DIR:-/var/cache/restic}
  restic backup --quiet --host apparens --tag payrent "$DIR/payrent-$TS.sql.gz"
  restic forget --quiet --host apparens --tag payrent --keep-daily 7 --keep-weekly 4 --keep-monthly 6 --prune
  restic check --quiet
fi
