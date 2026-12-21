package db

import (
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

var (
	ErrInvalidUsername = errors.New("username must be 1-32 characters: letters, digits, '_' or '-'")
	ErrUserExists      = errors.New("username is already taken")
	ErrBadCredentials  = errors.New("invalid username or password")
	ErrBadAccount      = errors.New("invalid account data")
	ErrNotSetUp        = errors.New("this account has not been set up yet: use the setup link")
	ErrBadSetupToken   = errors.New("this setup link is invalid or has expired")
)

var usernameRE = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)

// dummyHash is compared against when a username doesn't exist (or isn't set
// up), so a failed login takes the same time either way.
var dummyHash, _ = bcrypt.GenerateFromPassword([]byte("hytte-dummy-auth-key"), bcrypt.DefaultCost)

// SetupTTL is how long a setup link stays valid.
const SetupTTL = 24 * time.Hour

// User is an authenticated account.
type User struct {
	ID       int64
	Username string
}

// ValidUsername reports whether name is an acceptable username.
func ValidUsername(name string) bool { return usernameRE.MatchString(name) }

// KDF are the password key-derivation parameters (see static/js/e2e.js).
// The browser refuses parameters below its own minimum, so a malicious
// server can't make it derive a cheaply crackable key.
type KDF struct {
	Alg string `json:"alg"` // "argon2id"
	M   int    `json:"m"`   // memory in KiB
	T   int    `json:"t"`   // iterations
	P   int    `json:"p"`   // parallelism
}

// DefaultKDF is what new accounts use: Argon2id, 64 MiB, 3 passes.
var DefaultKDF = KDF{Alg: "argon2id", M: 65536, T: 3, P: 1}

func (k KDF) valid() bool {
	return k.Alg == "argon2id" && k.M >= 19456 && k.M <= 1<<20 && k.T >= 2 && k.T <= 20 && k.P >= 1 && k.P <= 8
}

// Account is what the browser sends to register or set a password. Auth is
// the base64 auth key derived from the password: the server never sees the
// password itself. Bundle is the user's private keys wrapped by a key
// derived from the same password, opaque to the server.
type Account struct {
	Salt     string `json:"salt"`
	KDF      KDF    `json:"kdf"`
	Auth     string `json:"auth"`
	Bundle   string `json:"bundle"`
	PubDH    string `json:"pubDH"`
	PubSign  string `json:"pubSign"`
	SetupPoP string `json:"setupPop,omitempty"` // Ed25519 signature over "hytte/setup-pop/v1|<token>" when reusing keys (HYT-07)
}

func decodeLen(b64 string, n int) bool {
	b, err := base64.StdEncoding.DecodeString(b64)
	return err == nil && len(b) == n
}

func (a Account) validate() error {
	if !decodeLen(a.Salt, 16) || !decodeLen(a.Auth, 32) || !a.KDF.valid() ||
		a.Bundle == "" || len(a.Bundle) > 8192 || !decodeLen(a.PubDH, 32) || !decodeLen(a.PubSign, 32) {
		return ErrBadAccount
	}
	return nil
}

func hashAuth(auth string) (string, error) {
	h, err := bcrypt.GenerateFromPassword([]byte(auth), bcrypt.DefaultCost)
	return string(h), err
}

// IdentityKey is one public identity of a user.
type IdentityKey struct {
	ID   int64  `json:"id"`
	DH   string `json:"dh"`
	Sign string `json:"sign"`
}

// UserInfo is a user as every client sees it: name, profile metadata and
// public identities, oldest first; the last one is current. A user without
// keys hasn't set up the account yet.
type UserInfo struct {
	ID              int64         `json:"-"`
	Name            string        `json:"name"`
	FullName        string        `json:"fullName,omitempty"`
	Nickname        string        `json:"nickname,omitempty"`
	Avatar          string        `json:"avatar,omitempty"`
	StatusEmoji     string        `json:"statusEmoji,omitempty"`
	StatusText      string        `json:"statusText,omitempty"`
	StatusExpiresAt int64         `json:"statusExpiresAt,omitempty"`
	Keys            []IdentityKey `json:"keys"`
	Admin           bool          `json:"admin,omitempty"`
	Bot             bool          `json:"bot,omitempty"`
	// Deleted accounts stay listed (as "~deleted-<id>") so their old
	// messages keep an author and verifiable signatures.
	Deleted bool `json:"deleted,omitempty"`
}

