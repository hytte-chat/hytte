package db

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	MaxFullName    = 80
	MaxNickname    = 40
	MaxStatusEmoji = 34 // fits standard emoji sequences and :custom_emoji_name: (max 32 + 2 colons)
	MaxStatusText  = 100
)

// UserStatus is a user's custom status message and optional expiry (unix ms).
type UserStatus struct {
	Emoji     string `json:"emoji,omitempty"`
	Text      string `json:"text,omitempty"`
	ExpiresAt int64  `json:"expiresAt,omitempty"`
}

func cleanStatusEmoji(s string) (string, error) {
	if !utf8.ValidString(s) {
		return "", fmt.Errorf("%w: status emoji is not valid text", ErrBadProfile)
	}
	// Strip control characters but keep ZWJ / variation selectors needed by emoji sequences.
	var b strings.Builder
	for _, r := range s {
		if unicode.Is(unicode.Cc, r) || unicode.IsSpace(r) {
			continue
		}
		// Reject bidi override/isolate code points (I-7).
		if (r >= 0x202A && r <= 0x202E) || (r >= 0x2066 && r <= 0x2069) || r == 0x200E || r == 0x200F || r == 0x061C {
			continue
		}
		b.WriteRune(r)
	}
	out := b.String()
	if utf8.RuneCountInString(out) > MaxStatusEmoji {
		return "", fmt.Errorf("%w: status emoji is too long", ErrBadProfile)
	}
	return out, nil
}

// SetUserStatus sets or clears userID's custom status. When both emoji and text
// are empty, expiresAt is cleared too.
func (d *DB) SetUserStatus(userID int64, emoji, text string, expiresAt int64) (UserStatus, error) {
	ce, err := cleanStatusEmoji(emoji)
	if err != nil {
		return UserStatus{}, err
	}
	ct, err := cleanField("status", text, MaxStatusText)
	if err != nil {
		return UserStatus{}, err
	}
	if ce == "" && ct == "" {
		expiresAt = 0
	}
	if expiresAt < 0 {
		expiresAt = 0
	}
	res, err := d.sql.Exec(
		`UPDATE users SET status_emoji = ?, status_text = ?, status_expires_at = ? WHERE id = ? AND deleted = 0`,
		ce, ct, expiresAt, userID,
	)
	if err != nil {
		return UserStatus{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return UserStatus{}, ErrNotFound
	}
	return UserStatus{Emoji: ce, Text: ct, ExpiresAt: expiresAt}, nil
}

// ErrBadProfile rejects overlong or malformed profile fields.
var ErrBadProfile = errors.New("invalid profile")

// Profile holds a user's editable profile fields and account-level link
// preview preference. Profiles are server metadata and stay unencrypted.
type Profile struct {
	FullName     string `json:"fullName"`
	Nickname     string `json:"nickname"`
	LinkPreviews bool   `json:"linkPreviews"`
}

// cleanInlineText strips Unicode format (bidi overrides, zero-width chars) and
// control characters (C0/C1, including ESC/BEL/DEL) and normalizes all Unicode
// whitespace to single ASCII spaces.
func cleanInlineText(s string) string {
	var stripped strings.Builder
	stripped.Grow(len(s))
	for _, r := range s {
		if unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Cc, r) {
			if unicode.IsSpace(r) {
				stripped.WriteByte(' ')
			}
			continue
		}
		if unicode.IsSpace(r) {
			stripped.WriteByte(' ')
			continue
		}
		stripped.WriteRune(r)
	}
	return strings.Join(strings.Fields(stripped.String()), " ")
}

func cleanField(label, s string, max int) (string, error) {
	if !utf8.ValidString(s) {
		return "", fmt.Errorf("%w: %s is not valid text", ErrBadProfile, label)
	}
	s = cleanInlineText(s)
	if strings.HasPrefix(strings.ToLower(s), DeletedPrefix) {
		return "", fmt.Errorf("%w: %s uses a reserved prefix", ErrBadProfile, label)
	}
	if utf8.RuneCountInString(s) > max {
		return "", fmt.Errorf("%w: %s must be at most %d characters", ErrBadProfile, label, max)
	}
	return s, nil
}

// UpdateProfile validates and saves userID's profile fields.
func (d *DB) UpdateProfile(userID int64, p Profile) error {
	fullName, err := cleanField("full name", p.FullName, MaxFullName)
	if err != nil {
		return err
	}
	nickname, err := cleanField("nickname", p.Nickname, MaxNickname)
	if err != nil {
		return err
	}
	res, err := d.sql.Exec(`UPDATE users SET full_name = ?, nickname = ?, link_previews = ? WHERE id = ?`,
		fullName, nickname, p.LinkPreviews, userID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return ErrNotFound
	}
	return err
}

// GetProfile returns userID's Profile and current avatar filename.
func (d *DB) GetProfile(userID int64) (Profile, string, error) {
	var p Profile
	var avatar string
	err := d.sql.QueryRow(`SELECT full_name, nickname, link_previews, avatar FROM users WHERE id = ?`, userID).
		Scan(&p.FullName, &p.Nickname, &p.LinkPreviews, &avatar)
	if errors.Is(err, sql.ErrNoRows) {
		return Profile{}, "", ErrNotFound
	}
	return p, avatar, err
}

// SetAvatar sets userID's stored avatar filename (empty string clears it) and
// returns the previous filename so the caller can remove the old file.
func (d *DB) SetAvatar(userID int64, filename string) (string, error) {
	tx, err := d.sql.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var old string
	if err := tx.QueryRow(`SELECT avatar FROM users WHERE id = ?`, userID).Scan(&old); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", ErrNotFound
		}
		return "", err
	}
	if _, err := tx.Exec(`UPDATE users SET avatar = ? WHERE id = ?`, filename, userID); err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	return old, nil
}
