package server

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
	"rsc.io/qr"

	"hyttechat.com/hytte/internal/db"
)

const (
	mfaChallengeTTL = 5 * time.Minute
	maxMFAAttempts  = 5
	maxMFAStoreSize = 10000
	// maxPasskeyChallenges caps unauthenticated passkey sign-in challenges.
	maxPasskeyChallenges = 2000
)

// prfSaltBytes is the fixed domain-separated 32-byte input for WebAuthn PRF
// evaluation (W3C WebAuthn Level 3 §10.1.4). Each credential already uses its
// own random 256-bit secret inside the authenticator, and a fixed input allows
// username-less discoverable passkeys to evaluate PRF in a single touch.
var prfSaltBytes = func() protocol.URLEncodedBase64 {
	sum := sha256.Sum256([]byte("hytte/webauthn-prf/v1"))
	return protocol.URLEncodedBase64(sum[:])
}()

type mfaTicket struct {
	user     db.User
	expires  time.Time
	attempts int
	// method is how the first factor was passed (db.AuthLocal or
	// db.AuthOIDC); the session created after MFA records it (M-1/M-2).
	method string
}

type totpPending struct {
	secret   string
	expires  time.Time
	attempts int
}

type waPending struct {
	kind     string // "reg" | "mfa" | "passkey"
	userID   int64
	mfaToken string
	keyName  string
	session  webauthn.SessionData
	expires  time.Time
}

type mfaStore struct {
	mu      sync.Mutex
	tickets map[string]*mfaTicket
	totp    map[int64]totpPending
	wa      map[string]waPending
}

func newMFAStore() *mfaStore {
	return &mfaStore{
		tickets: map[string]*mfaTicket{},
		totp:    map[int64]totpPending{},
		wa:      map[string]waPending{},
	}
}

func (m *mfaStore) pruneLocked(now time.Time) {
	for k, t := range m.tickets {
		if now.After(t.expires) {
			delete(m.tickets, k)
		}
	}
	for k, t := range m.totp {
		if now.After(t.expires) {
			delete(m.totp, k)
		}
	}
	for k, w := range m.wa {
		if now.After(w.expires) {
			delete(m.wa, k)
		}
	}
}

func (m *mfaStore) newTicket(u db.User) (string, error) {
	return m.newTicketFor(u, db.AuthLocal)
}

// newTicketFor starts an MFA step after a first factor of the given method.
func (m *mfaStore) newTicketFor(u db.User, method string) (string, error) {
	tok, err := db.RandomToken()
	if err != nil {
		return "", err
	}
	now := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruneLocked(now)
	// Allow at most one active MFA ticket per user (HYT-04).
	for k, t := range m.tickets {
		if t.user.ID == u.ID {
			delete(m.tickets, k)
		}
	}
	if len(m.tickets) >= maxMFAStoreSize {
		return "", errors.New("too many pending MFA challenges")
	}
	m.tickets[tok] = &mfaTicket{user: u, expires: now.Add(mfaChallengeTTL), method: method}
	return tok, nil
}

func (m *mfaStore) peekTicket(tok string) (db.User, bool) {
	now := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruneLocked(now)
	t, ok := m.tickets[tok]
	if !ok {
		return db.User{}, false
	}
	return t.user, true
}

// beginAttempt atomically checks the ticket and reserves one attempt under
// m.mu so concurrent requests cannot race past maxMFAAttempts (HYT-04).
func (m *mfaStore) beginAttempt(tok string) (db.User, bool) {
	now := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruneLocked(now)
	t, ok := m.tickets[tok]
	if !ok || t.attempts >= maxMFAAttempts {
		delete(m.tickets, tok)
		return db.User{}, false
	}
	t.attempts++
	return t.user, true
}

func (m *mfaStore) failTicket(tok string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tickets[tok]
	if !ok {
		return
	}
	if t.attempts >= maxMFAAttempts {
		delete(m.tickets, tok)
	}
}

