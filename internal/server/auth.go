package server

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"html/template"
	"log"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"hyttechat.com/hytte/internal/db"
)

const (
	sessionCookie     = "hytte-session"
	hostSessionCookie = "__Host-hytte-session"
)

// maxAuthBody caps the JSON bodies of the auth endpoints.
const maxAuthBody = 64 << 10

type ctxKey struct{}

// sessionFrom returns the authenticated session stored by requireAuth.
func sessionFrom(r *http.Request) (db.Session, bool) {
	s, ok := r.Context().Value(ctxKey{}).(db.Session)
	return s, ok
}

// authHandlers implement login, registration, account setup and password
// changes. The browser derives everything from the password itself (see
// static/js/e2e.js): the server receives an auth key to check and the
// user's private keys wrapped by a key it never learns.
type authHandlers struct {
	db            *db.DB
	tmpl          *template.Template
	settings      *settingsStore
	secureCookies bool
	domain        string
	quickTunnel   bool
	mfa           *mfaStore
	limiter       *authLimiter
	// httpsHost, when set, reports whether a Host is reached over HTTPS via a
	// TLS-terminating proxy that doesn't send X-Forwarded-Proto (--tunnel).
	httpsHost func(host string) bool
	// disconnectUser, when set, closes a user's live websockets so a revoked
	// session can't keep an already-open socket. Set to hub.DisconnectUser.
	disconnectUser    func(userID int64)
	disconnectSession func(sessionHash string)
	// userChanged, when set, announces a new user or identity to connected
	// browsers (hub.UserChanged), which then share channel keys with it.
	userChanged   func(userID int64)
	staticVersion string
	oidc          *oidcStore
	oidcSecret    []byte
	brand         *brandStore
	publicURL     func(r *http.Request, tail string) string
	// securityAlert, when set, pushes an account-security notice to the
	// user's devices (notifier.securityAlert).
	securityAlert func(userID int64, text string)
	// roleChanged, when set, tells a user's clients their admin role changed.
	roleChanged func(userID int64, admin bool)
}

// openRegistration reports whether anyone may sign up (a server setting).
func (a *authHandlers) openRegistration() bool {
	return a.settings != nil && a.settings.get().Registration
}

type loginPageData struct {
	Notice            string
	Error             string
	OpenRegistration  bool
	Register          bool
	Setup             bool
	Invite            bool
	VerifyEmail       bool
	Passkeys          bool
	OIDCEnabled       bool
	OIDCButtonLabel   string
	DisableLocalLogin bool
	Brand             BrandView
	V                 string
}

// currentSession validates the request's session cookie (preferring the
// host-only __Host- cookie when served securely, HYT-18) or a scoped bot
// bearer token ("Authorization: Bearer hytte_bot_...", Phase 5.2).
func (a *authHandlers) currentSession(r *http.Request) (db.Session, string, bool) {
	if raw, ok := bearerBotToken(r); ok {
		s, err := a.db.ValidateBotToken(raw)
		if err != nil {
			return db.Session{}, "", false
		}
		a.db.TouchBotToken(raw)
		return s, raw, true
	}
	if strings.TrimSpace(r.Header.Get("Authorization")) != "" {
		return db.Session{}, "", false
	}

	var c *http.Cookie
	var err error
	if a.secure(r) {
		// Served securely: only the __Host- cookie is honoured. Falling back to
		// the plain cookie here would undo the __Host- hardening (HYT-18), since
		// a sibling subdomain or a non-HTTPS origin can set the plain cookie but
		// not the __Host- one — re-opening session fixation.
		c, err = r.Cookie(hostSessionCookie)
	} else {
		c, err = r.Cookie(sessionCookie)
	}
	if err != nil || c == nil {
		return db.Session{}, "", false
	}
	s, err := a.db.ValidateSession(c.Value)
	if err != nil {
		if !errors.Is(err, db.ErrNotFound) {
			log.Printf("Session lookup failed: %v", err)
		}
		return db.Session{}, "", false
	}
	a.db.TouchSession(c.Value, r.UserAgent())
	return s, c.Value, true
}

