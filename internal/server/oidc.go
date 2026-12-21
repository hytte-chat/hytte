package server

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"hyttechat.com/hytte/internal/db"
	"hyttechat.com/hytte/internal/oidc"
)

const (
	cfgOIDCEnabled      = "oidc.enabled"
	cfgOIDCIssuer       = "oidc.issuer"
	cfgOIDCClientID     = "oidc.client_id"
	cfgOIDCClientSecret = "oidc.client_secret"
	cfgOIDCScopes       = "oidc.scopes"
	cfgOIDCButtonLabel  = "oidc.button_label"
	cfgOIDCAutoRegister = "oidc.auto_register"
	cfgOIDCDisableLocal = "oidc.disable_local"
	cfgOIDCAdminClaim   = "oidc.admin_claim"
	cfgOIDCAdminValue   = "oidc.admin_value"
	cfgOIDCTrustIdPMFA  = "oidc.trust_idp_mfa"

	oidcCookieName     = "hytte-oidc"
	hostOIDCCookieName = "__Host-hytte-oidc"
	oidcFlowTTL        = 10 * time.Minute
)

// oidcStore merges CLI/env defaults with owner-configured DB overrides.
type oidcStore struct {
	db              *db.DB
	defaults        oidc.Config
	allowLocalForce bool // --allow-local-login escape hatch
	client          *oidc.Client
}

func newOIDCStore(database *db.DB, defaults oidc.Config, allowLocalForce bool) *oidcStore {
	defaults.Issuer = strings.TrimRight(strings.TrimSpace(defaults.Issuer), "/")
	defaults.ClientID = strings.TrimSpace(defaults.ClientID)
	defaults.Scopes = strings.TrimSpace(defaults.Scopes)
	defaults.ButtonLabel = strings.TrimSpace(defaults.ButtonLabel)
	defaults.AdminClaim = strings.TrimSpace(defaults.AdminClaim)
	defaults.AdminValue = strings.TrimSpace(defaults.AdminValue)
	return &oidcStore{
		db:              database,
		defaults:        defaults,
		allowLocalForce: allowLocalForce,
		client:          oidc.NewClient(nil),
	}
}

// oidcView is the safe admin representation (never returns clientSecret).
type oidcView struct {
	Enabled           bool   `json:"enabled"`
	Configured        bool   `json:"configured"`
	Issuer            string `json:"issuer"`
	ClientID          string `json:"clientId"`
	HasClientSecret   bool   `json:"hasClientSecret"`
	Scopes            string `json:"scopes"`
	ButtonLabel       string `json:"buttonLabel"`
	AutoRegister      bool   `json:"autoRegister"`
	DisableLocalLogin bool   `json:"disableLocalLogin"`
	AdminClaim        string `json:"adminClaim"`
	AdminValue        string `json:"adminValue"`
	TrustIdPMFA       bool   `json:"trustIdpMfa"`
}

type oidcInput struct {
	Enabled           bool   `json:"enabled"`
	Issuer            string `json:"issuer"`
	ClientID          string `json:"clientId"`
	ClientSecret      string `json:"clientSecret"`
	ClearSecret       bool   `json:"clearSecret"`
	Scopes            string `json:"scopes"`
	ButtonLabel       string `json:"buttonLabel"`
	AutoRegister      bool   `json:"autoRegister"`
	DisableLocalLogin bool   `json:"disableLocalLogin"`
	AdminClaim        string `json:"adminClaim"`
	AdminValue        string `json:"adminValue"`
	TrustIdPMFA       bool   `json:"trustIdpMfa"`
	Auth              string `json:"auth"`
}

