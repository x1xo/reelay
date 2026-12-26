package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
)

type DB struct {
	SQL *sql.DB
}

func Open(path string) (*DB, error) {
	if path != ":memory:" {
		dir := filepath.Dir(path)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("create db dir: %w", err)
		}
	}

	sqlDB, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}

	// Single connection eliminates SQLITE_BUSY write contention and keeps Pi memory usage tiny.
	// WAL mode still ensures safe concurrent backups via VACUUM INTO.
	sqlDB.SetMaxOpenConns(1)
	sqlDB.SetMaxIdleConns(1)
	sqlDB.SetConnMaxLifetime(0)

	pragmas := []string{
		"PRAGMA busy_timeout = 5000;",
		"PRAGMA foreign_keys = ON;",
		"PRAGMA journal_mode = WAL;",
		"PRAGMA synchronous = NORMAL;",
		"PRAGMA temp_store = MEMORY;",
		"PRAGMA cache_size = -16384;", // 16 MiB page cache for Pi
	}
	for _, p := range pragmas {
		if _, err := sqlDB.Exec(p); err != nil {
			_ = sqlDB.Close()
			return nil, fmt.Errorf("exec %q: %w", p, err)
		}
	}

	if path != ":memory:" {
		_ = os.Chmod(path, 0o600)
	}

	d := &DB{SQL: sqlDB}
	if err := d.Migrate(context.Background()); err != nil {
		_ = sqlDB.Close()
		return nil, err
	}
	return d, nil
}

func (d *DB) Close() error {
	return d.SQL.Close()
}

// WithTx executes fn inside a serialized SQLite transaction (MaxOpenConns=1 ensures atomic
// read-modify-write flows like QR redemption, refresh rotation, and quota checks cannot race).
func (d *DB) WithTx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	tx, err := d.SQL.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

// Backup writes a consistent point-in-time SQLite snapshot using VACUUM INTO.
func (d *DB) Backup(ctx context.Context, destPath string) error {
	absDest, err := filepath.Abs(destPath)
	if err != nil {
		return fmt.Errorf("resolve backup path: %w", err)
	}
	if _, err := os.Stat(absDest); err == nil {
		return fmt.Errorf("backup destination already exists: %s", absDest)
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("stat backup destination: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(absDest), 0o700); err != nil {
		return fmt.Errorf("create backup dir: %w", err)
	}

	// VACUUM INTO accepts a bound parameter in SQLite 3.27+.
	if _, err := d.SQL.ExecContext(ctx, "VACUUM INTO ?", absDest); err != nil {
		return fmt.Errorf("vacuum into backup: %w", err)
	}
	if err := os.Chmod(absDest, 0o600); err != nil {
		return fmt.Errorf("chmod backup: %w", err)
	}
	return nil
}

func NowUTC() string {
	return time.Now().UTC().Format(time.RFC3339Nano)
}

func FormatTimeUTC(t time.Time) string {
	return t.UTC().Format(time.RFC3339Nano)
}

func ParseTimeUTC(s string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t, nil
	}
	return time.Parse(time.RFC3339, s)
}
