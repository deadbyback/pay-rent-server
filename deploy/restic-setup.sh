#!/bin/bash
# One-time setup of the off-site backup repository (restic on S3-compatible storage).
# Run on the server: sudo bash restic-setup.sh
# Secrets are typed without echo and go only to a root-only file; nothing is printed.
# Keep the passphrase outside this server too: without it the backups cannot be read.
set -euo pipefail
[ "$(id -u)" = 0 ] || { echo "run with sudo" >&2; exit 1; }
ENVF=${RESTIC_ENV:-/opt/apparens/restic.env}
[ ! -e "$ENVF" ] || { echo "$ENVF already exists; move it away first" >&2; exit 1; }
command -v restic >/dev/null || { echo "install restic first: apt-get install restic" >&2; exit 1; }

read -rp "S3 endpoint URL (https://<account>.eu.r2.cloudflarestorage.com): " ENDPOINT
read -rp "Bucket name: " BUCKET
read -rp "Access key ID: " KEYID
read -rsp "Secret access key: " SECRET; echo
read -rsp "Repository passphrase (16+ chars): " PASS; echo
read -rsp "Repeat the passphrase: " PASS2; echo
[ "$PASS" = "$PASS2" ] || { echo "passphrases differ" >&2; exit 1; }
[ "${#PASS}" -ge 16 ] || { echo "passphrase is shorter than 16 characters" >&2; exit 1; }

umask 077
{
  printf 'RESTIC_REPOSITORY=%q\n' "s3:${ENDPOINT%/}/${BUCKET}"
  printf 'AWS_ACCESS_KEY_ID=%q\n' "$KEYID"
  printf 'AWS_SECRET_ACCESS_KEY=%q\n' "$SECRET"
  printf 'AWS_DEFAULT_REGION=auto\n'
  printf 'RESTIC_PASSWORD=%q\n' "$PASS"
} > "$ENVF"
chown root:root "$ENVF"; chmod 600 "$ENVF"

set -a; . "$ENVF"; set +a
restic init
restic snapshots
echo "Off-site repository is ready. Run: systemctl start apparens-backup.service"
