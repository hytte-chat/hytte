// Package oidc implements OpenID Connect (OIDC) Authorization Code Flow with
// PKCE (S256), Discovery (/.well-known/openid-configuration), and JWKS ID Token
// verification using only Go's standard library. It works out of the box with
// Keycloak, Authentik, Authelia, Pocket ID, Zitadel, Okta, Entra ID, and
// Google Workspace.
package oidc

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	DefaultScopes      = "openid profile email"
	DefaultButtonLabel = "Sign in with SSO"
	maxResponseBytes   = 1 << 20 // 1 MiB cap on discovery / JWKS / token responses
	cacheTTL           = 15 * time.Minute
	clockSkew          = 2 * time.Minute
)

var (
	ErrBadConfig   = errors.New("invalid OIDC configuration")
	ErrBadToken    = errors.New("invalid OIDC ID token")
	ErrDiscovery   = errors.New("OIDC discovery failed")
	ErrTokenExch   = errors.New("OIDC code exchange failed")
	ErrKeyNotFound = errors.New("signing key not found in JWKS")
)

// Config holds OIDC provider settings. ClientSecret is optional (public PKCE
// clients work with an empty secret).
type Config struct {
	Enabled           bool   `json:"enabled"`
	Issuer            string `json:"issuer"`
	ClientID          string `json:"clientId"`
	ClientSecret      string `json:"clientSecret,omitempty"`
	Scopes            string `json:"scopes"`
	ButtonLabel       string `json:"buttonLabel"`
	AutoRegister      bool   `json:"autoRegister"`
	DisableLocalLogin bool   `json:"disableLocalLogin"`
	AdminClaim        string `json:"adminClaim"`
	AdminValue        string `json:"adminValue"`
	TrustIdPMFA       bool   `json:"trustIdpMfa"`
}

// Configured reports whether OIDC is enabled and has the required fields.
func (c Config) Configured() bool {
	return c.Enabled && strings.TrimSpace(c.Issuer) != "" && strings.TrimSpace(c.ClientID) != ""
}

// EffectiveScopes returns configured scopes or DefaultScopes.
func (c Config) EffectiveScopes() string {
	s := strings.TrimSpace(c.Scopes)
	if s == "" {
		return DefaultScopes
	}
	return s
}

// EffectiveButtonLabel returns configured button label or DefaultButtonLabel.
func (c Config) EffectiveButtonLabel() string {
	s := strings.TrimSpace(c.ButtonLabel)
	if s == "" {
		return DefaultButtonLabel
	}
	return s
}

// ValidateIssuer checks that issuer is a valid http(s) URL without fragments
// or query strings (HTTPS required except localhost for local dev/tests).
func ValidateIssuer(raw string) (string, error) {
	s := strings.TrimRight(strings.TrimSpace(raw), "/")
	if s == "" {
		return "", nil
	}
	if len(s) > 512 || strings.ContainsAny(s, " \t\r\n") {
		return "", fmt.Errorf("%w: invalid issuer URL", ErrBadConfig)
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("%w: issuer must be a clean URL (e.g. https://idp.example.com/realms/team)", ErrBadConfig)
	}
	host := strings.ToLower(u.Hostname())
	local := host == "localhost" || host == "127.0.0.1" || host == "::1"
	if u.Scheme != "https" && !(u.Scheme == "http" && local) {
		return "", fmt.Errorf("%w: issuer must use https://", ErrBadConfig)
	}
	return s, nil
}

// Discovery holds the provider metadata from /.well-known/openid-configuration.
type Discovery struct {
	Issuer                string `json:"issuer"`
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
	JWKSURI               string `json:"jwks_uri"`
	UserinfoEndpoint      string `json:"userinfo_endpoint,omitempty"`
}

// Claims holds the verified user claims from an OIDC ID Token.
type Claims struct {
	Issuer            string
	Subject           string
	PreferredUsername string
	Email             string
	EmailVerified     bool
	Name              string
	Raw               map[string]any
}

// HasClaimValue checks whether claimPath (supporting dot-separated paths like
// "realm_access.roles" for Keycloak or flat claims like "groups") contains want.
func (c Claims) HasClaimValue(claimPath, want string) bool {
	claimPath = strings.TrimSpace(claimPath)
	want = strings.TrimSpace(want)
	if claimPath == "" || want == "" || c.Raw == nil {
		return false
	}
	var cur any = c.Raw
	for _, part := range strings.Split(claimPath, ".") {
		m, ok := cur.(map[string]any)
		if !ok {
			return false
		}
		cur, ok = m[part]
		if !ok {
			return false
		}
	}
	switch v := cur.(type) {
	case string:
		return v == want
	case []any:
		for _, item := range v {
			if s, ok := item.(string); ok && s == want {
				return true
			}
		}
	}
	return false
}

