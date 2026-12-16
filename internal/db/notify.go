package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"
)

// Notification levels, for the account (desktop, push) and per channel.
const (
	NotifyAll      = "all"
	NotifyMentions = "mentions" // mentions, DMs, group DMs, followed threads, keywords
	NotifyNothing  = "nothing"
)

// Sounds the browser synthesizes (D8.1); the names are all the server knows.
var notifySounds = map[string]bool{"chime": true, "pop": true, "knock": true, "bell": true}

const (
	maxKeywordsBlob = 8192
	maxPushPerUser  = 20
)

// QuietHours suppresses notifications during a daily window (Start..End in TZ).
type QuietHours struct {
	Enabled bool   `json:"enabled"`
	Start   string `json:"start"` // "HH:MM" (24h)
	End     string `json:"end"`   // "HH:MM" (24h)
	TZ      string `json:"tz"`    // IANA timezone, e.g. "Europe/Berlin" (empty = UTC)
}

// NotifySettings are a user's notification preferences (Phase 8 + Phase 2.2).
// Keywords are encrypted in the browser to the user's own identity key ("S1:…"),
// so the server stores them without being able to read them.
type NotifySettings struct {
	Desktop    string      `json:"desktop"`
	Push       string      `json:"push"`
	Sound      bool        `json:"sound"`
	SoundName  string      `json:"soundName"`
	Volume     int         `json:"volume"` // 0–100
	Keywords   string      `json:"keywords,omitempty"`
	DNDUntil   int64       `json:"dndUntil,omitempty"` // unix ms; > now suppresses notifications
	QuietHours *QuietHours `json:"quietHours,omitempty"`
}

// DefaultNotifySettings is what an account starts with.
func DefaultNotifySettings() NotifySettings {
	return NotifySettings{Desktop: NotifyMentions, Push: NotifyMentions, Sound: true, SoundName: "chime", Volume: 60}
}

func validLevel(l string) bool { return l == NotifyAll || l == NotifyMentions || l == NotifyNothing }

func parseHHMM(s string) (int, bool) {
	if len(s) != 5 || s[2] != ':' {
		return 0, false
	}
	h, err1 := strconv.Atoi(s[:2])
	m, err2 := strconv.Atoi(s[3:])
	if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, false
	}
	return h*60 + m, true
}

// MutedAt reports whether notifications are suppressed at now due to a DND
// snooze or scheduled quiet hours.
func (s NotifySettings) MutedAt(now time.Time) bool {
	if s.DNDUntil > 0 && now.UnixMilli() < s.DNDUntil {
		return true
	}
	if s.QuietHours != nil && s.QuietHours.Enabled {
		start, ok1 := parseHHMM(s.QuietHours.Start)
		end, ok2 := parseHHMM(s.QuietHours.End)
		if !ok1 || !ok2 || start == end {
			return false
		}
		loc := time.UTC
		if s.QuietHours.TZ != "" {
			if l, err := time.LoadLocation(s.QuietHours.TZ); err == nil {
				loc = l
			}
		}
		local := now.In(loc)
		cur := local.Hour()*60 + local.Minute()
		if start < end {
			return cur >= start && cur < end
		}
		// Overnight window (e.g. 22:00 -> 08:00).
		return cur >= start || cur < end
	}
	return false
}

// Check validates s.
func (s NotifySettings) Check() error {
	if !validLevel(s.Desktop) || !validLevel(s.Push) || !notifySounds[s.SoundName] || s.Volume < 0 || s.Volume > 100 {
		return ErrBadProfile
	}
	if s.Keywords != "" && (!strings.HasPrefix(s.Keywords, "S1:") || len(s.Keywords) > maxKeywordsBlob) {
		return ErrBadProfile
	}
	if s.DNDUntil < 0 {
		return ErrBadProfile
	}
	if s.QuietHours != nil {
		if s.QuietHours.Start != "" {
			if _, ok := parseHHMM(s.QuietHours.Start); !ok {
				return ErrBadProfile
			}
		}
		if s.QuietHours.End != "" {
			if _, ok := parseHHMM(s.QuietHours.End); !ok {
				return ErrBadProfile
			}
		}
		if len(s.QuietHours.TZ) > 64 {
			return ErrBadProfile
		}
		if s.QuietHours.TZ != "" {
			if _, err := time.LoadLocation(s.QuietHours.TZ); err != nil {
				return ErrBadProfile
			}
		}
		if s.QuietHours.Enabled && (s.QuietHours.Start == "" || s.QuietHours.End == "") {
			return ErrBadProfile
		}
	}
	return nil
}

