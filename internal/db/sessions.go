package db

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"time"
)

// SessionTTL is how long a login lasts.
const SessionTTL = 30 * 24 * time.Hour

// Session is a validated login session.
type Session struct {
	User
	CSRFToken string
}

func randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// Only a hash of the token is stored, so a leaked DB can't be replayed as
// session cookies.
func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// CreateSession starts a session for userID and returns the cookie token.
func (d *DB) CreateSession(userID int64) (token string, err error) {
	token, err = randomHex(32)
	if err != nil {
		return "", err
	}
	csrf, err := randomHex(32)
	if err != nil {
		return "", err
	}
	now := time.Now()
	// Opportunistic cleanup of expired sessions.
	if _, err := d.sql.Exec(`DELETE FROM sessions WHERE expires_at < ?`, now.Unix()); err != nil {
		return "", err
	}
	_, err = d.sql.Exec(
		`INSERT INTO sessions (token_hash, user_id, csrf_token, expires_at) VALUES (?, ?, ?, ?)`,
		hashToken(token), userID, csrf, now.Add(SessionTTL).Unix(),
	)
	if err != nil {
		return "", err
	}
	return token, nil
}

// ValidateSession resolves a cookie token to its session, or ErrNotFound if it
// is unknown or expired.
func (d *DB) ValidateSession(token string) (Session, error) {
	if token == "" {
		return Session{}, ErrNotFound
	}
	var s Session
	err := d.sql.QueryRow(`
		SELECT u.id, u.username, s.csrf_token
		FROM sessions s JOIN users u ON u.id = s.user_id
		WHERE s.token_hash = ? AND s.expires_at > ?`,
		hashToken(token), time.Now().Unix(),
	).Scan(&s.ID, &s.Username, &s.CSRFToken)
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, ErrNotFound
	}
	if err != nil {
		return Session{}, err
	}
	return s, nil
}

// DeleteSession ends the session identified by token.
func (d *DB) DeleteSession(token string) error {
	_, err := d.sql.Exec(`DELETE FROM sessions WHERE token_hash = ?`, hashToken(token))
	return err
}

// DeleteOtherSessions ends every session of userID except keepToken (used
// after a password change to log out other devices).
func (d *DB) DeleteOtherSessions(userID int64, keepToken string) error {
	_, err := d.sql.Exec(
		`DELETE FROM sessions WHERE user_id = ? AND token_hash != ?`,
		userID, hashToken(keepToken),
	)
	return err
}

// RandomToken returns 128 random bits in hex, e.g. for unguessable file names.
func RandomToken() (string, error) {
	return randomHex(16)
}

// RandomPassword returns a random password suitable for an initial login.
func RandomPassword() (string, error) {
	return randomHex(10)
}