func (m *mfaStore) consumeTicket(tok string) (db.User, bool) {
	u, _, ok := m.consumeTicketMethod(tok)
	return u, ok
}

// consumeTicketMethod is consumeTicket also returning the first factor's
// method.
func (m *mfaStore) consumeTicketMethod(tok string) (db.User, string, bool) {
	now := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruneLocked(now)
	t, ok := m.tickets[tok]
	if !ok {
		return db.User{}, "", false
	}
	delete(m.tickets, tok)
	return t.user, t.method, true
}

// purgeUser removes all in-memory MFA tickets and pending challenges for
// userID on security events such as disable, delete, reset-mfa, or setup (HYT-07, HYT-16).
func (m *mfaStore) purgeUser(userID int64) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for k, t := range m.tickets {
		if t.user.ID == userID {
			delete(m.tickets, k)
		}
	}
	delete(m.totp, userID)
	for k, w := range m.wa {
		if w.userID == userID {
			delete(m.wa, k)
		}
	}
}

func (m *mfaStore) putTOTP(userID int64, secret string) {
	now := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruneLocked(now)
	m.totp[userID] = totpPending{secret: secret, expires: now.Add(mfaChallengeTTL)}
}

func (m *mfaStore) beginTOTPAttempt(userID int64) (string, bool) {
	now := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruneLocked(now)
	t, ok := m.totp[userID]
	if !ok || t.attempts >= maxMFAAttempts {
		delete(m.totp, userID)
		return "", false
	}
	t.attempts++
	m.totp[userID] = t
	return t.secret, true
}

func (m *mfaStore) clearTOTP(userID int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.totp, userID)
}

func (m *mfaStore) putWA(p waPending) (string, error) {
	id, err := db.RandomToken()
	if err != nil {
		return "", err
	}
	now := time.Now()
	p.expires = now.Add(mfaChallengeTTL)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruneLocked(now)
	// L-2: bounded. Passwordless passkey challenges need no account, so
	// they get their own smaller share: flooding them can't crowd out the
	// second-factor and enrolment challenges of signed-in users.
	if len(m.wa) >= maxMFAStoreSize {
		return "", errors.New("too many pending security key challenges")
	}
	if p.kind == "passkey" {
		n := 0
		for _, w := range m.wa {
			if w.kind == "passkey" {
				n++
			}
		}
		if n >= maxPasskeyChallenges {
			return "", errors.New("too many pending passkey sign-ins")
		}
	}
	m.wa[id] = p
	return id, nil
}

func (m *mfaStore) takeWA(id, kind string) (waPending, bool) {
	now := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruneLocked(now)
	p, ok := m.wa[id]
	if !ok || p.kind != kind {
		return waPending{}, false
	}
	delete(m.wa, id)
	return p, true
}

// ── WebAuthn user adapter & origin rules ────────────────────────────────────

type waUser struct {
	id          int64
	username    string
	displayName string
	handle      []byte
	creds       []webauthn.Credential
}

func (u *waUser) WebAuthnID() []byte                         { return u.handle }
func (u *waUser) WebAuthnName() string                       { return u.username }
func (u *waUser) WebAuthnDisplayName() string                { return u.displayName }
func (u *waUser) WebAuthnCredentials() []webauthn.Credential { return u.creds }

func (a *authHandlers) loadWAUser(userID int64, username string) (*waUser, error) {
	handle, err := a.db.WebAuthnHandle(userID)
	if err != nil {
		return nil, err
	}
	keys, err := a.db.WebAuthnKeys(userID)
	if err != nil {
		return nil, err
	}
	creds := make([]webauthn.Credential, len(keys))
	for i, k := range keys {
		creds[i] = k.Credential
	}
	display := username
	if p, _, err := a.db.GetProfile(userID); err == nil {
		if p.Nickname != "" {
			display = p.Nickname
		} else if p.FullName != "" {
			display = p.FullName
		}
	}
	return &waUser{id: userID, username: username, displayName: display, handle: handle, creds: creds}, nil
}

