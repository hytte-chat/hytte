// Package db is the SQLite persistence layer for hytte: accounts and their
// public/wrapped keys, login sessions, channels, channel keys, and encrypted
// messages and reactions. It uses modernc.org/sqlite, a pure-Go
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

// SchemaVersion is the PRAGMA user_version of a database with the current
// schema. Versions 1-3 were the pre-E2E-v2 schemas (plaintext or passphrase
// channels); they can't be converted, so such a database is set aside and
// replaced (see Open).
const SchemaVersion = 4

// schema creates a fresh database. Everything a user writes is end-to-end
// encrypted in the browser: the server stores ciphertext, wrapped keys and
// public keys only. Later changes go into migrations, never in here.
const schema = `
CREATE TABLE users (
	id              INTEGER PRIMARY KEY AUTOINCREMENT,
	username        TEXT    NOT NULL UNIQUE COLLATE NOCASE,
	-- bcrypt of the auth key the browser derives from the password; empty
	-- until the account is set up (accounts made with --create-user).
	auth_hash       TEXT    NOT NULL DEFAULT '',
	salt            TEXT    NOT NULL DEFAULT '', -- base64 KDF salt
	kdf             TEXT    NOT NULL DEFAULT '', -- JSON KDF parameters
	key_bundle      TEXT    NOT NULL DEFAULT '', -- private keys, wrapped by the password
	recovery_bundle TEXT    NOT NULL DEFAULT '', -- private keys, wrapped by the recovery key
	identity_key_id INTEGER REFERENCES identity_keys(id),
	created_at      INTEGER NOT NULL
);

-- Every public identity a user has had. A new one appears only when keys
-- are lost (password reset without a recovery key); old ones stay so old
-- signatures and wrapped keys still verify.
CREATE TABLE identity_keys (
	id         INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	dh         TEXT    NOT NULL, -- base64 X25519 public key
	sign       TEXT    NOT NULL, -- base64 Ed25519 public key
	created_at INTEGER NOT NULL
);
CREATE INDEX identity_keys_user ON identity_keys(user_id);

CREATE TABLE sessions (
	token_hash TEXT    PRIMARY KEY,
	user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	csrf_token TEXT    NOT NULL,
	expires_at INTEGER NOT NULL
);
CREATE INDEX sessions_user ON sessions(user_id);

-- One-time links to set (or reset) an account's password in the browser.
CREATE TABLE setup_tokens (
	token_hash TEXT    PRIMARY KEY,
	user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	expires_at INTEGER NOT NULL
);

CREATE TABLE server_secrets (
	name  TEXT PRIMARY KEY,
	value BLOB NOT NULL
);

CREATE TABLE channels (
	id             INTEGER PRIMARY KEY AUTOINCREMENT,
	name           TEXT    NOT NULL DEFAULT '',
	kind           TEXT    NOT NULL DEFAULT 'channel'
	               CHECK (kind IN ('channel', 'private', 'dm', 'group')),
	topic          TEXT    NOT NULL DEFAULT '',
	dm_key         TEXT    UNIQUE,
	-- Current key epoch; 0 = no key yet (the first member's browser makes one).
	key_epoch      INTEGER NOT NULL DEFAULT 0,
	-- Set when a member left: the next member online makes a new epoch.
	rotate_pending INTEGER NOT NULL DEFAULT 0,
	created_by     INTEGER REFERENCES users(id) ON DELETE SET NULL,
	created_at     INTEGER NOT NULL,
	archived       INTEGER NOT NULL DEFAULT 0
);
CREATE UNIQUE INDEX channels_name ON channels(name) WHERE kind IN ('channel', 'private');

CREATE TABLE channel_members (
	channel_id INTEGER NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
	user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	PRIMARY KEY (channel_id, user_id)
);
CREATE INDEX channel_members_user ON channel_members(user_id);

-- A channel key of one epoch, wrapped for one recipient identity by a sender
-- identity (X25519 + HKDF + AES-GCM in the browser).
CREATE TABLE channel_keys (
	channel_id       INTEGER NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
	epoch            INTEGER NOT NULL,
	recipient_key_id INTEGER NOT NULL REFERENCES identity_keys(id) ON DELETE CASCADE,
	sender_key_id    INTEGER NOT NULL REFERENCES identity_keys(id) ON DELETE CASCADE,
	wrapped          TEXT    NOT NULL,
	created_at       INTEGER NOT NULL,
	PRIMARY KEY (channel_id, epoch, recipient_key_id)
);
CREATE INDEX channel_keys_recipient ON channel_keys(recipient_key_id);

-- Identities that still need a channel's keys; any member's browser that
-- is online fulfils them.
CREATE TABLE key_requests (
	channel_id INTEGER NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
	key_id     INTEGER NOT NULL REFERENCES identity_keys(id) ON DELETE CASCADE,
	created_at INTEGER NOT NULL,
	PRIMARY KEY (channel_id, key_id)
);

CREATE TABLE channel_reads (
	user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	channel_id INTEGER NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
	last_read  INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (user_id, channel_id)
);

CREATE TABLE messages (
	id         INTEGER PRIMARY KEY AUTOINCREMENT,
	channel_id INTEGER NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
	parent_id  INTEGER REFERENCES messages(id) ON DELETE CASCADE,
	user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	content    TEXT    NOT NULL, -- "E2:" envelope, see static/js/e2e.js
	created_at INTEGER NOT NULL, -- unix ms
	edited     INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX messages_channel ON messages(channel_id, parent_id, id);
CREATE INDEX messages_parent ON messages(parent_id, id);

-- tag = HMAC(channel key, message, emoji) groups equal reactions without
-- telling the server which emoji it is; enc is the encrypted emoji.
CREATE TABLE reactions (
	message_id INTEGER NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
	tag        TEXT    NOT NULL,
	enc        TEXT    NOT NULL,
	user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	PRIMARY KEY (message_id, tag, user_id)
);

-- Explicit follow state; the root's author follows unless a row says 0.
CREATE TABLE thread_follows (
	message_id INTEGER NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
	user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	following  INTEGER NOT NULL,
	PRIMARY KEY (message_id, user_id)
);

CREATE TABLE thread_reads (
	user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	message_id INTEGER NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
	last_read  INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (user_id, message_id)
);

INSERT INTO channels (id, name, kind, created_at)
VALUES (1, 'general', 'channel', CAST(strftime('%s', 'now') AS INTEGER));
`

