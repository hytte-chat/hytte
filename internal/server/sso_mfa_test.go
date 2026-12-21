package server

import (
	"bytes"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"hyttechat.com/hytte/internal/db"
	"hyttechat.com/hytte/internal/oidc"
)

const ssoIssuer = "https://sso.example.com/realms/hytte"

// ssoEnv is an mfaEnv with a fake OIDC provider. Each SSO login signs an ID
// token for sub / claims.
type ssoEnv struct {
	*mfaEnv
	store  *oidcStore
	sub    string
	claims map[string]any
	nonce  string
	alerts []string
	roles  map[int64]bool
}

func newSSOEnv(t *testing.T, cfg oidc.Config) *ssoEnv {
	t.Helper()
	e := &ssoEnv{mfaEnv: newMFAEnv(t), sub: "alice-sub", roles: map[int64]bool{}}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Enabled, cfg.Issuer, cfg.ClientID = true, ssoIssuer, "hytte-client"
	e.store = newOIDCStore(e.db, cfg, true)
	b64 := base64.RawURLEncoding.EncodeToString
	sign := func() string {
		hdr, _ := json.Marshal(map[string]any{"alg": "RS256", "kid": "k1"})
		c := map[string]any{
			"iss": ssoIssuer, "sub": e.sub, "aud": "hytte-client", "nonce": e.nonce,
			"exp": time.Now().Add(10 * time.Minute).Unix(), "preferred_username": "sso_" + e.sub,
		}
		for k, v := range e.claims {
			c[k] = v
		}
		pay, _ := json.Marshal(c)
		in := b64(hdr) + "." + b64(pay)
		sum := sha256.Sum256([]byte(in))
		sig, _ := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
		return in + "." + b64(sig)
	}
	e.store.client.HTTP = &http.Client{Transport: testRT(func(r *http.Request) (*http.Response, error) {
		mk := func(v any) *http.Response {
			b, _ := json.Marshal(v)
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(bytes.NewReader(b))}
		}
		switch r.URL.String() {
		case ssoIssuer + "/.well-known/openid-configuration":
			return mk(oidc.Discovery{Issuer: ssoIssuer, AuthorizationEndpoint: ssoIssuer + "/auth", TokenEndpoint: ssoIssuer + "/token", JWKSURI: ssoIssuer + "/jwks"}), nil
		case ssoIssuer + "/jwks":
			return mk(map[string]any{"keys": []map[string]any{{
				"kty": "RSA", "use": "sig", "alg": "RS256", "kid": "k1",
				"n": b64(key.PublicKey.N.Bytes()), "e": b64(big.NewInt(int64(key.PublicKey.E)).Bytes()),
			}}}), nil
		case ssoIssuer + "/token":
			return mk(oidc.TokenResponse{IDToken: sign()}), nil
		}
		return &http.Response{StatusCode: 404, Body: io.NopCloser(strings.NewReader(""))}, nil
	})}
	secret, _ := e.db.Secret("oidc-state")
	a := e.auth
	a.oidc, a.oidcSecret = e.store, secret
	a.settings = &settingsStore{db: e.db}
	a.publicURL = func(_ *http.Request, tail string) string { return "http://localhost:8000" + tail }
	a.securityAlert = func(_ int64, text string) { e.alerts = append(e.alerts, text) }
	a.roleChanged = func(id int64, admin bool) { e.roles[id] = admin }
	e.mux.HandleFunc("GET /auth/oidc/login", a.oidcLogin)
	e.mux.HandleFunc("GET /auth/oidc/callback", a.oidcCallback)
	e.mux.HandleFunc("POST /auth/oidc/link", a.oidcLink)
	e.mux.HandleFunc("POST /auth/oidc/unlink", a.oidcUnlink)
	e.mux.HandleFunc("POST /auth/oidc/mfa", a.oidcMFA)
	e.mux.HandleFunc("POST /auth/passkey/begin", a.passkeyBegin)
	return e
}

// callback runs an IdP round trip: start (login, or the link redirect URL)
// then the callback, with session tok attached to the callback if set.
func (e *ssoEnv) callback(start *httptest.ResponseRecorder, tok string) *httptest.ResponseRecorder {
	e.t.Helper()
	var target string
	if loc := start.Header().Get("Location"); loc != "" {
		target = loc
	} else {
		var out map[string]string
		json.Unmarshal(start.Body.Bytes(), &out)
		target = out["redirectUrl"]
	}
	u, err := url.Parse(target)
	if err != nil || u.Query().Get("state") == "" {
		e.t.Fatalf("no IdP redirect: %d %s", start.Code, start.Body.String())
	}
	e.nonce = u.Query().Get("nonce")
	r := httptest.NewRequest("GET", "/auth/oidc/callback?code=abc&state="+url.QueryEscape(u.Query().Get("state")), nil)
	for _, c := range start.Result().Cookies() {
		if c.Name == oidcCookieName {
			r.AddCookie(c)
		}
	}
	if tok != "" {
		r.AddCookie(&http.Cookie{Name: sessionCookie, Value: tok})
	}
	w := httptest.NewRecorder()
	e.mux.ServeHTTP(w, r)
	return w
}

