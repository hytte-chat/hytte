package server

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"hyttechat.com/hytte/internal/db"
	"hyttechat.com/hytte/internal/unfurl"
)

func TestMediaRoutesAndSecurityHeaders(t *testing.T) {
	database, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })

	fill := func(n int, b byte) string { return base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{b}, n)) }
	u, err := database.CreateUser("alice", db.Account{
		Salt: fill(16, 1), KDF: db.DefaultKDF, Auth: fill(32, 2), Bundle: "bundle",
		PubDH: fill(32, 3), PubSign: fill(32, 4),
	})
	if err != nil {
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

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/post":
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, `<head><meta property="og:title" content="Hello"><meta property="og:image" content="/pic.png"></head>`)
		case "/pic.png":
			w.Header().Set("Content-Type", "image/png")
			w.Write([]byte("\x89PNG\r\n\x1a\nok"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(upstream.Close)

	key, err := database.Secret("media-proxy")
	if err != nil {
		t.Fatal(err)
	}
	svc := unfurl.New(database, key)
	svc.Fetch.AllowPrivate, svc.Fetch.AnyPort = true, true

	mux := http.NewServeMux()
	auth := &authHandlers{db: database}
	mediaRoutes(mux, auth, svc)
	mux.HandleFunc("GET /ping", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) })
	h := securityHeaders(false, mux)

	// Security headers on every response.
	w := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "http://localhost:8000/ping", nil)
	h.ServeHTTP(w, req)
	csp := w.Header().Get("Content-Security-Policy")
	for _, want := range []string{
		"default-src 'self'",
		"script-src 'self' 'wasm-unsafe-eval'",
		"style-src 'self'",
		"img-src 'self' blob: data:",
		"media-src 'self' blob:",
		"frame-src https://www.youtube-nocookie.com",
		"frame-ancestors 'none'",
	} {
		if !strings.Contains(csp, want) {
			t.Errorf("CSP %q missing %q", csp, want)
		}
	}
	if w.Header().Get("X-Frame-Options") != "DENY" || w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("headers = %v", w.Header())
	}

	postUnfurl := func(cookie, csrf, target string) *httptest.ResponseRecorder {
		body, _ := json.Marshal(map[string]string{"url": target})
		r := httptest.NewRequest("POST", "/media/unfurl", bytes.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if cookie != "" {
			r.AddCookie(&http.Cookie{Name: sessionCookie, Value: cookie})
		}
		if csrf != "" {
			r.Header.Set("X-CSRF-Token", csrf)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec
	}

	if rec := postUnfurl("", "", upstream.URL+"/post"); rec.Code != 401 {
		t.Errorf("unauthenticated unfurl = %d", rec.Code)
	}
	if rec := postUnfurl(tok, "wrong", upstream.URL+"/post"); rec.Code != 403 {
		t.Errorf("bad CSRF unfurl = %d", rec.Code)
	}
	if rec := postUnfurl(tok, sess.CSRFToken, "javascript:alert(1)"); rec.Code != 422 {
		t.Errorf("bad URL unfurl = %d", rec.Code)
	}

	rec := postUnfurl(tok, sess.CSRFToken, upstream.URL+"/post")
	if rec.Code != 200 {
		t.Fatalf("unfurl = %d %s", rec.Code, rec.Body.String())
	}
	var p unfurl.Preview
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil || p.Title != "Hello" || !strings.HasPrefix(p.Image, "/media/p?") {
		t.Fatalf("preview = %+v, %v", p, err)
	}

	// Media proxy requires authentication and a valid HMAC signature.
	r := httptest.NewRequest("GET", p.Image, nil)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 401 {
		t.Errorf("unauthenticated proxy = %d", w.Code)
	}

	r = httptest.NewRequest("GET", p.Image, nil)
	r.AddCookie(&http.Cookie{Name: sessionCookie, Value: tok})
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 200 || w.Header().Get("Content-Type") != "image/png" || w.Header().Get("Content-Security-Policy") != "default-src 'none'; sandbox" {
		t.Errorf("authenticated proxy = %d %v", w.Code, w.Header())
	}
}
