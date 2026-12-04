package db

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/subtle"
	"database/sql"
	"encoding/base32"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-webauthn/webauthn/webauthn"
)

// ── TOTP (RFC 6238: SHA-1, 6 digits, 30 s) ──────────────────────────────────

const (
	totpStep   = 30
	totpDigits = 6
)

var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

// NewTOTPSecret returns a random 160-bit Base32 secret for authenticator apps.
func NewTOTPSecret() (string, error) {
	b := make([]byte, 20)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return b32.EncodeToString(b), nil
}

// TOTPURI builds the otpauth:// URI encoded in the TOTP setup QR code.
func TOTPURI(secret, username string) string {
	label := url.PathEscape("hytte:" + username)
	q := url.Values{
		"secret":    {secret},
		"issuer":    {"hytte"},
		"algorithm": {"SHA1"},
		"digits":    {"6"},
		"period":    {"30"},
	}
	return "otpauth://totp/" + label + "?" + q.Encode()
}

func totpAt(key []byte, step int64) string {
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(step))
	mac := hmac.New(sha1.New, key)
	mac.Write(msg[:])
	sum := mac.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	n := binary.BigEndian.Uint32(sum[off:off+4]) & 0x7fffffff
	return fmt.Sprintf("%0*d", totpDigits, n%1_000_000)
}

// TOTPCode returns the 6-digit code for secret at time t.
func TOTPCode(secret string, t time.Time) (string, error) {
	key, err := b32.DecodeString(strings.ToUpper(strings.TrimSpace(secret)))
	if err != nil {
		return "", err
	}
	return totpAt(key, t.Unix()/totpStep), nil
}

// CheckTOTP verifies a 6-digit TOTP code allowing ±1 step of clock drift and
// rejecting any step <= lastStep so a code works only once.
func CheckTOTP(secret, code string, now time.Time, lastStep int64) (int64, bool) {
	key, err := b32.DecodeString(strings.ToUpper(strings.TrimSpace(secret)))
	code = strings.ReplaceAll(strings.TrimSpace(code), " ", "")
	if err != nil || len(code) != totpDigits {
		return 0, false
	}
	cur := now.Unix() / totpStep
	for _, step := range []int64{cur - 1, cur, cur + 1} {
		if step > lastStep && subtle.ConstantTimeCompare([]byte(totpAt(key, step)), []byte(code)) == 1 {
			return step, true
		}
	}
	return 0, false
}

