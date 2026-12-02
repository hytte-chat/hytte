// Package db is the SQLite persistence layer for hytte: users, login
// sessions, chat messages and reactions. It uses modernc.org/sqlite, a pure-Go
// driver, so the binary stays CGo-free.
package db

import (
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
)

// ErrNotFound is returned when a looked-up row does not exist (or, for
// ownership-checked mutations, does not belong to the acting user).
var ErrNotFound = errors.New("not found")

// DB wraps the SQL handle.
type DB struct {
	sql *sql.DB
}

// migrations are applied in order; the index+1 is stored in PRAGMA user_version.
// Never edit an existing entry — append a new one.
var migrations = []string{
	// v1: initial schema
	`
	CREATE TABLE users (
		id            INTEGER PRIMARY KEY AUTOINCREMENT,
		username      TEXT    NOT NULL UNIQUE COLLATE NOCASE,
		password_hash TEXT    NOT NULL,
		created_at    INTEGER NOT NULL
	);
	CREATE TABLE sessions (
		token_hash TEXT    PRIMARY KEY,
		user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		csrf_token TEXT    NOT NULL,
		expires_at INTEGER NOT NULL
	);
	CREATE INDEX sessions_user ON sessions(user_id);
	CREATE TABLE messages (
		id      INTEGER PRIMARY KEY AUTOINCREMENT,
		user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		content TEXT    NOT NULL,
		time    TEXT    NOT NULL,
		edited  INTEGER NOT NULL DEFAULT 0
	);
	CREATE TABLE reactions (
		message_id INTEGER NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
		emoji      TEXT    NOT NULL,
		user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		PRIMARY KEY (message_id, emoji, user_id)
	);
	`,

	// v2: channels (public, private, DMs, group DMs), threads, read state.
	// Existing history becomes #general. ALTER TABLE ... REFERENCES needs a
	// NULL default while foreign keys are on, hence the nullable columns.
	`
	CREATE TABLE channels (
		id         INTEGER PRIMARY KEY AUTOINCREMENT,
		name       TEXT    NOT NULL DEFAULT '',
		kind       TEXT    NOT NULL DEFAULT 'channel'
		           CHECK (kind IN ('channel', 'private', 'dm', 'group')),
		topic      TEXT    NOT NULL DEFAULT '',
		dm_key     TEXT    UNIQUE,
		e2e        INTEGER NOT NULL DEFAULT 0,
		e2e_salt   TEXT    NOT NULL DEFAULT '',
		e2e_check  TEXT    NOT NULL DEFAULT '',
		created_by INTEGER REFERENCES users(id) ON DELETE SET NULL,
		created_at INTEGER NOT NULL,
		archived   INTEGER NOT NULL DEFAULT 0
	);
	CREATE UNIQUE INDEX channels_name ON channels(name) WHERE kind IN ('channel', 'private');

	CREATE TABLE channel_members (
		channel_id INTEGER NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
		user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		PRIMARY KEY (channel_id, user_id)
	);
	CREATE INDEX channel_members_user ON channel_members(user_id);

	CREATE TABLE channel_reads (
		user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		channel_id INTEGER NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
		last_read  INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY (user_id, channel_id)
	);

	INSERT INTO channels (id, name, kind, e2e, created_at)
	VALUES (1, 'general', 'channel',
	        EXISTS (SELECT 1 FROM messages WHERE content LIKE 'ENC:%'),
	        CAST(strftime('%s', 'now') AS INTEGER));

	ALTER TABLE messages ADD COLUMN channel_id INTEGER REFERENCES channels(id) ON DELETE CASCADE;
	ALTER TABLE messages ADD COLUMN parent_id  INTEGER REFERENCES messages(id) ON DELETE CASCADE;
	ALTER TABLE messages ADD COLUMN created_at INTEGER NOT NULL DEFAULT 0;
	UPDATE messages SET channel_id = 1;
	CREATE INDEX messages_channel ON messages(channel_id, parent_id, id);
	CREATE INDEX messages_parent ON messages(parent_id, id);

	-- Explicit follow state; the root's author follows unless a row says 0.
	CREATE TABLE thread_follows (
		message_id INTEGER NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
		user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		following  INTEGER NOT NULL,
		PRIMARY KEY (message_id, user_id)
	);

	-- Existing users have read everything so far.
	INSERT INTO channel_reads (user_id, channel_id, last_read)
	SELECT id, 1, COALESCE((SELECT MAX(id) FROM messages), 0) FROM users;
	`,

	// v3: per-thread read state for followed-thread unread tracking.
	`
	CREATE TABLE thread_reads (
		user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		message_id INTEGER NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
		last_read  INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY (user_id, message_id)
	);
	INSERT OR IGNORE INTO thread_reads (user_id, message_id, last_read)
	SELECT u.id, m.parent_id, MAX(m.id)
	FROM users u
	CROSS JOIN messages m
	WHERE m.parent_id IS NOT NULL
	GROUP BY u.id, m.parent_id;
	`,
}

