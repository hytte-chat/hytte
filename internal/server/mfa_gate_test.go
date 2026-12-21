package server

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"hyttechat.com/hytte/internal/db"
)

// TestMFAGateAllowsKeysForEnrolment guards against a deadlock in the
// require-MFA setup flow: a user who must still enrol MFA has to fetch their
// wrapped key bundle via /auth/keys (askPassword -> unlockedPrivate) to derive
// the auth key for the step-up that guards enrolment. If the MFA gate blocks
// /auth/keys, enrolment can never start — the gate blocks its own prerequisite.
func TestMFAGateAllowsKeysForEnrolment(t *testing.T) {
	if !mfaGateAllowed("/auth/keys") {
		t.Fatal("/auth/keys must be reachable while MFA enrolment is pending")
	}

	database, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	u, err := database.CreateUser("alice", testAccount())
	if err != nil {
		t.Fatal(err)
	}
	// Server requires MFA; alice has none enrolled yet -> mfaMissing is true.
	if err := database.SetSetting(db.SettingRequireMFA, "on"); err != nil {
		t.Fatal(err)
	}
	tok, err := database.CreateSession(u.ID)
	if err != nil {
		t.Fatal(err)
	}
	sess, err := database.ValidateSession(tok)
	if err != nil {
		t.Fatal(err)
	}

	a := &authHandlers{db: database, settings: &settingsStore{db: database}, mfa: newMFAStore()}
	if !a.mfaMissing(sess) {
		t.Fatal("precondition: alice should be MFA-missing with require-MFA on")
	}

	mux := http.NewServeMux()
	mux.HandleFunc("POST /auth/keys", a.keys)

	r := httptest.NewRequest("POST", "/auth/keys", strings.NewReader("{}"))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-CSRF-Token", sess.CSRFToken)
	r.AddCookie(&http.Cookie{Name: sessionCookie, Value: tok})
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)

	if w.Code != http.StatusOK {
		t.Fatalf("POST /auth/keys during MFA enrolment: got %d, want 200 (body: %s)", w.Code, strings.TrimSpace(w.Body.String()))
	}
}
