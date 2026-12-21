package oidc

import "testing"

func TestEndpointAndDialGuard(t *testing.T) {
	for _, bad := range []string{
		"http://idp.example.com/token", "https://169.254.169.254/latest/meta-data",
		"https://[fe80::1]/x", "https://0.0.0.0/x", "https://user:pw@idp.example.com/x", "javascript:alert(1)",
	} {
		if validateEndpoint(bad) == nil {
			t.Errorf("endpoint %q accepted", bad)
		}
	}
	for _, ok := range []string{"https://idp.example.com/token", "http://localhost:8080/token", "https://10.0.0.5/jwks"} {
		if err := validateEndpoint(ok); err != nil {
			t.Errorf("endpoint %q: %v", ok, err)
		}
	}
	if guardDial("tcp", "169.254.169.254:80", nil) == nil || guardDial("tcp", "[fe80::1]:443", nil) == nil {
		t.Error("dial to link-local allowed")
	}
	if guardDial("tcp", "10.0.0.5:443", nil) != nil || guardDial("tcp", "127.0.0.1:8080", nil) != nil {
		t.Error("LAN / loopback IdP refused")
	}
}
