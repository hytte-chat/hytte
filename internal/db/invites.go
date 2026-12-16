package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

var (
	ErrBadInvite = errors.New("this invite link is invalid, expired, or has reached its limit")
)

// InviteLink is a reusable multi-use registration invite link (Phase 3.4).
type InviteLink struct {
	ID        int64  `json:"id"`
	Label     string `json:"label"`
	MaxUses   int    `json:"maxUses"`   // 0 = unlimited
	UseCount  int    `json:"useCount"`
	ExpiresAt int64  `json:"expiresAt"` // unix seconds, 0 = never
	CreatedBy string `json:"createdBy,omitempty"`
	CreatedAt int64  `json:"createdAt"` // unix seconds
	RevokedAt int64  `json:"revokedAt,omitempty"`
}

// CreateInviteLink creates a new shareable invite link and returns the
// metadata and raw one-time-displayed token.
func (d *DB) CreateInviteLink(label string, maxUses int, ttl time.Duration, createdBy int64) (InviteLink, string, error) {
	label = strings.TrimSpace(label)
	if len(label) > 80 {
		label = label[:80]
	}
	if maxUses < 0 {
		maxUses = 0
	}
	tok, err := randomHex(24)
	if err != nil {
		return InviteLink{}, "", err
	}
	now := time.Now()
	var exp int64
	if ttl > 0 {
		exp = now.Add(ttl).Unix()
	}
	res, err := d.sql.Exec(`
		INSERT INTO invite_links (token_hash, label, max_uses, use_count, expires_at, created_by, created_at)
		VALUES (?, ?, ?, 0, ?, ?, ?)`,
		hashToken(tok), label, maxUses, exp, createdBy, now.Unix(),
	)
	if err != nil {
		return InviteLink{}, "", err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return InviteLink{}, "", err
	}
	return InviteLink{
		ID: id, Label: label, MaxUses: maxUses, ExpiresAt: exp, CreatedAt: now.Unix(),
	}, tok, nil
}

// ListInviteLinks lists all invite links, newest first.
func (d *DB) ListInviteLinks() ([]InviteLink, error) {
	rows, err := d.sql.Query(`
		SELECT l.id, l.label, l.max_uses, l.use_count, l.expires_at,
		       COALESCE(u.username, ''), l.created_at, l.revoked_at
		FROM invite_links l
		LEFT JOIN users u ON u.id = l.created_by
		ORDER BY l.created_at DESC, l.id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []InviteLink{}
	for rows.Next() {
		var l InviteLink
		if err := rows.Scan(&l.ID, &l.Label, &l.MaxUses, &l.UseCount, &l.ExpiresAt, &l.CreatedBy, &l.CreatedAt, &l.RevokedAt); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// RevokeInviteLink marks invite link id as revoked.
func (d *DB) RevokeInviteLink(id int64) error {
	res, err := d.sql.Exec(`UPDATE invite_links SET revoked_at = ? WHERE id = ? AND revoked_at = 0`, time.Now().Unix(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ValidateInviteToken verifies that token is an active, unexpired invite link
// with remaining uses.
func (d *DB) ValidateInviteToken(token string) (InviteLink, error) {
	if token == "" {
		return InviteLink{}, ErrBadInvite
	}
	var l InviteLink
	err := d.sql.QueryRow(`
		SELECT id, label, max_uses, use_count, expires_at, created_at, revoked_at
		FROM invite_links WHERE token_hash = ?`, hashToken(token)).
		Scan(&l.ID, &l.Label, &l.MaxUses, &l.UseCount, &l.ExpiresAt, &l.CreatedAt, &l.RevokedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return InviteLink{}, ErrBadInvite
	}
	if err != nil {
		return InviteLink{}, err
	}
	now := time.Now().Unix()
	if l.RevokedAt > 0 || (l.ExpiresAt > 0 && now > l.ExpiresAt) || (l.MaxUses > 0 && l.UseCount >= l.MaxUses) {
		return InviteLink{}, ErrBadInvite
	}
	return l, nil
}

// RegisterWithInvite atomically consumes one use of token and creates a new
// user account (works even when open_registration is off).
func (d *DB) RegisterWithInvite(token, username string, a Account) (User, error) {
	username = strings.TrimSpace(username)
	if !ValidUsername(username) {
		return User{}, ErrInvalidUsername
	}
	if err := a.validate(); err != nil {
		return User{}, err
	}
	hash, err := hashAuth(a.Auth)
	if err != nil {
		return User{}, err
	}
	kdfJSON, _ := json.Marshal(a.KDF)

	tx, err := d.sql.Begin()
	if err != nil {
		return User{}, err
	}
	defer tx.Rollback()

	now := time.Now().Unix()
	var inviteID int64
	var maxUses, useCount int
	var expiresAt, revokedAt int64
	err = tx.QueryRow(`
		SELECT id, max_uses, use_count, expires_at, revoked_at
		FROM invite_links WHERE token_hash = ?`, hashToken(token)).
		Scan(&inviteID, &maxUses, &useCount, &expiresAt, &revokedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, ErrBadInvite
	}
	if err != nil {
		return User{}, err
	}
	if revokedAt > 0 || (expiresAt > 0 && now > expiresAt) || (maxUses > 0 && useCount >= maxUses) {
		return User{}, ErrBadInvite
	}

	var total int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM users WHERE deleted = 0`).Scan(&total); err != nil {
		return User{}, err
	}
	isFirst := total == 0

	res, err := tx.Exec(`
		INSERT INTO users (username, auth_hash, salt, kdf, key_bundle, is_admin, is_owner, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		username, hash, a.Salt, string(kdfJSON), a.Bundle, isFirst, isFirst, now,
	)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			return User{}, ErrUserExists
		}
		return User{}, err
	}
	uid, err := res.LastInsertId()
	if err != nil {
		return User{}, err
	}
	kres, err := tx.Exec(
		`INSERT INTO identity_keys (user_id, dh, sign, created_at) VALUES (?, ?, ?, ?)`,
		uid, a.PubDH, a.PubSign, now,
	)
	if err != nil {
		return User{}, err
	}
	kid, err := kres.LastInsertId()
	if err != nil {
		return User{}, err
	}
	if _, err := tx.Exec(`UPDATE users SET identity_key_id = ? WHERE id = ?`, kid, uid); err != nil {
		return User{}, err
	}
	if _, err := tx.Exec(`UPDATE invite_links SET use_count = use_count + 1 WHERE id = ?`, inviteID); err != nil {
		return User{}, err
	}
	if err := tx.Commit(); err != nil {
		return User{}, err
	}
	_ = d.SyncAllKeyRequests()
	return User{ID: uid, Username: username}, nil
}