// mfaGateAllowed lists the only authenticated endpoints a user may access
// while the server requires MFA and their account has none enrolled (HYT-12).
func mfaGateAllowed(path string) bool {
	switch path {
	case "/", "/auth/mfa", "/auth/logout",
		// /auth/keys delivers the (already-login-delivered) wrapped key bundle
		// the browser needs to derive the auth key for the step-up that guards
		// MFA enrolment. Without it, a user who must set up MFA can never fetch
		// their keys to do so — the gate would deadlock its own prerequisite.
		"/auth/keys",
		"/auth/oidc/setup-keys",
		"/auth/mfa/totp/begin", "/auth/mfa/totp/finish",
		"/auth/mfa/webauthn/begin", "/auth/mfa/webauthn/finish", "/auth/mfa/webauthn/prf":
		return true
	}
	return false
}

// requireAuth wraps h so that only logged-in users reach it. Browser page
// loads are redirected to the login page; API/websocket calls get a 401.
// Enforces the server's require-MFA policy deny-by-default (HYT-12).
func (a *authHandlers) requireAuth(h http.HandlerFunc, redirect bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s, _, ok := a.currentSession(r)
		if !ok {
			if redirect {
				http.Redirect(w, r, "/auth/login", http.StatusSeeOther)
			} else {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
			}
			return
		}
		if s.IsBot && (redirect || strings.HasPrefix(r.URL.Path, "/auth/") || strings.HasPrefix(r.URL.Path, "/admin/")) {
			http.Error(w, "not permitted for bot accounts", http.StatusForbidden)
			return
		}
		if !s.IsBot && !mfaGateAllowed(r.URL.Path) && a.mfaMissing(s) {
			http.Error(w, "two-factor authentication required", http.StatusForbidden)
			return
		}
		h(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, s)))
	}
}

// checkCSRF verifies the per-session CSRF token from the X-CSRF-Token header
// only (I-4: never from query string). Form-based POST /auth/logout uses
// checkLogoutCSRF which reads the POST body field only.
func checkCSRF(r *http.Request, s db.Session) bool {
	tok := r.Header.Get("X-CSRF-Token")
	return tok != "" && subtle.ConstantTimeCompare([]byte(tok), []byte(s.CSRFToken)) == 1
}

func checkLogoutCSRF(r *http.Request, s db.Session) bool {
	if checkCSRF(r, s) {
		return true
	}
	if r.Method == http.MethodPost {
		_ = r.ParseForm()
		tok := r.PostForm.Get("csrf")
		return tok != "" && subtle.ConstantTimeCompare([]byte(tok), []byte(s.CSRFToken)) == 1
	}
	return false
}

// sameOrigin guards the pre-login endpoints (where there is no session to
// bind a CSRF token to) against cross-site requests. Browsers always send
// Origin on cross-site POSTs; requests with neither header are non-browser
// clients.
func sameOrigin(r *http.Request) bool {
	src := r.Header.Get("Origin")
	if src == "" {
		src = r.Header.Get("Referer")
	}
	if src == "" {
		return true
	}
	u, err := url.Parse(src)
	return err == nil && u.Host == r.Host
}

// secure reports whether the session cookie should carry the Secure flag:
// always with --tls, --tunnel, or a public --domain (HYT-18), or when the
// request arrived over HTTPS.
func (a *authHandlers) secure(r *http.Request) bool {
	return a.secureCookies || (a.domain != "" && a.domain != "localhost") ||
		r.TLS != nil || (r.Header.Get("X-Forwarded-Proto") == "https" && a.limiter.trustedPeer(r)) ||
		(a.httpsHost != nil && a.httpsHost(r.Host))
}

// cookieDomain always returns "" so session cookies are strictly host-only
// and never leaked to sibling subdomains (HYT-18).
func (a *authHandlers) cookieDomain(*http.Request) string { return "" }

func (a *authHandlers) sessionCookieName(r *http.Request) string {
	if a.secure(r) {
		return hostSessionCookie
	}
	return sessionCookie
}

