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
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func jsonResp(status int, v any) *http.Response {
	b, _ := json.Marshal(v)
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(string(b))),
	}
}

func b64url(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func signJWT(t *testing.T, alg, kid string, claims map[string]any, key any) string {
	t.Helper()
	hdr, _ := json.Marshal(map[string]any{"alg": alg, "typ": "JWT", "kid": kid})
	pay, _ := json.Marshal(claims)
	input := b64url(hdr) + "." + b64url(pay)
	var sig []byte
	var err error
	switch alg {
	case "RS256":
		sum := sha256.Sum256([]byte(input))
		sig, err = rsa.SignPKCS1v15(rand.Reader, key.(*rsa.PrivateKey), crypto.SHA256, sum[:])
	case "ES256":
		sum := sha256.Sum256([]byte(input))
		r, s, e := ecdsa.Sign(rand.Reader, key.(*ecdsa.PrivateKey), sum[:])
		err = e
		sig = make([]byte, 64)
		r.FillBytes(sig[:32])
		s.FillBytes(sig[32:])
	case "EdDSA":
		sig = ed25519.Sign(key.(ed25519.PrivateKey), []byte(input))
	case "none":
		sig = nil
	default:
		t.Fatalf("unsupported test alg %s", alg)
	}
	if err != nil {
		t.Fatalf("sign %s: %v", alg, err)
	}
	return input + "." + b64url(sig)
}

func rsaJWK(kid string, pub *rsa.PublicKey) map[string]any {
	eBytes := big.NewInt(int64(pub.E)).Bytes()
	return map[string]any{
		"kty": "RSA", "use": "sig", "alg": "RS256", "kid": kid,
		"n": b64url(pub.N.Bytes()), "e": b64url(eBytes),
	}
}

func ecJWK(kid string, pub *ecdsa.PublicKey) map[string]any {
	x := make([]byte, 32)
	y := make([]byte, 32)
	pub.X.FillBytes(x)
	pub.Y.FillBytes(y)
	return map[string]any{
		"kty": "EC", "use": "sig", "alg": "ES256", "crv": "P-256", "kid": kid,
		"x": b64url(x), "y": b64url(y),
	}
}

func edJWK(kid string, pub ed25519.PublicKey) map[string]any {
	return map[string]any{
		"kty": "OKP", "use": "sig", "alg": "EdDSA", "crv": "Ed25519", "kid": kid,
		"x": b64url(pub),
	}
}

func TestValidateIssuer(t *testing.T) {
	good := []string{
		"https://sso.example.com/realms/team/",
		"https://auth.example.com/application/o/hytte",
		"http://localhost:8080/realms/dev",
		"http://127.0.0.1:9000",
	}
	for _, g := range good {
		got, err := ValidateIssuer(g)
		if err != nil || strings.HasSuffix(got, "/") {
			t.Errorf("ValidateIssuer(%q) = (%q, %v)", g, got, err)
		}
	}
	bad := []string{
		"http://sso.example.com/realms/team",
		"https://sso.example.com/realms/team?foo=1",
		"https://sso.example.com/realms/team#frag",
		"ftp://sso.example.com",
		"not a url",
	}
	for _, b := range bad {
		if _, err := ValidateIssuer(b); err == nil {
			t.Errorf("ValidateIssuer(%q) expected error", b)
		}
	}
}

func TestPKCEAndAuthURL(t *testing.T) {
	v, ch, err := NewPKCE()
	if err != nil || len(v) < 40 || len(ch) < 40 {
		t.Fatalf("NewPKCE = (%q, %q, %v)", v, ch, err)
	}
	sum := sha256.Sum256([]byte(v))
	if want := b64url(sum[:]); ch != want {
		t.Fatalf("challenge = %q, want %q", ch, want)
	}
	doc := Discovery{AuthorizationEndpoint: "https://idp.example.com/auth"}
	cfg := Config{ClientID: "hytte-web"}
	raw, err := AuthURL(doc, cfg, "https://chat.example.com/auth/oidc/callback", "st1", "nc1", ch)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(raw)
	q := u.Query()
	if q.Get("client_id") != "hytte-web" || q.Get("code_challenge_method") != "S256" ||
		q.Get("code_challenge") != ch || q.Get("state") != "st1" || q.Get("nonce") != "nc1" ||
		q.Get("scope") != DefaultScopes {
		t.Fatalf("unexpected AuthURL query: %v", q)
	}
}

func TestHasClaimValue(t *testing.T) {
	cl := Claims{
		Raw: map[string]any{
			"realm_access": map[string]any{"roles": []any{"offline_access", "hytte-admin"}},
			"groups":       []any{"engineering", "admins"},
			"role":         "owner",
		},
	}
	if !cl.HasClaimValue("realm_access.roles", "hytte-admin") {
		t.Error("expected Keycloak nested role match")
	}
	if cl.HasClaimValue("realm_access.roles", "missing") {
		t.Error("unexpected nested role match")
	}
	if !cl.HasClaimValue("groups", "admins") {
		t.Error("expected flat groups match")
	}
	if !cl.HasClaimValue("role", "owner") {
		t.Error("expected scalar string match")
	}
	if cl.HasClaimValue("nonexistent.path", "x") {
		t.Error("unexpected nonexistent match")
	}
}

func TestDiscoverExchangeAndVerifyAllAlgs(t *testing.T) {
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	edPub, edPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	rsaKey2, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}

	const issuer = "https://idp.example.com/realms/cabin"
	jwksKeys := []map[string]any{
		rsaJWK("rsa-1", &rsaKey.PublicKey),
		ecJWK("ec-1", &ecKey.PublicKey),
		edJWK("ed-1", edPub),
	}
	jwksCalls := 0
	var nextIDToken string

	client := NewClient(&http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			switch r.URL.String() {
			case issuer + "/.well-known/openid-configuration":
				return jsonResp(200, Discovery{
					Issuer:                issuer,
					AuthorizationEndpoint: issuer + "/protocol/openid-connect/auth",
					TokenEndpoint:         issuer + "/protocol/openid-connect/token",
					JWKSURI:               issuer + "/protocol/openid-connect/certs",
				}), nil
			case issuer + "/protocol/openid-connect/certs":
				jwksCalls++
				return jsonResp(200, map[string]any{"keys": jwksKeys}), nil
			case issuer + "/protocol/openid-connect/token":
				body, _ := io.ReadAll(r.Body)
				vals, _ := url.ParseQuery(string(body))
				if vals.Get("code") != "code-123" || vals.Get("code_verifier") != "ver-123" {
					return jsonResp(400, map[string]string{"error": "invalid_grant"}), nil
				}
				return jsonResp(200, TokenResponse{IDToken: nextIDToken, AccessToken: "at", TokenType: "Bearer"}), nil
			default:
				return jsonResp(404, nil), nil
			}
		}),
	})

	ctx := context.Background()
	cfg := Config{Enabled: true, Issuer: issuer, ClientID: "hytte"}
	doc, err := client.Discover(ctx, issuer, false)
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}

	now := time.Now().UTC()
	baseClaims := func(nonce string) map[string]any {
		return map[string]any{
			"iss":                issuer,
			"sub":                "sub-alice",
			"aud":                "hytte",
			"nonce":              nonce,
			"iat":                now.Add(-time.Minute).Unix(),
			"exp":                now.Add(10 * time.Minute).Unix(),
			"preferred_username": "alice",
			"email":              "alice@example.com",
			"email_verified":     true,
			"name":               "Alice Nord",
			"realm_access":       map[string]any{"roles": []string{"hytte-admin"}},
		}
	}

	// Verify RS256, ES256, EdDSA + Exchange flow.
	for _, tc := range []struct {
		alg, kid string
		key      any
	}{
		{"RS256", "rsa-1", rsaKey},
		{"ES256", "ec-1", ecKey},
		{"EdDSA", "ed-1", edPriv},
	} {
		nextIDToken = signJWT(t, tc.alg, tc.kid, baseClaims("nonce-"+tc.alg), tc.key)
		tok, err := client.Exchange(ctx, doc, cfg, "code-123", "https://chat.example.com/auth/oidc/callback", "ver-123")
		if err != nil {
			t.Fatalf("%s Exchange: %v", tc.alg, err)
		}
		claims, err := client.VerifyIDToken(ctx, doc, cfg, tok.IDToken, "nonce-"+tc.alg, now)
		if err != nil {
			t.Fatalf("%s VerifyIDToken: %v", tc.alg, err)
		}
		if claims.Subject != "sub-alice" || claims.PreferredUsername != "alice" || !claims.HasClaimValue("realm_access.roles", "hytte-admin") {
			t.Fatalf("%s unexpected claims: %+v", tc.alg, claims)
		}
	}

	// Reject bad nonce, expired token, wrong aud, wrong iss, alg:none.
	badCases := []struct {
		name  string
		token string
		nonce string
	}{
		{"wrong nonce", signJWT(t, "RS256", "rsa-1", baseClaims("n1"), rsaKey), "n2"},
		{"expired", signJWT(t, "RS256", "rsa-1", map[string]any{"iss": issuer, "sub": "s", "aud": "hytte", "nonce": "n", "exp": now.Add(-10 * time.Minute).Unix()}, rsaKey), "n"},
		{"wrong aud", signJWT(t, "RS256", "rsa-1", map[string]any{"iss": issuer, "sub": "s", "aud": "other", "nonce": "n", "exp": now.Add(time.Hour).Unix()}, rsaKey), "n"},
		{"wrong iss", signJWT(t, "RS256", "rsa-1", map[string]any{"iss": "https://evil.example.com", "sub": "s", "aud": "hytte", "nonce": "n", "exp": now.Add(time.Hour).Unix()}, rsaKey), "n"},
		{"alg none", signJWT(t, "none", "rsa-1", baseClaims("n"), nil), "n"},
	}
	for _, bc := range badCases {
		if _, err := client.VerifyIDToken(ctx, doc, cfg, bc.token, bc.nonce, now); !errors.Is(err, ErrBadToken) {
			t.Errorf("%s: got err=%v, want ErrBadToken", bc.name, err)
		}
	}

	// JWKS rotation: add rsa-2 to server after cache is warm and verify auto-refresh finds it.
	beforeCalls := jwksCalls
	jwksKeys = append(jwksKeys, rsaJWK("rsa-2", &rsaKey2.PublicKey))
	rotTok := signJWT(t, "RS256", "rsa-2", baseClaims("n-rot"), rsaKey2)
	if _, err := client.VerifyIDToken(ctx, doc, cfg, rotTok, "n-rot", now); err != nil {
		t.Fatalf("JWKS rotation verify failed: %v", err)
	}
	if jwksCalls <= beforeCalls {
		t.Fatalf("expected JWKS refresh call on unknown kid (before=%d after=%d)", beforeCalls, jwksCalls)
	}
}