func (o *oidcStore) get() oidc.Config {
	out := o.defaults
	stored, err := o.db.ConfigAll()
	if err != nil {
		log.Printf("Loading OIDC config: %v", err)
		return out
	}
	if v, ok := stored[cfgOIDCEnabled]; ok {
		out.Enabled = v == "on"
	}
	if v, ok := stored[cfgOIDCIssuer]; ok {
		out.Issuer = v
	}
	if v, ok := stored[cfgOIDCClientID]; ok {
		out.ClientID = v
	}
	if v, ok := stored[cfgOIDCClientSecret]; ok {
		out.ClientSecret = v
	}
	if v, ok := stored[cfgOIDCScopes]; ok {
		out.Scopes = v
	}
	if v, ok := stored[cfgOIDCButtonLabel]; ok {
		out.ButtonLabel = v
	}
	if v, ok := stored[cfgOIDCAutoRegister]; ok {
		out.AutoRegister = v == "on"
	}
	if v, ok := stored[cfgOIDCDisableLocal]; ok {
		out.DisableLocalLogin = v == "on"
	}
	if v, ok := stored[cfgOIDCAdminClaim]; ok {
		out.AdminClaim = v
	}
	if v, ok := stored[cfgOIDCAdminValue]; ok {
		out.AdminValue = v
	}
	if v, ok := stored[cfgOIDCTrustIdPMFA]; ok {
		out.TrustIdPMFA = v == "on"
	}
	if o.allowLocalForce {
		out.DisableLocalLogin = false
	}
	return out
}

func (o *oidcStore) configured() bool {
	return o != nil && o.get().Configured()
}

func (o *oidcStore) localLoginDisabled() bool {
	if o == nil || o.allowLocalForce {
		return false
	}
	c := o.get()
	return c.Configured() && c.DisableLocalLogin
}

func (o *oidcStore) view() oidcView {
	c := o.get()
	return oidcView{
		Enabled:           c.Enabled,
		Configured:        c.Configured(),
		Issuer:            c.Issuer,
		ClientID:          c.ClientID,
		HasClientSecret:   c.ClientSecret != "",
		Scopes:            c.EffectiveScopes(),
		ButtonLabel:       c.EffectiveButtonLabel(),
		AutoRegister:      c.AutoRegister,
		DisableLocalLogin: c.DisableLocalLogin,
		AdminClaim:        c.AdminClaim,
		AdminValue:        c.AdminValue,
		TrustIdPMFA:       c.TrustIdPMFA,
	}
}

func (o *oidcStore) set(in oidcInput) error {
	issuer, err := oidc.ValidateIssuer(in.Issuer)
	if err != nil {
		return err
	}
	clientID := strings.TrimSpace(in.ClientID)
	scopes := strings.TrimSpace(in.Scopes)
	label := strings.TrimSpace(in.ButtonLabel)
	adminClaim := strings.TrimSpace(in.AdminClaim)
	adminValue := strings.TrimSpace(in.AdminValue)
	if len(clientID) > 256 || hasCRLF(clientID) {
		return fmt.Errorf("%w: invalid client ID", oidc.ErrBadConfig)
	}
	if len(in.ClientSecret) > 512 || hasCRLF(in.ClientSecret) {
		return fmt.Errorf("%w: invalid client secret", oidc.ErrBadConfig)
	}
	if len(scopes) > 256 || hasCRLF(scopes) {
		return fmt.Errorf("%w: invalid scopes", oidc.ErrBadConfig)
	}
	if len(label) > 64 || hasCRLF(label) {
		return fmt.Errorf("%w: invalid button label", oidc.ErrBadConfig)
	}
	if len(adminClaim) > 128 || len(adminValue) > 128 || hasCRLF(adminClaim) || hasCRLF(adminValue) {
		return fmt.Errorf("%w: invalid admin claim mapping", oidc.ErrBadConfig)
	}
	if in.Enabled && (issuer == "" || clientID == "") {
		return fmt.Errorf("%w: issuer URL and client ID are required when OIDC is enabled", oidc.ErrBadConfig)
	}

	cur := o.get()
	secret := cur.ClientSecret
	if in.ClearSecret {
		secret = ""
	} else if in.ClientSecret != "" {
		secret = in.ClientSecret
	}

	boolVal := func(b bool) string {
		if b {
			return "on"
		}
		return "off"
	}
	pairs := map[string]string{
		cfgOIDCEnabled:      boolVal(in.Enabled),
		cfgOIDCIssuer:       issuer,
		cfgOIDCClientID:     clientID,
		cfgOIDCClientSecret: secret,
		cfgOIDCScopes:       scopes,
		cfgOIDCButtonLabel:  label,
		cfgOIDCAutoRegister: boolVal(in.AutoRegister),
		cfgOIDCDisableLocal: boolVal(in.DisableLocalLogin),
		cfgOIDCAdminClaim:   adminClaim,
		cfgOIDCAdminValue:   adminValue,
		cfgOIDCTrustIdPMFA:  boolVal(in.TrustIdPMFA),
	}
	for k, v := range pairs {
		if err := o.db.ConfigSet(k, v); err != nil {
			return err
		}
	}
	return nil
}

