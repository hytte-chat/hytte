package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"hyttechat.com/hytte/internal/chat"
	"hyttechat.com/hytte/internal/db"
	"hyttechat.com/hytte/internal/ws"
)

func TestHealthzEndpoint(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "hytte.db")
	database, err := db.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	h := healthzHandler(database)

	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/healthz", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("healthy /healthz status = %d, want 200", w.Code)
	}
	if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}
	var body struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || body.Status != "ok" {
		t.Fatalf("healthy /healthz body = %q, err = %v", w.Body.String(), err)
	}

	// Close the DB and verify /healthz returns 503 Service Unavailable.
	if err := database.Close(); err != nil {
		t.Fatal(err)
	}
	w2 := httptest.NewRecorder()
	h.ServeHTTP(w2, httptest.NewRequest("GET", "/healthz", nil))
	if w2.Code != http.StatusServiceUnavailable {
		t.Fatalf("closed DB /healthz status = %d, want 503", w2.Code)
	}
}

func TestPrometheusMetricsExposition(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "hytte.db")
	database, err := db.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	u, _, err := database.CreatePendingUser("alice")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.AddMessage(db.GeneralID, 0, u.ID, "E2:msg1"); err != nil {
		t.Fatal(err)
	}
	if _, err := database.AddMessage(db.GeneralID, 0, u.ID, "E2:msg2"); err != nil {
		t.Fatal(err)
	}
	if err := database.RecordUpload("0123456789abcdef0123456789abcdef", u.ID, db.GeneralID, 4096); err != nil {
		t.Fatal(err)
	}

	hub := ws.NewHub(chat.New(database), "")
	mc := newMetricsCollector("v1.4.0-test", database, dbPath, hub)

	// Simulate 3 public HTTP requests and push delivery outcomes.
	wrapped := mc.wrapHTTP(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	for i := 0; i < 3; i++ {
		wrapped.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil))
	}
	mc.recordPush("ok")
	mc.recordPush("ok")
	mc.recordPush("gone")
	mc.recordPush("error")

	w := httptest.NewRecorder()
	mc.mux().ServeHTTP(w, httptest.NewRequest("GET", "/metrics", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("/metrics status = %d, want 200", w.Code)
	}
	if ct := w.Header().Get("Content-Type"); ct != "text/plain; version=0.0.4; charset=utf-8" {
		t.Errorf("/metrics Content-Type = %q", ct)
	}
	out := w.Body.String()

	expectedLines := []string{
		`hytte_build_info{version="v1.4.0-test"} 1`,
		`hytte_up 1`,
		`hytte_ws_connections 0`,
		`hytte_active_users 0`,
		`hytte_messages_total 2`,
		`hytte_uploads_bytes 4096`,
		`hytte_push_sent_total{status="ok"} 2`,
		`hytte_push_sent_total{status="gone"} 1`,
		`hytte_push_sent_total{status="error"} 1`,
		`hytte_http_requests_total 3`,
		`# TYPE hytte_db_bytes gauge`,
		`# TYPE go_goroutines gauge`,
		`# TYPE go_memstats_alloc_bytes gauge`,
		`# TYPE process_uptime_seconds gauge`,
	}
	for _, want := range expectedLines {
		if !strings.Contains(out, want) {
			t.Errorf("/metrics output missing %q\n--- full output ---\n%s", want, out)
		}
	}
	// DB bytes must be > 0 for an initialized SQLite file.
	if strings.Contains(out, "\nhytte_db_bytes 0\n") {
		t.Errorf("expected hytte_db_bytes > 0, got:\n%s", out)
	}
}
