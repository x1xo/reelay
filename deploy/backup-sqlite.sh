#!/usr/bin/env bash
set -euo pipefail

# Online SQLite backup using VACUUM INTO (safe while Reelay is running in WAL mode).
DB_PATH="${REELAY_DB_PATH:-/var/lib/reelay/reelay.db}"
BACKUP_DIR="${REELAY_BACKUP_DIR:-/mnt/gallery/backups/sqlite}"
RETAIN_DAYS="${REELAY_BACKUP_RETAIN_DAYS:-14}"
BIN="${REELAY_BIN:-/usr/local/bin/reelay}"

mkdir -p "$BACKUP_DIR"
chmod 700 "$BACKUP_DIR"

STAMP="$(date -u +%Y%m%dT%H%M%SZ)"
DEST="${BACKUP_DIR}/reelay-${STAMP}.db"

"$BIN" backup --db "$DB_PATH" --out "$DEST"
gzip -9 "$DEST"
chmod 600 "${DEST}.gz"

# Optional integrity check reminder & retention pruning
find "$BACKUP_DIR" -name 'reelay-*.db.gz' -type f -mtime +"$RETAIN_DAYS" -delete
echo "Backup complete: ${DEST}.gz"