// ── OIDC HTTP Flow ──────────────────────────────────────────────────────────

type oidcStateCookie struct {
	State    string `json:"s"`
	Nonce    string `json:"n"`
	Verifier string `json:"v"`
	Mode     string `json:"m"`           // "login" | "link"
	UserID   int64  `json:"u,omitempty"` // non-zero when mode == "link"
	// SessHash binds a link flow to the step-up-verified session that
	// started it (L-1): the callback must arrive on that same session.
	SessHash string `json:"h,omitempty"`
	Exp      int64  `json:"e"`
}

func signOIDCState(secret []byte, st oidcStateCookie) (string, error) {
	raw, err := json.Marshal(st)
	if err != nil {
		return "", err
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write(raw)
	return base64.RawURLEncoding.EncodeToString(raw) + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), nil
}

func verifyOIDCState(secret []byte, cookieVal string) (oidcStateCookie, bool) {
	p1, p2, ok := strings.Cut(cookieVal, ".")
	if !ok {
		return oidcStateCookie{}, false
	}
	raw, err1 := base64.RawURLEncoding.DecodeString(p1)
	sig, err2 := base64.RawURLEncoding.DecodeString(p2)
	if err1 != nil || err2 != nil {
		return oidcStateCookie{}, false
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write(raw)
	if !hmac.Equal(sig, mac.Sum(nil)) {
		return oidcStateCookie{}, false
	}
	var st oidcStateCookie
	if json.Unmarshal(raw, &st) != nil || time.Now().Unix() > st.Exp {
		return oidcStateCookie{}, false
	}
	return st, true
}

func (a *authHandlers) oidcCookieName(r *http.Request) string {
	if a.secure(r) {
		return hostOIDCCookieName
	}
	return oidcCookieName
}

func oidcRedirectError(w http.ResponseWriter, r *http.Request, msg string) {
	http.Redirect(w, r, "/auth/login?oidc_error="+url.QueryEscape(msg), http.StatusSeeOther)
}

func (a *authHandlers) oidcStart(w http.ResponseWriter, r *http.Request, mode string, linkUserID int64) {
	if a.oidc == nil || !a.oidc.configured() {
		oidcRedirectError(w, r, "Single sign-on is not enabled on this server.")
		return
	}
	if !a.rateLimitIP(w, r, "oidc-login", 20, 10) {
		return
	}
	target, msg := a.oidcPrepare(w, r, mode, linkUserID, "")
	if msg != "" {
		oidcRedirectError(w, r, msg)
		return
	}
	http.Redirect(w, r, target, http.StatusFound)
}

// oidcPrepare sets the signed one-shot state cookie and returns the IdP
// authorization URL, or a user-facing error message.
func (a *authHandlers) oidcPrepare(w http.ResponseWriter, r *http.Request, mode string, linkUserID int64, sessHash string) (string, string) {
	cfg := a.oidc.get()
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	doc, err := a.oidc.client.Discover(ctx, cfg.Issuer, false)
	if err != nil {
		log.Printf("OIDC discovery failed for %s: %v", cfg.Issuer, err)
		return "", "Could not reach the identity provider."
	}
	state, err := db.RandomToken()
	if err != nil {
		return "", "Internal error."
	}
	nonce, err := db.RandomToken()
	if err != nil {
		return "", "Internal error."
	}
	verifier, challenge, err := oidc.NewPKCE()
	if err != nil {
		return "", "Internal error."
	}
	st := oidcStateCookie{
		State: state, Nonce: nonce, Verifier: verifier, Mode: mode, UserID: linkUserID,
		SessHash: sessHash, Exp: time.Now().Add(oidcFlowTTL).Unix(),
	}
	val, err := signOIDCState(a.oidcSecret, st)
	if err != nil {
		return "", "Internal error."
	}
	sec := a.secure(r)
	http.SetCookie(w, &http.Cookie{
		Name:     a.oidcCookieName(r),
		Value:    val,
		Path:     "/",
		MaxAge:   int(oidcFlowTTL.Seconds()),
		HttpOnly: true,
		Secure:   sec,
		SameSite: http.SameSiteLaxMode,
	})
	redirectURI := a.publicURL(r, "/auth/oidc/callback")
	target, err := oidc.AuthURL(doc, cfg, redirectURI, state, nonce, challenge)
	if err != nil {
		return "", "Invalid identity provider URL."
	}
	return target, ""
}

func (a *authHandlers) oidcLogin(w http.ResponseWriter, r *http.Request) {
	a.oidcStart(w, r, "login", 0)
}

// oidcLink starts linking an SSO identity to the signed-in account (L-1).
// It is a CSRF-protected POST that needs the password (step-up) and a fully
// signed-in session (MFA gate, no bots); the flow is bound to this session.
func (a *authHandlers) oidcLink(w http.ResponseWriter, r *http.Request) {
	s, token, ok := a.session(w, r)
	if !ok {
		return
	}
	if s.IsBot {
		jsonError(w, http.StatusForbidden, "not permitted for bot accounts")
		return
	}
	if a.oidc == nil || !a.oidc.configured() {
		jsonError(w, http.StatusBadRequest, "single sign-on is not enabled on this server")
		return
	}
	var in struct {
		Auth string `json:"auth"`
	}
	if !readJSON(w, r, &in) || !a.stepUp(w, r, s.ID, in.Auth) {
		return
	}
	target, msg := a.oidcPrepare(w, r, "link", s.ID, db.TokenHash(token))
	if msg != "" {
		jsonError(w, http.StatusBadGateway, msg)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"redirectUrl": target})
}

