package server

import (
	"context"
	"crypto/subtle"
	"errors"
	"html/template"
	"log"
	"net/http"
	"net/url"
	"time"

	"github.com/patrickhener/hytte/internal/db"
)

const sessionCookie = "hytte-session"

type ctxKey struct{}

// sessionFrom returns the authenticated session stored by requireAuth.
func sessionFrom(r *http.Request) (db.Session, bool) {
	s, ok := r.Context().Value(ctxKey{}).(db.Session)
	return s, ok
}

type authHandlers struct {
	db               *db.DB
	tmpl             *template.Template
	openRegistration bool
	secureCookies    bool
	// httpsHost, when set, reports whether a Host is reached over HTTPS via a
	// TLS-terminating proxy that doesn't send X-Forwarded-Proto (--tunnel).
	httpsHost func(host string) bool
	// disconnectUser, when set, closes a user's live websockets so a revoked
	// session can't keep an already-open socket. Set to hub.DisconnectUser.
	disconnectUser func(userID int64)
	staticVersion  string
}

type loginPageData struct {
	Error            string
	Notice           string
	Username         string
	OpenRegistration bool
	Register         bool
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

// sameOrigin guards the pre-login forms (where there is no session to bind a
// CSRF token to) against cross-site submission. Browsers always send Origin
// on cross-site POSTs; requests with neither header are non-browser clients.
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

func (a *authHandlers) setSessionCookie(w http.ResponseWriter, r *http.Request, token string) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    token,
		Path:     "/",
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
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   a.secure(r),
		SameSite: http.SameSiteLaxMode,
	})
}

func (a *authHandlers) render(w http.ResponseWriter, status int, data loginPageData) {
	data.OpenRegistration = a.openRegistration
	data.V = a.staticVersion
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := a.tmpl.Execute(w, data); err != nil {
		log.Printf("Login template error: %v", err)
	}
}

func (a *authHandlers) loginPage(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := a.currentSession(r); ok {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	data := loginPageData{Register: r.URL.Query().Get("register") == "1" && a.openRegistration}
	if r.URL.Query().Get("loggedout") == "1" {
		data.Notice = "You have been logged out."
	}
	a.render(w, http.StatusOK, data)
}

func (a *authHandlers) startSession(w http.ResponseWriter, r *http.Request, u db.User) bool {
	token, err := a.db.CreateSession(u.ID)
	if err != nil {
		log.Printf("Creating session failed: %v", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return false
	}
	a.setSessionCookie(w, r, token)
	http.Redirect(w, r, "/", http.StatusSeeOther)
	return true
}

func (a *authHandlers) login(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r) {
		http.Error(w, "cross-origin request rejected", http.StatusForbidden)
		return
	}
	username := r.FormValue("username")
	u, err := a.db.AuthenticateUser(username, r.FormValue("password"))
	if err != nil {
		if !errors.Is(err, db.ErrBadCredentials) {
			log.Printf("Login failed: %v", err)
		}
		a.render(w, http.StatusUnauthorized, loginPageData{Error: db.ErrBadCredentials.Error(), Username: username})
		return
	}
	a.startSession(w, r, u)
}

func (a *authHandlers) register(w http.ResponseWriter, r *http.Request) {
	if !a.openRegistration {
		http.Error(w, "registration is disabled", http.StatusForbidden)
		return
	}
	if !sameOrigin(r) {
		http.Error(w, "cross-origin request rejected", http.StatusForbidden)
		return
	}
	username := r.FormValue("username")
	password := r.FormValue("password")
	fail := func(msg string) {
		a.render(w, http.StatusBadRequest, loginPageData{Error: msg, Username: username, Register: true})
	}
	if password != r.FormValue("password2") {
		fail("passwords do not match")
		return
	}
	u, err := a.db.CreateUser(username, password)
	switch {
	case errors.Is(err, db.ErrInvalidUsername), errors.Is(err, db.ErrWeakPassword), errors.Is(err, db.ErrUserExists):
		fail(err.Error())
		return
	case err != nil:
		log.Printf("Registration failed: %v", err)
		fail("registration failed")
		return
	}
	log.Printf("Registered new user %q", u.Username)
	a.startSession(w, r, u)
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

// changePassword is called via fetch from the chat page; it answers with a
// plain-text status rather than a page.
func (a *authHandlers) changePassword(w http.ResponseWriter, r *http.Request) {
	s, token, ok := a.currentSession(r)
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if !checkCSRF(r, s) {
		http.Error(w, "invalid CSRF token", http.StatusForbidden)
		return
	}
	newPw := r.FormValue("new")
	if newPw != r.FormValue("new2") {
		http.Error(w, "new passwords do not match", http.StatusBadRequest)
		return
	}
	err := a.db.ChangePassword(s.ID, r.FormValue("old"), newPw)
	switch {
	case errors.Is(err, db.ErrBadCredentials):
		http.Error(w, "current password is wrong", http.StatusBadRequest)
		return
	case errors.Is(err, db.ErrWeakPassword):
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	case err != nil:
		log.Printf("Changing password failed: %v", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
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