// CurrentKey is the user's current identity key ID, 0 if none.
func (u UserInfo) CurrentKey() int64 {
	if len(u.Keys) == 0 {
		return 0
	}
	return u.Keys[len(u.Keys)-1].ID
}

// CreateUser registers a new user with the keys the browser created.
func (d *DB) CreateUser(username string, a Account) (User, error) {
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
	tx, err := d.sql.Begin()
	if err != nil {
		return User{}, err
	}
	defer tx.Rollback()
	u, err := insertUser(tx, username)
	if err != nil {
		return User{}, err
	}
	if err := setAccount(tx, u.ID, a, hash, true); err != nil {
		return User{}, err
	}
	if err := tx.Commit(); err != nil {
		return User{}, err
	}
	return u, d.SyncAllKeyRequests()
}

// CreatePendingUser adds an account without a password and returns a setup
// token for it: the user opens the setup link and sets the password in the
// browser, which creates their keys.
func (d *DB) CreatePendingUser(username string) (User, string, error) {
	username = strings.TrimSpace(username)
	if !ValidUsername(username) {
		return User{}, "", ErrInvalidUsername
	}
	tx, err := d.sql.Begin()
	if err != nil {
		return User{}, "", err
	}
	defer tx.Rollback()
	u, err := insertUser(tx, username)
	if err != nil {
		return User{}, "", err
	}
	if err := tx.Commit(); err != nil {
		return User{}, "", err
	}
	token, err := d.NewSetupToken(u.ID)
	return u, token, err
}

func insertUser(tx *sql.Tx, username string) (User, error) {
	res, err := tx.Exec(`INSERT INTO users (username, created_at) VALUES (?, ?)`, username, time.Now().Unix())
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			return User{}, ErrUserExists
		}
		return User{}, fmt.Errorf("creating user: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return User{}, err
	}
	// The server's first human account is its admin and owner (D10.1, HYT-14).
	if _, err := tx.Exec(`UPDATE users SET is_admin = 1, is_owner = 1 WHERE id = ? AND is_bot = 0 AND NOT EXISTS (SELECT 1 FROM users WHERE is_admin = 1 AND is_bot = 0)`, id); err != nil {
		return User{}, err
	}
	// A new user starts with every public channel read, not with "99+".
	if _, err := tx.Exec(`
		INSERT OR IGNORE INTO channel_reads (user_id, channel_id, last_read)
		SELECT ?, c.id, COALESCE((SELECT MAX(m.id) FROM messages m WHERE m.channel_id = c.id), 0)
		FROM channels c WHERE c.kind = 'channel'`, id); err != nil {
		return User{}, fmt.Errorf("initializing read state: %w", err)
	}
	return User{ID: id, Username: username}, nil
}

// setAccount stores the password-derived parts of an account. With newKeys
// the public keys become a new identity; otherwise they must match the
// current one.
func setAccount(tx *sql.Tx, userID int64, a Account, authHash string, newKeys bool) error {
	kdf, _ := json.Marshal(a.KDF)
	if _, err := tx.Exec(`UPDATE users SET auth_hash = ?, salt = ?, kdf = ?, key_bundle = ? WHERE id = ?`,
		authHash, a.Salt, string(kdf), a.Bundle, userID); err != nil {
		return err
	}
	if !newKeys {
		return nil
	}
	if err := rotateForNewIdentity(tx, userID); err != nil {
		return err
	}
	res, err := tx.Exec(`INSERT INTO identity_keys (user_id, dh, sign, created_at) VALUES (?, ?, ?, ?)`,
		userID, a.PubDH, a.PubSign, time.Now().Unix())
	if err != nil {
		return err
	}
	kid, err := res.LastInsertId()
	if err != nil {
		return err
	}
	// The old identity's recovery copy can't open the new keys.
	_, err = tx.Exec(`UPDATE users SET identity_key_id = ?, recovery_bundle = '' WHERE id = ?`, kid, userID)
	return err
}