// ssoMFACookie carries the MFA ticket from the SSO callback to the login
// page, which completes the second factor (M-1).
const ssoMFACookie = "hytte_sso_mfa"

// oidcMFA hands the login page the pending MFA challenge of an SSO login
// (from the HttpOnly cookie set by the callback) so it can ask for the
// second factor exactly like after a password.
func (a *authHandlers) oidcMFA(w http.ResponseWriter, r *http.Request) {
	if !a.rateLimitIP(w, r, "mfa", 30, 15) {
		return
	}
	var empty struct{}
	if !preLogin(w, r, &empty) {
		return
	}
	c, err := r.Cookie(ssoMFACookie)
	http.SetCookie(w, &http.Cookie{Name: ssoMFACookie, Value: "", Path: "/auth/oidc/mfa", MaxAge: -1, HttpOnly: true, Secure: a.secure(r), SameSite: http.SameSiteLaxMode})
	if err != nil || c.Value == "" || a.mfa == nil {
		jsonError(w, http.StatusUnauthorized, "sign-in expired — use single sign-on again")
		return
	}
	u, ok := a.mfa.peekTicket(c.Value)
	if !ok {
		jsonError(w, http.StatusUnauthorized, "sign-in expired — use single sign-on again")
		return
	}
	a.mfaChallenge(w, r, u, c.Value)
}