func hostOnly(hostport string) string {
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		return strings.ToLower(h)
	}
	return strings.ToLower(hostport)
}

// passkeysAvailable reports whether r reached hytte on a stable WebAuthn
// origin: either the configured --domain (incl. --le-domains), or localhost.
// Quick tunnels (*.trycloudflare.com, *.lhr.life) rotate on restart, so
// passkeys bound to them would stop working and are hidden there (Phase 7.1).
func (a *authHandlers) passkeysAvailable(r *http.Request) bool {
	h := hostOnly(r.Host)
	if a.domain != "" {
		return strings.EqualFold(h, a.domain)
	}
	return h == "localhost"
}

func (a *authHandlers) webAuthnFor(r *http.Request) (*webauthn.WebAuthn, error) {
	if !a.passkeysAvailable(r) {
		return nil, errors.New("passkeys require a stable domain (--domain) or localhost")
	}
	rpID := "localhost"
	if a.domain != "" {
		rpID = a.domain
	}
	scheme := "http"
	if a.secure(r) {
		scheme = "https"
	}
	origins := []string{scheme + "://" + r.Host}
	if a.domain != "" {
		canon := "https://" + a.domain
		if origins[0] != canon {
			origins = append(origins, canon)
		}
	}
	return webauthn.New(&webauthn.Config{
		RPDisplayName:                     "hytte",
		RPID:                              rpID,
		RPOrigins:                         origins,
		AttestationPreference:             protocol.PreferNoAttestation,
		ExtensionsUnsolicitedOutputPolicy: protocol.UnsolicitedOutputPolicyIgnore,
	})
}

// qrSVG renders text as a crisp self-contained SVG QR code (no external
// requests, strict-CSP safe).
func qrSVG(text string) (string, error) {
	code, err := qr.Encode(text, qr.M)
	if err != nil {
		return "", err
	}
	n := code.Size
	const quiet = 2
	total := n + quiet*2
	var b strings.Builder
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" width="176" height="176" shape-rendering="crispEdges" role="img" aria-label="QR code">`, total, total)
	fmt.Fprintf(&b, `<rect width="%d" height="%d" fill="#ffffff"/>`, total, total)
	b.WriteString(`<path fill="#000000" d="`)
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			if code.Black(x, y) {
				fmt.Fprintf(&b, "M%d,%dh1v1h-1z", x+quiet, y+quiet)
			}
		}
	}
	b.WriteString(`"/></svg>`)
	return b.String(), nil
}

// ── Login MFA & passkey ceremonies ──────────────────────────────────────────

func (a *authHandlers) loginTOTP(w http.ResponseWriter, r *http.Request) {
	if !a.rateLimitIP(w, r, "mfa", 30, 15) {
		return
	}
	var in struct {
		MFAToken string `json:"mfaToken"`
		Code     string `json:"code"`
	}
	if !preLogin(w, r, &in) {
		return
	}
	u, ok := a.mfa.beginAttempt(in.MFAToken)
	if !ok {
		jsonError(w, http.StatusUnauthorized, "login session expired — enter your password again")
		return
	}
	if active, err := a.db.UserActive(u.ID); err != nil || !active {
		a.mfa.purgeUser(u.ID)
		jsonError(w, http.StatusUnauthorized, "account is disabled")
		return
	}
	if until, err := a.db.MFALockedUntil(u.ID); err == nil && until > time.Now().Unix() {
		jsonError(w, http.StatusTooManyRequests, "too many failed 2FA attempts — try again later")
		return
	}
	matched, err := a.db.UseTOTP(u.ID, in.Code, time.Now())
	if err == nil && !matched {
		matched, err = a.db.UseMFARecoveryCode(u.ID, in.Code)
	}
	if err != nil {
		log.Printf("MFA check for %s failed: %v", u.Username, err)
		jsonError(w, http.StatusInternalServerError, "login failed")
		return
	}
	if !matched {
		a.mfa.failTicket(in.MFAToken)
		if _, lockedUntil, err := a.db.RecordMFAFailure(u.ID); err == nil && lockedUntil > time.Now().Unix() {
			a.mfa.consumeTicket(in.MFAToken)
			jsonError(w, http.StatusTooManyRequests, "too many failed 2FA attempts — try again later")
			return
		}
		jsonError(w, http.StatusUnauthorized, "invalid authentication code")
		return
	}
	_, method, ok := a.mfa.consumeTicketMethod(in.MFAToken)
	if !ok {
		jsonError(w, http.StatusUnauthorized, "login session expired — enter your password again")
		return
	}
	_ = a.db.ResetMFAFailures(u.ID)
	a.startSessionWith(w, r, u, method)
}

