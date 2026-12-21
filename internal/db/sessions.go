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

// Session is a validated login session (or scoped bot bearer token).
type Session struct {
	User
	CSRFToken string
	ExpiresAt int64
	IsBot     bool
	// AuthMethod is how the session signed in: AuthLocal, AuthOIDC or
	// AuthPasskey (M-2).
	AuthMethod string
}

// Session auth methods.
const (
	AuthLocal   = "local"
	AuthOIDC    = "oidc"
	AuthPasskey = "passkey"
)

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

// SessionInfo describes one active login session for the device manager UI.
type SessionInfo struct {
	ID         string `json:"id"`
	UserAgent  string `json:"userAgent"`
	CreatedAt  int64  `json:"createdAt"`  // unix seconds
	LastSeenAt int64  `json:"lastSeenAt"` // unix seconds
	ExpiresAt  int64  `json:"expiresAt"`  // unix seconds
	HasPush    bool   `json:"hasPush"`
	Current    bool   `json:"current"`
}

// TokenHash returns the stored SHA-256 hex digest of a raw session token.
func TokenHash(token string) string { return hashToken(token) }

// CreateSession starts a session for userID and returns the cookie token.
func (d *DB) CreateSession(userID int64) (token string, err error) {
	return d.CreateSessionWithMeta(userID, "")
}

// CreateSessionWithMeta starts a session for userID recording its User-Agent
// and timestamps for the Active Sessions UI (Phase 3.1).
func (d *DB) CreateSessionWithMeta(userID int64, userAgent string) (token string, err error) {
	return d.CreateSessionWithMethod(userID, userAgent, AuthLocal)
}

// CreateSessionWithMethod is CreateSessionWithMeta recording how the session
// signed in (AuthLocal, AuthOIDC or AuthPasskey).
func (d *DB) CreateSessionWithMethod(userID int64, userAgent, method string) (token string, err error) {
	switch method {
	case AuthLocal, AuthOIDC, AuthPasskey:
	default:
		return "", errors.New("unknown session auth method")
	}
	token, err = randomHex(32)
	if err != nil {
		return "", err
	}
	csrf, err := randomHex(32)
	if err != nil {
		return "", err
	}
	sid, err := randomHex(8)
	if err != nil {
		return "", err
	}
	if len(userAgent) > 256 {
		userAgent = userAgent[:256]
	}
	now := time.Now()
	nowUnix := now.Unix()
	// Opportunistic cleanup of expired sessions.
	if _, err := d.sql.Exec(`DELETE FROM sessions WHERE expires_at < ?`, nowUnix); err != nil {
		return "", err
	}
	_, err = d.sql.Exec(
		`INSERT INTO sessions (token_hash, user_id, csrf_token, expires_at, id, user_agent, created_at, last_seen_at, auth_method)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		hashToken(token), userID, csrf, now.Add(SessionTTL).Unix(), sid, userAgent, nowUnix, nowUnix, method,
	)
	if err != nil {
		return "", err
	}
	return token, nil
}

const sessionTouchInterval = 5 * 60 // 5 minutes

// TouchSession updates last_seen_at (and User-Agent if empty) at most once
// every 5 minutes to avoid SQLite write churn.
func (d *DB) TouchSession(token, userAgent string) {
	if token == "" {
		return
	}
	if len(userAgent) > 256 {
		userAgent = userAgent[:256]
	}
	now := time.Now().Unix()
	_, _ = d.sql.Exec(`
		UPDATE sessions
		SET last_seen_at = ?, user_agent = CASE WHEN user_agent = '' THEN ? ELSE user_agent END
		WHERE token_hash = ? AND last_seen_at < ?`,
		now, userAgent, hashToken(token), now-sessionTouchInterval)
}

// ListSessions returns all unexpired sessions of userID, newest active first.
func (d *DB) ListSessions(userID int64, currentToken string) ([]SessionInfo, error) {
	curHash := ""
	if currentToken != "" {
		curHash = hashToken(currentToken)
	}
	rows, err := d.sql.Query(`
		SELECT s.id, s.token_hash, s.user_agent, s.created_at, s.last_seen_at, s.expires_at,
		       EXISTS(SELECT 1 FROM push_subscriptions p WHERE p.session_hash = s.token_hash)
		FROM sessions s
		WHERE s.user_id = ? AND s.expires_at > ?
		ORDER BY s.last_seen_at DESC, s.created_at DESC`, userID, time.Now().Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SessionInfo{}
	for rows.Next() {
		var si SessionInfo
		var hash string
		if err := rows.Scan(&si.ID, &hash, &si.UserAgent, &si.CreatedAt, &si.LastSeenAt, &si.ExpiresAt, &si.HasPush); err != nil {
			return nil, err
		}
		si.Current = curHash != "" && hash == curHash
		out = append(out, si)
	}
	return out, rows.Err()
}

// RevokeSession removes a single session belonging to userID by its public id
// and returns its token_hash (for closing only that device's live WebSockets).
func (d *DB) RevokeSession(userID int64, sessionID string) (string, error) {
	if sessionID == "" {
		return "", ErrNotFound
	}
	var hash string
	err := d.sql.QueryRow(`SELECT token_hash FROM sessions WHERE user_id = ? AND id = ?`, userID, sessionID).Scan(&hash)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	if _, err := d.sql.Exec(`DELETE FROM sessions WHERE token_hash = ? AND user_id = ?`, hash, userID); err != nil {
		return "", err
	}
	return hash, nil
}

// ValidateSession resolves a cookie token to its session, or ErrNotFound if it
// is unknown or expired.
func (d *DB) ValidateSession(token string) (Session, error) {
	if token == "" {
		return Session{}, ErrNotFound
	}
	var s Session
	err := d.sql.QueryRow(`
		SELECT u.id, u.username, s.csrf_token, s.expires_at, s.auth_method
		FROM sessions s JOIN users u ON u.id = s.user_id
		WHERE s.token_hash = ? AND s.expires_at > ? AND u.disabled = 0`,
		hashToken(token), time.Now().Unix(),
	).Scan(&s.ID, &s.Username, &s.CSRFToken, &s.ExpiresAt, &s.AuthMethod)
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

// DeleteOtherSessionsReturningHashes ends every session of userID except
// keepToken and returns their token hashes so the hub can close only those
// revoked devices' WebSocket connections.
func (d *DB) DeleteOtherSessionsReturningHashes(userID int64, keepToken string) ([]string, error) {
	keepHash := hashToken(keepToken)
	rows, err := d.sql.Query(
		`SELECT token_hash FROM sessions WHERE user_id = ? AND token_hash != ?`,
		userID, keepHash,
	)
	if err != nil {
		return nil, err
	}
	var hashes []string
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			rows.Close()
			return nil, err
		}
		hashes = append(hashes, h)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	if len(hashes) == 0 {
		return nil, nil
	}
	if _, err := d.sql.Exec(
		`DELETE FROM sessions WHERE user_id = ? AND token_hash != ?`,
		userID, keepHash,
	); err != nil {
		return nil, err
	}
	return hashes, nil
}

// RandomToken returns 128 random bits in hex, e.g. for unguessable file names.
func RandomToken() (string, error) {
	return randomHex(16)
}
