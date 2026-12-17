package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPWARoutes(t *testing.T) {
	mux := http.NewServeMux()
	if err := pwaRoutes(mux, "abc123def456", nil); err != nil {
		t.Fatal(err)
	}
	get := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		return w
	}

	w := get("/sw.js")
	body := w.Body.String()
	if !strings.HasPrefix(w.Header().Get("Content-Type"), "text/javascript") || w.Header().Get("Cache-Control") != "no-cache" {
		t.Fatalf("sw.js headers %v", w.Header())
	}
	if strings.Contains(body, "__V__") || strings.Contains(body, "__SHELL__") || !strings.Contains(body, `"hytte-shell-abc123def456"`) {
		t.Fatal("sw.js markers not replaced")
	}
	i := strings.Index(body, "var SHELL = ")
	j := strings.Index(body[i:], ";\n")
	var shell []string
	if err := json.Unmarshal([]byte(body[i+len("var SHELL = "):i+j]), &shell); err != nil {
		t.Fatalf("shell list: %v", err)
	}
	has := map[string]bool{}
	for _, u := range shell {
		has[u] = true
		if !strings.HasSuffix(u, "?v=abc123def456") {
			t.Errorf("unversioned shell entry %s", u)
		}
		if strings.Contains(u, "/templates/") || strings.Contains(u, "sw.js") || strings.HasSuffix(strings.Split(u, "?")[0], ".woff") {
			t.Errorf("shouldn't be in the shell: %s", u)
		}
	}
	for _, need := range []string{"/static/js/app.js", "/static/js/outbox.js", "/static/css/style.css", "/static/offline.html", "/static/js/offline.js", "/static/fonts/FiraCode-VF.woff2"} {
		if !has[need+"?v=abc123def456"] {
			t.Errorf("shell is missing %s", need)
		}
	}

	w = get("/manifest.webmanifest")
	if w.Header().Get("Content-Type") != "application/manifest+json" {
		t.Fatalf("manifest type %q", w.Header().Get("Content-Type"))
	}
	var m struct {
		StartURL, Display, Scope string
		Icons                    []struct{ Src, Sizes, Purpose string }
	}
	if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil {
		t.Fatalf("manifest: %v", err)
	}
	purposes := map[string]bool{}
	for _, ic := range m.Icons {
		purposes[ic.Sizes+"/"+ic.Purpose] = true
		if !has[ic.Src] {
			t.Errorf("manifest icon %s isn't a shipped static file", ic.Src)
		}
	}
	if m.Display != "standalone" || !purposes["192x192/any"] || !purposes["512x512/any"] || !purposes["512x512/maskable"] {
		t.Fatalf("manifest = %+v", m)
	}

	w = get("/static/offline.html?v=abc123def456")
	off := w.Body.String()
	if !strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("offline.html type %q", w.Header().Get("Content-Type"))
	}
	if strings.Contains(off, "__V__") {
		t.Fatal("offline.html still contains unstamped __V__")
	}
	for _, want := range []string{"/static/css/style.css?v=abc123def456", "/static/js/theme.js?v=abc123def456", "/static/js/offline.js?v=abc123def456"} {
		if !strings.Contains(off, want) {
			t.Errorf("offline.html missing %s", want)
		}
	}
}
