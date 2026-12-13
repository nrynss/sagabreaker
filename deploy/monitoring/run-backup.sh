#!/bin/sh
# Scheduled-backup entry point (T8.8), run by
# sagabreaker-backup.service. Creates the backup directory
# (mode 0700), runs the existing deploy/backup.sh in its
# production COMPOSE_FILE form writing to
# /srv/sagabreaker/backups/, then prints the archive SHA-256
# to the journal. Retention pruning is a separate
# ExecStartPost (prune-backups.sh) in the service unit.
set -eu

BACKUP_DIR="${SAGABREAKER_BACKUP_DIR:-/srv/sagabreaker/backups}"
SCRIPT_DIR=$(CDPATH= cd -- "$(dirname "$0")" && pwd)
DEPLOY_DIR=$(dirname "$SCRIPT_DIR")

mkdir -p "$BACKUP_DIR"
chmod 0700 "$BACKUP_DIR"

# Production compose form (base + prod override). The systemd
# unit also sets this; defaulting here keeps manual runs honest.
COMPOSE_FILE="${COMPOSE_FILE:-docker-compose.yml:docker-compose.prod.yml}"
export COMPOSE_FILE

ARCHIVE="${BACKUP_DIR}/sagabreaker-backup-$(date +%Y%m%d%H%M%S).tgz"
"${DEPLOY_DIR}/backup.sh" "$ARCHIVE"
sha256sum "$ARCHIVE"
echo "run-backup: backup complete archive=${ARCHIVE}"
