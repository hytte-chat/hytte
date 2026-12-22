package server

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestBotBearerBoundaries checks that a bot bearer token reaches the bot
// self-service endpoints (without CSRF) but never admin or account routes,
// and that a bad bearer token never falls back to a session cookie.
func TestBotBearerBoundaries(t *testing.T) {
	e, _ := newAdminEnv(t, nil)
	botRoutes(e.mux, &authHandlers{db: e.db, limiter: newAuthLimiter(false)}, e.db, nil, nil)

	// An admin creates a bot through Admin → Bots.
	w, out := e.do("POST", "/admin/bots", "alice", map[string]any{"username": "ci", "tokenName": "gh"})
	if w.Code != http.StatusOK {
		t.Fatalf("create bot: %d %s", w.Code, w.Body.String())
	}
	tok, _ := out["token"].(string)
	if tok == "" {
		t.Fatalf("no token in %v", out)
	}
	if w, _ := e.do("POST", "/admin/bots", "bob", map[string]any{"username": "evil"}); w.Code != http.StatusForbidden {
		t.Errorf("non-admin create bot: %d", w.Code)
	}

	bearer := func(method, path, token string, body any) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		if body != nil {
			json.NewEncoder(&buf).Encode(body)
		}
		r := httptest.NewRequest(method, path, &buf)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		e.mux.ServeHTTP(rec, r)
		return rec
	}
	key := func(b byte) string { return base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{b}, 32)) }

	if rec := bearer("GET", "/bot/me", tok, nil); rec.Code != http.StatusOK {
		t.Errorf("GET /bot/me: %d %s", rec.Code, rec.Body.String())
	}
	// POST without a CSRF token: fine for bearer auth.
	rec := bearer("POST", "/bot/keys", tok, map[string]any{"pubDH": key(1), "pubSign": key(2)})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /bot/keys: %d %s", rec.Code, rec.Body.String())
	}
	if rec := bearer("POST", "/bot/keys", tok, map[string]any{"pubDH": key(3), "pubSign": key(4)}); rec.Code != http.StatusConflict {
		t.Errorf("key overwrite without replace: %d", rec.Code)
	}

	// Admin endpoints are closed to bots.
	if rec := bearer("GET", "/admin/state", tok, nil); rec.Code != http.StatusForbidden {
		t.Errorf("bot GET /admin/state: %d", rec.Code)
	}
	if rec := bearer("POST", "/admin/bots", tok, map[string]any{"username": "x"}); rec.Code != http.StatusForbidden {
		t.Errorf("bot POST /admin/bots: %d", rec.Code)
	}

	// Humans can't use the bot self-service endpoints.
	if w, _ := e.do("GET", "/bot/me", "alice", nil); w.Code != http.StatusForbidden && w.Code != http.StatusUnauthorized {
		t.Errorf("human GET /bot/me: %d", w.Code)
	}

	// A bogus bearer token must not fall back to a valid session cookie.
	r := httptest.NewRequest("GET", "/admin/state", nil)
	r.Header.Set("Authorization", "Bearer hytte_bot_nope")
	r.AddCookie(&http.Cookie{Name: sessionCookie, Value: e.toks["alice"]})
	rec = httptest.NewRecorder()
	e.mux.ServeHTTP(rec, r)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("bad bearer + admin cookie: %d", rec.Code)
	}

	// Revoking the token locks the bot out.
	var st struct {
		Bots []struct {
			Tokens []struct{ ID int64 } `json:"tokens"`
		} `json:"bots"`
	}
	w, _ = e.do("GET", "/admin/state", "alice", nil)
	json.Unmarshal(w.Body.Bytes(), &st)
	if len(st.Bots) != 1 || len(st.Bots[0].Tokens) != 1 {
		t.Fatalf("admin state bots: %s", w.Body.String())
	}
	if w, _ := e.do("POST", "/admin/bots/tokens/revoke", "alice", map[string]any{"id": st.Bots[0].Tokens[0].ID}); w.Code != http.StatusNoContent {
		t.Fatalf("revoke: %d %s", w.Code, w.Body.String())
	}
	if rec := bearer("GET", "/bot/me", tok, nil); rec.Code != http.StatusUnauthorized {
		t.Errorf("revoked token GET /bot/me: %d", rec.Code)
	}
}