func (a *authHandlers) setSessionCookie(w http.ResponseWriter, r *http.Request, token string) {
	sec := a.secure(r)
	http.SetCookie(w, &http.Cookie{
		Name:     a.sessionCookieName(r),
		Value:    token,
		Path:     "/",
		Expires:  time.Now().Add(db.SessionTTL),
		MaxAge:   int(db.SessionTTL.Seconds()),
		HttpOnly: true,
		Secure:   sec,
		SameSite: http.SameSiteLaxMode,
	})
}

func (a *authHandlers) clearSessionCookie(w http.ResponseWriter, r *http.Request) {
	sec := a.secure(r)
	for _, name := range []string{sessionCookie, hostSessionCookie} {
		if name == hostSessionCookie && !sec {
			continue
		}
		http.SetCookie(w, &http.Cookie{
			Name:     name,
			Value:    "",
			Path:     "/",
			MaxAge:   -1,
			HttpOnly: true,
			Secure:   sec || name == hostSessionCookie,
			SameSite: http.SameSiteLaxMode,
		})
	}
}

func (a *authHandlers) render(w http.ResponseWriter, data loginPageData) {
	data.OpenRegistration = a.openRegistration()
	data.V = a.staticVersion
	if a.brand != nil {
		data.Brand = a.brand.get()
	} else {
		data.Brand = BrandView{Name: defaultBrandName, Welcome: defaultBrandWelcome}
	}
	if a.oidc != nil && a.oidc.configured() {
		c := a.oidc.get()
		data.OIDCEnabled = true
		data.OIDCButtonLabel = c.EffectiveButtonLabel()
		data.DisableLocalLogin = a.oidc.localLoginDisabled()
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if err := a.tmpl.Execute(w, data); err != nil {
		log.Printf("Login template error: %v", err)
	}
}

func (a *authHandlers) loginPage(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := a.currentSession(r); ok {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	data := loginPageData{
		Register: r.URL.Query().Get("register") == "1" && a.openRegistration(),
		Passkeys: a.passkeysAvailable(r),
	}
	if r.URL.Query().Get("loggedout") == "1" {
		data.Notice = "You have been logged out."
	}
	if oe := strings.TrimSpace(r.URL.Query().Get("oidc_error")); oe != "" {
		if len(oe) > 300 {
			oe = oe[:300]
		}
		data.Error = oe
	}
	a.render(w, data)
}

// setupPage serves the page behind a setup link; the token is in the URL
// fragment, so it never shows up in logs or Referer headers.
func (a *authHandlers) setupPage(w http.ResponseWriter, r *http.Request) {
	a.render(w, loginPageData{Setup: true})
}

// invitePage serves the registration page behind a reusable invite link
// (/auth/invite#<token>, Phase 3.4).
func (a *authHandlers) invitePage(w http.ResponseWriter, r *http.Request) {
	a.render(w, loginPageData{Invite: true})
}

// verifyEmailPage serves the page behind an email-verification link; like
// setupPage, the single-use token lives in the URL fragment.
func (a *authHandlers) verifyEmailPage(w http.ResponseWriter, r *http.Request) {
	a.render(w, loginPageData{VerifyEmail: true})
}

// ── JSON helpers ────────────────────────────────────────────────────────────

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func jsonError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// readJSON decodes a JSON request body into v. Requiring the JSON content
// type also keeps plain cross-site form posts out.
func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
		jsonError(w, http.StatusUnsupportedMediaType, "expected JSON")
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxAuthBody)
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		jsonError(w, http.StatusBadRequest, "invalid request")
		return false
	}
	return true
}

// preLogin is readJSON for endpoints used before a session exists.
func preLogin(w http.ResponseWriter, r *http.Request, v any) bool {
	if !sameOrigin(r) {
		jsonError(w, http.StatusForbidden, "cross-origin request rejected")
		return false
	}
	return readJSON(w, r, v)
}