// NewPKCE generates a 32-byte random code_verifier and its S256 code_challenge.
func NewPKCE() (verifier, challenge string, err error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", "", err
	}
	verifier = base64.RawURLEncoding.EncodeToString(b)
	sum := sha256.Sum256([]byte(verifier))
	challenge = base64.RawURLEncoding.EncodeToString(sum[:])
	return verifier, challenge, nil
}

// Client caches OIDC Discovery documents and JWKS per issuer.
type Client struct {
	HTTP *http.Client

	mu        sync.RWMutex
	discCache map[string]cachedDisc
	jwksCache map[string]cachedJWKS
}

type cachedDisc struct {
	doc Discovery
	exp time.Time
}

type cachedJWKS struct {
	keys []jwkKey
	exp  time.Time
}

// NewClient creates an OIDC Client with sensible timeouts. The default
// HTTP client never connects to link-local (cloud metadata such as
// 169.254.169.254), unspecified or multicast addresses, even after DNS
// resolution or a redirect. Private and loopback addresses stay allowed:
// identity providers often run on the LAN or the same host.
func NewClient(hc *http.Client) *Client {
	if hc == nil {
		dialer := &net.Dialer{Timeout: 10 * time.Second, Control: guardDial}
		tr := http.DefaultTransport.(*http.Transport).Clone()
		tr.Proxy = nil
		tr.DialContext = dialer.DialContext
		hc = &http.Client{Timeout: 10 * time.Second, Transport: tr}
	}
	return &Client{
		HTTP:      hc,
		discCache: map[string]cachedDisc{},
		jwksCache: map[string]cachedJWKS{},
	}
}

