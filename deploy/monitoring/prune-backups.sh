#!/bin/sh
# Prune scheduled Sagabreaker backups (T8.8).
#
# Retention: keep the newest SAGABREAKER_BACKUP_KEEP (default 7)
# sagabreaker-backup-*.tgz files in SAGABREAKER_BACKUP_DIR
# (default /srv/sagabreaker/backups) regardless of age, and
# delete any older file that is more than
# SAGABREAKER_BACKUP_RETENTION_DAYS (default 7) days old.
# Only regular files matching sagabreaker-backup-*.tgz directly
# in the backup directory are ever considered; nothing else in
# the directory is touched. The list is printed before and after.
#
# Run by sagabreaker-backup.service via ExecStartPost, after a
# successful backup. Safe to run manually.
set -eu

BACKUP_DIR="${SAGABREAKER_BACKUP_DIR:-/srv/sagabreaker/backups}"
KEEP="${SAGABREAKER_BACKUP_KEEP:-7}"
RETENTION_DAYS="${SAGABREAKER_BACKUP_RETENTION_DAYS:-7}"

case "$BACKUP_DIR" in
  ""|/) echo "prune-backups: refusing unsafe BACKUP_DIR: ${BACKUP_DIR}" >&2; exit 1 ;;
esac
case "$KEEP" in ''|*[!0-9]*) echo "prune-backups: KEEP must be a non-negative integer" >&2; exit 1 ;; esac
case "$RETENTION_DAYS" in ''|*[!0-9]*) echo "prune-backups: RETENTION_DAYS must be a non-negative integer" >&2; exit 1 ;; esac

mkdir -p "$BACKUP_DIR"

echo "prune-backups: dir=${BACKUP_DIR} keep=${KEEP} retention_days=${RETENTION_DAYS}"
echo "prune-backups: before:"
if [ -n "$(find "$BACKUP_DIR" -maxdepth 1 -type f -name 'sagabreaker-backup-*.tgz' -print 2>/dev/null | head -n 1)" ]; then
  find "$BACKUP_DIR" -maxdepth 1 -type f -name 'sagabreaker-backup-*.tgz' -exec ls -l {} + | sort -k6,8 || true
else
  echo "  (none)"
fi

# Newest first (mtime epoch descending). Filenames produced by
# backup.sh / the backup timer contain no spaces.
_sorted=$(find "$BACKUP_DIR" -maxdepth 1 -type f -name 'sagabreaker-backup-*.tgz' -printf '%T@ %p\n' 2>/dev/null | sort -nr | awk '{ sub(/^[^ ]+ /, ""); print }' || true)

_now=$(date +%s)
_max_age=$((RETENTION_DAYS * 86400))
_idx=0
for _f in $_sorted; do
  _idx=$((_idx + 1))
  [ -f "$_f" ] || continue
  if [ "$_idx" -le "$KEEP" ]; then
    continue
  fi
  _mtime=$(stat -c %Y "$_f" 2>/dev/null || echo "")
  case "$_mtime" in ''|*[!0-9-]*) continue ;; esac
  _age=$((_now - _mtime))
  if [ "$_age" -gt "$_max_age" ]; then
    echo "prune-backups: deleting age_seconds=${_age} file=${_f}"
    rm -f "$_f"
  fi
done

echo "prune-backups: after:"
if [ -n "$(find "$BACKUP_DIR" -maxdepth 1 -type f -name 'sagabreaker-backup-*.tgz' -print 2>/dev/null | head -n 1)" ]; then
  find "$BACKUP_DIR" -maxdepth 1 -type f -name 'sagabreaker-backup-*.tgz' -exec ls -l {} + | sort -k6,8 || true
else
  echo "  (none)"
fi
echo "prune-backups: done kept_index_count=${_idx}"
