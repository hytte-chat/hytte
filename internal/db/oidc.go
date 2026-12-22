package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

var (
	ErrOIDCAlreadyLinked = errors.New("this SSO account is already linked to another user")
	ErrCannotUnlinkOnly  = errors.New("set a password first before unlinking your only sign-in method")
)

// OIDCIdentity is an external OpenID Connect subject linked to a hytte user.
type OIDCIdentity struct {
	Issuer   string `json:"issuer"`
	Subject  string `json:"subject"`
	UserID   int64  `json:"-"`
	Email    string `json:"email,omitempty"`
	LinkedAt int64  `json:"linkedAt"` // unix seconds
}

// FindOIDCUser resolves an OIDC (issuer, subject) pair to its hytte account.
// Returns ErrDisabled if the account is disabled, or ErrNotFound if unlinked.
func (d *DB) FindOIDCUser(issuer, subject string) (User, error) {
	var u User
	var disabled bool
	err := d.sql.QueryRow(`
		SELECT u.id, u.username, u.disabled
		FROM oidc_identities oi
		JOIN users u ON u.id = oi.user_id
		WHERE oi.issuer = ? AND oi.subject = ? AND u.deleted = 0`,
		issuer, subject,
	).Scan(&u.ID, &u.Username, &disabled)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, ErrNotFound
	}
	if err != nil {
		return User{}, err
	}
	if disabled {
		return User{}, ErrDisabled
	}
	return u, nil
}