// session is the authenticated, CSRF-checked session of a JSON request.
func (a *authHandlers) session(w http.ResponseWriter, r *http.Request) (db.Session, string, bool) {
	s, token, ok := a.currentSession(r)
	if !ok {
		jsonError(w, http.StatusUnauthorized, "unauthorized")
		return db.Session{}, "", false
	}
	if s.IsBot {
		if strings.HasPrefix(r.URL.Path, "/auth/") || strings.HasPrefix(r.URL.Path, "/admin/") ||
			strings.HasPrefix(r.URL.Path, "/push/") || strings.HasPrefix(r.URL.Path, "/notify") {
			jsonError(w, http.StatusForbidden, "not permitted for bot accounts")
			return db.Session{}, "", false
		}
		return s, token, true
	}
	if !checkCSRF(r, s) {
		jsonError(w, http.StatusForbidden, "invalid CSRF token")
		return db.Session{}, "", false
	}
	if !mfaGateAllowed(r.URL.Path) && a.mfaMissing(s) {
		jsonError(w, http.StatusForbidden, "two-factor authentication required")
		return db.Session{}, "", false
	}
	return s, token, true
}

// startSession logs u in and answers with their wrapped keys and the new
// session's CSRF token (the login page may save a recovery key right away).
func (a *authHandlers) startSession(w http.ResponseWriter, r *http.Request, u db.User) {
	a.startSessionWith(w, r, u, db.AuthLocal)
}

// startSessionWith starts a session recording how it signed in.
func (a *authHandlers) startSessionWith(w http.ResponseWriter, r *http.Request, u db.User, method string) {
	if method == "" {
		method = db.AuthLocal
	}
	for _, name := range []string{hostSessionCookie, sessionCookie} {
		if c, err := r.Cookie(name); err == nil && c.Value != "" {
			_ = a.db.DeleteSession(c.Value)
		}
	}
	token, err := a.db.CreateSessionWithMethod(u.ID, r.UserAgent(), method)
	var s db.Session
	if err == nil {
		s, err = a.db.ValidateSession(token)
	}
	if err != nil {
		log.Printf("Creating session failed: %v", err)
		jsonError(w, http.StatusInternalServerError, "internal error")
		return
	}
	a.enforceSingleSession(u.ID, token)
	a.setSessionCookie(w, r, token)
	a.keysResponse(w, u.ID, s.CSRFToken)
}

// enforceSingleSession revokes and disconnects any earlier sessions of userID
// when the admin has enabled single-session mode (Phase 7.3).
func (a *authHandlers) enforceSingleSession(userID int64, keepSessionToken string) {
	if a.settings == nil || !a.settings.get().SingleSession {
		return
	}
	hashes, err := a.db.DeleteOtherSessionsReturningHashes(userID, keepSessionToken)
	if err != nil {
		log.Printf("Enforcing single session for user %d failed: %v", userID, err)
		return
	}
	if a.disconnectSession != nil {
		for _, h := range hashes {
			a.disconnectSession(h)
		}
	}
}

// revokeOtherAccess revokes other sessions, pending setup tokens, and in-memory
// MFA challenges for userID on credential or MFA changes (HYT-16).
func (a *authHandlers) revokeOtherAccess(userID int64, keepSessionToken string) {
	if err := a.db.DeleteOtherSessions(userID, keepSessionToken); err != nil {
		log.Printf("Revoking other sessions failed: %v", err)
	}
	if err := a.db.DeleteSetupTokens(userID); err != nil {
		log.Printf("Deleting setup tokens failed: %v", err)
	}
	if a.mfa != nil {
		a.mfa.purgeUser(userID)
	}
	if a.disconnectUser != nil {
		a.disconnectUser(userID)
	}
}

func (a *authHandlers) rateLimitIP(w http.ResponseWriter, r *http.Request, scope string, ratePerMin, burst float64) bool {
	if a.limiter == nil {
		return true
	}
	ip := a.limiter.clientIP(r)
	if !a.limiter.allow(scope+":"+ip, ratePerMin, burst) {
		w.Header().Set("Retry-After", "60")
		jsonError(w, http.StatusTooManyRequests, "too many requests — try again shortly")
		return false
	}
	return true
}

