package db

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/go-webauthn/webauthn/webauthn"
)

// RFC 6238 appendix B secret ("12345678901234567890"), 6-digit truncation.
const rfcSecret = "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ"

func TestTOTPVectors(t *testing.T) {
	for _, tc := range []struct {
		unix int64
		code string
	}{
		{59, "287082"},
		{1111111109, "081804"},
		{1234567890, "005924"},
		{2000000000, "279037"},
	} {
		got, err := TOTPCode(rfcSecret, time.Unix(tc.unix, 0))
		if err != nil || got != tc.code {
			t.Errorf("TOTPCode(%d) = %q, %v; want %q", tc.unix, got, err, tc.code)
		}
	}
}

func TestCheckTOTP(t *testing.T) {
	now := time.Unix(1111111109, 0)
	cur := now.Unix() / totpStep
	code, _ := TOTPCode(rfcSecret, now)
	if step, ok := CheckTOTP(rfcSecret, code, now, 0); !ok || step != cur {
		t.Fatalf("current code: step %d ok %v", step, ok)
	}
	if _, ok := CheckTOTP(rfcSecret, "081 804", now, 0); !ok {
		t.Error("spaces should be ignored")
	}
	if _, ok := CheckTOTP(rfcSecret, code, now, cur); ok {
		t.Error("a used step must not be accepted again")
	}
	prev, _ := TOTPCode(rfcSecret, now.Add(-30*time.Second))
	if _, ok := CheckTOTP(rfcSecret, prev, now, 0); !ok {
		t.Error("one step of drift should be accepted")
	}
	old, _ := TOTPCode(rfcSecret, now.Add(-90*time.Second))
	if _, ok := CheckTOTP(rfcSecret, old, now, 0); ok {
		t.Error("three steps old must be rejected")
	}
	for _, bad := range []string{"", "12345", "1234567", "abcdef"} {
		if _, ok := CheckTOTP(rfcSecret, bad, now, 0); ok {
			t.Errorf("%q accepted", bad)
		}
	}
	if !strings.HasPrefix(TOTPURI(rfcSecret, "alice"), "otpauth://totp/hytte:alice?") {
		t.Errorf("URI = %s", TOTPURI(rfcSecret, "alice"))
	}
}

func TestTOTPStorage(t *testing.T) {
	d := openTest(t)
	u := mkUser(t, d, "alice")
	other := mkUser(t, d, "bob")
	secret, err := NewTOTPSecret()
	if err != nil || len(secret) != 32 {
		t.Fatalf("secret %q %v", secret, err)
	}
	now := time.Now()
	if ok, err := d.UseTOTP(u.ID, "000000", now); ok || err != nil {
		t.Fatalf("no TOTP yet: %v %v", ok, err)
	}
	if err := d.SetTOTP(u.ID, secret, 0); err != nil {
		t.Fatal(err)
	}

	// Sealed at rest, and bound to the user.
	var stored string
	d.sql.QueryRow(`SELECT secret FROM totp WHERE user_id = ?`, u.ID).Scan(&stored)
	if strings.Contains(stored, secret) {
		t.Fatal("TOTP secret stored in plaintext")
	}
	if _, err := d.openTOTP(other.ID, stored); err == nil {
		t.Fatal("sealed secret opened for another user")
	}

	code, _ := TOTPCode(secret, now)
	if ok, err := d.UseTOTP(u.ID, code, now); !ok || err != nil {
		t.Fatalf("valid code: %v %v", ok, err)
	}
	if ok, _ := d.UseTOTP(u.ID, code, now); ok {
		t.Fatal("replayed code accepted")
	}
	if ok, _ := d.UseTOTP(other.ID, code, now); ok {
		t.Fatal("code accepted for another user")
	}
	st, _ := d.MFA(u.ID)
	if !st.TOTP || st.TOTPCreated == 0 || !st.Enabled() {
		t.Fatalf("status %+v", st)
	}

	if _, err := d.NewMFARecoveryCodes(u.ID); err != nil {
		t.Fatal(err)
	}
	if err := d.DeleteTOTP(u.ID); err != nil {
		t.Fatal(err)
	}
	st, _ = d.MFA(u.ID)
	if st.TOTP || st.Enabled() || st.RecoveryLeft != 0 {
		t.Fatalf("after delete: %+v (backup codes should go with the last factor)", st)
	}
}

func TestMFARecoveryCodes(t *testing.T) {
	d := openTest(t)
	u := mkUser(t, d, "alice")
	other := mkUser(t, d, "bob")
	codes, err := d.NewMFARecoveryCodes(u.ID)
	if err != nil || len(codes) != 10 {
		t.Fatalf("%v %v", codes, err)
	}
	seen := map[string]bool{}
	for _, c := range codes {
		if len(c) != 14 || c[4] != '-' || c[9] != '-' || seen[c] {
			t.Fatalf("bad code %q", c)
		}
		seen[c] = true
	}
	var plain int
	d.sql.QueryRow(`SELECT COUNT(*) FROM recovery_codes WHERE code_hash = ?`, normalizeBackupCode(codes[0])).Scan(&plain)
	if plain != 0 {
		t.Fatal("backup code stored in plaintext")
	}

	if ok, _ := d.UseMFARecoveryCode(other.ID, codes[0]); ok {
		t.Fatal("code accepted for another user")
	}
	// Case, spaces and dashes don't matter.
	if ok, err := d.UseMFARecoveryCode(u.ID, " "+strings.ToUpper(strings.ReplaceAll(codes[0], "-", " "))+" "); !ok || err != nil {
		t.Fatalf("valid code: %v %v", ok, err)
	}
	if ok, _ := d.UseMFARecoveryCode(u.ID, codes[0]); ok {
		t.Fatal("used code accepted twice")
	}
	if ok, _ := d.UseMFARecoveryCode(u.ID, "short"); ok {
		t.Fatal("short code accepted")
	}
	st, _ := d.MFA(u.ID)
	if st.RecoveryLeft != 9 {
		t.Fatalf("left = %d", st.RecoveryLeft)
	}

	fresh, _ := d.NewMFARecoveryCodes(u.ID)
	if ok, _ := d.UseMFARecoveryCode(u.ID, codes[1]); ok {
		t.Fatal("old code still valid after regenerating")
	}
	if ok, _ := d.UseMFARecoveryCode(u.ID, fresh[0]); !ok {
		t.Fatal("new code rejected")
	}
}

