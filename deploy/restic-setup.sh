#!/bin/bash
# One-time setup of the off-site backup repository (restic on S3-compatible storage).
# Run on the server: sudo bash restic-setup.sh
# Secrets are typed without echo and go only to a root-only file; only their lengths
# are printed. Keep the passphrase outside this server too: without it the backups
# cannot be read.
set -euo pipefail
[ "$(id -u)" = 0 ] || { echo "run with sudo" >&2; exit 1; }
ENVF=${RESTIC_ENV:-/opt/apparens/restic.env}
[ ! -e "$ENVF" ] || { echo "$ENVF already exists; move it away first" >&2; exit 1; }
command -v restic >/dev/null || { echo "install restic first: apt-get install restic" >&2; exit 1; }

TMP=$(mktemp "$(dirname "$ENVF")/.restic.env.XXXXXX")
cleanup() { [ -n "${TMP:-}" ] && [ -f "$TMP" ] && unlink "$TMP"; return 0; }
trap cleanup EXIT   # an aborted run never leaves a half-written env file

# A terminal can wrap pasted text in bracketed-paste markers (ESC[200~ ... ESC[201~)
# or show them as literal ^[[200~. read -e lets readline swallow the real ones; the
# filter drops any that still get through, then every remaining control character.
clean() {
  sed -E $'s/\x1b\\[20[01]~//g; s/\\^\\[\\[20[01]~//g' <<<"$1" | tr -d '[:cntrl:]'
}
ask()  { local v; read -e -r -p "$1" v; clean "$v"; }
asks() { local v; read -e -r -s -p "$1" v; echo >&2; clean "$v"; }
trim() { local v=$1; v=${v#"${v%%[![:space:]]*}"}; v=${v%"${v##*[![:space:]]}"}; printf '%s' "$v"; }

ENDPOINT=$(trim "$(ask "S3 endpoint URL (https://<account>.eu.r2.cloudflarestorage.com): ")")
ENDPOINT=${ENDPOINT%/}
BUCKET=$(trim "$(ask "Bucket name: ")")
KEYID=$(trim "$(ask "Access key ID: ")")
SECRET=$(trim "$(asks "Secret access key: ")")
PASS=$(asks "Repository passphrase (16+ chars): ")
PASS2=$(asks "Repeat the passphrase: ")

[[ "$ENDPOINT" =~ ^https://[A-Za-z0-9.-]+$ ]] || { echo "endpoint must look like https://<host> (no path)" >&2; exit 1; }
[[ "$BUCKET" =~ ^[a-z0-9][a-z0-9.-]{2,62}$ ]] || { echo "bucket name looks wrong" >&2; exit 1; }
[[ "$KEYID" =~ ^[A-Za-z0-9]+$ ]] || { echo "access key ID must be letters and digits only" >&2; exit 1; }
[[ "$SECRET" =~ ^[A-Za-z0-9]+$ ]] || { echo "secret access key must be letters and digits only" >&2; exit 1; }
[ "$PASS" = "$PASS2" ] || { echo "passphrases differ" >&2; exit 1; }
[ "${#PASS}" -ge 16 ] || { echo "passphrase is shorter than 16 characters" >&2; exit 1; }
echo "endpoint: ${ENDPOINT%%.*}.<hidden> | bucket: $BUCKET | key ID length: ${#KEYID} | secret length: ${#SECRET} | passphrase length: ${#PASS}"

umask 077
{
  printf 'RESTIC_REPOSITORY=%q\n' "s3:${ENDPOINT}/${BUCKET}"
  printf 'AWS_ACCESS_KEY_ID=%q\n' "$KEYID"
  printf 'AWS_SECRET_ACCESS_KEY=%q\n' "$SECRET"
  printf 'AWS_DEFAULT_REGION=auto\n'
  printf 'RESTIC_PASSWORD=%q\n' "$PASS"
} > "$TMP"
chown root:root "$TMP"; chmod 600 "$TMP"

# Initialise from the temporary file; it becomes the real one only if that works.
( set -a; . "$TMP"; set +a; restic init; restic snapshots )
mv "$TMP" "$ENVF"
echo "Off-site repository is ready. Run: systemctl start apparens-backup.service"
