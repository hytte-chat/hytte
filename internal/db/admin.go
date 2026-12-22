package db

import (
	"database/sql"
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Admin & moderation (Phase 10). Admins act on metadata — accounts,
// channels, settings — and on messages members report; they can't read
// messages, which stay end-to-end encrypted.

var (
	ErrLastAdmin = errors.New("a server needs at least one admin")
	ErrDisabled  = errors.New("this account is disabled")
	ErrProtected = errors.New("#general can't be archived or deleted")
)

// DeletedPrefix starts a deleted account's username. '~' is not allowed in
// usernames, so nobody can register it or be mentioned by it.
const DeletedPrefix = "~deleted-"

const auditKeep = 365 * 24 * time.Hour

// ── Roles & account state ───────────────────────────────────────────────────

// IsAdmin reports whether userID is an admin (bots are never admins).
func (d *DB) IsAdmin(userID int64) (bool, error) {
	var a bool
	err := d.sql.QueryRow(`SELECT is_admin != 0 AND is_bot = 0 FROM users WHERE id = ? AND deleted = 0`, userID).Scan(&a)
	if errors.Is(err, sql.ErrNoRows) {
		return false, ErrNotFound
	}
	return a, err
}

// CountAdmins counts active (not disabled) human admins.
func (d *DB) CountAdmins() (int, error) {
	var n int
	err := d.sql.QueryRow(`SELECT COUNT(*) FROM users WHERE is_admin = 1 AND is_bot = 0 AND disabled = 0 AND deleted = 0`).Scan(&n)
	return n, err
}

// AdminIDs lists the active human admins.
func (d *DB) AdminIDs() ([]int64, error) {
	rows, err := d.sql.Query(`SELECT id FROM users WHERE is_admin = 1 AND is_bot = 0 AND disabled = 0 AND deleted = 0`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// SetAdmin promotes or demotes userID; the last active admin stays. Bots
// cannot hold admin privileges (Phase 5.2).
func (d *DB) SetAdmin(userID int64, on bool) error {
	if on {
		if isBot, err := d.IsBot(userID); err == nil && isBot {
			return ErrBotAccount
		}
	} else {
		if err := d.keepAnAdmin(userID); err != nil {
			return err
		}
	}
	res, err := d.sql.Exec(`UPDATE users SET is_admin = ? WHERE id = ? AND deleted = 0 AND is_bot = 0`, on, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// IsOwner reports whether userID holds the instance owner role (HYT-14).
func (d *DB) IsOwner(userID int64) (bool, error) {
	var owner bool
	err := d.sql.QueryRow(`SELECT is_owner != 0 AND is_bot = 0 FROM users WHERE id = ? AND deleted = 0`, userID).Scan(&owner)
	if errors.Is(err, sql.ErrNoRows) {
		return false, ErrNotFound
	}
	return owner, err
}

// SetOwner grants userID the owner (and admin) role (--make-owner, HYT-14).
func (d *DB) SetOwner(userID int64) error {
	if isBot, err := d.IsBot(userID); err == nil && isBot {
		return ErrBotAccount
	}
	res, err := d.sql.Exec(`UPDATE users SET is_owner = 1, is_admin = 1 WHERE id = ? AND deleted = 0 AND is_bot = 0`, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// keepAnAdmin fails if userID is the only active admin.
func (d *DB) keepAnAdmin(userID int64) error {
	var admin, disabled bool
	if err := d.sql.QueryRow(`SELECT is_admin, disabled FROM users WHERE id = ?`, userID).Scan(&admin, &disabled); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	if !admin || disabled {
		return nil
	}
	n, err := d.CountAdmins()
	if err != nil {
		return err
	}
	if n <= 1 {
		return ErrLastAdmin
	}
	return nil
}

// SetDisabled locks an account out (ending its sessions) or lets it back in.
func (d *DB) SetDisabled(userID int64, on bool) error {
	if on {
		if err := d.keepAnAdmin(userID); err != nil {
			return err
		}
	}
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`UPDATE users SET disabled = ? WHERE id = ? AND deleted = 0`, on, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	if on {
		for _, q := range []string{
			`DELETE FROM sessions WHERE user_id = ?`,
			`DELETE FROM setup_tokens WHERE user_id = ?`,
			`UPDATE channels SET rotate_pending = 1 WHERE key_epoch > 0 AND (
				(kind = 'channel' AND (SELECT is_bot FROM users WHERE id = ?) = 0)
				OR id IN (SELECT channel_id FROM channel_members WHERE user_id = ?)
			)`,
		} {
			var args []any = []any{userID}
			if strings.Contains(q, "rotate_pending") {
				args = []any{userID, userID}
			}
			if _, err := tx.Exec(q, args...); err != nil {
				return err
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	return d.SyncAllKeyRequests()
}

// DeletedUser is what DeleteUser removed, for the caller to tidy up.
type DeletedUser struct {
	Name     string
	Avatar   string  // avatar file to remove
	Channels []int64 // 1:1 DMs that were deleted
	Left     []int64 // groups and private channels the user left
}

// DeleteUser removes an account (D10.5): sign-in, keys to unwrap anything
// new, profile, MFA, push, 1:1 DMs and memberships go. The row stays as a
// tombstone ("~deleted-<id>") so their messages in shared conversations
// keep an author and their old signatures still verify.
func (d *DB) DeleteUser(userID int64) (DeletedUser, error) {
	if err := d.keepAnAdmin(userID); err != nil {
		return DeletedUser{}, err
	}
	tx, err := d.sql.Begin()
	if err != nil {
		return DeletedUser{}, err
	}
	defer tx.Rollback()
	var out DeletedUser
	var wasBot bool
	if err := tx.QueryRow(`SELECT username, avatar, is_bot != 0 FROM users WHERE id = ? AND deleted = 0`, userID).Scan(&out.Name, &out.Avatar, &wasBot); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return DeletedUser{}, ErrNotFound
		}
		return DeletedUser{}, err
	}

	rows, err := tx.Query(`SELECT c.id, c.kind FROM channels c JOIN channel_members m ON m.channel_id = c.id WHERE m.user_id = ?`, userID)
	if err != nil {
		return DeletedUser{}, err
	}
	for rows.Next() {
		var id int64
		var kind string
		if err := rows.Scan(&id, &kind); err != nil {
			rows.Close()
			return DeletedUser{}, err
		}
		if kind == KindDM {
			out.Channels = append(out.Channels, id)
		} else {
			out.Left = append(out.Left, id)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return DeletedUser{}, err
	}
	for _, id := range out.Channels {
		if _, err := tx.Exec(`DELETE FROM channels WHERE id = ?`, id); err != nil {
			return DeletedUser{}, err
		}
	}
	for _, id := range out.Left {
		if _, err := tx.Exec(`DELETE FROM channel_members WHERE channel_id = ? AND user_id = ?`, id, userID); err != nil {
			return DeletedUser{}, err
		}
		if _, err := tx.Exec(`UPDATE channels SET rotate_pending = 1 WHERE id = ? AND key_epoch > 0`, id); err != nil {
			return DeletedUser{}, err
		}
	}
	for _, q := range []string{
		`DELETE FROM sessions WHERE user_id = ?`,
		`DELETE FROM setup_tokens WHERE user_id = ?`,
		`DELETE FROM totp WHERE user_id = ?`,
		`DELETE FROM recovery_codes WHERE user_id = ?`,
		`DELETE FROM webauthn_credentials WHERE user_id = ?`,
		`DELETE FROM push_subscriptions WHERE user_id = ?`,
		`DELETE FROM notify_settings WHERE user_id = ?`,
		`DELETE FROM channel_notify WHERE user_id = ?`,
		`DELETE FROM channel_reads WHERE user_id = ?`,
		`DELETE FROM thread_reads WHERE user_id = ?`,
		`DELETE FROM thread_follows WHERE user_id = ?`,
		`DELETE FROM email_verifications WHERE user_id = ?`,
		`DELETE FROM oidc_identities WHERE user_id = ?`,
		`DELETE FROM bookmarks WHERE user_id = ?`,
		`DELETE FROM bot_tokens WHERE user_id = ?`,
		`DELETE FROM user_prefs WHERE user_id = ?`,
		`DELETE FROM scheduled_messages WHERE user_id = ?`,
		`DELETE FROM user_group_members WHERE user_id = ?`,
		`DELETE FROM bot_commands WHERE bot_id = ?`,
		`DELETE FROM channel_keys WHERE recipient_key_id IN (SELECT id FROM identity_keys WHERE user_id = ?)`,
		`DELETE FROM key_requests WHERE key_id IN (SELECT id FROM identity_keys WHERE user_id = ?)`,
	} {
		if _, err := tx.Exec(q, userID); err != nil {
			return DeletedUser{}, err
		}
	}
	if _, err := tx.Exec(`
		UPDATE users SET username = ?, auth_hash = '', salt = '', kdf = '', key_bundle = '', recovery_bundle = '',
			full_name = '', nickname = '', avatar = '', email = '', email_verified = 0, webauthn_handle = NULL, identity_key_id = NULL,
			is_admin = 0, is_owner = 0, disabled = 1, deleted = 1
		WHERE id = ?`, DeletedPrefix+strconv.FormatInt(userID, 10), userID); err != nil {
		return DeletedUser{}, err
	}
	if !wasBot {
		if _, err := tx.Exec(`UPDATE channels SET rotate_pending = 1 WHERE kind = 'channel' AND key_epoch > 0`); err != nil {
			return DeletedUser{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return DeletedUser{}, err
	}
	if err := d.SyncAllKeyRequests(); err != nil {
		return out, err
	}
	return out, nil
}

// AdminUser is a row of the admin panel's user list.
type AdminUser struct {
	ID            int64  `json:"id"`
	Name          string `json:"name"`
	FullName      string `json:"fullName,omitempty"`
	Nickname      string `json:"nickname,omitempty"`
	Email         string `json:"email,omitempty"`
	EmailVerified bool   `json:"emailVerified,omitempty"`
	Admin         bool   `json:"admin"`
	Owner         bool   `json:"owner,omitempty"`
	Bot           bool   `json:"bot,omitempty"`
	Disabled      bool   `json:"disabled"`
	Pending       bool   `json:"pending"` // hasn't set a password yet (or bot has no E2E keys yet)
	MFA           bool   `json:"mfa"`
	CreatedAt     int64  `json:"createdAt"`
}

// AdminUsers lists every account that isn't deleted.
func (d *DB) AdminUsers() ([]AdminUser, error) {
	rows, err := d.sql.Query(`
		SELECT u.id, u.username, u.full_name, u.nickname, u.email, u.email_verified != 0,
		       u.is_admin != 0, u.is_owner != 0, u.is_bot != 0, u.disabled != 0,
		       CASE WHEN u.is_bot != 0 THEN u.identity_key_id IS NULL ELSE u.auth_hash = '' END,
		       u.created_at,
		       EXISTS (SELECT 1 FROM totp t WHERE t.user_id = u.id) OR EXISTS (SELECT 1 FROM webauthn_credentials w WHERE w.user_id = u.id)
		FROM users u WHERE u.deleted = 0 ORDER BY u.is_bot != 0, u.username COLLATE NOCASE`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AdminUser{}
	for rows.Next() {
		var u AdminUser
		if err := rows.Scan(&u.ID, &u.Name, &u.FullName, &u.Nickname, &u.Email, &u.EmailVerified, &u.Admin, &u.Owner, &u.Bot, &u.Disabled, &u.Pending, &u.CreatedAt, &u.MFA); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// UserFlags is a user's role and state.
type UserFlags struct {
	Admin, Bot, Disabled, Deleted bool
}

// Flags returns userID's role and state.
func (d *DB) Flags(userID int64) (UserFlags, error) {
	var f UserFlags
	err := d.sql.QueryRow(`SELECT is_admin != 0 AND is_bot = 0, is_bot != 0, disabled != 0, deleted != 0 FROM users WHERE id = ?`, userID).
		Scan(&f.Admin, &f.Bot, &f.Disabled, &f.Deleted)
	if errors.Is(err, sql.ErrNoRows) {
		return f, ErrNotFound
	}
	return f, err
}

// ── Server settings (D10.3) ─────────────────────────────────────────────────

// Server setting names and their values.
const (
	SettingRegistration    = "registration"     // "on" | "off"
	SettingChannelCreation = "channel_creation" // "everyone" | "admins"
	SettingRequireMFA      = "require_mfa"      // "on" | "off"
	SettingBroadcast       = "broadcast"        // @channel/@all/@here: "everyone" | "admins"
	SettingPinning         = "pinning"          // public channel pins: "everyone" | "admins"
	SettingCustomEmoji     = "custom_emoji"     // custom server emoji uploads: "admins" | "everyone"
	SettingSingleSession   = "single_session"   // "off" (multi-device) | "on" (new login signs out prior devices)
	SettingDisposableRooms = "disposable_rooms" // "members" | "anyone" | "off"
	SettingGroups          = "groups"           // who creates user groups: "admins" | "everyone"
)

var settingValues = map[string][]string{
	SettingRegistration:    {"off", "on"},
	SettingChannelCreation: {"everyone", "admins"},
	SettingRequireMFA:      {"off", "on"},
	SettingBroadcast:       {"everyone", "admins"},
	SettingPinning:         {"everyone", "admins"},
	SettingCustomEmoji:     {"admins", "everyone"},
	SettingSingleSession:   {"off", "on"},
	SettingDisposableRooms: {"members", "anyone", "off"},
	SettingGroups:          {"admins", "everyone"},
}

// ServerSettings are the admin-controlled settings.
type ServerSettings struct {
	Registration    bool   `json:"registration"`
	ChannelCreation string `json:"channelCreation"`
	RequireMFA      bool   `json:"requireMFA"`
	Broadcast       string `json:"broadcast"`
	Pinning         string `json:"pinning"`
	CustomEmoji     string `json:"customEmoji"`
	SingleSession   bool   `json:"singleSession"`
	DisposableRooms string `json:"disposableRooms"`
	Groups          string `json:"groups"`
}

// ValidSetting reports whether value is allowed for setting name.
func ValidSetting(name, value string) bool {
	for _, v := range settingValues[name] {
		if v == value {
			return true
		}
	}
	return false
}

// Settings returns the server settings (the first value of each is its default).
func (d *DB) Settings() (ServerSettings, error) {
	vals := map[string]string{}
	for k, v := range settingValues {
		vals[k] = v[0]
	}
	rows, err := d.sql.Query(`SELECT name, value FROM server_settings`)
	if err != nil {
		return ServerSettings{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return ServerSettings{}, err
		}
		if ValidSetting(k, v) {
			vals[k] = v
		}
	}
	return ServerSettings{
		Registration:    vals[SettingRegistration] == "on",
		ChannelCreation: vals[SettingChannelCreation],
		RequireMFA:      vals[SettingRequireMFA] == "on",
		Broadcast:       vals[SettingBroadcast],
		Pinning:         vals[SettingPinning],
		CustomEmoji:     vals[SettingCustomEmoji],
		SingleSession:   vals[SettingSingleSession] == "on",
		DisposableRooms: vals[SettingDisposableRooms],
		Groups:          vals[SettingGroups],
	}, rows.Err()
}

// SetSetting changes one server setting.
func (d *DB) SetSetting(name, value string) error {
	if !ValidSetting(name, value) {
		return ErrBadProfile
	}
	_, err := d.sql.Exec(`INSERT INTO server_settings (name, value) VALUES (?, ?)
		ON CONFLICT (name) DO UPDATE SET value = excluded.value`, name, value)
	return err
}

// ── Audit log (D10.2) ───────────────────────────────────────────────────────

// AuditEntry is one admin action.
type AuditEntry struct {
	ID     int64  `json:"id"`
	TS     int64  `json:"ts"` // unix seconds
	Actor  string `json:"actor"`
	Action string `json:"action"`
	Target string `json:"target,omitempty"`
	Detail string `json:"detail,omitempty"`
}

// Audit records an admin action; entries older than a year are dropped.
func (d *DB) Audit(actor, action, target, detail string) error {
	now := time.Now()
	if _, err := d.sql.Exec(`INSERT INTO audit_log (ts, actor, action, target, detail) VALUES (?, ?, ?, ?, ?)`,
		now.Unix(), actor, action, truncate(target, 200), truncate(detail, 500)); err != nil {
		return err
	}
	_, err := d.sql.Exec(`DELETE FROM audit_log WHERE ts < ?`, now.Add(-auditKeep).Unix())
	return err
}

// AuditLog returns the newest entries first.
func (d *DB) AuditLog(limit int) ([]AuditEntry, error) {
	rows, err := d.sql.Query(`SELECT id, ts, actor, action, target, detail FROM audit_log ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AuditEntry{}
	for rows.Next() {
		var e AuditEntry
		if err := rows.Scan(&e.ID, &e.TS, &e.Actor, &e.Action, &e.Target, &e.Detail); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// ── Reports (D10.4) ─────────────────────────────────────────────────────────

const (
	maxReportReason  = 500
	maxReportContent = 8000
)

var ErrBadReport = errors.New("a report needs a reason (up to 500 characters)")

// Report is a member's report of a message. Content is the text the
// reporter's browser decrypted and chose to send: what admins get to see.
type Report struct {
	ID          int64  `json:"id"`
	MessageID   int    `json:"messageId,omitempty"` // 0 once the message is gone
	ChannelID   int64  `json:"channelId,omitempty"`
	ChannelName string `json:"channelName"`
	Reporter    string `json:"reporter"`
	Author      string `json:"author"`
	Reason      string `json:"reason"`
	Content     string `json:"content"`
	Envelope    string `json:"envelope,omitempty"` // original ciphertext snapshot for channel-member verification (HYT-15)
	ParentID    int    `json:"parentId,omitempty"`
	CreatedAt   int64  `json:"createdAt"`
	ResolvedAt  int64  `json:"resolvedAt,omitempty"`
	ResolvedBy  string `json:"resolvedBy,omitempty"`
	Resolution  string `json:"resolution,omitempty"`
}

// AddReport files a report; the caller has checked the reporter can read m.
func (d *DB) AddReport(reporter string, m Message, ch Channel, reason, content string) (Report, error) {
	reason = strings.TrimSpace(reason)
	if reason == "" || utf8.RuneCountInString(reason) > maxReportReason {
		return Report{}, ErrBadReport
	}
	content = truncate(content, maxReportContent)
	name := ch.Name
	if ch.Kind == KindDM || ch.Kind == KindGroup {
		name = "(direct message)"
	}
	r := Report{MessageID: m.ID, ChannelID: ch.ID, ChannelName: name, Reporter: reporter, Author: m.Author,
		Reason: reason, Content: content, Envelope: m.Content, ParentID: m.Parent, CreatedAt: time.Now().Unix()}
	res, err := d.sql.Exec(`INSERT INTO reports (message_id, channel_id, channel_name, reporter, author, reason, content, envelope, parent_id, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, m.ID, ch.ID, r.ChannelName, reporter, m.Author, reason, content, m.Content, m.Parent, r.CreatedAt)
	if err != nil {
		return Report{}, err
	}
	r.ID, err = res.LastInsertId()
	return r, err
}

// Reports lists open reports first, then the latest resolved ones.
func (d *DB) Reports(resolved int) ([]Report, error) {
	rows, err := d.sql.Query(`
		SELECT * FROM (
			SELECT id, COALESCE(message_id, 0), COALESCE(channel_id, 0), channel_name, reporter, author, reason, content,
				envelope, parent_id, created_at, COALESCE(resolved_at, 0), resolved_by, resolution
			FROM reports WHERE resolved_at IS NULL ORDER BY id DESC)
		UNION ALL
		SELECT * FROM (
			SELECT id, COALESCE(message_id, 0), COALESCE(channel_id, 0), channel_name, reporter, author, reason, content,
				envelope, parent_id, created_at, COALESCE(resolved_at, 0), resolved_by, resolution
			FROM reports WHERE resolved_at IS NOT NULL ORDER BY resolved_at DESC LIMIT ?)`, resolved)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Report{}
	for rows.Next() {
		var r Report
		if err := rows.Scan(&r.ID, &r.MessageID, &r.ChannelID, &r.ChannelName, &r.Reporter, &r.Author, &r.Reason, &r.Content,
			&r.Envelope, &r.ParentID, &r.CreatedAt, &r.ResolvedAt, &r.ResolvedBy, &r.Resolution); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// GetReport returns one report.
func (d *DB) GetReport(id int64) (Report, error) {
	var r Report
	err := d.sql.QueryRow(`
		SELECT id, COALESCE(message_id, 0), COALESCE(channel_id, 0), channel_name, reporter, author, reason, content,
			envelope, parent_id, created_at, COALESCE(resolved_at, 0), resolved_by, resolution
		FROM reports WHERE id = ?`, id).Scan(&r.ID, &r.MessageID, &r.ChannelID, &r.ChannelName, &r.Reporter, &r.Author,
		&r.Reason, &r.Content, &r.Envelope, &r.ParentID, &r.CreatedAt, &r.ResolvedAt, &r.ResolvedBy, &r.Resolution)
	if errors.Is(err, sql.ErrNoRows) {
		return Report{}, ErrNotFound
	}
	return r, err
}

// ResolveReport closes a report: "removed" (the message was deleted) or
// "dismissed".
func (d *DB) ResolveReport(id int64, by, resolution string) error {
	if resolution != "removed" && resolution != "dismissed" {
		return ErrBadProfile
	}
	// L-13: a resolved report keeps who/why/what was decided, not the
	// reported message's text or ciphertext.
	res, err := d.sql.Exec(`UPDATE reports SET resolved_at = ?, resolved_by = ?, resolution = ?, content = '', envelope = ''
		WHERE id = ? AND resolved_at IS NULL`,
		time.Now().Unix(), by, resolution, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ResolvedReportTTL is how long resolved reports stay in the admin panel.
const ResolvedReportTTL = 90 * 24 * time.Hour

// PruneResolvedReports deletes reports resolved before now - ttl.
func (d *DB) PruneResolvedReports(now time.Time, ttl time.Duration) (int64, error) {
	res, err := d.sql.Exec(`DELETE FROM reports WHERE resolved_at IS NOT NULL AND resolved_at < ?`, now.Add(-ttl).Unix())
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// OpenReportCount counts unresolved reports (the admin menu badge).
func (d *DB) OpenReportCount() (int, error) {
	var n int
	err := d.sql.QueryRow(`SELECT COUNT(*) FROM reports WHERE resolved_at IS NULL`).Scan(&n)
	return n, err
}

// ── Channels & messages ─────────────────────────────────────────────────────

// AdminChannel is a row of the admin panel's channel list. DMs and group
// DMs are people's private conversations and aren't listed.
type AdminChannel struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	Topic    string `json:"topic,omitempty"`
	Members  int    `json:"members"` // 0 for public channels: everyone
	Messages int    `json:"messages"`
	Archived bool   `json:"archived"`
}

// AdminChannels lists public and private channels, archived ones too.
func (d *DB) AdminChannels() ([]AdminChannel, error) {
	rows, err := d.sql.Query(`
		SELECT c.id, c.name, c.kind, c.topic, c.archived,
			(SELECT COUNT(*) FROM channel_members m WHERE m.channel_id = c.id),
			(SELECT COUNT(*) FROM messages g WHERE g.channel_id = c.id)
		FROM channels c WHERE c.kind IN ('channel', 'private') ORDER BY c.archived, c.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AdminChannel{}
	for rows.Next() {
		var c AdminChannel
		if err := rows.Scan(&c.ID, &c.Name, &c.Kind, &c.Topic, &c.Archived, &c.Members, &c.Messages); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (d *DB) adminChannelKind(id int64) (string, error) {
	var kind string
	err := d.sql.QueryRow(`SELECT kind FROM channels WHERE id = ?`, id).Scan(&kind)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && kind != KindChannel && kind != KindPrivate) {
		return "", ErrNotFound
	}
	return kind, err
}

// RenameChannel renames a public or private channel.
func (d *DB) RenameChannel(id int64, name string) error {
	name = strings.TrimSpace(strings.ToLower(name))
	if !ValidChannelName(name) {
		return ErrInvalidChannelName
	}
	if _, err := d.adminChannelKind(id); err != nil {
		return err
	}
	_, err := d.sql.Exec(`UPDATE channels SET name = ? WHERE id = ?`, name, id)
	if err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed") {
		return ErrChannelExists
	}
	return err
}

// SetArchived archives (hides, read-only for nobody) or restores a channel.
func (d *DB) SetArchived(id int64, on bool) error {
	if id == GeneralID {
		return ErrProtected
	}
	if _, err := d.adminChannelKind(id); err != nil {
		return err
	}
	_, err := d.sql.Exec(`UPDATE channels SET archived = ? WHERE id = ?`, on, id)
	return err
}

// DeleteChannel removes a channel with its messages, keys and files' rows.
func (d *DB) DeleteChannel(id int64) error {
	if id == GeneralID {
		return ErrProtected
	}
	if _, err := d.adminChannelKind(id); err != nil {
		return err
	}
	_, err := d.sql.Exec(`DELETE FROM channels WHERE id = ?`, id)
	return err
}

// RemoveMessage deletes any message (an admin acting on a report).
func (d *DB) RemoveMessage(id int) (Message, error) {
	m, err := d.GetMessage(id)
	if err != nil {
		return Message{}, err
	}
	if _, err := d.sql.Exec(`DELETE FROM messages WHERE id = ?`, id); err != nil {
		return Message{}, err
	}
	return m, nil
}