func parseNotify(data string) NotifySettings {
	s := DefaultNotifySettings()
	if data == "" {
		return s
	}
	var v NotifySettings
	if json.Unmarshal([]byte(data), &v) != nil || v.Check() != nil {
		return s
	}
	return v
}

// GetNotifySettings returns userID's settings (defaults if never saved).
func (d *DB) GetNotifySettings(userID int64) (NotifySettings, error) {
	var data string
	err := d.sql.QueryRow(`SELECT data FROM notify_settings WHERE user_id = ?`, userID).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return DefaultNotifySettings(), nil
	}
	if err != nil {
		return NotifySettings{}, err
	}
	return parseNotify(data), nil
}

// SetNotifySettings saves userID's settings.
func (d *DB) SetNotifySettings(userID int64, s NotifySettings) error {
	if err := s.Check(); err != nil {
		return err
	}
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	_, err = d.sql.Exec(`INSERT INTO notify_settings (user_id, data) VALUES (?, ?)
		ON CONFLICT (user_id) DO UPDATE SET data = excluded.data`, userID, string(data))
	return err
}

// ChannelNotify returns userID's per-channel overrides (channel → level).
func (d *DB) ChannelNotify(userID int64) (map[int64]string, error) {
	rows, err := d.sql.Query(`SELECT channel_id, level FROM channel_notify WHERE user_id = ?`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]string{}
	for rows.Next() {
		var id int64
		var l string
		if err := rows.Scan(&id, &l); err != nil {
			return nil, err
		}
		out[id] = l
	}
	return out, rows.Err()
}

// SetChannelNotify overrides userID's level for one channel; "default"
// (or "") removes the override. The caller checks channel access.
func (d *DB) SetChannelNotify(userID, channelID int64, level string) error {
	if level == "" || level == "default" {
		_, err := d.sql.Exec(`DELETE FROM channel_notify WHERE user_id = ? AND channel_id = ?`, userID, channelID)
		return err
	}
	if !validLevel(level) {
		return ErrBadProfile
	}
	_, err := d.sql.Exec(`INSERT INTO channel_notify (user_id, channel_id, level) VALUES (?, ?, ?)
		ON CONFLICT (user_id, channel_id) DO UPDATE SET level = excluded.level`, userID, channelID, level)
	return err
}

// PushSubscription is one browser's Web Push endpoint and keys.
type PushSubscription struct {
	ID       int64
	UserID   int64
	Endpoint string
	P256dh   string
	Auth     string
}

// SavePushSubscription stores (or moves to this user and session) a
// subscription; the caller has validated it. A user keeps at most
// maxPushPerUser, the oldest going first.
func (d *DB) SavePushSubscription(userID int64, sessionToken, endpoint, p256dh, auth string) error {
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`
		INSERT INTO push_subscriptions (user_id, session_hash, endpoint, p256dh, auth, created_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (endpoint) DO UPDATE SET user_id = excluded.user_id, session_hash = excluded.session_hash,
			p256dh = excluded.p256dh, auth = excluded.auth, created_at = excluded.created_at`,
		userID, hashToken(sessionToken), endpoint, p256dh, auth, time.Now().UnixNano()); err != nil {
		return err
	}
	if _, err := tx.Exec(`
		DELETE FROM push_subscriptions WHERE user_id = ? AND id NOT IN (
			SELECT id FROM push_subscriptions WHERE user_id = ? ORDER BY created_at DESC LIMIT ?)`,
		userID, userID, maxPushPerUser); err != nil {
		return err
	}
	return tx.Commit()
}

