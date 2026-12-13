#!/bin/sh
# Back up the Sagabreaker data volume (SQLite + WAL sidecars,
# private originals, erase state, corpus ledger) to a tarball.
#
# Usage: deploy/backup.sh [archive.tgz]
#
# Consistency: the service is stopped first, so the SQLite
# database, its -wal/-shm sidecars and the originals are copied
# as one frozen set. Restoring copies them back together
# (deploy/restore.sh); never copy the .db file without its
# sidecars while it is live.
#
# Safety: the archive is written to a temp file in the target
# directory and atomically mv'd into place only after tar
# succeeds — a failed backup never truncates an existing archive.
# A trap restarts the service on every exit path after it stops.
set -eu
cd "$(dirname "$0")"
ARCHIVE="${1:-sagabreaker-backup-$(date +%Y%m%d%H%M%S).tgz}"
case "$ARCHIVE" in
  /*) ;;
  *) ARCHIVE="$(pwd)/$ARCHIVE" ;;
esac

TMP=""
STOPPED=0
FAILED=0
restart_service() {
  if [ "$STOPPED" = 1 ]; then
    STOPPED=0
    docker compose start sagabreaker \
      || echo "backup: WARNING: failed to restart sagabreaker; run: docker compose start sagabreaker" >&2
  fi
}
cleanup() {
  rc=$?
  # Some /bin/sh implementations reset $? to 0 when running an
  # EXIT trap after an errexit-triggered exit, which would mask
  # the real failure as exit 0. FAILED (set at explicit failure
  # points) makes the exit status robust across shells. (These
  # scripts are POSIX sh: no pipefail; load-bearing commands are
  # checked explicitly instead.)
  if [ "$rc" = 0 ] && [ "$FAILED" = 1 ]; then rc=1; fi
  [ -n "$TMP" ] && rm -f "$TMP"
  restart_service
  exit "$rc"
}
trap cleanup EXIT INT TERM

if ! TMP="$(mktemp "${ARCHIVE}.tmp.XXXXXX")"; then
  FAILED=1
  echo "backup: cannot create temp file next to $ARCHIVE (unwritable target directory?)" >&2
  exit 1
fi
docker compose stop sagabreaker
STOPPED=1
# One-off container from the service image (busybox tar), mounting
# the same volume read-only via the service definition.
docker compose run --rm --no-deps -T --entrypoint tar sagabreaker czf - -C / data > "$TMP"
mv "$TMP" "$ARCHIVE"
TMP=""
restart_service
trap - EXIT INT TERM
echo "backup written to $ARCHIVE"