// rotateForNewIdentity runs before userID gets a new identity key (L-9): if
// they had one, every keyed channel they belong to is marked for rotation,
// so the old (possibly compromised) identity can't read what comes next,
// and the old identity's channel keys are dropped.
func rotateForNewIdentity(tx *sql.Tx, userID int64) error {
	var old sql.NullInt64
	var bot bool
	if err := tx.QueryRow(`SELECT identity_key_id, is_bot != 0 FROM users WHERE id = ?`, userID).Scan(&old, &bot); err != nil {
		return err
	}
	if !old.Valid || old.Int64 <= 0 {
		return nil
	}
	q := `UPDATE channels SET rotate_pending = 1 WHERE key_epoch > 0 AND archived = 0
	      AND (id IN (SELECT channel_id FROM channel_members WHERE user_id = ?)`
	if !bot {
		q += ` OR kind = 'channel'`
	}
	q += `)`
	if _, err := tx.Exec(q, userID); err != nil {
		return err
	}
	_, err := tx.Exec(`DELETE FROM channel_keys WHERE recipient_key_id = ?`, old.Int64)
	return err
}

// secret returns a 32-byte server secret, creating it on first use.
func (d *DB) secret(name string) ([]byte, error) {
	var v []byte
	err := d.sql.QueryRow(`SELECT value FROM server_secrets WHERE name = ?`, name).Scan(&v)
	if err == nil {
		return v, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	v = make([]byte, 32)
	if _, err := rand.Read(v); err != nil {
		return nil, err
	}
	if _, err := d.sql.Exec(`INSERT OR IGNORE INTO server_secrets (name, value) VALUES (?, ?)`, name, v); err != nil {
		return nil, err
	}
	return d.secret(name)
}

// Prelogin returns the salt and KDF parameters to derive username's auth
// key. An unknown (or not yet set up) username gets a stable made-up salt,
// so the answer doesn't reveal which accounts exist.
func (d *DB) Prelogin(username string) (salt string, kdf KDF, err error) {
	var s, k string
	err = d.sql.QueryRow(`SELECT salt, kdf FROM users WHERE username = ? AND auth_hash != ''`,
		strings.TrimSpace(username)).Scan(&s, &k)
	if err == nil && json.Unmarshal([]byte(k), &kdf) == nil {
		return s, kdf, nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", KDF{}, err
	}
	key, err := d.secret("prelogin")
	if err != nil {
		return "", KDF{}, err
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(strings.ToLower(strings.TrimSpace(username))))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil)[:16]), DefaultKDF, nil
}

// AuthenticateUser checks a username and auth key. On any mismatch it
// returns ErrBadCredentials without revealing which part was wrong.
func (d *DB) AuthenticateUser(username, auth string) (User, error) {
	var u User
	var hash string
	var disabled bool
	err := d.sql.QueryRow(`SELECT id, username, auth_hash, disabled FROM users WHERE username = ?`,
		strings.TrimSpace(username)).Scan(&u.ID, &u.Username, &hash, &disabled)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && hash == "") {
		_ = bcrypt.CompareHashAndPassword(dummyHash, []byte(auth))
		return User{}, ErrBadCredentials
	}
	if err != nil {
		return User{}, err
	}
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte(auth)) != nil {
		return User{}, ErrBadCredentials
	}
	if disabled {
		return User{}, ErrDisabled
	}
	return u, nil
}