// Open opens (creating if needed) the database at path and migrates it to the
// latest schema.
func Open(path string) (*DB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("creating db dir: %w", err)
	}
	q := url.Values{}
	q.Add("_pragma", "foreign_keys(1)")
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "journal_mode(WAL)")
	dsn := "file:" + path + "?" + q.Encode()

	sqlDB, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// SQLite allows a single writer; one connection keeps things simple and
	// avoids SQLITE_BUSY under concurrent websocket writes.
	sqlDB.SetMaxOpenConns(1)

	if err := sqlDB.Ping(); err != nil {
		sqlDB.Close()
		return nil, fmt.Errorf("opening %s: %w", path, err)
	}
	// The DB holds password hashes and session hashes — keep it private.
	_ = os.Chmod(path, 0o600)

	d := &DB{sql: sqlDB}
	if err := d.migrate(); err != nil {
		sqlDB.Close()
		return nil, err
	}
	if err := d.backfillTimestamps(); err != nil {
		sqlDB.Close()
		return nil, fmt.Errorf("backfilling message timestamps: %w", err)
	}
	return d, nil
}

// backfillTimestamps gives messages from before schema v2 a created_at,
// parsed from their display time (which was written in the server's local
// time zone). Idempotent: only rows still at 0 are touched.
func (d *DB) backfillTimestamps() error {
	rows, err := d.sql.Query(`SELECT id, time FROM messages WHERE created_at = 0`)
	if err != nil {
		return err
	}
	type fix struct {
		id int
		ts int64
	}
	var fixes []fix
	for rows.Next() {
		var id int
		var s string
		if err := rows.Scan(&id, &s); err != nil {
			rows.Close()
			return err
		}
		t, err := time.ParseInLocation(TimeFormat, s, time.Local)
		if err != nil {
			t = time.Unix(0, 0)
		}
		fixes = append(fixes, fix{id, t.UnixMilli()})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, f := range fixes {
		if _, err := d.sql.Exec(`UPDATE messages SET created_at = ? WHERE id = ?`, f.ts, f.id); err != nil {
			return err
		}
	}
	return nil
}

// Close closes the database.
func (d *DB) Close() error { return d.sql.Close() }

func (d *DB) migrate() error {
	var version int
	if err := d.sql.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		return fmt.Errorf("reading schema version: %w", err)
	}
	for i := version; i < len(migrations); i++ {
		tx, err := d.sql.Begin()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(migrations[i]); err != nil {
			tx.Rollback()
			return fmt.Errorf("migration %d: %w", i+1, err)
		}
		// PRAGMA doesn't accept bind parameters.
		if _, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, i+1)); err != nil {
			tx.Rollback()
			return fmt.Errorf("migration %d: %w", i+1, err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("migration %d: %w", i+1, err)
		}
	}
	return nil
}
