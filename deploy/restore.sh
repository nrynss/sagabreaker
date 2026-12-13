#!/bin/sh
# Restore the Sagabreaker data volume from a deploy/backup.sh archive.
#
# Usage: deploy/restore.sh [--force] archive.tgz
#
# Safety (preflight runs BEFORE the volume or service is touched):
#   1. `tar tzf` must succeed and every entry must live under the
#      top-level `data/` tree backup.sh writes.
#   2. The archive is extracted to a host staging directory and
#      must contain data/sagabreaker/sagabreaker.db.
#   3. If the current volume is non-empty, restore refuses unless
#      --force is given (service untouched).
# Only then is the service stopped (a trap restarts it on every
# exit path): the staged tree is copied into an in-volume staging
# dir, re-verified, and only then swapped over /data. A corrupt
# or wrong-layout archive therefore never destroys the live data.
# Public work/analysis IDs in the backup are the IDs the restored
# service serves: public links survive a restore.
set -eu
cd "$(dirname "$0")"

FORCE=0
ARCHIVE=""
for a in "$@"; do
  case "$a" in
    --force) FORCE=1 ;;
    --*) echo "restore: unknown option: $a" >&2; exit 2 ;;
    *)
      [ -n "$ARCHIVE" ] && { echo "restore: multiple archives given" >&2; exit 2; }
      ARCHIVE="$a" ;;
  esac
done
[ -n "$ARCHIVE" ] || { echo "usage: restore.sh [--force] archive.tgz" >&2; exit 2; }
case "$ARCHIVE" in
  /*) ;;
  *) ARCHIVE="$(pwd)/$ARCHIVE" ;;
esac
[ -f "$ARCHIVE" ] || { echo "restore: no such archive: $ARCHIVE" >&2; exit 1; }
command -v tar >/dev/null 2>&1 || { echo "restore: host tar is required for preflight staging" >&2; exit 1; }

if ! STAGE="$(mktemp -d)"; then
  echo "restore: cannot create staging directory (mktemp -d failed)" >&2
  exit 1
fi
STOPPED=0
FAILED=0
restart_service() {
  if [ "$STOPPED" = 1 ]; then
    STOPPED=0
    docker compose start sagabreaker \
      || echo "restore: WARNING: failed to restart sagabreaker; run: docker compose start sagabreaker" >&2
  fi
}
cleanup() {
  rc=$?
  # Guard against shells that reset $? to 0 in an EXIT trap
  # after errexit (see backup.sh).
  if [ "$rc" = 0 ] && [ "$FAILED" = 1 ]; then rc=1; fi
  rm -rf "$STAGE"
  restart_service
  exit "$rc"
}
trap cleanup EXIT INT TERM
fail() { FAILED=1; echo "restore: $*" >&2; exit 1; }

# ---- Preflight: archive integrity, layout, staging, volume check ----
if ! tar tzf "$ARCHIVE" > "$STAGE/listing.txt" 2>/dev/null; then
  fail "archive failed tar tzf (corrupt?): $ARCHIVE — volume and service untouched"
fi
[ -s "$STAGE/listing.txt" ] || fail "archive is empty — volume and service untouched"
if grep -vqE '^data(/|$)' "$STAGE/listing.txt"; then
  fail "archive entries are not all under top-level data/ (expected the backup.sh layout) — volume and service untouched"
fi
tar xzf "$ARCHIVE" -C "$STAGE" || fail "archive failed to extract to staging — volume and service untouched"
[ -f "$STAGE/data/sagabreaker/sagabreaker.db" ] \
  || fail "staged volume has no data/sagabreaker/sagabreaker.db — volume and service untouched"
# NOTE: this host staging copy is verification only. The swap below
# re-extracts the archive inside the volume (as the container
# user) so file modes/ownership are restored faithfully — host
# staging modes must never be copied into /data (the store
# requires e.g. sagabreaker/ to be exactly mode 0700).
if ! CURRENT="$(docker compose run --rm --no-deps -T --entrypoint sh sagabreaker -c 'ls -A /data' 2>/dev/null)"; then
  fail "cannot inspect current volume (is the image built?) — volume and service untouched"
fi
if [ -n "$(printf %s "$CURRENT" | tr -d ' \t\r\n')" ] && [ "$FORCE" != 1 ]; then
  fail "current volume is non-empty; refusing to overwrite without --force — volume and service untouched"
fi

# ---- Stop, swap staged tree into place, restart (trap-guarded) ----
docker compose stop sagabreaker
STOPPED=1
# The archive is fed on stdin (no bind mount): backup.sh writes
# it mode 0600 owned by the operator, which the container user
# could not read through a mount.
docker compose run --rm --no-deps -T \
  --entrypoint sh sagabreaker -c '
    set -eu
    rm -rf /data/.restore-staging
    mkdir -p /data/.restore-staging
    tar xzf - -C /data/.restore-staging
    test -f /data/.restore-staging/data/sagabreaker/sagabreaker.db
    for p in /data/* /data/.[!.]*; do
      [ -e "$p" ] || continue
      [ "$p" = /data/.restore-staging ] && continue
      rm -rf "$p"
    done
    for p in /data/.restore-staging/data/* /data/.restore-staging/data/.[!.]*; do
      [ -e "$p" ] || continue
      mv "$p" /data/
    done
    rmdir /data/.restore-staging/data /data/.restore-staging
  ' < "$ARCHIVE"
restart_service
trap - EXIT INT TERM
rm -rf "$STAGE"
echo "restored from $ARCHIVE"