func (a *authHandlers) oidcCallback(w http.ResponseWriter, r *http.Request) {
	if a.oidc == nil || !a.oidc.configured() {
		oidcRedirectError(w, r, "Single sign-on is not enabled.")
		return
	}
	// Always clear the one-shot OIDC state cookie.
	cName := a.oidcCookieName(r)
	c, err := r.Cookie(cName)
	http.SetCookie(w, &http.Cookie{
		Name: cName, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, Secure: a.secure(r), SameSite: http.SameSiteLaxMode,
	})
	if err != nil || c == nil {
		oidcRedirectError(w, r, "Sign-in session expired — please try again.")
		return
	}
	st, ok := verifyOIDCState(a.oidcSecret, c.Value)
	if !ok {
		oidcRedirectError(w, r, "Sign-in session expired — please try again.")
		return
	}
	if errParam := r.URL.Query().Get("error"); errParam != "" {
		desc := r.URL.Query().Get("error_description")
		if desc == "" {
			desc = errParam
		}
		oidcRedirectError(w, r, "Identity provider returned: "+desc)
		return
	}
	if r.URL.Query().Get("state") != st.State {
		oidcRedirectError(w, r, "Sign-in state mismatch — please try again.")
		return
	}
	code := r.URL.Query().Get("code")
	if code == "" {
		oidcRedirectError(w, r, "Missing authorization code.")
		return
	}

	cfg := a.oidc.get()
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	doc, err := a.oidc.client.Discover(ctx, cfg.Issuer, false)
	if err != nil {
		log.Printf("OIDC callback discovery failed: %v", err)
		oidcRedirectError(w, r, "Could not reach the identity provider.")
		return
	}
	redirectURI := a.publicURL(r, "/auth/oidc/callback")
	tok, err := a.oidc.client.Exchange(ctx, doc, cfg, code, redirectURI, st.Verifier)
	if err != nil {
		log.Printf("OIDC code exchange failed: %v", err)
		oidcRedirectError(w, r, "Authentication with the identity provider failed.")
		return
	}
	claims, err := a.oidc.client.VerifyIDToken(ctx, doc, cfg, tok.IDToken, st.Nonce, time.Now())
	if err != nil {
		log.Printf("OIDC ID token verification failed: %v", err)
		oidcRedirectError(w, r, "Could not verify the identity token.")
		return
	}

	if st.Mode == "link" {
		s, token, ok := a.currentSession(r)
		if !ok || s.IsBot || s.ID != st.UserID || st.SessHash == "" || db.TokenHash(token) != st.SessHash {
			oidcRedirectError(w, r, "Please log in again before linking SSO.")
			return
		}
		if err := a.db.LinkOIDC(claims.Issuer, claims.Subject, s.ID, claims.Email); err != nil {
			http.Redirect(w, r, "/?oidc_error="+url.QueryEscape(err.Error()), http.StatusSeeOther)
			return
		}
		// A new way into the account: end every other session and alert the
		// owner, like a password change (L-1).
		log.Printf("SECURITY: user %q linked SSO identity %s (%s)", s.Username, claims.Subject, claims.Issuer)
		a.revokeOtherAccess(s.ID, token)
		if a.securityAlert != nil {
			a.securityAlert(s.ID, "A single sign-on identity was linked to your account. Other devices were signed out.")
		}
		http.Redirect(w, r, "/?oidc=linked", http.StatusSeeOther)
		return
	}

	// Mode: login
	u, err := a.db.FindOIDCUser(claims.Issuer, claims.Subject)
	if errors.Is(err, db.ErrDisabled) {
		oidcRedirectError(w, r, "This account has been disabled by an admin.")
		return
	}
	created := false
	if errors.Is(err, db.ErrNotFound) {
		if !cfg.AutoRegister {
			oidcRedirectError(w, r, "No hytte account is linked to this SSO identity. Sign in with your password to link it in Profile, or ask an admin.")
			return
		}
		grantAdmin := claims.HasClaimValue(cfg.AdminClaim, cfg.AdminValue)
		u, err = a.db.CreateOIDCUser(claims.PreferredUsername, claims.Email, claims.Name, claims.EmailVerified, grantAdmin, claims.Issuer, claims.Subject)
		if err != nil {
			log.Printf("OIDC user creation failed: %v", err)
			oidcRedirectError(w, r, "Could not create your account.")
			return
		}
		created = true
	} else if err != nil {
		log.Printf("OIDC user lookup failed: %v", err)
		oidcRedirectError(w, r, "Internal error.")
		return
	}

	if !created && cfg.AdminClaim != "" && cfg.AdminValue != "" {
		admin, _ := a.db.IsAdmin(u.ID)
		switch want := claims.HasClaimValue(cfg.AdminClaim, cfg.AdminValue); {
		case want && !admin:
			if a.db.SetAdmin(u.ID, true) == nil && a.roleChanged != nil {
				a.roleChanged(u.ID, true)
			}
		case !want && admin:
			// The IdP is the source of truth for the admin role: revoke it
			// when the claim is gone, except for the owner and the last admin.
			if owner, _ := a.db.IsOwner(u.ID); !owner {
				if err := a.db.SetAdmin(u.ID, false); err == nil {
					log.Printf("SSO: removed admin role from %q (claim %s missing)", u.Username, cfg.AdminClaim)
					if a.roleChanged != nil {
						a.roleChanged(u.ID, false)
					}
				} else if !errors.Is(err, db.ErrLastAdmin) {
					log.Printf("SSO: removing admin role from %q: %v", u.Username, err)
				}
			}
		}
	}

	// M-1: SSO is a first factor. Locally enrolled TOTP / security keys are
	// still required unless the admin trusts the IdP's MFA.
	if !created && a.mfa != nil && !cfg.TrustIdPMFA {
		mst, err := a.db.MFA(u.ID)
		if err != nil {
			log.Printf("Loading MFA for %s: %v", u.Username, err)
			oidcRedirectError(w, r, "Internal error.")
			return
		}
		if mst.Enabled() {
			tok, err := a.mfa.newTicketFor(u, db.AuthOIDC)
			if err != nil {
				oidcRedirectError(w, r, "Internal error.")
				return
			}
			http.SetCookie(w, &http.Cookie{
				Name: ssoMFACookie, Value: tok, Path: "/auth/oidc/mfa",
				MaxAge: int(mfaChallengeTTL.Seconds()), HttpOnly: true, Secure: a.secure(r), SameSite: http.SameSiteLaxMode,
			})
			http.Redirect(w, r, "/auth/login?sso_mfa=1", http.StatusSeeOther)
			return
		}
	}

	for _, name := range []string{hostSessionCookie, sessionCookie} {
		if old, err := r.Cookie(name); err == nil && old.Value != "" {
			_ = a.db.DeleteSession(old.Value)
		}
	}
	sessTok, err := a.db.CreateSessionWithMethod(u.ID, r.UserAgent(), db.AuthOIDC)
	if err != nil {
		log.Printf("OIDC session creation failed: %v", err)
		oidcRedirectError(w, r, "Internal error.")
		return
	}
	a.enforceSingleSession(u.ID, sessTok)
	a.setSessionCookie(w, r, sessTok)
	if created && a.userChanged != nil {
		a.userChanged(u.ID)
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (a *authHandlers) oidcStatus(w http.ResponseWriter, r *http.Request) {
	s, ok := sessionFrom(r)
	if !ok {
		jsonError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	ids, err := a.db.UserOIDCIdentities(s.ID)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, "could not load SSO status")
		return
	}
	configured := a.oidc != nil && a.oidc.configured()
	label := oidc.DefaultButtonLabel
	if configured {
		label = a.oidc.get().EffectiveButtonLabel()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"configured":  configured,
		"buttonLabel": label,
		"identities":  ids,
	})
}

