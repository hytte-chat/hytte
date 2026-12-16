package server

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"hyttechat.com/hytte/internal/db"
)

// TestCurrentSessionCookieSelection pins down which session cookie
// currentSession honours. On a secure connection only the __Host- cookie may
// authenticate: falling back to the plain hytte-session cookie would undo the
// __Host- hardening (HYT-18), re-opening session fixation from a sibling
// subdomain or a non-HTTPS origin.
func TestCurrentSessionCookieSelection(t *testing.T) {
	database, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	u, err := database.CreateUser("alice", testAccount())
	if err != nil {
		t.Fatal(err)
	}
	tok, err := database.CreateSession(u.ID)
	if err != nil {
		t.Fatal(err)
	}

	// secureCookies forces a.secure(r) == true regardless of the test request's
	// scheme, so we exercise the HTTPS path.
	secure := &authHandlers{db: database, secureCookies: true}
	insecure := &authHandlers{db: database}

	req := func(cookieName string) *http.Request {
		r := httptest.NewRequest("GET", "/", nil)
		r.AddCookie(&http.Cookie{Name: cookieName, Value: tok})
		return r
	}

	t.Run("secure rejects plain cookie", func(t *testing.T) {
		if _, _, ok := secure.currentSession(req(sessionCookie)); ok {
			t.Fatal("plain hytte-session cookie must not authenticate on a secure connection (HYT-18)")
		}
	})
	t.Run("secure accepts __Host- cookie", func(t *testing.T) {
		if _, _, ok := secure.currentSession(req(hostSessionCookie)); !ok {
			t.Fatal("__Host- cookie should authenticate on a secure connection")
		}
	})
	t.Run("insecure accepts plain cookie", func(t *testing.T) {
		if _, _, ok := insecure.currentSession(req(sessionCookie)); !ok {
			t.Fatal("plain cookie should authenticate on a plaintext connection")
		}
	})
}
