package db

import (
	"context"
	"fmt"
)

type migration struct {
	version int
	name    string
	sql     string
}

var migrations = []migration{
	{
		version: 1,
		name:    "initial_schema",
		sql: `
CREATE TABLE IF NOT EXISTS users (
	id TEXT PRIMARY KEY,
	email TEXT COLLATE NOCASE,
	display_name TEXT NOT NULL,
	role TEXT NOT NULL CHECK (role IN ('admin', 'user')),
	password_hash TEXT,
	password_login_enabled INTEGER NOT NULL DEFAULT 0 CHECK (password_login_enabled IN (0, 1)),
	status TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'disabled')),
	storage_quota_bytes INTEGER CHECK (storage_quota_bytes IS NULL OR storage_quota_bytes >= 0),
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_users_email_unique ON users(email) WHERE email IS NOT NULL;

CREATE TABLE IF NOT EXISTS invite_qr_tokens (
	id TEXT PRIMARY KEY,
	user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	token_hash TEXT NOT NULL UNIQUE,
	expires_at TEXT NOT NULL,
	consumed_at TEXT,
	revoked_at TEXT,
	created_by TEXT REFERENCES users(id) ON DELETE SET NULL,
	created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_invite_qr_user_id ON invite_qr_tokens(user_id);
CREATE INDEX IF NOT EXISTS idx_invite_qr_expires_at ON invite_qr_tokens(expires_at);

CREATE TABLE IF NOT EXISTS devices (
	id TEXT PRIMARY KEY,
	user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	device_name TEXT NOT NULL,
	app_version TEXT NOT NULL DEFAULT '',
	last_seen_at TEXT NOT NULL,
	revoked_at TEXT,
	created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_devices_user_id ON devices(user_id);

CREATE TABLE IF NOT EXISTS sessions (
	id TEXT PRIMARY KEY,
	user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	device_id TEXT NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
	family_id TEXT NOT NULL,
	access_token_hash TEXT NOT NULL UNIQUE,
	access_expires_at TEXT NOT NULL,
	refresh_token_hash TEXT NOT NULL UNIQUE,
	expires_at TEXT NOT NULL,
	consumed_at TEXT,
	revoked_at TEXT,
	last_used_at TEXT,
	created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_sessions_user_id ON sessions(user_id);
CREATE INDEX IF NOT EXISTS idx_sessions_device_id ON sessions(device_id);
CREATE INDEX IF NOT EXISTS idx_sessions_family_id ON sessions(family_id);

CREATE TABLE IF NOT EXISTS upload_sessions (
	id TEXT PRIMARY KEY,
	user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	device_id TEXT REFERENCES devices(id) ON DELETE SET NULL,
	expected_size INTEGER NOT NULL CHECK (expected_size >= 0),
	received_offset INTEGER NOT NULL DEFAULT 0 CHECK (received_offset >= 0),
	expected_sha256 TEXT NOT NULL,
	chunk_size INTEGER NOT NULL CHECK (chunk_size > 0),
	temp_path TEXT NOT NULL,
	original_filename TEXT NOT NULL,
	mime_type TEXT NOT NULL,
	original_metadata_json TEXT NOT NULL DEFAULT '{}',
	expires_at TEXT NOT NULL,
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_upload_sessions_user_id ON upload_sessions(user_id);
CREATE INDEX IF NOT EXISTS idx_upload_sessions_expires_at ON upload_sessions(expires_at);

CREATE TABLE IF NOT EXISTS media_items (
	id TEXT PRIMARY KEY,
	user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	original_filename TEXT NOT NULL,
	mime_type TEXT NOT NULL,
	size_bytes INTEGER NOT NULL CHECK (size_bytes >= 0),
	sha256 TEXT NOT NULL,
	storage_path TEXT NOT NULL,
	thumb_path TEXT,
	taken_at TEXT,
	created_at TEXT NOT NULL,
	client_modified_at TEXT,
	source_metadata_json TEXT NOT NULL DEFAULT '{}',
	trashed_at TEXT,
	UNIQUE(user_id, sha256)
);
CREATE INDEX IF NOT EXISTS idx_media_user_timeline ON media_items(user_id, trashed_at, taken_at DESC, created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_media_user_sha ON media_items(user_id, sha256);

CREATE TABLE IF NOT EXISTS albums (
	id TEXT PRIMARY KEY,
	user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	name TEXT NOT NULL,
	kind TEXT NOT NULL CHECK (kind IN ('synced', 'custom')),
	source_key TEXT,
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_albums_user_source ON albums(user_id, kind, source_key) WHERE source_key IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_albums_user_id ON albums(user_id);

CREATE TABLE IF NOT EXISTS album_items (
	album_id TEXT NOT NULL REFERENCES albums(id) ON DELETE CASCADE,
	media_id TEXT NOT NULL REFERENCES media_items(id) ON DELETE CASCADE,
	created_at TEXT NOT NULL,
	PRIMARY KEY (album_id, media_id)
);
CREATE INDEX IF NOT EXISTS idx_album_items_media_id ON album_items(media_id);

CREATE TABLE IF NOT EXISTS audit_logs (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	actor_user_id TEXT REFERENCES users(id) ON DELETE SET NULL,
	action TEXT NOT NULL,
	target_type TEXT NOT NULL,
	target_id TEXT NOT NULL DEFAULT '',
	details_json TEXT NOT NULL DEFAULT '{}',
	ip_address TEXT NOT NULL DEFAULT '',
	user_agent TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_audit_logs_created_at ON audit_logs(created_at DESC);
CREATE INDEX IF NOT EXISTS idx_audit_logs_actor ON audit_logs(actor_user_id);
`,
	},
	{
		version: 2,
		name:    "album_sync_suppressions",
		sql: `
CREATE TABLE IF NOT EXISTS album_sync_suppressions (
	user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	source_key TEXT NOT NULL,
	created_at TEXT NOT NULL,
	PRIMARY KEY (user_id, source_key)
);
		`,
	},
	{
		version: 3,
		name:    "storage_mounts",
		sql: `
CREATE TABLE IF NOT EXISTS storage_mounts (
	id TEXT PRIMARY KEY,
	label TEXT NOT NULL,
	path TEXT NOT NULL UNIQUE,
	enabled INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);
ALTER TABLE media_items ADD COLUMN mount_id TEXT REFERENCES storage_mounts(id);
ALTER TABLE upload_sessions ADD COLUMN mount_id TEXT REFERENCES storage_mounts(id);
CREATE INDEX IF NOT EXISTS idx_media_items_mount_id ON media_items(mount_id);
CREATE INDEX IF NOT EXISTS idx_upload_sessions_mount_id ON upload_sessions(mount_id);
`,
	},
}

func (d *DB) Migrate(ctx context.Context) error {
	if _, err := d.SQL.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS schema_migrations (
	version INTEGER PRIMARY KEY,
	name TEXT NOT NULL,
	applied_at TEXT NOT NULL
);`); err != nil {
		return fmt.Errorf("create schema_migrations: %w", err)
	}

	for _, m := range migrations {
		var count int
		if err := d.SQL.QueryRowContext(ctx, "SELECT COUNT(1) FROM schema_migrations WHERE version = ?", m.version).Scan(&count); err != nil {
			return fmt.Errorf("check migration %d: %w", m.version, err)
		}
		if count > 0 {
			continue
		}

		tx, err := d.SQL.BeginTx(ctx, nil)
		if err != nil {
			return fmt.Errorf("begin migration %d: %w", m.version, err)
		}
		if _, err := tx.ExecContext(ctx, m.sql); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("apply migration %d (%s): %w", m.version, m.name, err)
		}
		if _, err := tx.ExecContext(ctx,
			"INSERT INTO schema_migrations (version, name, applied_at) VALUES (?, ?, ?)",
			m.version, m.name, NowUTC(),
		); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("record migration %d: %w", m.version, err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("commit migration %d: %w", m.version, err)
		}
	}
	return nil
}