// migrations upgrade a database from SchemaVersion onwards; entry i takes
// it to SchemaVersion+i+1. Never edit an existing entry, append a new one.
var migrations = []string{
	// 5: link preview cache (internal/unfurl). Holds what public pages say
	// about themselves, keyed by a hash of the URL: no users, no messages.
	`CREATE TABLE link_previews (
		url_hash   TEXT PRIMARY KEY,
		data       BLOB,
		ok         INTEGER NOT NULL,
		fetched_at INTEGER NOT NULL
	);
	CREATE INDEX link_previews_fetched ON link_previews (fetched_at);`,
	// 6: user profiles and account-level link preview preference (Phase 6).
	// Profiles are metadata and stay unencrypted.
	`ALTER TABLE users ADD COLUMN full_name     TEXT    NOT NULL DEFAULT '';
	 ALTER TABLE users ADD COLUMN nickname      TEXT    NOT NULL DEFAULT '';
	 ALTER TABLE users ADD COLUMN avatar        TEXT    NOT NULL DEFAULT '';
	 ALTER TABLE users ADD COLUMN link_previews INTEGER NOT NULL DEFAULT 1;`,
	// 7: multi-factor authentication (TOTP, WebAuthn security keys & passkeys
	// with optional PRF-wrapped E2E key bundles, and one-time backup codes).
	`ALTER TABLE users ADD COLUMN webauthn_handle BLOB;

	 CREATE TABLE totp (
		user_id    INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
		secret     TEXT    NOT NULL,
		last_step  INTEGER NOT NULL DEFAULT 0,
		created_at INTEGER NOT NULL
	 );

	 CREATE TABLE recovery_codes (
		user_id   INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		code_hash TEXT    NOT NULL,
		used_at   INTEGER,
		PRIMARY KEY (user_id, code_hash)
	 );

	 CREATE TABLE webauthn_credentials (
		id            INTEGER PRIMARY KEY AUTOINCREMENT,
		user_id       INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		credential_id BLOB    NOT NULL UNIQUE,
		name          TEXT    NOT NULL,
		data          TEXT    NOT NULL,
		prf_bundle    TEXT    NOT NULL DEFAULT '',
		created_at    INTEGER NOT NULL,
		last_used_at  INTEGER
	 );
	 CREATE INDEX webauthn_user ON webauthn_credentials(user_id);`,
	// 8: notification settings and Web Push subscriptions. Settings are
	// metadata (keywords inside are encrypted to the user's own key); a
	// subscription belongs to the session that made it and ends with it.
	`CREATE TABLE notify_settings (
		user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
		data    TEXT    NOT NULL
	 );

	 CREATE TABLE channel_notify (
		user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		channel_id INTEGER NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
		level      TEXT    NOT NULL,
		PRIMARY KEY (user_id, channel_id)
	 );

	 CREATE TABLE push_subscriptions (
		id           INTEGER PRIMARY KEY AUTOINCREMENT,
		user_id      INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		session_hash TEXT    NOT NULL REFERENCES sessions(token_hash) ON DELETE CASCADE,
		endpoint     TEXT    NOT NULL UNIQUE,
		p256dh       TEXT    NOT NULL,
		auth         TEXT    NOT NULL,
		created_at   INTEGER NOT NULL
	 );
	 CREATE INDEX push_user ON push_subscriptions(user_id);`,
	// 9: admin & moderation (Phase 10). Roles and account state; server
	// settings changed in the admin panel; an audit log of admin actions;
	// reports of messages (with the text the reporter's browser decrypted).
	// The oldest set-up account of an existing server becomes its admin.
	`ALTER TABLE users ADD COLUMN is_admin INTEGER NOT NULL DEFAULT 0;
	 ALTER TABLE users ADD COLUMN disabled INTEGER NOT NULL DEFAULT 0;
	 ALTER TABLE users ADD COLUMN deleted  INTEGER NOT NULL DEFAULT 0;
	 UPDATE users SET is_admin = 1 WHERE id = (SELECT MIN(id) FROM users WHERE auth_hash != '');

	 CREATE TABLE server_settings (
		name  TEXT PRIMARY KEY,
		value TEXT NOT NULL
	 );

	 CREATE TABLE audit_log (
		id     INTEGER PRIMARY KEY AUTOINCREMENT,
		ts     INTEGER NOT NULL,
		actor  TEXT    NOT NULL,
		action TEXT    NOT NULL,
		target TEXT    NOT NULL DEFAULT '',
		detail TEXT    NOT NULL DEFAULT ''
	 );
	 CREATE INDEX audit_ts ON audit_log(ts);

	 CREATE TABLE reports (
		id           INTEGER PRIMARY KEY AUTOINCREMENT,
		message_id   INTEGER REFERENCES messages(id) ON DELETE SET NULL,
		channel_id   INTEGER REFERENCES channels(id) ON DELETE SET NULL,
		channel_name TEXT    NOT NULL,
		reporter     TEXT    NOT NULL,
		author       TEXT    NOT NULL,
		reason       TEXT    NOT NULL,
		content      TEXT    NOT NULL,
		created_at   INTEGER NOT NULL,
		resolved_at  INTEGER,
		resolved_by  TEXT    NOT NULL DEFAULT '',
		resolution   TEXT    NOT NULL DEFAULT ''
	 );`,
	// 10: security notice when an admin issues a setup link (HYT-01c).
	`ALTER TABLE users ADD COLUMN setup_notice_at INTEGER NOT NULL DEFAULT 0;
	 ALTER TABLE users ADD COLUMN setup_notice_by TEXT    NOT NULL DEFAULT '';`,
	// 11: persistent MFA failure lockout (HYT-04) and rejected key shares (HYT-05b).
	`ALTER TABLE users ADD COLUMN mfa_failures     INTEGER NOT NULL DEFAULT 0;
	 ALTER TABLE users ADD COLUMN mfa_locked_until INTEGER NOT NULL DEFAULT 0;
	 CREATE TABLE rejected_key_shares (
		channel_id       INTEGER NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
		epoch            INTEGER NOT NULL,
		recipient_key_id INTEGER NOT NULL,
		sender_key_id    INTEGER NOT NULL,
		PRIMARY KEY (channel_id, epoch, recipient_key_id, sender_key_id)
	 );`,
	// 12: upload tracking for per-user storage quotas and channel-delete cleanup (HYT-08c).
	`CREATE TABLE uploads (
		name       TEXT    PRIMARY KEY,
		user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		channel_id INTEGER REFERENCES channels(id) ON DELETE SET NULL,
		size       INTEGER NOT NULL,
		created_at INTEGER NOT NULL
	 );
	 CREATE INDEX uploads_user    ON uploads(user_id);
	 CREATE INDEX uploads_channel ON uploads(channel_id);`,
	// 13: owner role (HYT-14) and report encrypted envelope snapshot (HYT-15).
	`ALTER TABLE users ADD COLUMN is_owner INTEGER NOT NULL DEFAULT 0;
	 UPDATE users SET is_owner = 1 WHERE id = (SELECT MIN(id) FROM users WHERE is_admin = 1 AND deleted = 0);
	 ALTER TABLE reports ADD COLUMN envelope  TEXT    NOT NULL DEFAULT '';
	 ALTER TABLE reports ADD COLUMN parent_id INTEGER NOT NULL DEFAULT 0;`,
	// 14: optional per-user email (admin metadata, for sending setup links)
	// and a generic key/value config store (for application settings such as
	// SMTP configuration). See FEAT-SMTP.
	`ALTER TABLE users ADD COLUMN email TEXT NOT NULL DEFAULT '';
	 CREATE TABLE config (
		key   TEXT PRIMARY KEY,
		value TEXT NOT NULL
	 );`,
	// 15: per-user email verification state and single-use verification tokens
	// (completing a setup link verifies an existing address; changing email in
	// profile requires clicking a verification email).
	`ALTER TABLE users ADD COLUMN email_verified INTEGER NOT NULL DEFAULT 0;
	 CREATE TABLE email_verifications (
		token_hash TEXT    PRIMARY KEY,
		user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		email      TEXT    NOT NULL,
		expires_at INTEGER NOT NULL
	 );
	 CREATE INDEX email_verifications_user ON email_verifications(user_id);`,
	// 16: per-channel pinned messages and per-user personal bookmarks (Phase 1.2).
	`CREATE TABLE channel_pins (
		channel_id INTEGER NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
		message_id INTEGER NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
		pinned_by  INTEGER REFERENCES users(id) ON DELETE SET NULL,
		pinned_at  INTEGER NOT NULL,
		PRIMARY KEY (channel_id, message_id)
	 );
	 CREATE INDEX channel_pins_channel ON channel_pins(channel_id, pinned_at DESC);

	 CREATE TABLE bookmarks (
		user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		message_id INTEGER NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
		created_at INTEGER NOT NULL,
		PRIMARY KEY (user_id, message_id)
	 );
	 CREATE INDEX bookmarks_user ON bookmarks(user_id, created_at DESC);`,
	// 17: encrypted polls (Phase 2.1). Poll questions and options live inside
	// the E2: message envelope; votes use HMAC(channel_key, "hytte/poll/v1|msgId|optId")
	// tags so the server counts votes and enforces single/multi-choice without
	// learning the question or option labels.
	`CREATE TABLE polls (
		message_id INTEGER PRIMARY KEY REFERENCES messages(id) ON DELETE CASCADE,
		channel_id INTEGER NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
		multi      INTEGER NOT NULL DEFAULT 0,
		anonymous  INTEGER NOT NULL DEFAULT 0,
		closes_at  INTEGER NOT NULL DEFAULT 0,
		closed_at  INTEGER NOT NULL DEFAULT 0
	 );
	 CREATE TABLE poll_votes (
		message_id INTEGER NOT NULL REFERENCES messages(id) ON DELETE CASCADE,
		tag        TEXT    NOT NULL,
		user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		voted_at   INTEGER NOT NULL,
		PRIMARY KEY (message_id, tag, user_id)
	 );
	 CREATE INDEX poll_votes_msg ON poll_votes(message_id);`,
	// 18: custom user statuses with optional auto-expiry (Phase 2.2).
	`ALTER TABLE users ADD COLUMN status_emoji      TEXT    NOT NULL DEFAULT '';
	 ALTER TABLE users ADD COLUMN status_text       TEXT    NOT NULL DEFAULT '';
	 ALTER TABLE users ADD COLUMN status_expires_at INTEGER NOT NULL DEFAULT 0;`,
	// 19: custom server emoji (Phase 2.3).
	`CREATE TABLE custom_emoji (
		name         TEXT    PRIMARY KEY COLLATE NOCASE,
		content_type TEXT    NOT NULL,
		file_name    TEXT    NOT NULL,
		created_by   INTEGER REFERENCES users(id) ON DELETE SET NULL,
		created_at   INTEGER NOT NULL
	 );`,
	// 20: active session metadata for device management (Phase 3.1).
	`ALTER TABLE sessions ADD COLUMN id           TEXT    NOT NULL DEFAULT '';
	 ALTER TABLE sessions ADD COLUMN user_agent   TEXT    NOT NULL DEFAULT '';
	 ALTER TABLE sessions ADD COLUMN created_at   INTEGER NOT NULL DEFAULT 0;
	 ALTER TABLE sessions ADD COLUMN last_seen_at INTEGER NOT NULL DEFAULT 0;
	 UPDATE sessions SET id = substr(token_hash, 1, 16) WHERE id = '';
	 CREATE INDEX sessions_id ON sessions(user_id, id);`,
	// 21: OpenID Connect (OIDC / SSO) linked identities (Phase 3.2).
	`CREATE TABLE oidc_identities (
		issuer    TEXT    NOT NULL,
		subject   TEXT    NOT NULL,
		user_id   INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		email     TEXT    NOT NULL DEFAULT '',
		linked_at INTEGER NOT NULL,
		PRIMARY KEY (issuer, subject)
	 );
	 CREATE INDEX oidc_identities_user ON oidc_identities(user_id);`,
	// 22: per-channel disappearing messages / retention policy (Phase 3.3).
	`ALTER TABLE channels ADD COLUMN retention_seconds INTEGER NOT NULL DEFAULT 0;`,
	// 23: reusable multi-use invite links (Phase 3.4).
	`CREATE TABLE invite_links (
		id         INTEGER PRIMARY KEY AUTOINCREMENT,
		token_hash TEXT    NOT NULL UNIQUE,
		label      TEXT    NOT NULL DEFAULT '',
		max_uses   INTEGER NOT NULL DEFAULT 0,
		use_count  INTEGER NOT NULL DEFAULT 0,
		expires_at INTEGER NOT NULL DEFAULT 0,
		created_by INTEGER REFERENCES users(id) ON DELETE SET NULL,
		created_at INTEGER NOT NULL,
		revoked_at INTEGER NOT NULL DEFAULT 0
	 );`,
	// 24: bot accounts and scoped bearer tokens (Phase 5.2).
	`ALTER TABLE users ADD COLUMN is_bot INTEGER NOT NULL DEFAULT 0;
	 CREATE TABLE bot_tokens (
		id           INTEGER PRIMARY KEY AUTOINCREMENT,
		user_id      INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		name         TEXT    NOT NULL DEFAULT '',
		token_hash   TEXT    NOT NULL UNIQUE,
		created_by   INTEGER REFERENCES users(id) ON DELETE SET NULL,
		created_at   INTEGER NOT NULL,
		last_used_at INTEGER NOT NULL DEFAULT 0,
		revoked_at   INTEGER NOT NULL DEFAULT 0
	 );
	 CREATE INDEX bot_tokens_user ON bot_tokens(user_id);`,
	// 25: per-epoch channel key commitments (M-5). Written once by the
	// rotation that starts the epoch; older epochs have none.
	`CREATE TABLE channel_epochs (
		channel_id INTEGER NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
		epoch      INTEGER NOT NULL,
		key_commit TEXT    NOT NULL,
		PRIMARY KEY (channel_id, epoch)
	 );`,
	// 26: how each session signed in (M-2): 'local' (password), 'oidc'
	// (SSO) or 'passkey'. --oidc-trust-idp-mfa only applies to 'oidc'.
	`ALTER TABLE sessions ADD COLUMN auth_method TEXT NOT NULL DEFAULT 'local';`,
	// 27: per-user client preferences (sidebar sections and favourites,
	// 1.3), sealed in the browser to the user's own identity key ("S1:…").
	// The server sees only their size and when they change. version is a
	// compare-and-swap counter so two devices can't overwrite each other.
	`CREATE TABLE user_prefs (
		user_id    INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
		data       TEXT    NOT NULL,
		version    INTEGER NOT NULL,
		updated_at INTEGER NOT NULL
	 );`,
	// 28: scheduled messages (1.3). content is a normal v3 envelope,
	// encrypted when it was scheduled; the server posts it at send_at after
	// checking membership and the key again. status 'pending' waits,
	// 'reencrypt' waits for the sender's browser to re-encrypt it for a new
	// conversation key, 'failed' can't be sent (error says why).
	`CREATE TABLE scheduled_messages (
		id         INTEGER PRIMARY KEY,
		user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		channel_id INTEGER NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
		parent_id  INTEGER NOT NULL DEFAULT 0,
		content    TEXT    NOT NULL,
		send_at    INTEGER NOT NULL,
		created_at INTEGER NOT NULL,
		status     TEXT    NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'reencrypt', 'failed')),
		error      TEXT    NOT NULL DEFAULT ''
	 );
	 CREATE INDEX scheduled_due ON scheduled_messages(status, send_at);
	 CREATE INDEX scheduled_user ON scheduled_messages(user_id);`,
	// 29: user groups (1.3): @handle mentions that reach a team. Handles
	// share the namespace with usernames (case-insensitive), enforced
	// here in both directions so every way of creating an account obeys it.
	`CREATE TABLE user_groups (
		id          INTEGER PRIMARY KEY,
		handle      TEXT    NOT NULL UNIQUE COLLATE NOCASE,
		name        TEXT    NOT NULL,
		description TEXT    NOT NULL DEFAULT '',
		created_by  INTEGER REFERENCES users(id) ON DELETE SET NULL,
		created_at  INTEGER NOT NULL
	 );
	 CREATE TABLE user_group_members (
		group_id INTEGER NOT NULL REFERENCES user_groups(id) ON DELETE CASCADE,
		user_id  INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		PRIMARY KEY (group_id, user_id)
	 );
	 CREATE INDEX user_group_members_user ON user_group_members(user_id);
	 CREATE TRIGGER user_groups_handle_free BEFORE INSERT ON user_groups
	 WHEN EXISTS (SELECT 1 FROM users WHERE username = NEW.handle)
	 BEGIN SELECT RAISE(ABORT, 'UNIQUE constraint failed: user_groups.handle (username)'); END;
	 CREATE TRIGGER users_name_not_group BEFORE INSERT ON users
	 WHEN EXISTS (SELECT 1 FROM user_groups WHERE handle = NEW.username)
	 BEGIN SELECT RAISE(ABORT, 'UNIQUE constraint failed: users.username (group)'); END;
	 CREATE TRIGGER users_rename_not_group BEFORE UPDATE OF username ON users
	 WHEN EXISTS (SELECT 1 FROM user_groups WHERE handle = NEW.username)
	 BEGIN SELECT RAISE(ABORT, 'UNIQUE constraint failed: users.username (group)'); END;`,
	// 30: bot slash commands (1.3). Public metadata, like a bot's name: the
	// invocations themselves are sealed to the bot and never stored.
	`CREATE TABLE bot_commands (
		bot_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
		name TEXT NOT NULL,
		description TEXT NOT NULL DEFAULT '',
		usage TEXT NOT NULL DEFAULT '',
		position INTEGER NOT NULL DEFAULT 0,
		PRIMARY KEY (bot_id, name)
	)`,
}

