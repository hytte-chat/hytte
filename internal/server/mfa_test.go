package server

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hyttechat.com/hytte/internal/db"
)

func testAccount() db.Account {
	fill := func(n int, b byte) string { return base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{b}, n)) }
	return db.Account{
		Salt: fill(16, 1), KDF: db.DefaultKDF, Auth: fill(32, 2), Bundle: "bundle",
		PubDH: fill(32, 3), PubSign: fill(32, 4),
	}
}

type mfaEnv struct {
	t    *testing.T
	db   *db.DB
	auth *authHandlers
	mux  *http.ServeMux
	user db.User
	acc  db.Account
}

func newMFAEnv(t *testing.T) *mfaEnv {
	t.Helper()
	database, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	acc := testAccount()
	u, err := database.CreateUser("alice", acc)
	if err != nil {
		t.Fatal(err)
	}
	a := &authHandlers{db: database, mfa: newMFAStore()}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /auth/login", a.login)
	mux.HandleFunc("POST /auth/setup", a.setup)
	mux.HandleFunc("POST /auth/dismiss-setup-notice", a.dismissSetupNotice)
	mux.HandleFunc("POST /auth/login/totp", a.loginTOTP)
	mux.HandleFunc("POST /auth/login/webauthn/begin", a.loginWebAuthnBegin)
	mux.HandleFunc("POST /auth/mfa/totp/begin", a.totpBegin)
	mux.HandleFunc("POST /auth/mfa/totp/finish", a.totpFinish)
	mux.HandleFunc("POST /auth/mfa/totp/delete", a.totpDelete)
	mux.HandleFunc("POST /auth/mfa/recovery", a.regenBackupCodes)
	mux.HandleFunc("POST /auth/mfa/webauthn/begin", a.webAuthnRegBegin)
	mux.HandleFunc("GET /auth/mfa", a.requireAuth(a.mfaStatus, false))
	return &mfaEnv{t: t, db: database, auth: a, mux: mux, user: u, acc: acc}
}

// do sends a JSON request, with a session if tok is set.
func (e *mfaEnv) do(method, path string, body any, tok string) (*httptest.ResponseRecorder, map[string]any) {
	e.t.Helper()
	var buf bytes.Buffer
	if body != nil {
		json.NewEncoder(&buf).Encode(body)
	}
	r := httptest.NewRequest(method, path, &buf)
	r.Header.Set("Content-Type", "application/json")
	if tok != "" {
		s, err := e.db.ValidateSession(tok)
		if err != nil {
			e.t.Fatal(err)
		}
		r.AddCookie(&http.Cookie{Name: sessionCookie, Value: tok})
		r.Header.Set("X-CSRF-Token", s.CSRFToken)
	}
	w := httptest.NewRecorder()
	e.mux.ServeHTTP(w, r)
	var out map[string]any
	json.Unmarshal(w.Body.Bytes(), &out)
	return w, out
}

func sessionSet(w *httptest.ResponseRecorder) bool {
	for _, c := range w.Result().Cookies() {
		if c.Name == sessionCookie && c.Value != "" {
			return true
		}
	}
	return false
}

func TestLoginWithoutMFA(t *testing.T) {
	e := newMFAEnv(t)
	w, out := e.do("POST", "/auth/login", map[string]string{"username": "alice", "auth": e.acc.Auth}, "")
	if w.Code != 200 || out["bundle"] != "bundle" || out["mfaRequired"] != nil || !sessionSet(w) {
		t.Fatalf("login = %d %v", w.Code, out)
	}
}