func (a *authHandlers) checkBackoff(w http.ResponseWriter, keys ...string) bool {
	if a.limiter == nil {
		return true
	}
	for _, k := range keys {
		if wait, ok := a.limiter.checkBackoff(k); !ok {
			secs := int(wait.Seconds()) + 1
			w.Header().Set("Retry-After", strconv.Itoa(secs))
			jsonError(w, http.StatusTooManyRequests, "too many failed attempts — try again later")
			return false
		}
	}
	return true
}

func (a *authHandlers) acquireBcrypt(w http.ResponseWriter, r *http.Request) (func(), bool) {
	if a.limiter == nil {
		return func() {}, true
	}
	rel, ok := a.limiter.acquireBcrypt(r.Context())
	if !ok {
		jsonError(w, http.StatusServiceUnavailable, "server busy — try again shortly")
		return nil, false
	}
	return rel, true
}

func (a *authHandlers) keysResponse(w http.ResponseWriter, userID int64, csrf string) {
	k, err := a.db.Keys(userID)
	if err != nil {
		log.Printf("Loading account keys: %v", err)
		jsonError(w, http.StatusInternalServerError, "internal error")
		return
	}
	writeJSON(w, http.StatusOK, struct {
		db.AccountKeys
		CSRF string `json:"csrf,omitempty"`
	}{k, csrf})
}

func accountError(w http.ResponseWriter, what string, err error) {
	switch {
	case errors.Is(err, db.ErrInvalidUsername), errors.Is(err, db.ErrUserExists),
		errors.Is(err, db.ErrBadAccount), errors.Is(err, db.ErrBadSetupToken),
		errors.Is(err, db.ErrBadVerifyToken), errors.Is(err, db.ErrBadEmail):
		jsonError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, db.ErrBadCredentials):
		jsonError(w, http.StatusUnauthorized, err.Error())
	case errors.Is(err, db.ErrDisabled):
		jsonError(w, http.StatusForbidden, err.Error())
	default:
		log.Printf("%s failed: %v", what, err)
		jsonError(w, http.StatusInternalServerError, what+" failed")
	}
}

// ── Endpoints ───────────────────────────────────────────────────────────────

// prelogin tells the browser how to derive a user's auth key.
func (a *authHandlers) prelogin(w http.ResponseWriter, r *http.Request) {
	if !a.rateLimitIP(w, r, "prelogin", 60, 20) {
		return
	}
	var in struct {
		Username string `json:"username"`
	}
	if !preLogin(w, r, &in) {
		return
	}
	salt, kdf, err := a.db.Prelogin(in.Username)
	if err != nil {
		accountError(w, "Login", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"salt": salt, "kdf": kdf})
}

// login checks the auth key. Without MFA it starts the session and answers
// with the wrapped private keys; with MFA it returns a short-lived challenge
// token instead, and the wrapped keys are released only after MFA succeeds.
func (a *authHandlers) login(w http.ResponseWriter, r *http.Request) {
	if a.oidc != nil && a.oidc.localLoginDisabled() {
		jsonError(w, http.StatusForbidden, "local password login is disabled; use single sign-on")
		return
	}
	if !a.rateLimitIP(w, r, "login", 30, 15) {
		return
	}
	var in struct {
		Username string `json:"username"`
		Auth     string `json:"auth"`
	}
	if !preLogin(w, r, &in) {
		return
	}
	// Backoff is per IP and per (IP, username): someone failing logins for
	// a name from their own addresses can't lock its owner out (Info DoS).
	// A looser per-username backoff still slows guessing spread over many
	// IPs, but starts late and never exceeds 30 seconds.
	ip := a.limiter.clientIP(r)
	name := strings.ToLower(strings.TrimSpace(in.Username))
	ipKey := "login-ip:" + ip
	pairKey := "login-pair:" + ip + "|" + name
	userKey := "login-user:" + name
	if !a.checkBackoff(w, ipKey, pairKey, userKey) {
		return
	}
	release, ok := a.acquireBcrypt(w, r)
	if !ok {
		return
	}
	u, err := a.db.AuthenticateUser(in.Username, in.Auth)
	release()
	if err != nil {
		if errors.Is(err, db.ErrBadCredentials) {
			a.limiter.recordFail(ipKey)
			a.limiter.recordFail(pairKey)
			a.limiter.recordFailAfter(userKey, 50, 30*time.Second)
		}
		accountError(w, "Login", err)
		return
	}
	a.limiter.resetFail(ipKey)
	a.limiter.resetFail(pairKey)
	a.finishAuth(w, r, u)
}

