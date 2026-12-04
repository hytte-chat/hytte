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
	MaxFullName = 80
	MaxNickname = 40
)

// ErrBadProfile rejects overlong or malformed profile fields.
var ErrBadProfile = errors.New("invalid profile")

// Profile holds a user's editable profile fields and account-level link
// preview preference. Profiles are server metadata and stay unencrypted.
type Profile struct {
	FullName     string `json:"fullName"`
	Nickname     string `json:"nickname"`
	LinkPreviews bool   `json:"linkPreviews"`
}

func cleanField(label, s string, max int) (string, error) {
	if !utf8.ValidString(s) {
		return "", fmt.Errorf("%w: %s is not valid text", ErrBadProfile, label)
	}
	// I-7: strip Unicode format (bidi overrides, zero-width chars) and control
	// characters, and normalize all Unicode whitespace to single ASCII spaces.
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
	s = strings.Join(strings.Fields(stripped.String()), " ")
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