// AccountKeys is what a logged-in browser needs to unlock its keys with the
// password: salt and KDF to derive the wrapping key, the wrapped bundle, and
// account-level settings.
type AccountKeys struct {
	Salt         string `json:"salt"`
	KDF          KDF    `json:"kdf"`
	Bundle       string `json:"bundle"`
	KeyID        int64  `json:"keyId"`
	HasRecovery  bool   `json:"hasRecovery"`
	LinkPreviews bool   `json:"linkPreviews"`
}

// Keys returns userID's AccountKeys.
func (d *DB) Keys(userID int64) (AccountKeys, error) {
	var k AccountKeys
	var kdf, rec string
	var kid sql.NullInt64
	var isBot bool
	err := d.sql.QueryRow(`SELECT salt, kdf, key_bundle, recovery_bundle, identity_key_id, link_previews, is_bot != 0 FROM users WHERE id = ?`, userID).
		Scan(&k.Salt, &kdf, &k.Bundle, &rec, &kid, &k.LinkPreviews, &isBot)
	if errors.Is(err, sql.ErrNoRows) {
		return AccountKeys{}, ErrNotFound
	}
	if err != nil {
		return AccountKeys{}, err
	}
	if isBot {
		if !kid.Valid || kid.Int64 <= 0 {
			return AccountKeys{}, ErrNotSetUp
		}
		k.KeyID = kid.Int64
		return k, nil
	}
	if err := json.Unmarshal([]byte(kdf), &k.KDF); err != nil {
		return AccountKeys{}, ErrNotSetUp
	}
	k.KeyID, k.HasRecovery = kid.Int64, rec != ""
	return k, nil
}

// VerifyAuth checks userID's auth key for step-up confirmation (e.g. changing
// MFA settings).
func (d *DB) VerifyAuth(userID int64, auth string) error {
	var hash string
	err := d.sql.QueryRow(`SELECT auth_hash FROM users WHERE id = ?`, userID).Scan(&hash)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if hash == "" || bcrypt.CompareHashAndPassword([]byte(hash), []byte(auth)) != nil {
		return ErrBadCredentials
	}
	return nil
}

// ChangePassword verifies the old auth key and stores the new password's
// salt, auth key and re-wrapped bundle. The identity keys stay the same.
func (d *DB) ChangePassword(userID int64, oldAuth string, a Account) error {
	var hash string
	err := d.sql.QueryRow(`SELECT auth_hash FROM users WHERE id = ?`, userID).Scan(&hash)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if hash == "" || bcrypt.CompareHashAndPassword([]byte(hash), []byte(oldAuth)) != nil {
		return ErrBadCredentials
	}
	if err := d.checkSameKeys(userID, a); err != nil {
		return err
	}
	newHash, err := hashAuth(a.Auth)
	if err != nil {
		return err
	}
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := setAccount(tx, userID, a, newHash, false); err != nil {
		return err
	}
	return tx.Commit()
}

// checkSameKeys validates a and requires its public keys to be the user's
// current identity.
func (d *DB) checkSameKeys(userID int64, a Account) error {
	if err := a.validate(); err != nil {
		return err
	}
	var dh, sign string
	err := d.sql.QueryRow(`SELECT k.dh, k.sign FROM users u JOIN identity_keys k ON k.id = u.identity_key_id WHERE u.id = ?`, userID).Scan(&dh, &sign)
	if err != nil || dh != a.PubDH || sign != a.PubSign {
		return ErrBadAccount
	}
	return nil
}

// SetRecovery stores the private keys wrapped by the user's recovery key.
func (d *DB) SetRecovery(userID int64, bundle string) error {
	if bundle == "" || len(bundle) > 8192 {
		return ErrBadAccount
	}
	_, err := d.sql.Exec(`UPDATE users SET recovery_bundle = ? WHERE id = ?`, bundle, userID)
	return err
}

