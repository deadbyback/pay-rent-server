#!/bin/bash
# Daily compressed pg_dump (7 days kept locally) and, when /opt/apparens/restic.env
# exists, an encrypted copy in off-site S3-compatible storage via restic.
# Set the off-site side up once with restic-setup.sh; check it with restore-test.sh.
# When /opt/apparens/monitoring.env sets HC_BACKUP_URL, the run reports to
# Healthchecks.io: "start" first, then a success ping only after every step below
# (dump, off-site copy, prune, check) passed, or "fail" on any error. A run that
# never happens sends nothing, and Healthchecks alerts on the missing ping.
set -euo pipefail
HERE=$(cd "$(dirname "$0")" && pwd)
MONITORING_ENV=${MONITORING_ENV:-/opt/apparens/monitoring.env}
if [ -f "$MONITORING_ENV" ]; then set -a; . "$MONITORING_ENV"; set +a; fi
HC_BACKUP_URL=${HC_BACKUP_URL:-}
"$HERE/hc-ping.sh" "$HC_BACKUP_URL" start
trap 'rc=$?; if [ "$rc" -eq 0 ]; then "$HERE/hc-ping.sh" "$HC_BACKUP_URL"; else "$HERE/hc-ping.sh" "$HC_BACKUP_URL" fail "backup.sh exited with $rc"; fi' EXIT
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
  restic backup --quiet --host apparens --tag payrent "$DIR/payrent-$TS.sql.gz"
  restic forget --quiet --host apparens --tag payrent --keep-daily 7 --keep-weekly 4 --keep-monthly 6 --prune
  restic check --quiet
fi
