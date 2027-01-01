#!/bin/bash
# One heartbeat to a Healthchecks.io check. Usage: hc-ping.sh <ping-url> [start|fail] [message]
# The URL is a bearer secret (anyone who knows it can mark the check up), so it is
# never printed. A failed ping never fails the caller: monitoring must not break
# what it watches. Without a URL (monitoring.env not set up) it does nothing.
URL=${1:-}
[ -n "$URL" ] || exit 0
SUFFIX=${2:-}
MSG=${3:-}
command -v curl >/dev/null || { echo "hc-ping: curl is not installed" >&2; exit 0; }
curl -fsS -m 10 --retry 3 --retry-delay 2 -o /dev/null \
  --data-raw "$MSG" "${URL}${SUFFIX:+/$SUFFIX}" 2>/dev/null \
  || echo "hc-ping: ping ${SUFFIX:-success} was not delivered" >&2
exit 0
