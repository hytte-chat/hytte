package db

import (
	"database/sql"
	"errors"
	"regexp"
	"strings"
	"time"
)

var (
	ErrInvalidEmojiName = errors.New("emoji name must be 2–32 characters: a-z, 0-9, '-' or '_'")
	ErrEmojiExists      = errors.New("an emoji with that name already exists")
)

var emojiNameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{1,31}$`)

// ValidEmojiName reports whether name is a valid custom emoji shortcode.
func ValidEmojiName(name string) bool {
	return emojiNameRE.MatchString(name)
}

// CustomEmoji is a server-hosted custom emoji.
type CustomEmoji struct {
	Name        string `json:"name"`
	ContentType string `json:"contentType,omitempty"`
	FileName    string `json:"-"`
	CreatedBy   string `json:"createdBy,omitempty"`
	CreatedByID int64  `json:"-"`
	CreatedAt   int64  `json:"createdAt"` // unix ms
	URL         string `json:"url"`
}

// AddCustomEmoji inserts a new custom server emoji.
func (d *DB) AddCustomEmoji(name, contentType, fileName string, createdBy int64) (CustomEmoji, error) {
	name = strings.ToLower(strings.TrimSpace(name))
	if !ValidEmojiName(name) {
		return CustomEmoji{}, ErrInvalidEmojiName
	}
	now := time.Now().UnixMilli()
	if _, err := d.sql.Exec(`
		INSERT INTO custom_emoji (name, content_type, file_name, created_by, created_at)
		VALUES (?, ?, ?, ?, ?)`,
		name, contentType, fileName, createdBy, now); err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed") || strings.Contains(err.Error(), "PRIMARY KEY") {
			return CustomEmoji{}, ErrEmojiExists
		}
		return CustomEmoji{}, err
	}
	return d.GetCustomEmoji(name)
}

// GetCustomEmoji looks up one custom emoji by shortcode name.
func (d *DB) GetCustomEmoji(name string) (CustomEmoji, error) {
	name = strings.ToLower(strings.TrimSpace(name))
	var e CustomEmoji
	var byID sql.NullInt64
	var byName sql.NullString
	err := d.sql.QueryRow(`
		SELECT e.name, e.content_type, e.file_name, e.created_by, COALESCE(u.username, ''), e.created_at
		FROM custom_emoji e LEFT JOIN users u ON u.id = e.created_by
		WHERE e.name = ?`, name).
		Scan(&e.Name, &e.ContentType, &e.FileName, &byID, &byName, &e.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return CustomEmoji{}, ErrNotFound
	}
	if err != nil {
		return CustomEmoji{}, err
	}
	e.CreatedByID = byID.Int64
	e.CreatedBy = byName.String
	e.URL = "/emoji/" + e.Name
	return e, nil
}

// ListCustomEmoji lists all custom server emoji sorted alphabetically by name.
func (d *DB) ListCustomEmoji() ([]CustomEmoji, error) {
	rows, err := d.sql.Query(`
		SELECT e.name, e.content_type, e.file_name, e.created_by, COALESCE(u.username, ''), e.created_at
		FROM custom_emoji e LEFT JOIN users u ON u.id = e.created_by
		ORDER BY e.name COLLATE NOCASE`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CustomEmoji{}
	for rows.Next() {
		var e CustomEmoji
		var byID sql.NullInt64
		var byName sql.NullString
		if err := rows.Scan(&e.Name, &e.ContentType, &e.FileName, &byID, &byName, &e.CreatedAt); err != nil {
			return nil, err
		}
		e.CreatedByID = byID.Int64
		e.CreatedBy = byName.String
		e.URL = "/emoji/" + e.Name
		out = append(out, e)
	}
	return out, rows.Err()
}

// DeleteCustomEmoji removes a custom emoji row and returns its stored file name.
func (d *DB) DeleteCustomEmoji(name string) (string, error) {
	e, err := d.GetCustomEmoji(name)
	if err != nil {
		return "", err
	}
	if _, err := d.sql.Exec(`DELETE FROM custom_emoji WHERE name = ?`, e.Name); err != nil {
		return "", err
	}
	return e.FileName, nil
}