// DeletePushSubscription removes userID's subscription for endpoint.
func (d *DB) DeletePushSubscription(userID int64, endpoint string) error {
	_, err := d.sql.Exec(`DELETE FROM push_subscriptions WHERE user_id = ? AND endpoint = ?`, userID, endpoint)
	return err
}

// DropPushSubscription removes a subscription the push service no longer knows.
func (d *DB) DropPushSubscription(id int64) error {
	_, err := d.sql.Exec(`DELETE FROM push_subscriptions WHERE id = ?`, id)
	return err
}

// PushTarget is a subscription to wake for a message, with its user's
// effective push level for the channel.
type PushTarget struct {
	PushSubscription
	Level string
}

// PushTargets lists the live subscriptions of everyone who can read ch,
// except the author, whose effective push level isn't "nothing".
func (d *DB) PushTargets(ch Channel, authorID int64) ([]PushTarget, error) {
	q := `
		SELECT p.id, p.user_id, p.endpoint, p.p256dh, p.auth, COALESCE(n.data, ''), COALESCE(cn.level, '')
		FROM push_subscriptions p
		JOIN sessions s ON s.token_hash = p.session_hash AND s.expires_at > ?
		LEFT JOIN notify_settings n ON n.user_id = p.user_id
		LEFT JOIN channel_notify cn ON cn.user_id = p.user_id AND cn.channel_id = ?
		WHERE p.user_id != ?`
	args := []any{time.Now().Unix(), ch.ID, authorID}
	if !ch.Public() {
		q += ` AND p.user_id IN (SELECT user_id FROM channel_members WHERE channel_id = ?)`
		args = append(args, ch.ID)
	}
	rows, err := d.sql.Query(q+` ORDER BY p.id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	now := time.Now()
	var out []PushTarget
	for rows.Next() {
		var t PushTarget
		var data, override string
		if err := rows.Scan(&t.ID, &t.UserID, &t.Endpoint, &t.P256dh, &t.Auth, &data, &override); err != nil {
			return nil, err
		}
		ns := parseNotify(data)
		if ns.MutedAt(now) {
			continue
		}
		t.Level = ns.Push
		if validLevel(override) {
			t.Level = override
		}
		if t.Level != NotifyNothing {
			out = append(out, t)
		}
	}
	return out, rows.Err()
}

// UserPushTargets lists all live push subscriptions for a single user,
// ignoring chat notification level (used for security alerts such as HYT-01c).
func (d *DB) UserPushTargets(userID int64) ([]PushTarget, error) {
	rows, err := d.sql.Query(`
		SELECT p.id, p.user_id, p.endpoint, p.p256dh, p.auth
		FROM push_subscriptions p
		JOIN sessions s ON s.token_hash = p.session_hash AND s.expires_at > ?
		WHERE p.user_id = ?
		ORDER BY p.id`, time.Now().Unix(), userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PushTarget
	for rows.Next() {
		var t PushTarget
		if err := rows.Scan(&t.ID, &t.UserID, &t.Endpoint, &t.P256dh, &t.Auth); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// IsRead reports whether userID has read message id (a reply of parent, or
// a root when parent is 0).
func (d *DB) IsRead(userID, channelID int64, id, parent int) (bool, error) {
	var last int
	var err error
	if parent == 0 {
		err = d.sql.QueryRow(`SELECT last_read FROM channel_reads WHERE user_id = ? AND channel_id = ?`, userID, channelID).Scan(&last)
	} else {
		err = d.sql.QueryRow(`SELECT last_read FROM thread_reads WHERE user_id = ? AND message_id = ?`, userID, parent).Scan(&last)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return last >= id, err
}

// IdentityKeyOwner returns an identity key and its owner's username.
func (d *DB) IdentityKeyOwner(keyID int64) (IdentityKey, string, error) {
	var k IdentityKey
	var name string
	err := d.sql.QueryRow(`SELECT k.id, k.dh, k.sign, u.username FROM identity_keys k JOIN users u ON u.id = k.user_id WHERE k.id = ?`, keyID).
		Scan(&k.ID, &k.DH, &k.Sign, &name)
	if errors.Is(err, sql.ErrNoRows) {
		return IdentityKey{}, "", ErrNotFound
	}
	return k, name, err
}