func (e *ssoEnv) ssoLogin() *httptest.ResponseRecorder {
	e.t.Helper()
	w := httptest.NewRecorder()
	e.mux.ServeHTTP(w, httptest.NewRequest("GET", "/auth/oidc/login", nil))
	return e.callback(w, "")
}

func cookieValue(w *httptest.ResponseRecorder, name string) string {
	for _, c := range w.Result().Cookies() {
		if c.Name == name && c.MaxAge >= 0 {
			return c.Value
		}
	}
	return ""
}

func (e *ssoEnv) enrolTOTP() string {
	e.t.Helper()
	secret := "JBSWY3DPEHPK3PXP"
	if err := e.db.SetTOTP(e.user.ID, secret, 0); err != nil {
		e.t.Fatal(err)
	}
	return secret
}

// M-1: an account with its own 2FA still needs it after SSO.
func TestSSOLoginRequiresLocalMFA(t *testing.T) {
	e := newSSOEnv(t, oidc.Config{})
	if err := e.db.LinkOIDC(ssoIssuer, e.sub, e.user.ID, ""); err != nil {
		t.Fatal(err)
	}
	secret := e.enrolTOTP()

	w := e.ssoLogin()
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/auth/login?sso_mfa=1" {
		t.Fatalf("callback = %d %q, want MFA step", w.Code, w.Header().Get("Location"))
	}
	if sessionSet(w) {
		t.Fatal("SSO callback issued a session before the second factor")
	}
	ticket := cookieValue(w, ssoMFACookie)
	if ticket == "" {
		t.Fatal("no MFA hand-off cookie")
	}

	// The login page picks up the challenge…
	r := httptest.NewRequest("POST", "/auth/oidc/mfa", strings.NewReader("{}"))
	r.Header.Set("Content-Type", "application/json")
	r.AddCookie(&http.Cookie{Name: ssoMFACookie, Value: ticket})
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, r)
	var ch map[string]any
	json.Unmarshal(rec.Body.Bytes(), &ch)
	if rec.Code != 200 || ch["mfaRequired"] != true || ch["totp"] != true || ch["mfaToken"] != ticket {
		t.Fatalf("oidc/mfa = %d %v", rec.Code, ch)
	}
	// …a wrong code gets nothing…
	if w, _ := e.do("POST", "/auth/login/totp", map[string]string{"mfaToken": ticket, "code": "000000"}, ""); w.Code != 401 || sessionSet(w) {
		t.Fatalf("wrong code = %d", w.Code)
	}
	// …the right one an SSO session.
	code, _ := db.TOTPCode(secret, time.Now())
	w2, _ := e.do("POST", "/auth/login/totp", map[string]string{"mfaToken": ticket, "code": code}, "")
	tok := cookieValue(w2, sessionCookie)
	if w2.Code != 200 || tok == "" {
		t.Fatalf("totp = %d %s", w2.Code, w2.Body.String())
	}
	if s, err := e.db.ValidateSession(tok); err != nil || s.AuthMethod != db.AuthOIDC {
		t.Fatalf("session = %+v %v, want auth method oidc", s, err)
	}
}

// Decision: with --oidc-trust-idp-mfa the IdP's MFA replaces local MFA.
func TestSSOLoginTrustIdPMFASkipsLocalMFA(t *testing.T) {
	e := newSSOEnv(t, oidc.Config{TrustIdPMFA: true})
	e.db.LinkOIDC(ssoIssuer, e.sub, e.user.ID, "")
	e.enrolTOTP()
	w := e.ssoLogin()
	tok := cookieValue(w, sessionCookie)
	if w.Header().Get("Location") != "/" || tok == "" {
		t.Fatalf("callback = %d %q", w.Code, w.Header().Get("Location"))
	}
	if s, _ := e.db.ValidateSession(tok); s.AuthMethod != db.AuthOIDC {
		t.Fatalf("auth method = %q", s.AuthMethod)
	}
}

// M-2 (poc_trust.py): the trust-IdP exemption covers SSO sessions only, not a
// password login of an SSO-linked account.
func TestTrustIdPMFAOnlyExemptsSSOSessions(t *testing.T) {
	e := newSSOEnv(t, oidc.Config{TrustIdPMFA: true})
	e.db.SetSetting(db.SettingRequireMFA, "on")
	e.db.LinkOIDC(ssoIssuer, e.sub, e.user.ID, "")

	pw, _ := e.db.CreateSession(e.user.ID)
	ps, _ := e.db.ValidateSession(pw)
	if !e.auth.mfaMissing(ps) {
		t.Fatal("password session of an SSO-linked account bypassed required MFA")
	}
	w := e.ssoLogin()
	ss, err := e.db.ValidateSession(cookieValue(w, sessionCookie))
	if err != nil {
		t.Fatalf("SSO login: %d %v", w.Code, err)
	}
	if e.auth.mfaMissing(ss) {
		t.Fatal("SSO session should be exempt with --oidc-trust-idp-mfa")
	}
	// /auth/oidc/link is not reachable from inside the MFA gate.
	if w, _ := e.do("POST", "/auth/oidc/link", map[string]string{"auth": e.acc.Auth}, pw); w.Code != http.StatusForbidden {
		t.Fatalf("link from MFA-gated session = %d, want 403", w.Code)
	}
}

