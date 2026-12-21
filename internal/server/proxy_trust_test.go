package server

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"
)

// L-3: forwarding headers are only believed from a trusted proxy.
func TestClientIPTrustsOnlyProxies(t *testing.T) {
	req := func(remote string, hdr ...string) string {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = remote
		for i := 0; i+1 < len(hdr); i += 2 {
			r.Header.Add(hdr[i], hdr[i+1])
		}
		l := newAuthLimiter(true)
		l.proxies = DefaultTrustedProxies
		return l.clientIP(r)
	}
	// A direct client (e.g. reaching a --tunnel server on its public IP)
	// can't pick its own rate-limit bucket.
	if got := req("198.51.100.7:5000", "CF-Connecting-IP", "1.2.3.4"); got != "198.51.100.7" {
		t.Errorf("spoofed CF-Connecting-IP from a direct client = %s", got)
	}
	if got := req("198.51.100.7:5000", "X-Forwarded-For", "1.2.3.4"); got != "198.51.100.7" {
		t.Errorf("spoofed X-Forwarded-For from a direct client = %s", got)
	}
	// Through the local tunnel / proxy.
	if got := req("127.0.0.1:5000", "CF-Connecting-IP", "1.2.3.4"); got != "1.2.3.4" {
		t.Errorf("CF-Connecting-IP via loopback proxy = %s", got)
	}
	// X-Forwarded-For is read right to left: the client-supplied left part
	// is ignored, the address the proxy saw wins.
	if got := req("10.0.0.2:5000", "X-Forwarded-For", "1.2.3.4, 203.0.113.9"); got != "203.0.113.9" {
		t.Errorf("XFF right-to-left = %s", got)
	}
	if got := req("10.0.0.2:5000", "X-Forwarded-For", "1.2.3.4, 203.0.113.9, 10.0.0.3"); got != "203.0.113.9" {
		t.Errorf("XFF through two proxies = %s", got)
	}
	// Without --trust-proxy / --tunnel nothing is believed.
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "127.0.0.1:5000"
	r.Header.Set("CF-Connecting-IP", "1.2.3.4")
	if got := newAuthLimiter(false).clientIP(r); got != "127.0.0.1" {
		t.Errorf("untrusted mode = %s", got)
	}
	// --trusted-proxies narrows it.
	l := newAuthLimiter(true)
	l.proxies = []netip.Prefix{netip.MustParsePrefix("10.9.9.9/32")}
	r.RemoteAddr = "10.0.0.2:5000"
	if got := l.clientIP(r); got != "10.0.0.2" {
		t.Errorf("proxy outside --trusted-proxies believed: %s", got)
	}
}

// X-Forwarded-Proto from a direct client must not switch cookie handling.
func TestForwardedProtoNeedsTrustedProxy(t *testing.T) {
	a := &authHandlers{limiter: newAuthLimiter(true)}
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "198.51.100.7:5000"
	r.Header.Set("X-Forwarded-Proto", "https")
	if a.secure(r) {
		t.Error("X-Forwarded-Proto believed from a direct client")
	}
	r.RemoteAddr = "127.0.0.1:5000"
	if !a.secure(r) {
		t.Error("X-Forwarded-Proto from the local proxy ignored")
	}
}

// L-4: mailed links never come from the Host header.
func TestLinksIgnoreHostHeader(t *testing.T) {
	r := httptest.NewRequest("GET", "/", nil)
	r.Host = "evil.example"

	pub, mail := linkBuilders("", nil, alwaysInsecure)
	if got := mail(r, "/auth/verify-email#t"); got != "" {
		t.Errorf("email link without --domain = %q, want none", got)
	}
	if got := pub(r, "/x"); got != "http://evil.example/x" {
		t.Errorf("in-app link = %q", got)
	}

	pub, mail = linkBuilders("chat.example.com", nil, alwaysInsecure)
	if got := mail(r, "/auth/verify-email#t"); got != "http://chat.example.com/auth/verify-email#t" {
		t.Errorf("email link with --domain = %q", got)
	}

	var tunnel atomic.Value
	tunnel.Store("abc.trycloudflare.com")
	_, mail = linkBuilders("", &tunnel, alwaysInsecure)
	if got := mail(r, "/v"); got != "https://abc.trycloudflare.com/v" {
		t.Errorf("email link via tunnel = %q", got)
	}
}

func alwaysInsecure(*http.Request) bool { return false }

// Failed logins from one address don't lock the account for its owner on
// another address.
func TestLoginBackoffNotGlobalPerUser(t *testing.T) {
	l := newAuthLimiter(false)
	for i := 0; i < 10; i++ {
		l.recordFail("login-ip:6.6.6.6")
		l.recordFail("login-pair:6.6.6.6|alice")
		l.recordFailAfter("login-user:alice", 50, 30*time.Second)
	}
	if _, ok := l.checkBackoff("login-pair:6.6.6.6|alice"); ok {
		t.Error("attacker pair not backed off")
	}
	for _, k := range []string{"login-ip:1.2.3.4", "login-pair:1.2.3.4|alice", "login-user:alice"} {
		if _, ok := l.checkBackoff(k); !ok {
			t.Errorf("owner blocked by %s", k)
		}
	}
}
