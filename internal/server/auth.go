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
	"strings"
	"time"

	"hyttechat.com/hytte/internal/db"
)

const sessionCookie = "hytte-session"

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
	// httpsHost, when set, reports whether a Host is reached over HTTPS via a
	// TLS-terminating proxy that doesn't send X-Forwarded-Proto (--tunnel).
	httpsHost func(host string) bool
	// disconnectUser, when set, closes a user's live websockets so a revoked
	// session can't keep an already-open socket. Set to hub.DisconnectUser.
	disconnectUser func(userID int64)
	// userChanged, when set, announces a new user or identity to connected
	// browsers (hub.UserChanged), which then share channel keys with it.
	userChanged   func(userID int64)
	staticVersion string
}

// openRegistration reports whether anyone may sign up (a server setting).
func (a *authHandlers) openRegistration() bool {
	return a.settings != nil && a.settings.get().Registration
}

type loginPageData struct {
	Notice           string
	OpenRegistration bool
	Register         bool
	Setup            bool
	Passkeys         bool
	V                string
}

// currentSession validates the request's session cookie.
func (a *authHandlers) currentSession(r *http.Request) (db.Session, string, bool) {
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return db.Session{}, "", false
	}
	s, err := a.db.ValidateSession(c.Value)
	if err != nil {
		if !errors.Is(err, db.ErrNotFound) {
			log.Printf("Session lookup failed: %v", err)
		}
		return db.Session{}, "", false
	}
	return s, c.Value, true
}

// requireAuth wraps h so that only logged-in users reach it. Browser page
// loads are redirected to the login page; API/websocket calls get a 401.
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
		h(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, s)))
	}
}

// checkCSRF verifies the per-session CSRF token from the X-CSRF-Token header
// or the "csrf" form field.
func checkCSRF(r *http.Request, s db.Session) bool {
	tok := r.Header.Get("X-CSRF-Token")
	if tok == "" {
		tok = r.FormValue("csrf")
	}
	return tok != "" && subtle.ConstantTimeCompare([]byte(tok), []byte(s.CSRFToken)) == 1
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
// always with --tls, otherwise when the request reached us over HTTPS via a
// TLS-terminating proxy such as the --tunnel. (A spoofed header can only make
// the attacker's own cookie stricter.)
func (a *authHandlers) secure(r *http.Request) bool {
	return a.secureCookies || r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" ||
		(a.httpsHost != nil && a.httpsHost(r.Host))
}

func (a *authHandlers) cookieDomain(r *http.Request) string {
	if a.domain != "" && a.domain != "localhost" && strings.EqualFold(hostOnly(r.Host), a.domain) {
		return a.domain
	}
	return ""
}

func (a *authHandlers) setSessionCookie(w http.ResponseWriter, r *http.Request, token string) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    token,
		Path:     "/",
		Domain:   a.cookieDomain(r),
		Expires:  time.Now().Add(db.SessionTTL),
		MaxAge:   int(db.SessionTTL.Seconds()),
		HttpOnly: true,
		Secure:   a.secure(r),
		SameSite: http.SameSiteLaxMode,
	})
}

func (a *authHandlers) clearSessionCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    "",
		Path:     "/",
		Domain:   a.cookieDomain(r),
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   a.secure(r),
		SameSite: http.SameSiteLaxMode,
	})
}

func (a *authHandlers) render(w http.ResponseWriter, data loginPageData) {
	data.OpenRegistration = a.openRegistration()
	data.V = a.staticVersion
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
	a.render(w, data)
}

// setupPage serves the page behind a setup link; the token is in the URL
// fragment, so it never shows up in logs or Referer headers.
func (a *authHandlers) setupPage(w http.ResponseWriter, r *http.Request) {
	a.render(w, loginPageData{Setup: true})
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
	if !checkCSRF(r, s) {
		jsonError(w, http.StatusForbidden, "invalid CSRF token")
		return db.Session{}, "", false
	}
	return s, token, true
}

// startSession logs u in and answers with their wrapped keys and the new
// session's CSRF token (the login page may save a recovery key right away).
func (a *authHandlers) startSession(w http.ResponseWriter, r *http.Request, u db.User) {
	token, err := a.db.CreateSession(u.ID)
	var s db.Session
	if err == nil {
		s, err = a.db.ValidateSession(token)
	}
	if err != nil {
		log.Printf("Creating session failed: %v", err)
		jsonError(w, http.StatusInternalServerError, "internal error")
		return
	}
	a.setSessionCookie(w, r, token)
	a.keysResponse(w, u.ID, s.CSRFToken)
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
		errors.Is(err, db.ErrBadAccount), errors.Is(err, db.ErrBadSetupToken):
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
	var in struct {
		Username string `json:"username"`
		Auth     string `json:"auth"`
	}
	if !preLogin(w, r, &in) {
		return
	}
	u, err := a.db.AuthenticateUser(in.Username, in.Auth)
	if err != nil {
		accountError(w, "Login", err)
		return
	}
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
			writeJSON(w, http.StatusOK, map[string]any{
				"mfaRequired": true,
				"mfaToken":    tok,
				"totp":        st.TOTP,
				"webauthn":    len(st.Keys) > 0 && a.passkeysAvailable(r),
				"recovery":    st.RecoveryLeft > 0,
			})
			return
		}
	}
	a.startSession(w, r, u)
}

func (a *authHandlers) register(w http.ResponseWriter, r *http.Request) {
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

// setupInfo resolves a setup link: whose account it is and, if they saved
// one, their keys wrapped by the recovery key.
func (a *authHandlers) setupInfo(w http.ResponseWriter, r *http.Request) {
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
	if a.disconnectUser != nil {
		a.disconnectUser(u.ID)
	}
	if a.userChanged != nil {
		a.userChanged(u.ID)
	}
	a.startSession(w, r, u)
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
		if !checkCSRF(r, s) {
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
	err := a.db.ChangePassword(s.ID, in.Old, in.Account)
	if errors.Is(err, db.ErrBadCredentials) {
		jsonError(w, http.StatusBadRequest, "current password is wrong")
		return
	}
	if err != nil {
		accountError(w, "Changing the password", err)
		return
	}
	// Log out every other device that knew the old password.
	if err := a.db.DeleteOtherSessions(s.ID, token); err != nil {
		log.Printf("Revoking other sessions failed: %v", err)
	}
	// Drop this user's live sockets too, so a device holding an open socket on
	// a now-revoked session can't keep using it. The current tab reconnects on
	// its still-valid session; the others get a 401 on reconnect.
	if a.disconnectUser != nil {
		a.disconnectUser(s.ID)
	}
	w.WriteHeader(http.StatusNoContent)
}