func TestTOTPEnrollAndLogin(t *testing.T) {
	e := newMFAEnv(t)
	tok, _ := e.db.CreateSession(e.user.ID)

	// Setup needs the password.
	if w, _ := e.do("POST", "/auth/mfa/totp/begin", map[string]string{"auth": "wrong"}, tok); w.Code != 400 {
		t.Fatalf("begin with wrong password = %d", w.Code)
	}
	w, out := e.do("POST", "/auth/mfa/totp/begin", map[string]string{"auth": e.acc.Auth}, tok)
	if w.Code != 200 || !strings.HasPrefix(out["qr"].(string), "<svg") || !strings.HasPrefix(out["uri"].(string), "otpauth://totp/") {
		t.Fatalf("begin = %d %v", w.Code, out)
	}
	secret := out["secret"].(string)

	if w, _ := e.do("POST", "/auth/mfa/totp/finish", map[string]string{"code": "000000"}, tok); w.Code != 400 {
		t.Fatalf("finish with wrong code = %d", w.Code)
	}
	code, _ := db.TOTPCode(secret, time.Now())
	w, out = e.do("POST", "/auth/mfa/totp/finish", map[string]string{"code": code}, tok)
	codes, _ := out["recoveryCodes"].([]any)
	if w.Code != 200 || len(codes) != 10 {
		t.Fatalf("finish = %d %v", w.Code, out)
	}

	// The password alone no longer starts a session or releases the keys.
	w, out = e.do("POST", "/auth/login", map[string]string{"username": "alice", "auth": e.acc.Auth}, "")
	if w.Code != 200 || out["mfaRequired"] != true || out["totp"] != true || out["bundle"] != nil || sessionSet(w) {
		t.Fatalf("login = %d %v", w.Code, out)
	}
	ticket := out["mfaToken"].(string)

	// The enrollment code can't be replayed.
	if w, _ := e.do("POST", "/auth/login/totp", map[string]string{"mfaToken": ticket, "code": code}, ""); w.Code != 401 {
		t.Fatalf("replayed code = %d", w.Code)
	}
	// A backup code works, once.
	w, out = e.do("POST", "/auth/login/totp", map[string]string{"mfaToken": ticket, "code": codes[0].(string)}, "")
	if w.Code != 200 || out["bundle"] != "bundle" || !sessionSet(w) {
		t.Fatalf("backup code = %d %v", w.Code, out)
	}
	// The ticket is single-use.
	if w, _ := e.do("POST", "/auth/login/totp", map[string]string{"mfaToken": ticket, "code": codes[1].(string)}, ""); w.Code != 401 {
		t.Fatalf("reused ticket = %d", w.Code)
	}
	_, out = e.do("POST", "/auth/login", map[string]string{"username": "alice", "auth": e.acc.Auth}, "")
	if w, _ := e.do("POST", "/auth/login/totp", map[string]string{"mfaToken": out["mfaToken"].(string), "code": codes[0].(string)}, ""); w.Code != 401 {
		t.Fatalf("used backup code = %d", w.Code)
	}

	// Status.
	w, out = e.do("GET", "/auth/mfa", nil, tok)
	if w.Code != 200 || out["totp"] != true || out["recoveryLeft"].(float64) != 9 || out["passkeysAvailable"] != false {
		t.Fatalf("status = %d %v", w.Code, out)
	}

	// New backup codes, then removing the app turns MFA off again.
	w, out = e.do("POST", "/auth/mfa/recovery", map[string]string{"auth": e.acc.Auth}, tok)
	if fresh, _ := out["recoveryCodes"].([]any); w.Code != 200 || len(fresh) != 10 {
		t.Fatalf("regen = %d %v", w.Code, out)
	}
	if w, _ := e.do("POST", "/auth/mfa/totp/delete", map[string]string{"auth": e.acc.Auth}, tok); w.Code != 204 {
		t.Fatalf("delete = %d", w.Code)
	}
	w, out = e.do("POST", "/auth/login", map[string]string{"username": "alice", "auth": e.acc.Auth}, "")
	if out["mfaRequired"] != nil || !sessionSet(w) {
		t.Fatalf("login after delete = %v", out)
	}
	if w, _ := e.do("POST", "/auth/mfa/recovery", map[string]string{"auth": e.acc.Auth}, tok); w.Code != 400 {
		t.Fatalf("backup codes without a factor = %d", w.Code)
	}
}