// NewSetupToken creates a one-time setup link token for userID, replacing any
// earlier unused setup tokens for that user (HYT-16).
func (d *DB) NewSetupToken(userID int64) (string, error) {
	if isBot, err := d.IsBot(userID); err == nil && isBot {
		return "", ErrBotAccount
	}
	token, err := randomHex(32)
	if err != nil {
		return "", err
	}
	if _, err := d.sql.Exec(`DELETE FROM setup_tokens WHERE expires_at < ? OR user_id = ?`, time.Now().Unix(), userID); err != nil {
		return "", err
	}
	_, err = d.sql.Exec(`INSERT INTO setup_tokens (token_hash, user_id, expires_at) VALUES (?, ?, ?)`,
		hashToken(token), userID, time.Now().Add(SetupTTL).Unix())
	return token, err
}

// DeleteSetupTokens revokes all pending setup tokens for userID (HYT-16).
func (d *DB) DeleteSetupTokens(userID int64) error {
	_, err := d.sql.Exec(`DELETE FROM setup_tokens WHERE user_id = ?`, userID)
	return err
}

// SetupInfo is what the setup page shows before the password is chosen.
type SetupInfo struct {
	Username string `json:"username"`
	// Recovery is the bundle wrapped by the recovery key, if one was saved:
	// with the recovery key the user keeps their identity and history.
	Recovery string `json:"recovery,omitempty"`
	HasKeys  bool   `json:"hasKeys"`
}

func (d *DB) setupUser(token string) (int64, error) {
	var uid int64
	err := d.sql.QueryRow(`SELECT t.user_id FROM setup_tokens t JOIN users u ON u.id = t.user_id
		WHERE t.token_hash = ? AND t.expires_at > ? AND u.disabled = 0`,
		hashToken(token), time.Now().Unix()).Scan(&uid)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrBadSetupToken
	}
	return uid, err
}

// SetupInfo resolves a setup token.
func (d *DB) SetupInfo(token string) (SetupInfo, error) {
	uid, err := d.setupUser(token)
	if err != nil {
		return SetupInfo{}, err
	}
	var s SetupInfo
	var kid sql.NullInt64
	err = d.sql.QueryRow(`SELECT username, recovery_bundle, identity_key_id FROM users WHERE id = ?`, uid).
		Scan(&s.Username, &s.Recovery, &kid)
	s.HasKeys = kid.Valid
	return s, err
}

// CompleteSetup sets the password of the account behind token and uses the
// token up. If the public keys equal the current identity (restored with the
// recovery key) it stays; otherwise they become a new identity, other members
// share the channel keys with it again, and contacts see a key change.
func (d *DB) CompleteSetup(token string, a Account) (User, error) {
	uid, err := d.setupUser(token)
	if err != nil {
		return User{}, err
	}
	if err := a.validate(); err != nil {
		return User{}, err
	}
	same := d.checkSameKeys(uid, a) == nil
	if same {
		// HYT-07: require Ed25519 proof of possession before keeping the
		// existing identity (otherwise anyone holding a setup link could
		// copy the public keys and silently overwrite the victim's bundle).
		pub, err1 := base64.StdEncoding.DecodeString(a.PubSign)
		sig, err2 := base64.StdEncoding.DecodeString(a.SetupPoP)
		if err1 != nil || err2 != nil || len(pub) != ed25519.PublicKeySize || len(sig) != ed25519.SignatureSize ||
			!ed25519.Verify(ed25519.PublicKey(pub), []byte("hytte/setup-pop/v1|"+token), sig) {
			return User{}, ErrBadAccount
		}
	}
	hash, err := hashAuth(a.Auth)
	if err != nil {
		return User{}, err
	}
	tx, err := d.sql.Begin()
	if err != nil {
		return User{}, err
	}
	defer tx.Rollback()
	if err := setAccount(tx, uid, a, hash, !same); err != nil {
		return User{}, err
	}
	if _, err := tx.Exec(`DELETE FROM setup_tokens WHERE user_id = ?`, uid); err != nil {
		return User{}, err
	}
	// Completing an account setup link also verifies any email address already
	// assigned to the account, and clears stale email verification tokens.
	if _, err := tx.Exec(`UPDATE users SET email_verified = CASE WHEN email != '' THEN 1 ELSE 0 END WHERE id = ?`, uid); err != nil {
		return User{}, err
	}
	if _, err := tx.Exec(`DELETE FROM email_verifications WHERE user_id = ?`, uid); err != nil {
		return User{}, err
	}
	// HYT-07: always revoke all existing sessions on account setup/recovery.
	if _, err := tx.Exec(`DELETE FROM sessions WHERE user_id = ?`, uid); err != nil {
		return User{}, err
	}
	if !same {
		// A new identity can't use the old one's passkey PRF-wrapped bundles.
		if _, err := tx.Exec(`UPDATE webauthn_credentials SET prf_bundle = '' WHERE user_id = ?`, uid); err != nil {
			return User{}, err
		}
	}
	var u User
	if err := tx.QueryRow(`SELECT id, username FROM users WHERE id = ?`, uid).Scan(&u.ID, &u.Username); err != nil {
		return User{}, err
	}
	if err := tx.Commit(); err != nil {
		return User{}, err
	}
	return u, d.SyncAllKeyRequests()
}

