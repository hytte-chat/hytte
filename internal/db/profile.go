package db

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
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
	s = strings.Join(strings.FieldsFunc(s, func(r rune) bool {
		return r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '\f' || r == '\v' || r < 0x20 || r == 0x7f
	}), " ")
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