func TestMFATicketAttempts(t *testing.T) {
	e := newMFAEnv(t)
	secret, _ := db.NewTOTPSecret()
	e.db.SetTOTP(e.user.ID, secret, 0)
	_, out := e.do("POST", "/auth/login", map[string]string{"username": "alice", "auth": e.acc.Auth}, "")
	ticket := out["mfaToken"].(string)
	for i := 0; i < maxMFAAttempts-1; i++ {
		if w, _ := e.do("POST", "/auth/login/totp", map[string]string{"mfaToken": ticket, "code": "000000"}, ""); w.Code != 401 {
			t.Fatalf("attempt %d = %d", i, w.Code)
		}
	}
	// 5th failure triggers persistent per-user MFA lockout (HYT-04).
	if w, _ := e.do("POST", "/auth/login/totp", map[string]string{"mfaToken": ticket, "code": "000000"}, ""); w.Code != http.StatusTooManyRequests {
		t.Fatalf("5th failure = %d, want 429", w.Code)
	}
	code, _ := db.TOTPCode(secret, time.Now())
	w, out := e.do("POST", "/auth/login/totp", map[string]string{"mfaToken": ticket, "code": code}, "")
	if w.Code != 401 || !strings.Contains(out["error"].(string), "expired") {
		t.Fatalf("after too many attempts = %d %v", w.Code, out)
	}
	// Minting a fresh ticket via /auth/login still hits persistent MFA lockout (HYT-04).
	_, out2 := e.do("POST", "/auth/login", map[string]string{"username": "alice", "auth": e.acc.Auth}, "")
	if w, _ := e.do("POST", "/auth/login/totp", map[string]string{"mfaToken": out2["mfaToken"].(string), "code": code}, ""); w.Code != http.StatusTooManyRequests {
		t.Fatalf("fresh ticket while locked out = %d, want 429", w.Code)
	}
	if w, _ := e.do("POST", "/auth/login/totp", map[string]string{"mfaToken": "bogus", "code": code}, ""); w.Code != 401 {
		t.Fatalf("bogus ticket = %d", w.Code)
	}
}

func TestPasskeysOnlyOnStableOrigins(t *testing.T) {
	e := newMFAEnv(t)
	tok, _ := e.db.CreateSession(e.user.ID)
	// httptest requests go to example.com: not localhost, no --domain.
	w, out := e.do("POST", "/auth/mfa/webauthn/begin", map[string]string{"auth": e.acc.Auth, "name": "k"}, tok)
	if w.Code != 400 || !strings.Contains(out["error"].(string), "stable domain") {
		t.Fatalf("passkey on unstable origin = %d %v", w.Code, out)
	}

	req := func(host string) *http.Request {
		r := httptest.NewRequest("GET", "/", nil)
		r.Host = host
		return r
	}
	a := &authHandlers{}
	if !a.passkeysAvailable(req("localhost:8000")) || a.passkeysAvailable(req("abc.trycloudflare.com")) {
		t.Error("without --domain only localhost has passkeys")
	}
	if a.cookieDomain(req("localhost:8000")) != "" {
		t.Error("no cookie domain without --domain")
	}
	a.domain = "chat.example.com"
	if !a.passkeysAvailable(req("Chat.Example.com:443")) || a.passkeysAvailable(req("localhost:8000")) || a.passkeysAvailable(req("evil.example.com")) {
		t.Error("with --domain only that host has passkeys")
	}
	if a.cookieDomain(req("chat.example.com")) != "" || a.cookieDomain(req("10.0.0.5:8000")) != "" {
		t.Error("session cookies must be host-only (no Domain attribute, HYT-18)")
	}
	wa, err := a.webAuthnFor(req("chat.example.com"))
	if err != nil || wa.Config.RPID != "chat.example.com" {
		t.Fatalf("webauthn config: %v", err)
	}
}