func testCred(id byte) *webauthn.Credential {
	return &webauthn.Credential{ID: []byte{id, id, id, id}, PublicKey: []byte{1, 2, 3}}
}

func TestWebAuthnKeys(t *testing.T) {
	d := openTest(t)
	u := mkUser(t, d, "alice")
	other := mkUser(t, d, "bob")

	h1, err := d.WebAuthnHandle(u.ID)
	if err != nil || len(h1) != 32 {
		t.Fatalf("handle %x %v", h1, err)
	}
	if h2, _ := d.WebAuthnHandle(u.ID); !bytes.Equal(h1, h2) {
		t.Fatal("handle changed")
	}
	if hb, _ := d.WebAuthnHandle(other.ID); bytes.Equal(h1, hb) {
		t.Fatal("handles collide")
	}
	if got, err := d.UserByWebAuthnHandle(h1); err != nil || got.ID != u.ID {
		t.Fatalf("by handle: %+v %v", got, err)
	}
	if _, err := d.UserByWebAuthnHandle(nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("empty handle: %v", err)
	}

	k1, err := d.AddWebAuthnKey(u.ID, "  YubiKey  ", testCred(1), "")
	if err != nil || k1.Name != "YubiKey" || k1.HasPRF {
		t.Fatalf("add: %+v %v", k1, err)
	}
	k2, err := d.AddWebAuthnKey(u.ID, "", testCred(2), "prf-bundle")
	if err != nil || k2.Name != "Passkey" || !k2.HasPRF {
		t.Fatalf("add with PRF: %+v %v", k2, err)
	}
	if _, err := d.AddWebAuthnKey(other.ID, "dup", testCred(1), ""); err == nil {
		t.Fatal("same credential registered twice")
	}
	if _, err := d.AddWebAuthnKey(u.ID, "big", testCred(3), strings.Repeat("x", 9000)); err == nil {
		t.Fatal("oversized PRF bundle accepted")
	}

	keys, _ := d.WebAuthnKeys(u.ID)
	if len(keys) != 2 || !bytes.Equal(keys[0].Credential.ID, testCred(1).ID) {
		t.Fatalf("keys %+v", keys)
	}

	// Usage returns the PRF bundle and records the time.
	c := testCred(2)
	c.Authenticator.SignCount = 7
	if b, err := d.WebAuthnKeyUsed(u.ID, c); err != nil || b != "prf-bundle" {
		t.Fatalf("used: %q %v", b, err)
	}
	if _, err := d.WebAuthnKeyUsed(other.ID, c); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other user's key: %v", err)
	}
	keys, _ = d.WebAuthnKeys(u.ID)
	if keys[1].LastUsedAt == 0 || keys[1].Credential.Authenticator.SignCount != 7 {
		t.Fatalf("usage not saved: %+v", keys[1])
	}

	// A PRF bundle can be added later, only to one's own key.
	if err := d.SetWebAuthnPRFBundle(other.ID, testCred(1).ID, "x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other user: %v", err)
	}
	if err := d.SetWebAuthnPRFBundle(u.ID, testCred(1).ID, ""); err == nil {
		t.Fatal("empty bundle accepted")
	}
	if err := d.SetWebAuthnPRFBundle(u.ID, testCred(1).ID, "late"); err != nil {
		t.Fatal(err)
	}

	d.NewMFARecoveryCodes(u.ID)
	if err := d.DeleteWebAuthnKey(other.ID, k1.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete other's key: %v", err)
	}
	if err := d.DeleteWebAuthnKey(u.ID, k1.ID); err != nil {
		t.Fatal(err)
	}
	if st, _ := d.MFA(u.ID); len(st.Keys) != 1 || st.RecoveryLeft != 10 {
		t.Fatalf("after one delete: %+v", st)
	}
	d.DeleteWebAuthnKey(u.ID, k2.ID)
	if st, _ := d.MFA(u.ID); st.Enabled() || st.RecoveryLeft != 0 {
		t.Fatalf("after last delete: %+v", st)
	}
}

func TestResetMFA(t *testing.T) {
	d := openTest(t)
	u := mkUser(t, d, "alice")
	d.SetTOTP(u.ID, rfcSecret, 0)
	d.AddWebAuthnKey(u.ID, "key", testCred(9), "")
	d.NewMFARecoveryCodes(u.ID)
	tok, _ := d.CreateSession(u.ID)
	if err := d.ResetMFA(u.ID); err != nil {
		t.Fatal(err)
	}
	st, _ := d.MFA(u.ID)
	if st.Enabled() || st.RecoveryLeft != 0 {
		t.Fatalf("after reset: %+v", st)
	}
	if _, err := d.ValidateSession(tok); err == nil {
		t.Fatal("sessions survived the reset")
	}
}