func (a *authHandlers) loginWebAuthnBegin(w http.ResponseWriter, r *http.Request) {
	if !a.rateLimitIP(w, r, "mfa", 30, 15) {
		return
	}
	var in struct {
		MFAToken string `json:"mfaToken"`
	}
	if !preLogin(w, r, &in) {
		return
	}
	u, ok := a.mfa.peekTicket(in.MFAToken)
	if !ok {
		jsonError(w, http.StatusUnauthorized, "login session expired — enter your password again")
		return
	}
	wa, err := a.webAuthnFor(r)
	if err != nil {
		jsonError(w, http.StatusBadRequest, err.Error())
		return
	}
	wu, err := a.loadWAUser(u.ID, u.Username)
	if err != nil || len(wu.creds) == 0 {
		jsonError(w, http.StatusBadRequest, "no security key registered")
		return
	}
	assertion, sd, err := wa.BeginLogin(wu, webauthn.WithUserVerification(protocol.VerificationDiscouraged))
	if err != nil {
		log.Printf("WebAuthn BeginLogin for %s: %v", u.Username, err)
		jsonError(w, http.StatusInternalServerError, "could not start security key check")
		return
	}
	cid, err := a.mfa.putWA(waPending{kind: "mfa", userID: u.ID, mfaToken: in.MFAToken, session: *sd})
	if err != nil {
		jsonError(w, http.StatusInternalServerError, "internal error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"challengeId": cid, "options": assertion})
}

func (a *authHandlers) loginWebAuthnFinish(w http.ResponseWriter, r *http.Request) {
	if !a.rateLimitIP(w, r, "mfa", 30, 15) {
		return
	}
	if !sameOrigin(r) {
		jsonError(w, http.StatusForbidden, "cross-origin request rejected")
		return
	}
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		jsonError(w, http.StatusUnsupportedMediaType, "expected application/json")
		return
	}
	p, ok := a.mfa.takeWA(r.URL.Query().Get("cid"), "mfa")
	if !ok {
		jsonError(w, http.StatusUnauthorized, "challenge expired — try again")
		return
	}
	u, ok := a.mfa.beginAttempt(p.mfaToken)
	if !ok || u.ID != p.userID {
		jsonError(w, http.StatusUnauthorized, "login session expired — enter your password again")
		return
	}
	if active, err := a.db.UserActive(u.ID); err != nil || !active {
		a.mfa.purgeUser(u.ID)
		jsonError(w, http.StatusUnauthorized, "account is disabled")
		return
	}
	if until, err := a.db.MFALockedUntil(u.ID); err == nil && until > time.Now().Unix() {
		jsonError(w, http.StatusTooManyRequests, "too many failed 2FA attempts — try again later")
		return
	}
	wa, err := a.webAuthnFor(r)
	if err != nil {
		jsonError(w, http.StatusBadRequest, err.Error())
		return
	}
	wu, err := a.loadWAUser(u.ID, u.Username)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, "login failed")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxAuthBody)
	cred, err := wa.FinishLogin(wu, p.session, r)
	if err != nil {
		a.mfa.failTicket(p.mfaToken)
		_, _, _ = a.db.RecordMFAFailure(u.ID)
		jsonError(w, http.StatusUnauthorized, "security key verification failed")
		return
	}
	if cred.Authenticator.CloneWarning {
		log.Printf("SECURITY: WebAuthn CloneWarning for user %q during MFA login", u.Username)
		a.mfa.consumeTicket(p.mfaToken)
		jsonError(w, http.StatusUnauthorized, "authenticator clone detected — sign in with another method and contact your admin")
		return
	}
	_, method, ok := a.mfa.consumeTicketMethod(p.mfaToken)
	if !ok {
		jsonError(w, http.StatusUnauthorized, "login session expired — enter your password again")
		return
	}
	_ = a.db.ResetMFAFailures(u.ID)
	if _, err := a.db.WebAuthnKeyUsed(u.ID, cred); err != nil {
		log.Printf("Updating WebAuthn key usage: %v", err)
	}
	a.startSessionWith(w, r, u, method)
}