// RecordSetupNotice marks that an admin generated a setup link for userID,
// so the user is alerted on active sessions and at next login (HYT-01c).
func (d *DB) RecordSetupNotice(userID int64, actor string) (int64, error) {
	now := time.Now().Unix()
	_, err := d.sql.Exec(`UPDATE users SET setup_notice_at = ?, setup_notice_by = ? WHERE id = ?`, now, actor, userID)
	return now, err
}

// SetupNotice returns the pending setup-link security notice for userID, if any.
func (d *DB) SetupNotice(userID int64) (ts int64, actor string, err error) {
	err = d.sql.QueryRow(`SELECT setup_notice_at, setup_notice_by FROM users WHERE id = ?`, userID).Scan(&ts, &actor)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, "", nil
	}
	return ts, actor, err
}

// ClearSetupNotice dismisses the pending setup-link security notice for userID.
func (d *DB) ClearSetupNotice(userID int64) error {
	_, err := d.sql.Exec(`UPDATE users SET setup_notice_at = 0, setup_notice_by = '' WHERE id = ?`, userID)
	return err
}

// maxEmailLen caps a stored email address (RFC 5321 forward-path limit).
const maxEmailLen = 254

// EmailVerifyTTL is how long a profile email verification link stays valid.
const EmailVerifyTTL = 24 * time.Hour

// ErrBadEmail is returned for a malformed email address.
var ErrBadEmail = errors.New("enter a valid email address")

// ErrBadVerifyToken is returned for an unknown, expired, or superseded email
// verification token.
var ErrBadVerifyToken = errors.New("this verification link is invalid or has expired")

// ValidEmail does a light syntactic check: non-empty addresses must have a
// single '@' with text on both sides, a dot in the domain, and no spaces.
// Empty clears the address.
func ValidEmail(email string) bool {
	if email == "" {
		return true
	}
	if len(email) > maxEmailLen || strings.ContainsAny(email, " \t\r\n") {
		return false
	}
	at := strings.IndexByte(email, '@')
	return at > 0 && at < len(email)-1 && strings.IndexByte(email[at+1:], '@') < 0 && strings.Contains(email[at+1:], ".")
}