// LegacySuffix is appended to a pre-E2E-v2 database (and its uploads
// directory) when Open sets it aside.
const LegacySuffix = ".pre-e2e-v2"

// Open opens (creating if needed) the database at path and migrates it to
// the latest schema. A database from before E2E v2 is renamed to
// path+LegacySuffix and a fresh one takes its place; replaced reports that.
func Open(path string) (*DB, error) {
	d, _, err := OpenReport(path)
	return d, err
}

// OpenReport is Open that also tells whether an old database was set aside.
func OpenReport(path string) (d *DB, replaced bool, err error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, false, fmt.Errorf("creating db dir: %w", err)
	}
	sqlDB, err := openSQL(path)
	if err != nil {
		return nil, false, err
	}
	var version int
	if err := sqlDB.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		sqlDB.Close()
		return nil, false, fmt.Errorf("reading schema version: %w", err)
	}
	if version > 0 && version < SchemaVersion {
		if err := setAside(sqlDB, path); err != nil {
			return nil, false, err
		}
		replaced = true
		if sqlDB, err = openSQL(path); err != nil {
			return nil, false, err
		}
	}
	// The DB holds password hashes, wrapped keys and session hashes.
	_ = os.Chmod(path, 0o600)
	_ = os.Chmod(path+"-wal", 0o600)
	_ = os.Chmod(path+"-shm", 0o600)

	d = &DB{sql: sqlDB}
	if err := d.migrate(); err != nil {
		sqlDB.Close()
		return nil, false, err
	}
	// Tighten WAL/SHM created during migration as well.
	_ = os.Chmod(path+"-wal", 0o600)
	_ = os.Chmod(path+"-shm", 0o600)
	return d, replaced, nil
}