func (a *authHandlers) passkeyBegin(w http.ResponseWriter, r *http.Request) {
	if a.oidc != nil && a.oidc.localLoginDisabled() {
		jsonError(w, http.StatusForbidden, "local login is disabled; use single sign-on")
		return
	}
	if !a.rateLimitIP(w, r, "passkey", 20, 10) {
		return
	}
	var empty struct{}
	if !preLogin(w, r, &empty) {
		return
	}
	wa, err := a.webAuthnFor(r)
	if err != nil {
		jsonError(w, http.StatusBadRequest, err.Error())
		return
	}
	assertion, sd, err := wa.BeginDiscoverableLogin(
		webauthn.WithUserVerification(protocol.VerificationRequired),
		webauthn.WithAssertionExtensions(webauthn.WithExtensionPRF(protocol.PRFValues{First: prfSaltBytes})),
	)
	if err != nil {
		log.Printf("WebAuthn BeginDiscoverableLogin: %v", err)
		jsonError(w, http.StatusInternalServerError, "could not start passkey sign-in")
		return
	}
	cid, err := a.mfa.putWA(waPending{kind: "passkey", session: *sd})
	if err != nil {
		jsonError(w, http.StatusServiceUnavailable, "too many sign-ins in progress — try again shortly")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"challengeId": cid, "options": assertion})
}

func (a *authHandlers) passkeyFinish(w http.ResponseWriter, r *http.Request) {
	if a.oidc != nil && a.oidc.localLoginDisabled() {
		jsonError(w, http.StatusForbidden, "local login is disabled; use single sign-on")
		return
	}
	if !a.rateLimitIP(w, r, "passkey", 20, 10) {
		return
	}
	if !sameOrigin(r) {
		jsonError(w, http.StatusForbidden, "cross-origin request rejected")
		return
	}
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		jsonError(w, http.StatusUnsupportedMediaType, "expected application/json")
		return
	}
	p, ok := a.mfa.takeWA(r.URL.Query().Get("cid"), "passkey")
	if !ok {
		jsonError(w, http.StatusUnauthorized, "challenge expired — try again")
		return
	}
	wa, err := a.webAuthnFor(r)
	if err != nil {
		jsonError(w, http.StatusBadRequest, err.Error())
		return
	}
	var resolved db.User
	handler := func(_, userHandle []byte) (webauthn.User, error) {
		u, err := a.db.UserByWebAuthnHandle(userHandle)
		if err != nil {
			return nil, err
		}
		resolved = u
		return a.loadWAUser(u.ID, u.Username)
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxAuthBody)
	_, cred, err := wa.FinishPasskeyLogin(handler, p.session, r)
	if err != nil || resolved.ID == 0 {
		jsonError(w, http.StatusUnauthorized, "passkey sign-in failed")
		return
	}
	if cred.Authenticator.CloneWarning {
		log.Printf("SECURITY: WebAuthn CloneWarning for user %q during passkey login", resolved.Username)
		jsonError(w, http.StatusUnauthorized, "authenticator clone detected — sign in with password and contact your admin")
		return
	}
	prfBundle, err := a.db.WebAuthnKeyUsed(resolved.ID, cred)
	if err != nil {
		log.Printf("Updating passkey usage for %s: %v", resolved.Username, err)
	}
	if c, err := r.Cookie(sessionCookie); err == nil && c.Value != "" {
		_ = a.db.DeleteSession(c.Value)
	}
	token, err := a.db.CreateSessionWithMethod(resolved.ID, r.UserAgent(), db.AuthPasskey)
	if err != nil {
		log.Printf("Creating session for %s: %v", resolved.Username, err)
		jsonError(w, http.StatusInternalServerError, "internal error")
		return
	}
	a.enforceSingleSession(resolved.ID, token)
	keys, err := a.db.Keys(resolved.ID)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, "internal error")
		return
	}
	a.setSessionCookie(w, r, token)
	writeJSON(w, http.StatusOK, map[string]any{
		"username":  resolved.Username,
		"keyId":     keys.KeyID,
		"prfBundle": prfBundle,
	})
}