// Discover fetches (or returns cached) OIDC discovery metadata for issuer.
func (c *Client) Discover(ctx context.Context, issuer string, forceRefresh bool) (Discovery, error) {
	issuer, err := ValidateIssuer(issuer)
	if err != nil || issuer == "" {
		return Discovery{}, fmt.Errorf("%w: invalid issuer", ErrDiscovery)
	}
	if !forceRefresh {
		c.mu.RLock()
		if hit, ok := c.discCache[issuer]; ok && time.Now().Before(hit.exp) {
			c.mu.RUnlock()
			return hit.doc, nil
		}
		c.mu.RUnlock()
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, issuer+"/.well-known/openid-configuration", nil)
	if err != nil {
		return Discovery{}, fmt.Errorf("%w: %v", ErrDiscovery, err)
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return Discovery{}, fmt.Errorf("%w: %v", ErrDiscovery, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Discovery{}, fmt.Errorf("%w: HTTP %d", ErrDiscovery, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return Discovery{}, fmt.Errorf("%w: %v", ErrDiscovery, err)
	}
	var doc Discovery
	if err := json.Unmarshal(body, &doc); err != nil {
		return Discovery{}, fmt.Errorf("%w: invalid JSON", ErrDiscovery)
	}
	if strings.TrimRight(doc.Issuer, "/") != issuer {
		return Discovery{}, fmt.Errorf("%w: issuer mismatch (%q != %q)", ErrDiscovery, doc.Issuer, issuer)
	}
	if doc.AuthorizationEndpoint == "" || doc.TokenEndpoint == "" || doc.JWKSURI == "" {
		return Discovery{}, fmt.Errorf("%w: missing required endpoints", ErrDiscovery)
	}
	for _, e := range []string{doc.AuthorizationEndpoint, doc.TokenEndpoint, doc.JWKSURI} {
		if err := validateEndpoint(e); err != nil {
			return Discovery{}, fmt.Errorf("%w: %v", ErrDiscovery, err)
		}
	}
	c.mu.Lock()
	c.discCache[issuer] = cachedDisc{doc: doc, exp: time.Now().Add(cacheTTL)}
	c.mu.Unlock()
	return doc, nil
}

// AuthURL builds the authorization redirect URL for Authorization Code + PKCE.
func AuthURL(doc Discovery, cfg Config, redirectURI, state, nonce, challenge string) (string, error) {
	u, err := url.Parse(doc.AuthorizationEndpoint)
	if err != nil {
		return "", err
	}
	q := u.Query()
	q.Set("response_type", "code")
	q.Set("client_id", cfg.ClientID)
	q.Set("redirect_uri", redirectURI)
	q.Set("scope", cfg.EffectiveScopes())
	q.Set("state", state)
	q.Set("nonce", nonce)
	q.Set("code_challenge", challenge)
	q.Set("code_challenge_method", "S256")
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// TokenResponse holds the relevant fields from the OIDC token endpoint.
type TokenResponse struct {
	IDToken     string `json:"id_token"`
	AccessToken string `json:"access_token"`
	TokenType   string `json:"token_type"`
}

// Exchange exchanges an authorization code + PKCE verifier for tokens.
func (c *Client) Exchange(ctx context.Context, doc Discovery, cfg Config, code, redirectURI, verifier string) (TokenResponse, error) {
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {redirectURI},
		"client_id":     {cfg.ClientID},
		"code_verifier": {verifier},
	}
	if cfg.ClientSecret != "" {
		form.Set("client_secret", cfg.ClientSecret)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, doc.TokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return TokenResponse{}, fmt.Errorf("%w: %v", ErrTokenExch, err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return TokenResponse{}, fmt.Errorf("%w: %v", ErrTokenExch, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return TokenResponse{}, fmt.Errorf("%w: %v", ErrTokenExch, err)
	}
	if resp.StatusCode != http.StatusOK {
		return TokenResponse{}, fmt.Errorf("%w: HTTP %d", ErrTokenExch, resp.StatusCode)
	}
	var tok TokenResponse
	if err := json.Unmarshal(body, &tok); err != nil || tok.IDToken == "" {
		return TokenResponse{}, fmt.Errorf("%w: missing id_token", ErrTokenExch)
	}
	return tok, nil
}

// VerifyIDToken validates the JWT signature against the provider's JWKS and
// verifies standard OIDC claims (iss, aud, exp, nbf, nonce, sub).
func (c *Client) VerifyIDToken(ctx context.Context, doc Discovery, cfg Config, rawJWT, expectedNonce string, now time.Time) (Claims, error) {
	parts := strings.Split(rawJWT, ".")
	if len(parts) != 3 {
		return Claims{}, fmt.Errorf("%w: malformed JWT", ErrBadToken)
	}
	hdrBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return Claims{}, fmt.Errorf("%w: bad header encoding", ErrBadToken)
	}
	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return Claims{}, fmt.Errorf("%w: bad payload encoding", ErrBadToken)
	}
	sigBytes, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return Claims{}, fmt.Errorf("%w: bad signature encoding", ErrBadToken)
	}
	var hdr struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if err := json.Unmarshal(hdrBytes, &hdr); err != nil {
		return Claims{}, fmt.Errorf("%w: bad header JSON", ErrBadToken)
	}
	if !allowedAlg(hdr.Alg) {
		return Claims{}, fmt.Errorf("%w: unsupported alg %q", ErrBadToken, hdr.Alg)
	}

	signingInput := []byte(parts[0] + "." + parts[1])
	if err := c.verifyJWSSig(ctx, doc.JWKSURI, hdr.Alg, hdr.Kid, signingInput, sigBytes); err != nil {
		return Claims{}, err
	}

	var raw map[string]any
	if err := json.Unmarshal(payloadBytes, &raw); err != nil {
		return Claims{}, fmt.Errorf("%w: bad claims JSON", ErrBadToken)
	}

	iss, _ := raw["iss"].(string)
	if strings.TrimRight(iss, "/") != strings.TrimRight(doc.Issuer, "/") {
		return Claims{}, fmt.Errorf("%w: issuer mismatch", ErrBadToken)
	}
	if !audContains(raw["aud"], cfg.ClientID) {
		return Claims{}, fmt.Errorf("%w: audience mismatch", ErrBadToken)
	}
	sub, _ := raw["sub"].(string)
	if sub == "" || len(sub) > 255 {
		return Claims{}, fmt.Errorf("%w: missing subject", ErrBadToken)
	}
	nonce, _ := raw["nonce"].(string)
	if expectedNonce == "" || nonce != expectedNonce {
		return Claims{}, fmt.Errorf("%w: nonce mismatch", ErrBadToken)
	}
	exp, ok := numClaim(raw["exp"])
	if !ok || now.Unix() > exp+int64(clockSkew.Seconds()) {
		return Claims{}, fmt.Errorf("%w: token expired", ErrBadToken)
	}
	if nbf, ok := numClaim(raw["nbf"]); ok && now.Unix() < nbf-int64(clockSkew.Seconds()) {
		return Claims{}, fmt.Errorf("%w: token not yet valid", ErrBadToken)
	}

	out := Claims{
		Issuer:            strings.TrimRight(iss, "/"),
		Subject:           sub,
		PreferredUsername: strClaim(raw["preferred_username"]),
		Email:             strClaim(raw["email"]),
		Name:              strClaim(raw["name"]),
		Raw:               raw,
	}
	if ev, ok := raw["email_verified"].(bool); ok {
		out.EmailVerified = ev
	}
	return out, nil
}

// FetchJWKSCount fetches the provider's JWKS and returns the number of keys
// (used by the Admin "Test Discovery" button).
func (c *Client) FetchJWKSCount(ctx context.Context, jwksURI string) (int, error) {
	keys, err := c.getJWKS(ctx, jwksURI, true)
	if err != nil {
		return 0, err
	}
	return len(keys), nil
}

// ── JWS / JWKS internals ────────────────────────────────────────────────────

type jwkKey struct {
	Kty string `json:"kty"`
	Use string `json:"use"`
	Kid string `json:"kid"`
	Alg string `json:"alg"`
	// RSA
	N string `json:"n"`
	E string `json:"e"`
	// EC / OKP
	Crv string `json:"crv"`
	X   string `json:"x"`
	Y   string `json:"y"`
}

func (c *Client) getJWKS(ctx context.Context, jwksURI string, force bool) ([]jwkKey, error) {
	if !force {
		c.mu.RLock()
		if hit, ok := c.jwksCache[jwksURI]; ok && time.Now().Before(hit.exp) {
			c.mu.RUnlock()
			return hit.keys, nil
		}
		c.mu.RUnlock()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, jwksURI, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("JWKS HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return nil, err
	}
	var set struct {
		Keys []jwkKey `json:"keys"`
	}
	if err := json.Unmarshal(body, &set); err != nil {
		return nil, err
	}
	c.mu.Lock()
	c.jwksCache[jwksURI] = cachedJWKS{keys: set.Keys, exp: time.Now().Add(cacheTTL)}
	c.mu.Unlock()
	return set.Keys, nil
}

func (c *Client) verifyJWSSig(ctx context.Context, jwksURI, alg, kid string, signingInput, sig []byte) error {
	for attempt := 0; attempt < 2; attempt++ {
		keys, err := c.getJWKS(ctx, jwksURI, attempt == 1)
		if err != nil {
			return fmt.Errorf("%w: fetching JWKS: %v", ErrBadToken, err)
		}
		matched := false
		for _, k := range keys {
			if k.Use != "" && k.Use != "sig" {
				continue
			}
			if kid != "" && k.Kid != "" && k.Kid != kid {
				continue
			}
			if k.Alg != "" && k.Alg != alg {
				continue
			}
			pub, err := k.publicKey()
			if err != nil {
				continue
			}
			matched = true
			if verifyWithKey(alg, pub, signingInput, sig) == nil {
				return nil
			}
		}
		if matched && attempt == 0 && kid != "" {
			// Key might have rotated; retry once with a fresh JWKS fetch.
			continue
		}
		if !matched && attempt == 0 {
			continue
		}
	}
	return fmt.Errorf("%w: signature verification failed", ErrBadToken)
}

func allowedAlg(alg string) bool {
	switch alg {
	case "RS256", "RS384", "RS512", "PS256", "PS384", "PS512", "ES256", "ES384", "ES512", "EdDSA":
		return true
	}
	return false
}

func (k jwkKey) publicKey() (crypto.PublicKey, error) {
	switch k.Kty {
	case "RSA":
		nb, err := base64.RawURLEncoding.DecodeString(k.N)
		if err != nil || len(nb) < 128 {
			return nil, errors.New("bad RSA n")
		}
		eb, err := base64.RawURLEncoding.DecodeString(k.E)
		if err != nil || len(eb) == 0 || len(eb) > 8 {
			return nil, errors.New("bad RSA e")
		}
		e := 0
		for _, b := range eb {
			e = (e << 8) | int(b)
		}
		if e < 3 {
			return nil, errors.New("bad RSA e")
		}
		return &rsa.PublicKey{N: new(big.Int).SetBytes(nb), E: e}, nil

	case "EC":
		var curve elliptic.Curve
		switch k.Crv {
		case "P-256":
			curve = elliptic.P256()
		case "P-384":
			curve = elliptic.P384()
		case "P-521":
			curve = elliptic.P521()
		default:
			return nil, errors.New("unsupported EC curve")
		}
		xb, err1 := base64.RawURLEncoding.DecodeString(k.X)
		yb, err2 := base64.RawURLEncoding.DecodeString(k.Y)
		if err1 != nil || err2 != nil {
			return nil, errors.New("bad EC coords")
		}
		x := new(big.Int).SetBytes(xb)
		y := new(big.Int).SetBytes(yb)
		if !curve.IsOnCurve(x, y) {
			return nil, errors.New("EC point not on curve")
		}
		return &ecdsa.PublicKey{Curve: curve, X: x, Y: y}, nil

	case "OKP":
		if k.Crv != "Ed25519" {
			return nil, errors.New("unsupported OKP curve")
		}
		xb, err := base64.RawURLEncoding.DecodeString(k.X)
		if err != nil || len(xb) != ed25519.PublicKeySize {
			return nil, errors.New("bad Ed25519 key")
		}
		return ed25519.PublicKey(xb), nil
	}
	return nil, errors.New("unsupported kty")
}

func verifyWithKey(alg string, pub crypto.PublicKey, input, sig []byte) error {
	switch alg {
	case "RS256", "RS384", "RS512":
		rk, ok := pub.(*rsa.PublicKey)
		if !ok {
			return errors.New("wrong key type")
		}
		h, digest := hashInput(alg[2:], input)
		return rsa.VerifyPKCS1v15(rk, h, digest, sig)

	case "PS256", "PS384", "PS512":
		rk, ok := pub.(*rsa.PublicKey)
		if !ok {
			return errors.New("wrong key type")
		}
		h, digest := hashInput(alg[2:], input)
		return rsa.VerifyPSS(rk, h, digest, sig, &rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash})

	case "ES256", "ES384", "ES512":
		ek, ok := pub.(*ecdsa.PublicKey)
		if !ok {
			return errors.New("wrong key type")
		}
		keyBytes := (ek.Curve.Params().BitSize + 7) / 8
		if len(sig) != 2*keyBytes {
			return errors.New("bad ECDSA sig length")
		}
		_, digest := hashInput(alg[2:], input)
		r := new(big.Int).SetBytes(sig[:keyBytes])
		s := new(big.Int).SetBytes(sig[keyBytes:])
		if !ecdsa.Verify(ek, digest, r, s) {
			return errors.New("invalid ECDSA signature")
		}
		return nil

	case "EdDSA":
		ek, ok := pub.(ed25519.PublicKey)
		if !ok {
			return errors.New("wrong key type")
		}
		if !ed25519.Verify(ek, input, sig) {
			return errors.New("invalid EdDSA signature")
		}
		return nil
	}
	return errors.New("unsupported alg")
}

func hashInput(bits string, input []byte) (crypto.Hash, []byte) {
	var h crypto.Hash
	var hf hash.Hash
	switch bits {
	case "256":
		h, hf = crypto.SHA256, sha256.New()
	case "384":
		h, hf = crypto.SHA384, sha512.New384()
	default:
		h, hf = crypto.SHA512, sha512.New()
	}
	hf.Write(input)
	return h, hf.Sum(nil)
}

func audContains(v any, clientID string) bool {
	switch a := v.(type) {
	case string:
		return a == clientID
	case []any:
		for _, item := range a {
			if s, ok := item.(string); ok && s == clientID {
				return true
			}
		}
	}
	return false
}

func numClaim(v any) (int64, bool) {
	f, ok := v.(float64)
	if !ok {
		return 0, false
	}
	return int64(f), true
}

func strClaim(v any) string {
	s, _ := v.(string)
	return strings.TrimSpace(s)
}

// blockedIP reports addresses hytte never contacts for SSO.
func blockedIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	return !ip.IsValid() || ip.IsUnspecified() || ip.IsMulticast() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsInterfaceLocalMulticast()
}

func guardDial(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	ip, err := netip.ParseAddr(host)
	if err != nil || blockedIP(ip) {
		return fmt.Errorf("address %s not allowed", host)
	}
	return nil
}

// validateEndpoint checks a discovered endpoint like the issuer: https
// (http only on localhost) and no link-local / metadata IP literal.
func validateEndpoint(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil {
		return fmt.Errorf("invalid endpoint URL %q", raw)
	}
	host := strings.ToLower(u.Hostname())
	local := host == "localhost" || host == "127.0.0.1" || host == "::1"
	if u.Scheme != "https" && !(u.Scheme == "http" && local) {
		return fmt.Errorf("endpoint %q must use https://", raw)
	}
	if ip, err := netip.ParseAddr(host); err == nil && blockedIP(ip) {
		return fmt.Errorf("endpoint %q points to a disallowed address", raw)
	}
	return nil
}
