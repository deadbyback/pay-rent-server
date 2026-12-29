#!/bin/bash
# Hourly disk watchdog. Reports to a Healthchecks.io check: "fail" when the data
# filesystem (or its inodes) is at or above the threshold, a normal ping otherwise.
# If the timer, the server or its network dies, the pings stop and Healthchecks
# alerts on the missing heartbeat. Config: /opt/apparens/monitoring.env (HC_DISK_URL).
set -uo pipefail
ENVF=${MONITORING_ENV:-/opt/apparens/monitoring.env}
[ -f "$ENVF" ] && { set -a; . "$ENVF"; set +a; }
PATH_TO_CHECK=${DISK_CHECK_PATH:-/}
THRESHOLD=${DISK_THRESHOLD_PCT:-80}
HERE=$(cd "$(dirname "$0")" && pwd)

read -r USED_PCT < <(df --output=pcent "$PATH_TO_CHECK" | tail -1 | tr -dc '0-9\n')
read -r INODE_PCT < <(df --output=ipcent "$PATH_TO_CHECK" | tail -1 | tr -dc '0-9\n')
MSG="disk ${USED_PCT:-?}% inodes ${INODE_PCT:-?}% (threshold ${THRESHOLD}%)"
echo "$MSG"

if [ -z "${USED_PCT:-}" ] || [ "$USED_PCT" -ge "$THRESHOLD" ] || { [ -n "${INODE_PCT:-}" ] && [ "$INODE_PCT" -ge "$THRESHOLD" ]; }; then
  "$HERE/hc-ping.sh" "${HC_DISK_URL:-}" fail "$MSG"
  exit 1
fi
"$HERE/hc-ping.sh" "${HC_DISK_URL:-}" "" "$MSG"