// ── Authenticated MFA management (Settings → Security) ──────────────────────

func (a *authHandlers) mfaStatus(w http.ResponseWriter, r *http.Request) {
	s, ok := sessionFrom(r)
	if !ok {
		jsonError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	st, err := a.db.MFA(s.ID)
	if err != nil {
		log.Printf("Loading MFA status for %s: %v", s.Username, err)
		jsonError(w, http.StatusInternalServerError, "internal error")
		return
	}
	writeJSON(w, http.StatusOK, struct {
		db.MFAStatus
		PasskeysAvailable bool   `json:"passkeysAvailable"`
		QuickTunnel       bool   `json:"quickTunnel"`
		Domain            string `json:"domain,omitempty"`
		// Required: the server requires MFA and this account has none.
		Required bool `json:"required,omitempty"`
	}{
		Required:          !st.Enabled() && a.mfaMissing(s),
		MFAStatus:         st,
		PasskeysAvailable: a.passkeysAvailable(r),
		QuickTunnel:       a.quickTunnel && !a.passkeysAvailable(r),
		Domain:            a.domain,
	})
}

func (a *authHandlers) stepUp(w http.ResponseWriter, r *http.Request, userID int64, authKey string) bool {
	if !a.rateLimitIP(w, r, "stepup", 20, 10) {
		return false
	}
	key := fmt.Sprintf("stepup:%d", userID)
	if !a.checkBackoff(w, key) {
		return false
	}
	release, ok := a.acquireBcrypt(w, r)
	if !ok {
		return false
	}
	err := a.db.VerifyAuth(userID, authKey)
	release()
	if errors.Is(err, db.ErrBadCredentials) {
		a.limiter.recordFail(key)
		jsonError(w, http.StatusBadRequest, "password is wrong")
		return false
	}
	if err != nil {
		log.Printf("Step-up verification failed: %v", err)
		jsonError(w, http.StatusInternalServerError, "verification failed")
		return false
	}
	a.limiter.resetFail(key)
	return true
}

func (a *authHandlers) totpBegin(w http.ResponseWriter, r *http.Request) {
	s, _, ok := a.session(w, r)
	if !ok {
		return
	}
	var in struct {
		Auth string `json:"auth"`
	}
	if !readJSON(w, r, &in) || !a.stepUp(w, r, s.ID, in.Auth) {
		return
	}
	secret, err := db.NewTOTPSecret()
	if err != nil {
		jsonError(w, http.StatusInternalServerError, "internal error")
		return
	}
	uri := db.TOTPURI(secret, s.Username)
	svg, err := qrSVG(uri)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, "internal error")
		return
	}
	a.mfa.putTOTP(s.ID, secret)
	writeJSON(w, http.StatusOK, map[string]string{
		"secret": secret,
		"uri":    uri,
		"qr":     svg,
	})
}

