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
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hyttechat.com/hytte/internal/chat"
	"hyttechat.com/hytte/internal/db"
	"hyttechat.com/hytte/internal/oidc"
	"hyttechat.com/hytte/internal/ws"
)

type testRT func(*http.Request) (*http.Response, error)

func (f testRT) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestPhase3SessionsRoutes(t *testing.T) {
	database, err := db.Open(filepath.Join(t.TempDir(), "sess.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	alice, err := database.CreateUser("alice", testAccount())
	if err != nil {
		t.Fatal(err)
	}
	tok1, _ := database.CreateSessionWithMeta(alice.ID, "Mozilla/5.0 (Macintosh) Chrome/125.0")
	tok2, _ := database.CreateSessionWithMeta(alice.ID, "Mozilla/5.0 (iPhone) Safari/605.1")
	s1, _ := database.ValidateSession(tok1)

	var disconnected []string
	auth := &authHandlers{
		db:                database,
		disconnectSession: func(h string) { disconnected = append(disconnected, h) },
		disconnectUser:    func(int64) {},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /auth/sessions", auth.requireAuth(auth.listSessions, false))
	mux.HandleFunc("POST /auth/sessions/revoke", auth.revokeSession)
	mux.HandleFunc("POST /auth/sessions/revoke-others", auth.revokeOtherSessions)

	// List sessions.
	req := httptest.NewRequest("GET", "/auth/sessions", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: tok1})
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /auth/sessions = %d: %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Sessions []db.SessionInfo `json:"sessions"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || len(resp.Sessions) != 2 {
		t.Fatalf("sessions = %+v err=%v", resp, err)
	}
	var otherID string
	for _, s := range resp.Sessions {
		if !s.Current {
			otherID = s.ID
		}
	}

	// Revoke other device -> closes only its WS hash.
	body, _ := json.Marshal(map[string]string{"id": otherID})
	req = httptest.NewRequest("POST", "/auth/sessions/revoke", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-CSRF-Token", s1.CSRFToken)
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: tok1})
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("POST /auth/sessions/revoke = %d: %s", rec.Code, rec.Body.String())
	}
	if len(disconnected) != 1 || disconnected[0] != db.TokenHash(tok2) {
		t.Fatalf("disconnected = %v, want [%s]", disconnected, db.TokenHash(tok2))
	}
}

func TestPhase3OIDCEndToEnd(t *testing.T) {
	database, err := db.Open(filepath.Join(t.TempDir(), "oidc.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	// Pre-create owner so OIDC user is the second account and admin-claim mapping is exercised.
	if _, err := database.CreateUser("owner", testAccount()); err != nil {
		t.Fatal(err)
	}

	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	const issuer = "https://sso.example.com/realms/hytte"
	var capturedNonce string

	store := newOIDCStore(database, oidc.Config{
		Enabled:      true,
		Issuer:       issuer,
		ClientID:     "hytte-client",
		AutoRegister: true,
		AdminClaim:   "realm_access.roles",
		AdminValue:   "hytte-admin",
	}, true)

	b64 := base64.RawURLEncoding.EncodeToString
	signID := func(nonce string) string {
		hdr, _ := json.Marshal(map[string]any{"alg": "RS256", "kid": "k1"})
		pay, _ := json.Marshal(map[string]any{
			"iss":                issuer,
			"sub":                "kc-user-42",
			"aud":                "hytte-client",
			"nonce":              nonce,
			"exp":                time.Now().Add(10 * time.Minute).Unix(),
			"preferred_username": "sso_alice",
			"email":              "alice@example.com",
			"email_verified":     true,
			"name":               "SSO Alice",
			"realm_access":       map[string]any{"roles": []string{"hytte-admin"}},
		})
		in := b64(hdr) + "." + b64(pay)
		sum := sha256.Sum256([]byte(in))
		sig, _ := rsa.SignPKCS1v15(rand.Reader, rsaKey, crypto.SHA256, sum[:])
		return in + "." + b64(sig)
	}

	store.client.HTTP = &http.Client{
		Transport: testRT(func(r *http.Request) (*http.Response, error) {
			mk := func(v any) *http.Response {
				b, _ := json.Marshal(v)
				return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(bytes.NewReader(b))}
			}
			switch r.URL.String() {
			case issuer + "/.well-known/openid-configuration":
				return mk(oidc.Discovery{
					Issuer:                issuer,
					AuthorizationEndpoint: issuer + "/auth",
					TokenEndpoint:         issuer + "/token",
					JWKSURI:               issuer + "/jwks",
				}), nil
			case issuer + "/jwks":
				return mk(map[string]any{
					"keys": []map[string]any{{
						"kty": "RSA", "use": "sig", "alg": "RS256", "kid": "k1",
						"n": b64(rsaKey.PublicKey.N.Bytes()),
						"e": b64(big.NewInt(int64(rsaKey.PublicKey.E)).Bytes()),
					}},
				}), nil
			case issuer + "/token":
				return mk(oidc.TokenResponse{IDToken: signID(capturedNonce)}), nil
			default:
				return &http.Response{StatusCode: 404, Body: io.NopCloser(strings.NewReader(""))}, nil
			}
		}),
	}

	secret, _ := database.Secret("oidc-state")
	auth := &authHandlers{
		db:          database,
		oidc:        store,
		oidcSecret:  secret,
		publicURL:   func(_ *http.Request, tail string) string { return "http://localhost:8000" + tail },
		userChanged: func(int64) {},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /auth/oidc/login", auth.oidcLogin)
	mux.HandleFunc("GET /auth/oidc/callback", auth.oidcCallback)
	mux.HandleFunc("GET /auth/oidc/status", auth.requireAuth(auth.oidcStatus, false))
	mux.HandleFunc("POST /auth/oidc/setup-keys", auth.oidcSetupKeys)

	// Step 1: start login -> redirects to IdP with state, nonce, PKCE, and sets state cookie.
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/auth/oidc/login", nil))
	if rec.Code != http.StatusFound {
		t.Fatalf("GET /auth/oidc/login = %d", rec.Code)
	}
	loc, _ := url.Parse(rec.Header().Get("Location"))
	state := loc.Query().Get("state")
	capturedNonce = loc.Query().Get("nonce")
	if state == "" || capturedNonce == "" || loc.Query().Get("code_challenge_method") != "S256" {
		t.Fatalf("bad IdP redirect: %s", loc)
	}
	var stateCookie *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == oidcCookieName {
			stateCookie = c
		}
	}
	if stateCookie == nil {
		t.Fatal("missing OIDC state cookie")
	}

	// Step 2: callback exchanges code, verifies RS256 ID token, provisions admin user, sets session cookie.
	cbReq := httptest.NewRequest("GET", "/auth/oidc/callback?code=abc&state="+url.QueryEscape(state), nil)
	cbReq.AddCookie(stateCookie)
	cbRec := httptest.NewRecorder()
	mux.ServeHTTP(cbRec, cbReq)
	if cbRec.Code != http.StatusSeeOther || cbRec.Header().Get("Location") != "/" {
		t.Fatalf("callback = %d loc=%q", cbRec.Code, cbRec.Header().Get("Location"))
	}
	var sessTok string
	for _, c := range cbRec.Result().Cookies() {
		if c.Name == sessionCookie {
			sessTok = c.Value
		}
	}
	if sessTok == "" {
		t.Fatal("missing session cookie after OIDC callback")
	}
	sess, err := database.ValidateSession(sessTok)
	if err != nil || sess.Username != "sso_alice" {
		t.Fatalf("session = (%+v, %v)", sess, err)
	}
	if ok, _ := database.IsAdmin(sess.ID); !ok {
		t.Fatal("expected OIDC admin claim mapping to grant admin")
	}

	// Step 3: status shows configured=true and 1 linked identity; needsKeys=true until setup-keys completes.
	if needs, _ := database.UserNeedsKeys(sess.ID); !needs {
		t.Fatal("expected needsKeys=true before setup-keys")
	}
	stReq := httptest.NewRequest("GET", "/auth/oidc/status", nil)
	stReq.AddCookie(&http.Cookie{Name: sessionCookie, Value: sessTok})
	stRec := httptest.NewRecorder()
	mux.ServeHTTP(stRec, stReq)
	var stBody struct {
		Configured bool              `json:"configured"`
		Identities []db.OIDCIdentity `json:"identities"`
	}
	if err := json.Unmarshal(stRec.Body.Bytes(), &stBody); err != nil || !stBody.Configured || len(stBody.Identities) != 1 {
		t.Fatalf("oidc status = %+v (code %d) err=%v", stBody, stRec.Code, err)
	}

	acc := testAccount()
	keyPayload, _ := json.Marshal(acc)
	skReq := httptest.NewRequest("POST", "/auth/oidc/setup-keys", bytes.NewReader(keyPayload))
	skReq.Header.Set("Content-Type", "application/json")
	skReq.Header.Set("X-CSRF-Token", sess.CSRFToken)
	skReq.AddCookie(&http.Cookie{Name: sessionCookie, Value: sessTok})
	skRec := httptest.NewRecorder()
	mux.ServeHTTP(skRec, skReq)
	if skRec.Code != http.StatusOK {
		t.Fatalf("setup-keys = %d: %s", skRec.Code, skRec.Body.String())
	}
	if needs, _ := database.UserNeedsKeys(sess.ID); needs {
		t.Fatal("expected needsKeys=false after setup-keys")
	}
}

func TestPhase3BrandingInvitesAndStorage(t *testing.T) {
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "admin.db")
	uploadDir := filepath.Join(tmp, "uploads")
	brandDir := filepath.Join(tmp, "brand")
	_ = os.MkdirAll(uploadDir, 0o700)
	_ = os.MkdirAll(brandDir, 0o700)

	database, err := db.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	ownerAcc := testAccount()
	owner, err := database.CreateUser("owner", ownerAcc)
	if err != nil {
		t.Fatal(err)
	}
	tok, _ := database.CreateSession(owner.ID)
	sess, _ := database.ValidateSession(tok)

	brand := newBrandStore(database, brandDir)
	settings, err := newSettingsStore(database, nil)
	if err != nil {
		t.Fatal(err)
	}
	ch := chat.New(database)
	hub := ws.NewHub(ch, "")
	auth := &authHandlers{
		db:             database,
		settings:       settings,
		brand:          brand,
		limiter:        newAuthLimiter(false),
		disconnectUser: func(int64) {},
		userChanged:    func(int64) {},
	}
	ah := &adminHandlers{
		auth: auth, db: database, chat: ch, hub: hub, settings: settings,
		brand: brand, uploadDir: uploadDir, dbPath: dbPath,
		inviteURL: func(_ *http.Request, t string) string { return "http://localhost:8000/auth/invite#" + t },
	}

	mux := http.NewServeMux()
	adminRoutes(mux, ah)
	mux.HandleFunc("GET /brand/logo", brand.serveLogo)
	mux.HandleFunc("POST /auth/invite/info", auth.inviteInfo)
	mux.HandleFunc("POST /auth/invite/register", auth.inviteRegister)
	if err := pwaRoutes(mux, "v1test", brand); err != nil {
		t.Fatal(err)
	}

	doJSON := func(method, path string, payload any, withAuth bool) *httptest.ResponseRecorder {
		var r io.Reader
		if payload != nil {
			b, _ := json.Marshal(payload)
			r = bytes.NewReader(b)
		}
		req := httptest.NewRequest(method, path, r)
		if payload != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if withAuth {
			req.AddCookie(&http.Cookie{Name: sessionCookie, Value: tok})
			req.Header.Set("X-CSRF-Token", sess.CSRFToken)
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}

	// 1. Branding text + logo + dynamic PWA manifest.
	rec := doJSON("POST", "/admin/branding", map[string]string{
		"name": "Nord Cabin", "welcome": "Encrypted fjord chat", "auth": ownerAcc.Auth,
	}, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /admin/branding = %d: %s", rec.Code, rec.Body.String())
	}
	mRec := doJSON("GET", "/manifest.webmanifest", nil, false)
	var manifest map[string]any
	_ = json.Unmarshal(mRec.Body.Bytes(), &manifest)
	if manifest["name"] != "Nord Cabin" || manifest["description"] != "Encrypted fjord chat" {
		t.Fatalf("manifest didn't reflect custom brand: %+v", manifest)
	}

	var mp bytes.Buffer
	mw := multipart.NewWriter(&mp)
	fw, _ := mw.CreateFormFile("file", "logo.png")
	_, _ = fw.Write(makeTestPNG(t, 200, 200))
	mw.Close()
	lReq := httptest.NewRequest("POST", "/admin/branding/logo", &mp)
	lReq.Header.Set("Content-Type", mw.FormDataContentType())
	lReq.Header.Set("X-CSRF-Token", sess.CSRFToken)
	lReq.AddCookie(&http.Cookie{Name: sessionCookie, Value: tok})
	lRec := httptest.NewRecorder()
	mux.ServeHTTP(lRec, lReq)
	if lRec.Code != http.StatusOK {
		t.Fatalf("logo upload = %d: %s", lRec.Code, lRec.Body.String())
	}
	getLogo := doJSON("GET", "/brand/logo", nil, false)
	if getLogo.Code != http.StatusOK || getLogo.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("GET /brand/logo = %d ctype=%q", getLogo.Code, getLogo.Header().Get("Content-Type"))
	}

	// Invite links expire after 7 days unless "never" is asked for explicitly.
	for _, tc := range []struct {
		body  map[string]any
		never bool
	}{{map[string]any{"label": "default"}, false}, {map[string]any{"label": "forever", "neverExpire": true}, true}} {
		rec := doJSON("POST", "/admin/invites", tc.body, true)
		var out struct {
			Invite db.InviteLink `json:"invite"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		week := time.Now().Add(7 * 24 * time.Hour).Unix()
		if rec.Code != http.StatusCreated || (tc.never != (out.Invite.ExpiresAt == 0)) ||
			(!tc.never && (out.Invite.ExpiresAt < week-60 || out.Invite.ExpiresAt > week+60)) {
			t.Fatalf("invite %v = %d expires %d", tc.body, rec.Code, out.Invite.ExpiresAt)
		}
	}

	// 2. Reusable invite link flow.
	invRec := doJSON("POST", "/admin/invites", map[string]any{"label": "Engineers", "maxUses": 2, "ttlHours": 24}, true)
	if invRec.Code != http.StatusCreated {
		t.Fatalf("POST /admin/invites = %d: %s", invRec.Code, invRec.Body.String())
	}
	var invOut struct {
		Invite db.InviteLink `json:"invite"`
		Link   string        `json:"link"`
	}
	_ = json.Unmarshal(invRec.Body.Bytes(), &invOut)
	_, inviteTok, _ := strings.Cut(invOut.Link, "#")
	if inviteTok == "" {
		t.Fatalf("empty invite token in link %q", invOut.Link)
	}
	infoRec := doJSON("POST", "/auth/invite/info", map[string]string{"token": inviteTok}, false)
	if infoRec.Code != http.StatusOK {
		t.Fatalf("invite info = %d: %s", infoRec.Code, infoRec.Body.String())
	}
	regAcc := testAccount()
	regRec := doJSON("POST", "/auth/invite/register", map[string]any{
		"token": inviteTok, "username": "newmember",
		"auth": regAcc.Auth, "salt": regAcc.Salt, "kdf": regAcc.KDF,
		"bundle": regAcc.Bundle, "pubDH": regAcc.PubDH, "pubSign": regAcc.PubSign,
	}, false)
	if regRec.Code != http.StatusOK {
		t.Fatalf("invite register = %d: %s", regRec.Code, regRec.Body.String())
	}

	// 3. Storage dashboard + orphan cleanup.
	trackedName := "11111111111111111111111111111111"
	orphanName := "22222222222222222222222222222222"
	_ = os.WriteFile(filepath.Join(uploadDir, trackedName), []byte("tracked-payload"), 0o600)
	_ = os.WriteFile(filepath.Join(uploadDir, orphanName), []byte("orphan-payload-12345"), 0o600)
	_ = database.RecordUpload(trackedName, owner.ID, 0, 15)

	stRec := doJSON("GET", "/admin/storage", nil, true)
	if stRec.Code != http.StatusOK {
		t.Fatalf("GET /admin/storage = %d: %s", stRec.Code, stRec.Body.String())
	}
	var stOut struct {
		OrphanCount int   `json:"orphanCount"`
		OrphanBytes int64 `json:"orphanBytes"`
		DBBytes     int64 `json:"dbBytes"`
	}
	_ = json.Unmarshal(stRec.Body.Bytes(), &stOut)
	if stOut.OrphanCount != 1 || stOut.OrphanBytes != 20 || stOut.DBBytes <= 0 {
		t.Fatalf("unexpected storage stats: %+v", stOut)
	}

	cleanRec := doJSON("POST", "/admin/storage/cleanup", map[string]any{
		"orphans": true, "auth": ownerAcc.Auth,
	}, true)
	if cleanRec.Code != http.StatusOK {
		t.Fatalf("cleanup = %d: %s", cleanRec.Code, cleanRec.Body.String())
	}
	if _, err := os.Stat(filepath.Join(uploadDir, orphanName)); !os.IsNotExist(err) {
		t.Fatal("orphan file was not removed")
	}
	if _, err := os.Stat(filepath.Join(uploadDir, trackedName)); err != nil {
		t.Fatal("tracked file should not be removed")
	}
}