func (d *DB) totpAEAD() (cipher.AEAD, error) {
	key, err := d.secret("totp")
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func (d *DB) sealTOTP(userID int64, plain string) (string, error) {
	aead, err := d.totpAEAD()
	if err != nil {
		return "", err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	aad := []byte("hytte/totp/v1|" + strconv.FormatInt(userID, 10))
	return base64.StdEncoding.EncodeToString(aead.Seal(nonce, nonce, []byte(plain), aad)), nil
}

func (d *DB) openTOTP(userID int64, stored string) (string, error) {
	aead, err := d.totpAEAD()
	if err != nil {
		return "", err
	}
	return openTOTPWith(aead, userID, stored)
}

func openTOTPWith(aead cipher.AEAD, userID int64, stored string) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(stored)
	if err != nil || len(raw) < aead.NonceSize() {
		return "", errors.New("corrupt TOTP secret")
	}
	n := aead.NonceSize()
	aad := []byte("hytte/totp/v1|" + strconv.FormatInt(userID, 10))
	plain, err := aead.Open(nil, raw[:n], raw[n:], aad)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

// SetTOTP enables or replaces userID's TOTP secret; lastStep records the step
// of the code that confirmed enrollment so it cannot be replayed immediately.
func (d *DB) SetTOTP(userID int64, secret string, lastStep int64) error {
	sealed, err := d.sealTOTP(userID, secret)
	if err != nil {
		return err
	}
	_, err = d.sql.Exec(`INSERT INTO totp (user_id, secret, last_step, created_at) VALUES (?, ?, ?, ?)
		ON CONFLICT (user_id) DO UPDATE SET secret = excluded.secret, last_step = excluded.last_step, created_at = excluded.created_at`,
		userID, sealed, lastStep, time.Now().Unix())
	return err
}

// DeleteTOTP removes userID's authenticator app; if no WebAuthn keys remain,
// unused backup codes are cleared too.
func (d *DB) DeleteTOTP(userID int64) error {
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM totp WHERE user_id = ?`, userID); err != nil {
		return err
	}
	if err := pruneOrphanRecoveryCodes(tx, userID); err != nil {
		return err
	}
	return tx.Commit()
}

// UseTOTP checks and consumes a TOTP code for userID at now.
func (d *DB) UseTOTP(userID int64, code string, now time.Time) (bool, error) {
	// Before the transaction: the database has a single connection, and the
	// key lookup uses it too.
	aead, err := d.totpAEAD()
	if err != nil {
		return false, err
	}
	tx, err := d.sql.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var sealed string
	var last int64
	err = tx.QueryRow(`SELECT secret, last_step FROM totp WHERE user_id = ?`, userID).Scan(&sealed, &last)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	secret, err := openTOTPWith(aead, userID, sealed)
	if err != nil {
		return false, err
	}
	step, ok := CheckTOTP(secret, code, now, last)
	if !ok {
		return false, nil
	}
	// Conditional, so two logins racing with the same code can't both pass.
	res, err := tx.Exec(`UPDATE totp SET last_step = ? WHERE user_id = ? AND last_step < ?`, step, userID, step)
	if err != nil {
		return false, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return false, nil
	}
	return true, tx.Commit()
}

// ── One-time MFA backup codes (D7.3) ────────────────────────────────────────

const (
	mfaRecoveryCount    = 10
	mfaRecoveryAlphabet = "abcdefghjkmnpqrstuvwxyz23456789"
)

func normalizeBackupCode(code string) string {
	return strings.Map(func(r rune) rune {
		if r == '-' || r == ' ' {
			return -1
		}
		return r
	}, strings.ToLower(strings.TrimSpace(code)))
}

func randomText(n int, alphabet string) (string, error) {
	limit := 256 - 256%len(alphabet)
	out := make([]byte, 0, n)
	buf := make([]byte, n*2)
	for len(out) < n {
		if _, err := rand.Read(buf); err != nil {
			return "", err
		}
		for _, c := range buf {
			if int(c) < limit && len(out) < n {
				out = append(out, alphabet[int(c)%len(alphabet)])
			}
		}
	}
	return string(out), nil
}

// NewMFARecoveryCodes replaces userID's MFA backup codes with 10 fresh ones
// and returns their plaintext forms (only SHA-256 hashes are stored).
func (d *DB) NewMFARecoveryCodes(userID int64) ([]string, error) {
	codes := make([]string, mfaRecoveryCount)
	for i := range codes {
		b, err := randomText(12, mfaRecoveryAlphabet)
		if err != nil {
			return nil, err
		}
		codes[i] = b[0:4] + "-" + b[4:8] + "-" + b[8:12]
	}
	tx, err := d.sql.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM recovery_codes WHERE user_id = ?`, userID); err != nil {
		return nil, err
	}
	for _, c := range codes {
		if _, err := tx.Exec(`INSERT INTO recovery_codes (user_id, code_hash) VALUES (?, ?)`,
			userID, hashToken(normalizeBackupCode(c))); err != nil {
			return nil, err
		}
	}
	return codes, tx.Commit()
}

// UseMFARecoveryCode verifies and marks one MFA backup code as used.
func (d *DB) UseMFARecoveryCode(userID int64, code string) (bool, error) {
	norm := normalizeBackupCode(code)
	if len(norm) != 12 {
		return false, nil
	}
	res, err := d.sql.Exec(`UPDATE recovery_codes SET used_at = ? WHERE user_id = ? AND code_hash = ? AND used_at IS NULL`,
		time.Now().Unix(), userID, hashToken(norm))
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// ── WebAuthn passkeys & security keys ───────────────────────────────────────

// WebAuthnKey is a registered passkey or hardware security key.
type WebAuthnKey struct {
	ID         int64               `json:"id"`
	Name       string              `json:"name"`
	HasPRF     bool                `json:"hasPRF"`
	CreatedAt  int64               `json:"createdAt"`
	LastUsedAt int64               `json:"lastUsedAt,omitempty"`
	PRFBundle  string              `json:"-"`
	Credential webauthn.Credential `json:"-"`
}

// WebAuthnHandle returns userID's opaque 32-byte WebAuthn user handle,
// generating and storing it on first use.
func (d *DB) WebAuthnHandle(userID int64) ([]byte, error) {
	var h []byte
	if err := d.sql.QueryRow(`SELECT webauthn_handle FROM users WHERE id = ?`, userID).Scan(&h); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if len(h) > 0 {
		return h, nil
	}
	h = make([]byte, 32)
	if _, err := rand.Read(h); err != nil {
		return nil, err
	}
	if _, err := d.sql.Exec(`UPDATE users SET webauthn_handle = ? WHERE id = ? AND webauthn_handle IS NULL`, h, userID); err != nil {
		return nil, err
	}
	return d.WebAuthnHandle(userID)
}

// UserByWebAuthnHandle resolves a discoverable passkey's userHandle.
func (d *DB) UserByWebAuthnHandle(handle []byte) (User, error) {
	if len(handle) == 0 {
		return User{}, ErrNotFound
	}
	var u User
	err := d.sql.QueryRow(`SELECT id, username FROM users WHERE webauthn_handle = ? AND auth_hash != '' AND disabled = 0`, handle).
		Scan(&u.ID, &u.Username)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, ErrNotFound
	}
	return u, err
}

// WebAuthnKeys lists userID's registered passkeys and security keys.
func (d *DB) WebAuthnKeys(userID int64) ([]WebAuthnKey, error) {
	rows, err := d.sql.Query(`
		SELECT id, name, data, prf_bundle, created_at, last_used_at
		FROM webauthn_credentials WHERE user_id = ? ORDER BY id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []WebAuthnKey{}
	for rows.Next() {
		var k WebAuthnKey
		var data string
		var used sql.NullInt64
		if err := rows.Scan(&k.ID, &k.Name, &data, &k.PRFBundle, &k.CreatedAt, &used); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(data), &k.Credential); err != nil {
			return nil, err
		}
		k.HasPRF = k.PRFBundle != ""
		if used.Valid {
			k.LastUsedAt = used.Int64
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// AddWebAuthnKey stores a newly registered passkey or security key.
func (d *DB) AddWebAuthnKey(userID int64, name string, cred *webauthn.Credential, prfBundle string) (WebAuthnKey, error) {
	cleanName, err := cleanField("key name", name, 60)
	if err != nil {
		return WebAuthnKey{}, err
	}
	if cleanName == "" {
		cleanName = "Passkey"
	}
	if len(prfBundle) > 8192 {
		return WebAuthnKey{}, ErrBadAccount
	}
	data, err := json.Marshal(cred)
	if err != nil {
		return WebAuthnKey{}, err
	}
	now := time.Now().Unix()
	res, err := d.sql.Exec(`
		INSERT INTO webauthn_credentials (user_id, credential_id, name, data, prf_bundle, created_at)
		VALUES (?, ?, ?, ?, ?, ?)`,
		userID, cred.ID, cleanName, string(data), prfBundle, now)
	if err != nil {
		return WebAuthnKey{}, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return WebAuthnKey{}, err
	}
	return WebAuthnKey{
		ID: id, Name: cleanName, HasPRF: prfBundle != "", CreatedAt: now,
		PRFBundle: prfBundle, Credential: *cred,
	}, nil
}

// WebAuthnKeyUsed updates the credential's signature counter/flags and last
// used timestamp after a verified assertion, returning its PRF bundle if any.
func (d *DB) WebAuthnKeyUsed(userID int64, cred *webauthn.Credential) (string, error) {
	data, err := json.Marshal(cred)
	if err != nil {
		return "", err
	}
	var prfBundle string
	err = d.sql.QueryRow(`SELECT prf_bundle FROM webauthn_credentials WHERE user_id = ? AND credential_id = ?`,
		userID, cred.ID).Scan(&prfBundle)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	_, err = d.sql.Exec(`UPDATE webauthn_credentials SET data = ?, last_used_at = ? WHERE user_id = ? AND credential_id = ?`,
		string(data), time.Now().Unix(), userID, cred.ID)
	return prfBundle, err
}

// SetWebAuthnPRFBundle updates the PRF-wrapped E2E key bundle for an existing
// credential owned by userID.
func (d *DB) SetWebAuthnPRFBundle(userID int64, credentialID []byte, prfBundle string) error {
	if prfBundle == "" || len(prfBundle) > 8192 {
		return ErrBadAccount
	}
	res, err := d.sql.Exec(`UPDATE webauthn_credentials SET prf_bundle = ? WHERE user_id = ? AND credential_id = ?`,
		prfBundle, userID, credentialID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteWebAuthnKey removes one passkey/security key; if no second factors
// remain, unused backup codes are cleared too.
func (d *DB) DeleteWebAuthnKey(userID, id int64) error {
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`DELETE FROM webauthn_credentials WHERE id = ? AND user_id = ?`, id, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	if err := pruneOrphanRecoveryCodes(tx, userID); err != nil {
		return err
	}
	return tx.Commit()
}

func pruneOrphanRecoveryCodes(tx *sql.Tx, userID int64) error {
	var hasTOTP bool
	var keyCount int
	if err := tx.QueryRow(`SELECT EXISTS (SELECT 1 FROM totp WHERE user_id = ?), (SELECT COUNT(*) FROM webauthn_credentials WHERE user_id = ?)`,
		userID, userID).Scan(&hasTOTP, &keyCount); err != nil {
		return err
	}
	if !hasTOTP && keyCount == 0 {
		_, err := tx.Exec(`DELETE FROM recovery_codes WHERE user_id = ?`, userID)
		return err
	}
	return nil
}

// ── Summary & admin reset ───────────────────────────────────────────────────

// MFAStatus describes a user's configured second factors.
type MFAStatus struct {
	TOTP         bool          `json:"totp"`
	TOTPCreated  int64         `json:"totpCreated,omitempty"`
	Keys         []WebAuthnKey `json:"keys"`
	RecoveryLeft int           `json:"recoveryLeft"`
}

// Enabled reports whether any second factor (TOTP or WebAuthn) is active.
func (m MFAStatus) Enabled() bool { return m.TOTP || len(m.Keys) > 0 }

// MFA returns userID's MFAStatus.
func (d *DB) MFA(userID int64) (MFAStatus, error) {
	var m MFAStatus
	var created sql.NullInt64
	err := d.sql.QueryRow(`
		SELECT
			(SELECT created_at FROM totp WHERE user_id = ?1),
			(SELECT COUNT(*) FROM recovery_codes WHERE user_id = ?1 AND used_at IS NULL)`, userID).
		Scan(&created, &m.RecoveryLeft)
	if err != nil {
		return MFAStatus{}, err
	}
	if created.Valid {
		m.TOTP = true
		m.TOTPCreated = created.Int64
	}
	keys, err := d.WebAuthnKeys(userID)
	if err != nil {
		return MFAStatus{}, err
	}
	m.Keys = keys
	return m, nil
}

// ResetMFA removes all second factors and active sessions for userID (--reset-mfa).
func (d *DB) ResetMFA(userID int64) error {
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, q := range []string{
		`DELETE FROM webauthn_credentials WHERE user_id = ?`,
		`DELETE FROM totp WHERE user_id = ?`,
		`DELETE FROM recovery_codes WHERE user_id = ?`,
		`DELETE FROM sessions WHERE user_id = ?`,
		`UPDATE users SET mfa_failures = 0, mfa_locked_until = 0 WHERE id = ?`,
	} {
		if _, err := tx.Exec(q, userID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// MFALockedUntil returns the unix timestamp until which userID's MFA checks
// are locked out, or 0 if not locked (HYT-04).
func (d *DB) MFALockedUntil(userID int64) (int64, error) {
	var until int64
	err := d.sql.QueryRow(`SELECT mfa_locked_until FROM users WHERE id = ?`, userID).Scan(&until)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	return until, err
}

// RecordMFAFailure increments userID's persistent MFA failure counter and
// applies exponential lockout (5 fails → 1m, 10+ fails → 15m) (HYT-04).
func (d *DB) RecordMFAFailure(userID int64) (failures int, lockedUntil int64, err error) {
	tx, err := d.sql.Begin()
	if err != nil {
		return 0, 0, err
	}
	defer tx.Rollback()
	if err := tx.QueryRow(`SELECT mfa_failures FROM users WHERE id = ?`, userID).Scan(&failures); err != nil {
		return 0, 0, err
	}
	failures++
	now := time.Now().Unix()
	switch {
	case failures >= 10:
		lockedUntil = now + 15*60
	case failures >= 5:
		lockedUntil = now + 60
	}
	if _, err := tx.Exec(`UPDATE users SET mfa_failures = ?, mfa_locked_until = ? WHERE id = ?`, failures, lockedUntil, userID); err != nil {
		return 0, 0, err
	}
	return failures, lockedUntil, tx.Commit()
}

// ResetMFAFailures clears userID's persistent MFA failure counter after a
// successful second-factor check (HYT-04).
func (d *DB) ResetMFAFailures(userID int64) error {
	_, err := d.sql.Exec(`UPDATE users SET mfa_failures = 0, mfa_locked_until = 0 WHERE id = ?`, userID)
	return err
}

// UserActive reports whether userID still exists and is neither disabled nor deleted.
func (d *DB) UserActive(userID int64) (bool, error) {
	var disabled, deleted int
	err := d.sql.QueryRow(`SELECT disabled, deleted FROM users WHERE id = ?`, userID).Scan(&disabled, &deleted)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return disabled == 0 && deleted == 0, nil
}
