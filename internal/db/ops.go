package db

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
)

// CurrentSchemaVersion returns the latest schema version known to this build.
func CurrentSchemaVersion() int {
	return SchemaVersion + len(migrations)
}

// Ping runs a lightweight SELECT 1 query to verify database reachability (/healthz).
func (d *DB) Ping(ctx context.Context) error {
	var one int
	return d.sql.QueryRowContext(ctx, `SELECT 1`).Scan(&one)
}

// UserVersion reads PRAGMA user_version from an open DB handle.
func (d *DB) UserVersion() (int, error) {
	var v int
	if err := d.sql.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil {
		return 0, err
	}
	return v, nil
}

// VacuumInto writes a crash-consistent, self-contained SQLite snapshot to
// destPath using SQLite's online VACUUM INTO command (safe in WAL mode).
// destPath must not already exist.
func (d *DB) VacuumInto(ctx context.Context, destPath string) error {
	if _, err := d.sql.ExecContext(ctx, `VACUUM INTO ?`, destPath); err != nil {
		return fmt.Errorf("vacuum into %s: %w", destPath, err)
	}
	_ = os.Chmod(destPath, 0o600)
	return nil
}

// SnapshotFile opens an existing SQLite database at srcPath (without creating
// or migrating it) and writes a crash-consistent snapshot to destPath via
// VACUUM INTO. Safe to call while another process has srcPath open in WAL mode.
func SnapshotFile(ctx context.Context, srcPath, destPath string) (schemaVersion int, err error) {
	st, err := os.Stat(srcPath)
	if err != nil {
		return 0, fmt.Errorf("stat database %s: %w", srcPath, err)
	}
	if st.IsDir() {
		return 0, fmt.Errorf("database path %s is a directory", srcPath)
	}
	q := url.Values{}
	q.Add("_pragma", "busy_timeout(15000)")
	sqlDB, err := sql.Open("sqlite", "file:"+srcPath+"?"+q.Encode())
	if err != nil {
		return 0, err
	}
	defer sqlDB.Close()
	sqlDB.SetMaxOpenConns(1)

	if err := sqlDB.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&schemaVersion); err != nil {
		return 0, fmt.Errorf("reading schema version: %w", err)
	}
	if _, err := sqlDB.ExecContext(ctx, `VACUUM INTO ?`, destPath); err != nil {
		return 0, fmt.Errorf("vacuum into %s: %w", destPath, err)
	}
	_ = os.Chmod(destPath, 0o600)
	return schemaVersion, nil
}

// VerifySnapshot checks that dbPath is a readable, uncorrupted SQLite database
// and returns its PRAGMA user_version.
func VerifySnapshot(ctx context.Context, dbPath string) (schemaVersion int, err error) {
	q := url.Values{}
	q.Add("mode", "ro")
	q.Add("_pragma", "busy_timeout(5000)")
	sqlDB, err := sql.Open("sqlite", "file:"+dbPath+"?"+q.Encode())
	if err != nil {
		return 0, err
	}
	defer sqlDB.Close()
	sqlDB.SetMaxOpenConns(1)

	var check string
	if err := sqlDB.QueryRowContext(ctx, `PRAGMA integrity_check(1)`).Scan(&check); err != nil {
		return 0, fmt.Errorf("integrity check failed: %w", err)
	}
	if check != "ok" {
		return 0, fmt.Errorf("database integrity check failed: %s", check)
	}
	if err := sqlDB.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&schemaVersion); err != nil {
		return 0, fmt.Errorf("reading schema version: %w", err)
	}
	return schemaVersion, nil
}

// MetricsCounts returns total stored messages and tracked upload bytes (/metrics).
func (d *DB) MetricsCounts(ctx context.Context) (messages int64, uploadsBytes int64, err error) {
	if err := d.sql.QueryRowContext(ctx, `SELECT COUNT(*) FROM messages`).Scan(&messages); err != nil {
		return 0, 0, err
	}
	if err := d.sql.QueryRowContext(ctx, `SELECT COALESCE(SUM(size), 0) FROM uploads`).Scan(&uploadsBytes); err != nil {
		return 0, 0, err
	}
	return messages, uploadsBytes, nil
}
