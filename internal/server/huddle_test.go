package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"hyttechat.com/hytte/internal/turn"
	"hyttechat.com/hytte/internal/ws"
)

func TestBuildICEServersDefaultsAndExternalTURN(t *testing.T) {
	// Default: Cloudflare STUN only.
	h := &huddleHandlers{}
	got := h.buildICEServers("alice", "chat.example.com")
	if len(got) != 1 || len(got[0].URLs) != 1 || got[0].URLs[0] != defaultSTUNURL {
		t.Fatalf("unexpected default ICE servers: %+v", got)
	}

	// STUN disabled ("none") + external TURN with HMAC secret.
	h2 := &huddleHandlers{
		cfg: HuddleConfig{
			STUNURLs:   []string{"none"},
			TURNURL:    "turn:turn.example.com:3478, turns:turn.example.com:5349",
			TURNSecret: "top-secret-hmac-key",
		},
	}
	got2 := h2.buildICEServers("alice", "chat.example.com")
	if len(got2) != 1 {
		t.Fatalf("expected 1 TURN entry when STUN disabled, got %+v", got2)
	}
	if len(got2[0].URLs) != 2 || got2[0].URLs[0] != "turn:turn.example.com:3478" || got2[0].URLs[1] != "turns:turn.example.com:5349" {
		t.Fatalf("unexpected TURN URLs: %+v", got2[0].URLs)
	}
	if !strings.HasSuffix(got2[0].Username, ":alice") || got2[0].Credential == "" {
		t.Fatalf("expected time-limited HMAC credentials, got user=%q cred=%q", got2[0].Username, got2[0].Credential)
	}

	// Static TURN credentials fallback when no secret.
	h3 := &huddleHandlers{
		cfg: HuddleConfig{
			STUNURLs: []string{"stun:stun.example.com:3478"},
			TURNURL:  "turn:turn.example.com:3478",
			TURNUser: "staticuser",
			TURNPass: "staticpass",
		},
	}
	got3 := h3.buildICEServers("bob", "chat.example.com")
	if len(got3) != 2 || got3[1].Username != "staticuser" || got3[1].Credential != "staticpass" {
		t.Fatalf("expected static TURN credentials, got %+v", got3)
	}
}

func TestBuildICEServersWithEmbeddedTURN(t *testing.T) {
	srv, err := turn.Start(turn.Config{
		Bind:     "127.0.0.1",
		Port:     -1,
		PublicIP: "127.0.0.1",
		Realm:    "chat.example.com",
	})
	if err != nil {
		t.Fatalf("turn.Start: %v", err)
	}
	defer srv.Close()

	h := &huddleHandlers{
		domain:       "chat.example.com",
		embeddedTURN: srv,
	}
	got := h.buildICEServers("alice", "chat.example.com")
	if len(got) != 2 {
		t.Fatalf("expected embedded STUN + TURN entries (no public STUN), got %+v", got)
	}
	if !strings.HasPrefix(got[0].URLs[0], "stun:chat.example.com:") {
		t.Fatalf("expected embedded STUN URL, got %+v", got[0])
	}
	if len(got[1].URLs) != 2 || !strings.Contains(got[1].URLs[0], "transport=udp") || !strings.Contains(got[1].URLs[1], "transport=tcp") {
		t.Fatalf("expected embedded UDP+TCP TURN URLs, got %+v", got[1])
	}
	if !strings.HasSuffix(got[1].Username, ":alice") || got[1].Credential == "" {
		t.Fatalf("expected generated TURN credentials, got %+v", got[1])
	}
}

func TestHuddleICEEndpointAuthAndHeaders(t *testing.T) {
	e, _ := newAdminEnv(t, nil)
	settings, err := newSettingsStore(e.db, nil)
	if err != nil {
		t.Fatalf("newSettingsStore: %v", err)
	}
	a := &authHandlers{db: e.db, settings: settings, limiter: newAuthLimiter(false)}
	botRoutes(e.mux, a, e.db, nil, nil)
	huddleRoutes(e.mux, &huddleHandlers{auth: a})

	// Unauthenticated -> 401.
	rr := httptest.NewRecorder()
	e.mux.ServeHTTP(rr, httptest.NewRequest("GET", "/chat/huddle/ice", nil))
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 unauthenticated, got %d", rr.Code)
	}

	// Authenticated human user -> 200 with no-store and ICE payload.
	req := httptest.NewRequest("GET", "/chat/huddle/ice", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: e.toks["alice"]})
	rr = httptest.NewRecorder()
	e.mux.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 authenticated, got %d: %s", rr.Code, rr.Body.String())
	}
	if cc := rr.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("expected Cache-Control: no-store, got %q", cc)
	}
	var resp huddleICEResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !resp.Enabled || resp.MaxParticipants != ws.MaxHuddlePeers || len(resp.ICEServers) == 0 {
		t.Fatalf("unexpected ICE response: %+v", resp)
	}

	// Bot bearer token -> 403 Forbidden.
	w, out := e.do("POST", "/admin/bots", "alice", map[string]any{"username": "huddlebot", "tokenName": "ci"})
	if w.Code != http.StatusOK {
		t.Fatalf("create bot: %d %s", w.Code, w.Body.String())
	}
	botTok, _ := out["token"].(string)
	botReq := httptest.NewRequest("GET", "/chat/huddle/ice", nil)
	botReq.Header.Set("Authorization", "Bearer "+botTok)
	rr = httptest.NewRecorder()
	e.mux.ServeHTTP(rr, botReq)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for bot, got %d: %s", rr.Code, rr.Body.String())
	}

	// Security headers allow self camera/mic/display-capture.
	hdrRec := httptest.NewRecorder()
	securityHeaders(true, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(hdrRec, httptest.NewRequest("GET", "https://chat.example.com/", nil))
	pp := hdrRec.Header().Get("Permissions-Policy")
	for _, want := range []string{"camera=(self)", "microphone=(self)", "display-capture=(self)"} {
		if !strings.Contains(pp, want) {
			t.Fatalf("Permissions-Policy missing %q: %q", want, pp)
		}
	}
}