// finishAuth completes login or setup: if the account has MFA enrolled it
// returns a short-lived challenge ticket instead of starting a session, so
// setup links can never bypass MFA (HYT-01a).
func (a *authHandlers) finishAuth(w http.ResponseWriter, r *http.Request, u db.User) {
	if a.mfa != nil {
		st, err := a.db.MFA(u.ID)
		if err != nil {
			log.Printf("Loading MFA for %s: %v", u.Username, err)
			jsonError(w, http.StatusInternalServerError, "login failed")
			return
		}
		if st.Enabled() {
			tok, err := a.mfa.newTicket(u)
			if err != nil {
				jsonError(w, http.StatusInternalServerError, "login failed")
				return
			}
			a.mfaChallenge(w, r, u, tok)
			return
		}
	}
	a.startSession(w, r, u)
}

// mfaChallenge answers a passed first factor with the MFA step to take.
func (a *authHandlers) mfaChallenge(w http.ResponseWriter, r *http.Request, u db.User, tok string) {
	st, err := a.db.MFA(u.ID)
	if err != nil {
		log.Printf("Loading MFA for %s: %v", u.Username, err)
		jsonError(w, http.StatusInternalServerError, "login failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"mfaRequired": true,
		"mfaToken":    tok,
		"totp":        st.TOTP,
		"webauthn":    len(st.Keys) > 0 && a.passkeysAvailable(r),
		"recovery":    st.RecoveryLeft > 0,
	})
}

func (a *authHandlers) register(w http.ResponseWriter, r *http.Request) {
	if !a.rateLimitIP(w, r, "register", 10, 5) {
		return
	}
	if !a.openRegistration() {
		jsonError(w, http.StatusForbidden, "registration is disabled")
		return
	}
	var in struct {
		Username string `json:"username"`
		db.Account
	}
	if !preLogin(w, r, &in) {
		return
	}
	u, err := a.db.CreateUser(in.Username, in.Account)
	if err != nil {
		accountError(w, "Registration", err)
		return
	}
	log.Printf("Registered new user %q", u.Username)
	if a.userChanged != nil {
		a.userChanged(u.ID)
	}
	a.startSession(w, r, u)
}

// inviteInfo validates a reusable invite token before showing the signup form.
func (a *authHandlers) inviteInfo(w http.ResponseWriter, r *http.Request) {
	if !a.rateLimitIP(w, r, "invite", 20, 10) {
		return
	}
	var in struct {
		Token string `json:"token"`
	}
	if !preLogin(w, r, &in) {
		return
	}
	inv, err := a.db.ValidateInviteToken(in.Token)
	if err != nil {
		jsonError(w, http.StatusBadRequest, db.ErrBadInvite.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"label": inv.Label})
}

// inviteRegister registers a new account using a reusable invite token.
func (a *authHandlers) inviteRegister(w http.ResponseWriter, r *http.Request) {
	if !a.rateLimitIP(w, r, "register", 10, 5) {
		return
	}
	var in struct {
		Token    string `json:"token"`
		Username string `json:"username"`
		db.Account
	}
	if !preLogin(w, r, &in) {
		return
	}
	release, ok := a.acquireBcrypt(w, r)
	if !ok {
		return
	}
	u, err := a.db.RegisterWithInvite(in.Token, in.Username, in.Account)
	release()
	if err != nil {
		if errors.Is(err, db.ErrBadInvite) {
			jsonError(w, http.StatusBadRequest, err.Error())
			return
		}
		accountError(w, "Registration", err)
		return
	}
	log.Printf("Registered new user %q via invite link", u.Username)
	if a.userChanged != nil {
		a.userChanged(u.ID)
	}
	a.startSession(w, r, u)
}