func openSQL(path string) (*sql.DB, error) {
	q := url.Values{}
	q.Add("_pragma", "foreign_keys(1)")
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "journal_mode(WAL)")
	sqlDB, err := sql.Open("sqlite", "file:"+path+"?"+q.Encode())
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
	return sqlDB, nil
}

// setAside folds the WAL into the old database file, closes it and renames
// it out of the way (keeping any earlier backup).
func setAside(sqlDB *sql.DB, path string) error {
	_, _ = sqlDB.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
	if err := sqlDB.Close(); err != nil {
		return err
	}
	backup := path + LegacySuffix
	if _, err := os.Stat(backup); err == nil {
		backup = fmt.Sprintf("%s.%d", backup, time.Now().Unix())
	}
	if err := os.Rename(path, backup); err != nil {
		return fmt.Errorf("setting the old database aside: %w", err)
	}
	for _, ext := range []string{"-wal", "-shm"} {
		_ = os.Remove(path + ext)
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
	if version == 0 {
		if err := d.inTx(schema, SchemaVersion); err != nil {
			return fmt.Errorf("creating schema: %w", err)
		}
		version = SchemaVersion
	}
	for i := version - SchemaVersion; i < len(migrations); i++ {
		if err := d.inTx(migrations[i], SchemaVersion+i+1); err != nil {
			return fmt.Errorf("migration %d: %w", SchemaVersion+i+1, err)
		}
	}
	return nil
}

func (d *DB) inTx(stmts string, version int) error {
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(stmts); err != nil {
		return err
	}
	// PRAGMA doesn't accept bind parameters.
	if _, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, version)); err != nil {
		return err
	}
	return tx.Commit()
}