// LinkOIDC links (issuer, subject) to userID (idempotent if already linked to
// the same user; returns ErrOIDCAlreadyLinked if owned by someone else).
func (d *DB) LinkOIDC(issuer, subject string, userID int64, email string) error {
	// Clean up any stale link left behind by a previously soft-deleted account.
	_, _ = d.sql.Exec(`
		DELETE FROM oidc_identities
		WHERE issuer = ? AND subject = ?
		  AND user_id IN (SELECT id FROM users WHERE deleted = 1)`, issuer, subject)
	var existing int64
	err := d.sql.QueryRow(`SELECT user_id FROM oidc_identities WHERE issuer = ? AND subject = ?`, issuer, subject).Scan(&existing)
	if err == nil {
		if existing != userID {
			return ErrOIDCAlreadyLinked
		}
		_, err = d.sql.Exec(`UPDATE oidc_identities SET email = ? WHERE issuer = ? AND subject = ?`, email, issuer, subject)
		return err
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	_, err = d.sql.Exec(
		`INSERT INTO oidc_identities (issuer, subject, user_id, email, linked_at) VALUES (?, ?, ?, ?, ?)`,
		issuer, subject, userID, email, time.Now().Unix(),
	)
	return err
}

// UnlinkOIDC removes one OIDC identity link from userID.
func (d *DB) UnlinkOIDC(userID int64, issuer, subject string) error {
	var authHash string
	if err := d.sql.QueryRow(`SELECT auth_hash FROM users WHERE id = ? AND deleted = 0`, userID).Scan(&authHash); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	var count int
	if err := d.sql.QueryRow(`SELECT COUNT(*) FROM oidc_identities WHERE user_id = ?`, userID).Scan(&count); err != nil {
		return err
	}
	if authHash == "" && count <= 1 {
		return ErrCannotUnlinkOnly
	}
	res, err := d.sql.Exec(`DELETE FROM oidc_identities WHERE user_id = ? AND issuer = ? AND subject = ?`, userID, issuer, subject)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// UserOIDCIdentities lists all OIDC identities linked to userID.
func (d *DB) UserOIDCIdentities(userID int64) ([]OIDCIdentity, error) {
	rows, err := d.sql.Query(
		`SELECT issuer, subject, user_id, email, linked_at FROM oidc_identities WHERE user_id = ? ORDER BY linked_at DESC`,
		userID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []OIDCIdentity{}
	for rows.Next() {
		var oi OIDCIdentity
		if err := rows.Scan(&oi.Issuer, &oi.Subject, &oi.UserID, &oi.Email, &oi.LinkedAt); err != nil {
			return nil, err
		}
		out = append(out, oi)
	}
	return out, rows.Err()
}

// UserHasOIDC reports whether userID has at least one linked OIDC identity.
func (d *DB) UserHasOIDC(userID int64) (bool, error) {
	var ok bool
	err := d.sql.QueryRow(`SELECT EXISTS(SELECT 1 FROM oidc_identities WHERE user_id = ?)`, userID).Scan(&ok)
	return ok, err
}

// UserNeedsKeys reports whether userID has not yet generated their E2E key
// bundle (true right after just-in-time OIDC provisioning until the browser
// completes E2E key setup).
func (d *DB) UserNeedsKeys(userID int64) (bool, error) {
	var kb string
	err := d.sql.QueryRow(`SELECT key_bundle FROM users WHERE id = ? AND deleted = 0`, userID).Scan(&kb)
	if errors.Is(err, sql.ErrNoRows) {
		return false, ErrNotFound
	}
	return kb == "", err
}

func sanitizeOIDCUsername(preferred, email string) string {
	base := preferred
	if base == "" && email != "" {
		base, _, _ = strings.Cut(email, "@")
	}
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(base)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			b.WriteRune(r)
		} else if r == '.' || r == ' ' {
			b.WriteByte('_')
		}
	}
	s := strings.Trim(b.String(), "_-")
	if len(s) > 26 {
		s = s[:26]
	}
	if s == "" || !ValidUsername(s) {
		tok, _ := randomHex(4)
		s = "user_" + tok
	}
	return s
}

// CreateOIDCUser provisions a new hytte user for an OIDC login (before E2E
// keys are generated in the browser). The first account ever created becomes
// owner & admin.
func (d *DB) CreateOIDCUser(preferred, email, fullName string, emailVerified, grantAdmin bool, issuer, subject string) (User, error) {
	cleanName, err := cleanField("full name", fullName, MaxFullName)
	if err != nil {
		cleanName = ""
	}
	cleanEmail := strings.TrimSpace(email)
	if !ValidEmail(cleanEmail) {
		cleanEmail = ""
		emailVerified = false
	}

	tx, err := d.sql.Begin()
	if err != nil {
		return User{}, err
	}
	defer tx.Rollback()

	var total int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM users WHERE deleted = 0`).Scan(&total); err != nil {
		return User{}, err
	}
	isOwner := total == 0
	isAdmin := isOwner || grantAdmin

	base := sanitizeOIDCUsername(preferred, cleanEmail)
	username := base
	for suffix := 2; suffix < 1000; suffix++ {
		var exists bool
		if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM users WHERE username = ?) OR EXISTS(SELECT 1 FROM user_groups WHERE handle = ?)`, username, username).Scan(&exists); err != nil {
			return User{}, err
		}
		if !exists {
			break
		}
		username = fmt.Sprintf("%s_%d", base, suffix)
	}

	now := time.Now().Unix()
	res, err := tx.Exec(`
		INSERT INTO users (username, full_name, email, email_verified, is_admin, is_owner, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		username, cleanName, cleanEmail, emailVerified && cleanEmail != "", isAdmin, isOwner, now,
	)
	if err != nil {
		return User{}, err
	}
	uid, err := res.LastInsertId()
	if err != nil {
		return User{}, err
	}
	if _, err := tx.Exec(`
		DELETE FROM oidc_identities
		WHERE issuer = ? AND subject = ?
		  AND user_id IN (SELECT id FROM users WHERE deleted = 1)`, issuer, subject); err != nil {
		return User{}, err
	}
	if _, err := tx.Exec(
		`INSERT INTO oidc_identities (issuer, subject, user_id, email, linked_at) VALUES (?, ?, ?, ?, ?)`,
		issuer, subject, uid, cleanEmail, now,
	); err != nil {
		return User{}, err
	}
	if err := tx.Commit(); err != nil {
		return User{}, err
	}
	return User{ID: uid, Username: username}, nil
}

// CompleteOIDCKeys stores the initial E2E key bundle and local unlock hash for
// a newly provisioned OIDC user (whose key_bundle is still empty).
func (d *DB) CompleteOIDCKeys(userID int64, acc Account) (int64, error) {
	if err := acc.validate(); err != nil {
		return 0, err
	}
	kdfBytes, err := json.Marshal(acc.KDF)
	if err != nil {
		return 0, err
	}
	kdfJSON := string(kdfBytes)
	hash, err := hashAuth(acc.Auth)
	if err != nil {
		return 0, err
	}
	tx, err := d.sql.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	var existingBundle string
	if err := tx.QueryRow(`SELECT key_bundle FROM users WHERE id = ? AND deleted = 0`, userID).Scan(&existingBundle); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, ErrNotFound
		}
		return 0, err
	}
	if existingBundle != "" {
		return 0, ErrUserExists
	}
	res, err := tx.Exec(
		`INSERT INTO identity_keys (user_id, dh, sign, created_at) VALUES (?, ?, ?, ?)`,
		userID, acc.PubDH, acc.PubSign, time.Now().Unix(),
	)
	if err != nil {
		return 0, err
	}
	kid, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	if _, err := tx.Exec(`
		UPDATE users SET auth_hash = ?, salt = ?, kdf = ?, key_bundle = ?, identity_key_id = ?
		WHERE id = ?`,
		hash, acc.Salt, kdfJSON, acc.Bundle, kid, userID,
	); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	_ = d.SyncAllKeyRequests()
	return kid, nil
}