// setupInfo resolves a setup link: whose account it is and, if they saved
// one, their keys wrapped by the recovery key.
func (a *authHandlers) setupInfo(w http.ResponseWriter, r *http.Request) {
	if !a.rateLimitIP(w, r, "setup", 20, 10) {
		return
	}
	var in struct {
		Token string `json:"token"`
	}
	if !preLogin(w, r, &in) {
		return
	}
	info, err := a.db.SetupInfo(in.Token)
	if err != nil {
		accountError(w, "Setup", err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

// setup sets the password of a new or reset account.
func (a *authHandlers) setup(w http.ResponseWriter, r *http.Request) {
	if !a.rateLimitIP(w, r, "setup", 20, 10) {
		return
	}
	var in struct {
		Token string `json:"token"`
		db.Account
	}
	if !preLogin(w, r, &in) {
		return
	}
	u, err := a.db.CompleteSetup(in.Token, in.Account)
	if err != nil {
		accountError(w, "Setup", err)
		return
	}
	log.Printf("Account %q set up", u.Username)
	if a.mfa != nil {
		a.mfa.purgeUser(u.ID)
	}
	if a.disconnectUser != nil {
		a.disconnectUser(u.ID)
	}
	if a.userChanged != nil {
		a.userChanged(u.ID)
	}
	a.finishAuth(w, r, u)
}

// verifyEmail consumes a profile email verification token.
func (a *authHandlers) verifyEmail(w http.ResponseWriter, r *http.Request) {
	if !a.rateLimitIP(w, r, "verify-email", 20, 10) {
		return
	}
	var in struct {
		Token string `json:"token"`
	}
	if !preLogin(w, r, &in) {
		return
	}
	u, email, err := a.db.VerifyEmailToken(in.Token)
	if err != nil {
		accountError(w, "Email verification", err)
		return
	}
	log.Printf("Verified email address for %q", u.Username)
	writeJSON(w, http.StatusOK, map[string]any{
		"username": u.Username,
		"email":    email,
	})
}

// dismissSetupNotice clears the user's pending setup-link security banner (HYT-01c).
func (a *authHandlers) dismissSetupNotice(w http.ResponseWriter, r *http.Request) {
	s, _, ok := a.session(w, r)
	if !ok {
		return
	}
	if err := a.db.ClearSetupNotice(s.ID); err != nil {
		log.Printf("Clearing setup notice for %s: %v", s.Username, err)
		jsonError(w, http.StatusInternalServerError, "could not dismiss notice")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// keys returns the logged-in user's wrapped keys, for a browser that has a
// session but no keys on this device (a "public computer" login after a
// reload, or keys cleared from the browser).
func (a *authHandlers) keys(w http.ResponseWriter, r *http.Request) {
	s, _, ok := a.session(w, r)
	if ok {
		a.keysResponse(w, s.ID, "")
	}
}

// setRecovery stores the private keys wrapped by a new recovery key.
func (a *authHandlers) setRecovery(w http.ResponseWriter, r *http.Request) {
	s, _, ok := a.session(w, r)
	if !ok {
		return
	}
	var in struct {
		Bundle string `json:"bundle"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if err := a.db.SetRecovery(s.ID, in.Bundle); err != nil {
		accountError(w, "Saving the recovery key", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *authHandlers) logout(w http.ResponseWriter, r *http.Request) {
	s, token, ok := a.currentSession(r)
	if ok {
		if !checkLogoutCSRF(r, s) {
			http.Error(w, "invalid CSRF token", http.StatusForbidden)
			return
		}
		if err := a.db.DeleteSession(token); err != nil {
			log.Printf("Deleting session failed: %v", err)
		}
		// Sever any socket still open on the now-revoked session. It will try
		// to reconnect, but the cookie is gone, so the upgrade gets a 401.
		if a.disconnectUser != nil {
			a.disconnectUser(s.ID)
		}
	}
	a.clearSessionCookie(w, r)
	http.Redirect(w, r, "/auth/login?loggedout=1", http.StatusSeeOther)
}

// changePassword re-keys the account: the browser proves the old password
// with its auth key and sends the new password's salt, auth key and the same
// private keys re-wrapped.
func (a *authHandlers) changePassword(w http.ResponseWriter, r *http.Request) {
	if !a.rateLimitIP(w, r, "chpw", 20, 10) {
		return
	}
	s, token, ok := a.session(w, r)
	if !ok {
		return
	}
	var in struct {
		Old string `json:"old"`
		db.Account
	}
	if !readJSON(w, r, &in) {
		return
	}
	release, ok := a.acquireBcrypt(w, r)
	if !ok {
		return
	}
	err := a.db.ChangePassword(s.ID, in.Old, in.Account)
	release()
	if errors.Is(err, db.ErrBadCredentials) {
		jsonError(w, http.StatusBadRequest, "current password is wrong")
		return
	}
	if err != nil {
		accountError(w, "Changing the password", err)
		return
	}
	// Rotate the current session token and revoke all other sessions, pending
	// setup tokens, and in-memory MFA challenges (HYT-16).
	csrf := s.CSRFToken
	if newTok, err := a.db.CreateSessionWithMethod(s.ID, r.UserAgent(), s.AuthMethod); err == nil {
		if ns, err := a.db.ValidateSession(newTok); err == nil {
			token = newTok
			csrf = ns.CSRFToken
			a.setSessionCookie(w, r, newTok)
		}
	}
	a.revokeOtherAccess(s.ID, token)
	writeJSON(w, http.StatusOK, map[string]string{"csrf": csrf})
}

// listSessions returns all active sessions of the logged-in user (Phase 3.1).
func (a *authHandlers) listSessions(w http.ResponseWriter, r *http.Request) {
	s, tok, ok := a.currentSession(r)
	if !ok {
		jsonError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	list, err := a.db.ListSessions(s.ID, tok)
	if err != nil {
		log.Printf("Listing sessions for %s: %v", s.Username, err)
		jsonError(w, http.StatusInternalServerError, "could not load sessions")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"sessions": list})
}

// revokeSession revokes one device session by its public ID and disconnects
// only that device's open WebSockets.
func (a *authHandlers) revokeSession(w http.ResponseWriter, r *http.Request) {
	s, tok, ok := a.session(w, r)
	if !ok {
		return
	}
	var in struct {
		ID string `json:"id"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if in.ID == "" {
		jsonError(w, http.StatusBadRequest, "missing session id")
		return
	}
	hash, err := a.db.RevokeSession(s.ID, in.ID)
	if errors.Is(err, db.ErrNotFound) {
		jsonError(w, http.StatusNotFound, "session not found")
		return
	}
	if err != nil {
		log.Printf("Revoking session %s for %s: %v", in.ID, s.Username, err)
		jsonError(w, http.StatusInternalServerError, "could not revoke session")
		return
	}
	if a.disconnectSession != nil {
		a.disconnectSession(hash)
	}
	if hash == db.TokenHash(tok) {
		a.clearSessionCookie(w, r)
	}
	w.WriteHeader(http.StatusNoContent)
}

// revokeOtherSessions ends every session of the logged-in user except this one.
func (a *authHandlers) revokeOtherSessions(w http.ResponseWriter, r *http.Request) {
	s, tok, ok := a.session(w, r)
	if !ok {
		return
	}
	if err := a.db.DeleteOtherSessions(s.ID, tok); err != nil {
		log.Printf("Revoking other sessions for %s: %v", s.Username, err)
		jsonError(w, http.StatusInternalServerError, "could not revoke sessions")
		return
	}
	if a.disconnectUser != nil {
		a.disconnectUser(s.ID)
	}
	w.WriteHeader(http.StatusNoContent)
}