func (a *authHandlers) totpFinish(w http.ResponseWriter, r *http.Request) {
	s, token, ok := a.session(w, r)
	if !ok {
		return
	}
	var in struct {
		Code string `json:"code"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	secret, ok := a.mfa.beginTOTPAttempt(s.ID)
	if !ok {
		jsonError(w, http.StatusBadRequest, "setup expired — start again")
		return
	}
	step, valid := db.CheckTOTP(secret, in.Code, time.Now(), 0)
	if !valid {
		jsonError(w, http.StatusBadRequest, "that 6-digit code doesn't match — check your authenticator app")
		return
	}
	prev, err := a.db.MFA(s.ID)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, "internal error")
		return
	}
	if err := a.db.SetTOTP(s.ID, secret, step); err != nil {
		log.Printf("Saving TOTP for %s: %v", s.Username, err)
		jsonError(w, http.StatusInternalServerError, "saving authenticator failed")
		return
	}
	a.mfa.clearTOTP(s.ID)
	a.revokeOtherAccess(s.ID, token)
	var codes []string
	if !prev.Enabled() || prev.RecoveryLeft == 0 {
		codes, _ = a.db.NewMFARecoveryCodes(s.ID)
	}
	writeJSON(w, http.StatusOK, map[string]any{"recoveryCodes": codes})
}

func (a *authHandlers) totpDelete(w http.ResponseWriter, r *http.Request) {
	s, token, ok := a.session(w, r)
	if !ok {
		return
	}
	var in struct {
		Auth string `json:"auth"`
	}
	if !readJSON(w, r, &in) || !a.stepUp(w, r, s.ID, in.Auth) {
		return
	}
	if err := a.db.DeleteTOTP(s.ID); err != nil {
		log.Printf("Deleting TOTP for %s: %v", s.Username, err)
		jsonError(w, http.StatusInternalServerError, "removing authenticator failed")
		return
	}
	a.revokeOtherAccess(s.ID, token)
	w.WriteHeader(http.StatusNoContent)
}

func (a *authHandlers) regenBackupCodes(w http.ResponseWriter, r *http.Request) {
	s, _, ok := a.session(w, r)
	if !ok {
		return
	}
	var in struct {
		Auth string `json:"auth"`
	}
	if !readJSON(w, r, &in) || !a.stepUp(w, r, s.ID, in.Auth) {
		return
	}
	st, err := a.db.MFA(s.ID)
	if err != nil || !st.Enabled() {
		jsonError(w, http.StatusBadRequest, "enable an authenticator app or security key first")
		return
	}
	codes, err := a.db.NewMFARecoveryCodes(s.ID)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, "generating backup codes failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"recoveryCodes": codes})
}

func (a *authHandlers) webAuthnRegBegin(w http.ResponseWriter, r *http.Request) {
	s, _, ok := a.session(w, r)
	if !ok {
		return
	}
	var in struct {
		Auth string `json:"auth"`
		Name string `json:"name"`
	}
	if !readJSON(w, r, &in) || !a.stepUp(w, r, s.ID, in.Auth) {
		return
	}
	wa, err := a.webAuthnFor(r)
	if err != nil {
		jsonError(w, http.StatusBadRequest, err.Error())
		return
	}
	wu, err := a.loadWAUser(s.ID, s.Username)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, "internal error")
		return
	}
	excl := make([]protocol.CredentialDescriptor, len(wu.creds))
	for i, c := range wu.creds {
		excl[i] = c.Descriptor()
	}
	creation, sd, err := wa.BeginRegistration(
		wu,
		webauthn.WithExclusions(excl),
		webauthn.WithAuthenticatorSelection(protocol.AuthenticatorSelection{
			ResidentKey:      protocol.ResidentKeyRequirementPreferred,
			UserVerification: protocol.VerificationPreferred,
		}),
		webauthn.WithExtensions(
			webauthn.WithExtensionPRF(protocol.PRFValues{First: prfSaltBytes}),
			webauthn.WithExtensionCredProps(),
		),
	)
	if err != nil {
		log.Printf("WebAuthn BeginRegistration for %s: %v", s.Username, err)
		jsonError(w, http.StatusInternalServerError, "could not start passkey registration")
		return
	}
	cid, err := a.mfa.putWA(waPending{kind: "reg", userID: s.ID, keyName: in.Name, session: *sd})
	if err != nil {
		jsonError(w, http.StatusInternalServerError, "internal error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"challengeId": cid, "options": creation})
}

func (a *authHandlers) webAuthnRegFinish(w http.ResponseWriter, r *http.Request) {
	s, token, ok := a.session(w, r)
	if !ok {
		return
	}
	p, ok := a.mfa.takeWA(r.URL.Query().Get("cid"), "reg")
	if !ok || p.userID != s.ID {
		jsonError(w, http.StatusBadRequest, "registration expired — try again")
		return
	}
	wa, err := a.webAuthnFor(r)
	if err != nil {
		jsonError(w, http.StatusBadRequest, err.Error())
		return
	}
	wu, err := a.loadWAUser(s.ID, s.Username)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, "internal error")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxAuthBody)
	cred, err := wa.FinishRegistration(wu, p.session, r)
	if err != nil {
		log.Printf("WebAuthn FinishRegistration for %s: %v", s.Username, err)
		jsonError(w, http.StatusBadRequest, "passkey registration failed")
		return
	}
	prev, err := a.db.MFA(s.ID)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, "internal error")
		return
	}
	prfBundle := strings.TrimSpace(r.Header.Get("X-PRF-Bundle"))
	key, err := a.db.AddWebAuthnKey(s.ID, p.keyName, cred, prfBundle)
	if err != nil {
		if errors.Is(err, db.ErrBadProfile) || errors.Is(err, db.ErrBadAccount) {
			jsonError(w, http.StatusBadRequest, err.Error())
			return
		}
		log.Printf("Saving WebAuthn key for %s: %v", s.Username, err)
		jsonError(w, http.StatusInternalServerError, "saving key failed")
		return
	}
	a.revokeOtherAccess(s.ID, token)
	var codes []string
	if !prev.Enabled() || prev.RecoveryLeft == 0 {
		codes, _ = a.db.NewMFARecoveryCodes(s.ID)
	}
	writeJSON(w, http.StatusOK, map[string]any{"key": key, "recoveryCodes": codes})
}

// webAuthnSetPRF saves a PRF-wrapped E2E key bundle for a newly registered
// hardware security key that only evaluates PRF during an assertion ceremony.
func (a *authHandlers) webAuthnSetPRF(w http.ResponseWriter, r *http.Request) {
	s, _, ok := a.session(w, r)
	if !ok {
		return
	}
	var in struct {
		CredentialID protocol.URLEncodedBase64 `json:"credentialId"`
		PRFBundle    string                    `json:"prfBundle"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if err := a.db.SetWebAuthnPRFBundle(s.ID, []byte(in.CredentialID), in.PRFBundle); err != nil {
		accountError(w, "Saving passkey bundle", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *authHandlers) webAuthnDelete(w http.ResponseWriter, r *http.Request) {
	s, token, ok := a.session(w, r)
	if !ok {
		return
	}
	var in struct {
		Auth string `json:"auth"`
		ID   int64  `json:"id"`
	}
	if !readJSON(w, r, &in) || !a.stepUp(w, r, s.ID, in.Auth) {
		return
	}
	if err := a.db.DeleteWebAuthnKey(s.ID, in.ID); err != nil {
		if errors.Is(err, db.ErrNotFound) {
			jsonError(w, http.StatusNotFound, "key not found")
			return
		}
		log.Printf("Deleting WebAuthn key for %s: %v", s.Username, err)
		jsonError(w, http.StatusInternalServerError, "removing key failed")
		return
	}
	a.revokeOtherAccess(s.ID, token)
	w.WriteHeader(http.StatusNoContent)
}