// SetUserEmail stores (or clears, with "") a user's optional email address.
// Changing to a different address resets email_verified to false and invalidates
// any pending verification links; keeping the same address preserves its
// verification status.
func (d *DB) SetUserEmail(userID int64, email string) (changed bool, verified bool, err error) {
	email = strings.TrimSpace(email)
	if !ValidEmail(email) {
		return false, false, ErrBadEmail
	}
	tx, err := d.sql.Begin()
	if err != nil {
		return false, false, err
	}
	defer tx.Rollback()

	var cur string
	var curVer bool
	if err := tx.QueryRow(`SELECT email, email_verified != 0 FROM users WHERE id = ? AND deleted = 0`, userID).Scan(&cur, &curVer); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, false, ErrNotFound
		}
		return false, false, err
	}
	if email == "" {
		if _, err := tx.Exec(`UPDATE users SET email = '', email_verified = 0 WHERE id = ?`, userID); err != nil {
			return false, false, err
		}
		if _, err := tx.Exec(`DELETE FROM email_verifications WHERE user_id = ?`, userID); err != nil {
			return false, false, err
		}
		return cur != "", false, tx.Commit()
	}
	if strings.EqualFold(cur, email) {
		if cur != email {
			if _, err := tx.Exec(`UPDATE users SET email = ? WHERE id = ?`, email, userID); err != nil {
				return false, false, err
			}
		}
		return false, curVer, tx.Commit()
	}
	if _, err := tx.Exec(`UPDATE users SET email = ?, email_verified = 0 WHERE id = ?`, email, userID); err != nil {
		return false, false, err
	}
	if _, err := tx.Exec(`DELETE FROM email_verifications WHERE user_id = ?`, userID); err != nil {
		return false, false, err
	}
	return true, false, tx.Commit()
}

// SetEmail stores (or clears, with "") a user's optional email address.
func (d *DB) SetEmail(userID int64, email string) error {
	_, _, err := d.SetUserEmail(userID, email)
	return err
}

// UserEmail returns a user's stored email address ("" if none).
func (d *DB) UserEmail(userID int64) (string, error) {
	var email string
	err := d.sql.QueryRow(`SELECT email FROM users WHERE id = ?`, userID).Scan(&email)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return email, err
}

// UserEmailStatus returns userID's stored email address and whether it has been
// verified.
func (d *DB) UserEmailStatus(userID int64) (email string, verified bool, err error) {
	err = d.sql.QueryRow(`SELECT email, email_verified != 0 FROM users WHERE id = ? AND deleted = 0`, userID).Scan(&email, &verified)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, ErrNotFound
	}
	return email, verified, err
}

// NewEmailVerifyToken creates a one-time 24-hour verification token bound to
// userID's current stored email address, replacing any earlier unused tokens.
func (d *DB) NewEmailVerifyToken(userID int64) (token string, email string, err error) {
	err = d.sql.QueryRow(`SELECT email FROM users WHERE id = ? AND deleted = 0 AND disabled = 0`, userID).Scan(&email)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", ErrNotFound
	}
	if err != nil {
		return "", "", err
	}
	if email == "" {
		return "", "", ErrBadEmail
	}
	token, err = randomHex(32)
	if err != nil {
		return "", "", err
	}
	now := time.Now()
	if _, err := d.sql.Exec(`DELETE FROM email_verifications WHERE expires_at < ? OR user_id = ?`, now.Unix(), userID); err != nil {
		return "", "", err
	}
	if _, err := d.sql.Exec(`INSERT INTO email_verifications (token_hash, user_id, email, expires_at) VALUES (?, ?, ?, ?)`,
		hashToken(token), userID, email, now.Add(EmailVerifyTTL).Unix()); err != nil {
		return "", "", err
	}
	return token, email, nil
}