func TestQRSVG(t *testing.T) {
	svg, err := qrSVG("otpauth://totp/hytte:alice?secret=" + strings.Repeat("A", 32))
	if err != nil || !strings.HasPrefix(svg, "<svg") || !strings.HasSuffix(svg, "</svg>") || strings.Contains(svg, "<script") {
		t.Fatalf("qrSVG = %.80s %v", svg, err)
	}
}

// HYT-01a: Completing a setup link for an MFA-enrolled user must not bypass MFA.
func TestSetupLinkRequiresMFA(t *testing.T) {
	e := newMFAEnv(t)
	tok, _ := e.db.CreateSession(e.user.ID)
	w, out := e.do("POST", "/auth/mfa/totp/begin", map[string]string{"auth": e.acc.Auth}, tok)
	if w.Code != 200 {
		t.Fatalf("totp begin = %d %v", w.Code, out)
	}
	secret := out["secret"].(string)
	code, _ := db.TOTPCode(secret, time.Now())
	w, out = e.do("POST", "/auth/mfa/totp/finish", map[string]string{"code": code}, tok)
	if w.Code != 200 {
		t.Fatalf("totp finish = %d %v", w.Code, out)
	}
	codes := out["recoveryCodes"].([]any)

	setupTok, err := e.db.NewSetupToken(e.user.ID)
	if err != nil {
		t.Fatal(err)
	}
	acc := testAccount()
	acc.PubDH = base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{9}, 32))
	acc.PubSign = base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{8}, 32))

	w, out = e.do("POST", "/auth/setup", map[string]any{
		"token": setupTok, "salt": acc.Salt, "kdf": acc.KDF, "auth": acc.Auth,
		"bundle": acc.Bundle, "pubDH": acc.PubDH, "pubSign": acc.PubSign,
	}, "")
	if w.Code != 200 || out["mfaRequired"] != true {
		t.Fatalf("setup with MFA enrolled = %d %v, want 200 mfaRequired=true", w.Code, out)
	}
	if sessionSet(w) {
		t.Fatal("setup with MFA enrolled must not issue a session cookie before MFA")
	}
	ticket, _ := out["mfaToken"].(string)
	if ticket == "" {
		t.Fatal("missing mfaToken in setup response")
	}
	w, out = e.do("POST", "/auth/login/totp", map[string]string{"mfaToken": ticket, "code": codes[0].(string)}, "")
	if w.Code != 200 || !sessionSet(w) {
		t.Fatalf("completing MFA after setup = %d %v (session=%v)", w.Code, out, sessionSet(w))
	}
}

// HYT-01c: Setup notice is persisted and can be dismissed via POST /auth/dismiss-setup-notice.
func TestSetupNoticeLifecycle(t *testing.T) {
	e := newMFAEnv(t)
	ts, err := e.db.RecordSetupNotice(e.user.ID, "boss")
	if err != nil || ts == 0 {
		t.Fatalf("RecordSetupNotice: ts=%d err=%v", ts, err)
	}
	gotTS, gotActor, err := e.db.SetupNotice(e.user.ID)
	if err != nil || gotTS != ts || gotActor != "boss" {
		t.Fatalf("SetupNotice = (%d, %q, %v), want (%d, \"boss\", nil)", gotTS, gotActor, err, ts)
	}
	tok, err := e.db.CreateSession(e.user.ID)
	if err != nil {
		t.Fatal(err)
	}
	w, _ := e.do("POST", "/auth/dismiss-setup-notice", map[string]any{}, tok)
	if w.Code != http.StatusNoContent {
		t.Fatalf("dismiss-setup-notice = %d, want 204", w.Code)
	}
	gotTS, gotActor, err = e.db.SetupNotice(e.user.ID)
	if err != nil || gotTS != 0 || gotActor != "" {
		t.Fatalf("after dismiss SetupNotice = (%d, %q, %v), want (0, \"\", nil)", gotTS, gotActor, err)
	}
}