func (a *authHandlers) oidcUnlink(w http.ResponseWriter, r *http.Request) {
	s, _, ok := a.session(w, r)
	if !ok {
		return
	}
	var in struct {
		Issuer  string `json:"issuer"`
		Subject string `json:"subject"`
		Auth    string `json:"auth"`
	}
	if !readJSON(w, r, &in) || !a.stepUp(w, r, s.ID, in.Auth) {
		return
	}
	if err := a.db.UnlinkOIDC(s.ID, in.Issuer, in.Subject); err != nil {
		if errors.Is(err, db.ErrCannotUnlinkOnly) {
			jsonError(w, http.StatusBadRequest, err.Error())
			return
		}
		if errors.Is(err, db.ErrNotFound) {
			jsonError(w, http.StatusNotFound, "SSO identity not found")
			return
		}
		jsonError(w, http.StatusInternalServerError, "could not unlink SSO")
		return
	}
	log.Printf("SECURITY: user %q unlinked SSO identity %s (%s)", s.Username, in.Subject, in.Issuer)
	if a.securityAlert != nil {
		a.securityAlert(s.ID, "A single sign-on identity was unlinked from your account.")
	}
	w.WriteHeader(http.StatusNoContent)
}

// oidcSetupKeys lets a newly provisioned OIDC user save their client-generated
// E2E key bundle and local unlock passphrase (keeping hytte 100% E2E).
func (a *authHandlers) oidcSetupKeys(w http.ResponseWriter, r *http.Request) {
	s, _, ok := a.session(w, r)
	if !ok {
		return
	}
	var acc db.Account
	if !readJSON(w, r, &acc) {
		return
	}
	release, ok := a.acquireBcrypt(w, r)
	if !ok {
		return
	}
	kid, err := a.db.CompleteOIDCKeys(s.ID, acc)
	release()
	if err != nil {
		accountError(w, "Setting up encryption keys", err)
		return
	}
	if a.userChanged != nil {
		a.userChanged(s.ID)
	}
	writeJSON(w, http.StatusOK, map[string]any{"keyId": kid})
}