// VerifyEmailToken consumes a valid email verification token and marks the
// user's email address verified.
func (d *DB) VerifyEmailToken(token string) (User, string, error) {
	if token == "" {
		return User{}, "", ErrBadVerifyToken
	}
	var u User
	var tokEmail, curEmail string
	err := d.sql.QueryRow(`
		SELECT u.id, u.username, v.email, u.email
		FROM email_verifications v
		JOIN users u ON u.id = v.user_id
		WHERE v.token_hash = ? AND v.expires_at > ? AND u.disabled = 0 AND u.deleted = 0`,
		hashToken(token), time.Now().Unix()).Scan(&u.ID, &u.Username, &tokEmail, &curEmail)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, "", ErrBadVerifyToken
	}
	if err != nil {
		return User{}, "", err
	}
	if curEmail == "" || !strings.EqualFold(tokEmail, curEmail) {
		return User{}, "", ErrBadVerifyToken
	}
	tx, err := d.sql.Begin()
	if err != nil {
		return User{}, "", err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE users SET email_verified = 1 WHERE id = ?`, u.ID); err != nil {
		return User{}, "", err
	}
	if _, err := tx.Exec(`DELETE FROM email_verifications WHERE user_id = ?`, u.ID); err != nil {
		return User{}, "", err
	}
	if err := tx.Commit(); err != nil {
		return User{}, "", err
	}
	return u, curEmail, nil
}

// UserByName returns the user with that name (case-insensitive).
func (d *DB) UserByName(name string) (User, error) {
	var u User
	err := d.sql.QueryRow(`SELECT id, username FROM users WHERE username = ?`, strings.TrimSpace(name)).Scan(&u.ID, &u.Username)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, ErrNotFound
	}
	return u, err
}

// Users lists every user with their profile and identity keys, sorted by name.
func (d *DB) Users() ([]UserInfo, error) {
	rows, err := d.sql.Query(`
		SELECT u.id, u.username, u.full_name, u.nickname, u.avatar,
		       u.status_emoji, u.status_text, u.status_expires_at,
		       u.is_admin, u.is_bot != 0, u.deleted, k.id, k.dh, k.sign
		FROM users u LEFT JOIN identity_keys k ON k.user_id = u.id
		ORDER BY u.username COLLATE NOCASE, k.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	nowMs := time.Now().UnixMilli()
	var out []UserInfo
	for rows.Next() {
		var id int64
		var name, fullName, nickname, avatar, stEmoji, stText string
		var stExp int64
		var admin, bot, deleted bool
		var kid sql.NullInt64
		var dh, sign sql.NullString
		if err := rows.Scan(&id, &name, &fullName, &nickname, &avatar, &stEmoji, &stText, &stExp, &admin, &bot, &deleted, &kid, &dh, &sign); err != nil {
			return nil, err
		}
		if stExp > 0 && stExp <= nowMs {
			stEmoji, stText, stExp = "", "", 0
		}
		if len(out) == 0 || out[len(out)-1].ID != id {
			out = append(out, UserInfo{
				ID: id, Name: name, FullName: fullName, Nickname: nickname, Avatar: avatar,
				StatusEmoji: stEmoji, StatusText: stText, StatusExpiresAt: stExp,
				Keys: []IdentityKey{}, Admin: admin, Bot: bot, Deleted: deleted,
			})
		}
		if kid.Valid {
			u := &out[len(out)-1]
			u.Keys = append(u.Keys, IdentityKey{kid.Int64, dh.String, sign.String})
		}
	}
	return out, rows.Err()
}

// User returns one user's UserInfo.
func (d *DB) User(id int64) (UserInfo, error) {
	all, err := d.Users()
	if err != nil {
		return UserInfo{}, err
	}
	for _, u := range all {
		if u.ID == id {
			return u, nil
		}
	}
	return UserInfo{}, ErrNotFound
}

// CurrentKeyID returns userID's current identity key ID (0: not set up).
func (d *DB) CurrentKeyID(userID int64) (int64, error) {
	var kid sql.NullInt64
	err := d.sql.QueryRow(`SELECT identity_key_id FROM users WHERE id = ?`, userID).Scan(&kid)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	return kid.Int64, err
}

// UserIDs resolves active usernames (case-insensitive) to IDs. Disabled,
// deleted, or unknown names fail with ErrNotFound (HYT-17).
func (d *DB) UserIDs(names []string) ([]int64, error) {
	out := make([]int64, 0, len(names))
	for _, n := range names {
		var id int64
		err := d.sql.QueryRow(`SELECT id FROM users WHERE LOWER(username) = LOWER(?) AND disabled = 0 AND deleted = 0`, n).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		if err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, nil
}