// L-1: linking needs the password, is bound to the session that started
// it, and signs out other devices with an alert.
func TestOIDCLinkHardening(t *testing.T) {
	e := newSSOEnv(t, oidc.Config{})
	tok, _ := e.db.CreateSession(e.user.ID)
	other, _ := e.db.CreateSession(e.user.ID)

	if w, _ := e.do("POST", "/auth/oidc/link", map[string]string{}, tok); w.Code != http.StatusBadRequest {
		t.Fatalf("link without password = %d", w.Code)
	}
	if w, _ := e.do("POST", "/auth/oidc/link", map[string]string{"auth": "wrong"}, tok); w.Code != http.StatusBadRequest {
		t.Fatalf("link with wrong password = %d", w.Code)
	}
	// Plain GET (a link or <img> planted by an attacker) no longer starts it.
	g := httptest.NewRecorder()
	e.mux.ServeHTTP(g, httptest.NewRequest("GET", "/auth/oidc/link", nil))
	if g.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET link = %d", g.Code)
	}

	// Started on one session, finished on another: refused.
	start, _ := e.do("POST", "/auth/oidc/link", map[string]string{"auth": e.acc.Auth}, tok)
	if start.Code != 200 {
		t.Fatalf("link = %d %s", start.Code, start.Body.String())
	}
	if w := e.callback(start, other); !strings.HasPrefix(w.Header().Get("Location"), "/auth/login?oidc_error=") {
		t.Fatalf("cross-session callback = %q", w.Header().Get("Location"))
	}
	if has, _ := e.db.UserHasOIDC(e.user.ID); has {
		t.Fatal("identity linked from the wrong session")
	}

	start, _ = e.do("POST", "/auth/oidc/link", map[string]string{"auth": e.acc.Auth}, tok)
	if w := e.callback(start, tok); w.Header().Get("Location") != "/?oidc=linked" {
		t.Fatalf("link callback = %q", w.Header().Get("Location"))
	}
	if has, _ := e.db.UserHasOIDC(e.user.ID); !has {
		t.Fatal("identity not linked")
	}
	if _, err := e.db.ValidateSession(other); err == nil {
		t.Fatal("other sessions survived an SSO link")
	}
	if _, err := e.db.ValidateSession(tok); err != nil {
		t.Fatal("linking session was revoked")
	}
	if len(e.alerts) != 1 {
		t.Fatalf("alerts = %v", e.alerts)
	}

	// Unlinking needs the password too.
	in := map[string]string{"issuer": ssoIssuer, "subject": e.sub}
	if w, _ := e.do("POST", "/auth/oidc/unlink", in, tok); w.Code != http.StatusBadRequest {
		t.Fatalf("unlink without password = %d", w.Code)
	}
	in["auth"] = e.acc.Auth
	if w, _ := e.do("POST", "/auth/oidc/unlink", in, tok); w.Code != http.StatusNoContent {
		t.Fatalf("unlink = %d %s", w.Code, w.Body.String())
	}
}

// Passkey sign-in is local login too: off when SSO-only.
func TestPasskeyLoginRespectsDisableLocalLogin(t *testing.T) {
	e := newSSOEnv(t, oidc.Config{DisableLocalLogin: true})
	e.store.allowLocalForce = false
	if w, _ := e.do("POST", "/auth/passkey/begin", map[string]string{}, ""); w.Code != http.StatusForbidden {
		t.Fatalf("passkey begin = %d, want 403", w.Code)
	}
}

// The IdP's admin claim is authoritative both ways (except for the owner).
func TestSSOAdminClaimRevokes(t *testing.T) {
	e := newSSOEnv(t, oidc.Config{TrustIdPMFA: true, AdminClaim: "groups", AdminValue: "hytte-admin"})
	bob, err := e.db.CreateUser("bob", testAccount())
	if err != nil {
		t.Fatal(err)
	}
	e.db.SetAdmin(bob.ID, true)
	e.sub = "bob-sub"
	e.db.LinkOIDC(ssoIssuer, e.sub, bob.ID, "")

	e.claims = map[string]any{"groups": []string{"staff"}}
	e.ssoLogin()
	if admin, _ := e.db.IsAdmin(bob.ID); admin {
		t.Fatal("admin role kept after the IdP claim was removed")
	}
	if v, ok := e.roles[bob.ID]; !ok || v {
		t.Fatalf("role event = %v %v", v, ok)
	}
	e.claims = map[string]any{"groups": []string{"hytte-admin"}}
	e.ssoLogin()
	if admin, _ := e.db.IsAdmin(bob.ID); !admin || !e.roles[bob.ID] {
		t.Fatal("admin claim did not promote")
	}
}
