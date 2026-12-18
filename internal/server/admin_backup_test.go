package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"hyttechat.com/hytte/internal/backup"
	"hyttechat.com/hytte/internal/ws"
)

func newAdminBackupEnv(t *testing.T, backupDir string, trigger func(string, bool) error) (*notifyEnv, string) {
	t.Helper()
	e := newNotifyEnv(t) // alice (owner+admin), bob, carol
	dataDir := t.TempDir()
	for _, sub := range []string{"uploads", "avatars", "emoji", "brand"} {
		if err := os.MkdirAll(filepath.Join(dataDir, sub), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	settings, err := newSettingsStore(e.db, nil)
	if err != nil {
		t.Fatal(err)
	}
	hub := ws.NewHub(e.chat, "")
	go hub.Run()
	t.Cleanup(hub.Close)
	auth := &authHandlers{db: e.db, settings: settings, limiter: newAuthLimiter(false)}
	adminRoutes(e.mux, &adminHandlers{
		auth:           auth,
		db:             e.db,
		chat:           e.chat,
		hub:            hub,
		settings:       settings,
		dataDir:        dataDir,
		avatarDir:      filepath.Join(dataDir, "avatars"),
		uploadDir:      filepath.Join(dataDir, "uploads"),
		version:        "v2.1.0-test",
		backupDir:      backupDir,
		backupInterval: 24 * time.Hour,
		backupKeep:     5,
		triggerRestore: trigger,
	})
	return e, dataDir
}

func csrfFor(t *testing.T, e *notifyEnv, user string) string {
	t.Helper()
	s, err := e.db.ValidateSession(e.toks[user])
	if err != nil {
		t.Fatal(err)
	}
	return s.CSRFToken
}

func TestAdminBackupOwnerOnlyAndDownload(t *testing.T) {
	backupDir := t.TempDir()
	e, _ := newAdminBackupEnv(t, backupDir, nil)

	// Promote bob to regular (non-owner) admin.
	if err := e.db.SetAdmin(e.users["bob"].ID, true); err != nil {
		t.Fatal(err)
	}

	// Regular admin bob cannot list or download backups.
	if w, _ := e.do("GET", "/admin/backups", "bob", nil); w.Code != http.StatusForbidden {
		t.Fatalf("regular admin GET /admin/backups = %d, want 403", w.Code)
	}
	if w, _ := e.do("POST", "/admin/backup/download", "bob", map[string]any{"auth": testAccount().Auth}); w.Code != http.StatusForbidden {
		t.Fatalf("regular admin POST /admin/backup/download = %d, want 403", w.Code)
	}

	// Owner alice can list backups.
	w, out := e.do("GET", "/admin/backups", "alice", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("owner GET /admin/backups = %d: %s", w.Code, w.Body.String())
	}
	if out["backupDirConfigured"] != true {
		t.Fatalf("expected backupDirConfigured=true, got %v", out["backupDirConfigured"])
	}

	// Missing step-up auth fails.
	if w, _ := e.do("POST", "/admin/backup/download", "alice", map[string]any{}); w.Code != http.StatusBadRequest {
		t.Fatalf("download without step-up = %d, want 400", w.Code)
	}

	// Owner live download streams a verifiable .tar.gz backup archive.
	reqBody, _ := json.Marshal(map[string]any{"auth": testAccount().Auth})
	req := httptest.NewRequest("POST", "/admin/backup/download", bytes.NewReader(reqBody))
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: e.toks["alice"]})
	req.Header.Set("X-CSRF-Token", csrfFor(t, e, "alice"))
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("live download = %d: %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/gzip" {
		t.Fatalf("Content-Type = %q, want application/gzip", ct)
	}
	tmpArchive := filepath.Join(t.TempDir(), "downloaded.tar.gz")
	if err := os.WriteFile(tmpArchive, rec.Body.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	manifest, err := backup.Verify(context.Background(), tmpArchive)
	if err != nil {
		t.Fatalf("downloaded backup failed verification: %v", err)
	}
	if manifest.HytteVersion != "v2.1.0-test" {
		t.Fatalf("manifest version = %q, want v2.1.0-test", manifest.HytteVersion)
	}
}

func TestAdminBackupSavedCRUDAndRestore(t *testing.T) {
	backupDir := t.TempDir()
	var (
		mu             sync.Mutex
		restoreCalls   int
		restoredPath   string
		restoredRemove bool
	)
	trigger := func(path string, removeAfter bool) error {
		mu.Lock()
		defer mu.Unlock()
		if restoreCalls > 0 {
			return errRestoreInProgress
		}
		restoreCalls++
		restoredPath = path
		restoredRemove = removeAfter
		return nil
	}
	e, _ := newAdminBackupEnv(t, backupDir, trigger)

	// 1. Create a saved backup in backupDir.
	w, out := e.do("POST", "/admin/backups/create", "alice", map[string]any{"auth": testAccount().Auth})
	if w.Code != http.StatusCreated {
		t.Fatalf("create saved backup = %d: %s", w.Code, w.Body.String())
	}
	name, _ := out["name"].(string)
	if !backup.SafeBackupName(name) {
		t.Fatalf("unexpected backup name %q", name)
	}

	// 2. Reject unsafe filename on download & delete.
	if w, _ := e.do("POST", "/admin/backups/delete", "alice", map[string]any{"name": "../evil.tar.gz", "auth": testAccount().Auth}); w.Code != http.StatusBadRequest {
		t.Fatalf("unsafe filename delete = %d, want 400", w.Code)
	}

	// 3. Download saved backup.
	dlBody, _ := json.Marshal(map[string]any{"name": name, "auth": testAccount().Auth})
	dlReq := httptest.NewRequest("POST", "/admin/backups/download", bytes.NewReader(dlBody))
	dlReq.Header.Set("Content-Type", "application/json")
	dlReq.AddCookie(&http.Cookie{Name: sessionCookie, Value: e.toks["alice"]})
	dlReq.Header.Set("X-CSRF-Token", csrfFor(t, e, "alice"))
	dlRec := httptest.NewRecorder()
	e.mux.ServeHTTP(dlRec, dlReq)
	if dlRec.Code != http.StatusOK || dlRec.Body.Len() == 0 {
		t.Fatalf("download saved backup = %d (len=%d)", dlRec.Code, dlRec.Body.Len())
	}
	archiveBytes := dlRec.Body.Bytes()

	// 4. Reject restore without confirm="RESTORE".
	if w, _ := e.do("POST", "/admin/backup/restore", "alice", map[string]any{
		"name": name, "auth": testAccount().Auth, "confirm": "yes",
	}); w.Code != http.StatusBadRequest {
		t.Fatalf("restore without RESTORE confirm = %d, want 400", w.Code)
	}

	// 5. Reject corrupt uploaded archive before triggering restore.
	var badBuf bytes.Buffer
	badMW := multipart.NewWriter(&badBuf)
	_ = badMW.WriteField("auth", testAccount().Auth)
	_ = badMW.WriteField("confirm", "RESTORE")
	badPart, _ := badMW.CreateFormFile("file", "corrupt.tar.gz")
	_, _ = io.WriteString(badPart, "not a gzip archive")
	badMW.Close()

	badReq := httptest.NewRequest("POST", "/admin/backup/restore", &badBuf)
	badReq.Header.Set("Content-Type", badMW.FormDataContentType())
	badReq.AddCookie(&http.Cookie{Name: sessionCookie, Value: e.toks["alice"]})
	badReq.Header.Set("X-CSRF-Token", csrfFor(t, e, "alice"))
	badRec := httptest.NewRecorder()
	e.mux.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("corrupt upload restore = %d, want 400 (%s)", badRec.Code, badRec.Body.String())
	}
	mu.Lock()
	if restoreCalls != 0 {
		t.Fatalf("corrupt upload should not trigger restore, got %d calls", restoreCalls)
	}
	mu.Unlock()

	// 6. Valid multipart upload triggers restore.
	var goodBuf bytes.Buffer
	goodMW := multipart.NewWriter(&goodBuf)
	_ = goodMW.WriteField("auth", testAccount().Auth)
	_ = goodMW.WriteField("confirm", "RESTORE")
	goodPart, _ := goodMW.CreateFormFile("file", name)
	_, _ = goodPart.Write(archiveBytes)
	goodMW.Close()

	goodReq := httptest.NewRequest("POST", "/admin/backup/restore", &goodBuf)
	goodReq.Header.Set("Content-Type", goodMW.FormDataContentType())
	goodReq.AddCookie(&http.Cookie{Name: sessionCookie, Value: e.toks["alice"]})
	goodReq.Header.Set("X-CSRF-Token", csrfFor(t, e, "alice"))
	goodRec := httptest.NewRecorder()
	e.mux.ServeHTTP(goodRec, goodReq)
	if goodRec.Code != http.StatusOK {
		t.Fatalf("valid upload restore = %d: %s", goodRec.Code, goodRec.Body.String())
	}
	mu.Lock()
	if restoreCalls != 1 || !restoredRemove || restoredPath == "" {
		t.Fatalf("expected 1 upload restore call with removeAfter=true, got calls=%d remove=%v path=%q", restoreCalls, restoredRemove, restoredPath)
	}
	_ = os.Remove(restoredPath)
	mu.Unlock()

	// 7. Second concurrent restore gets 409 Conflict.
	if w, _ := e.do("POST", "/admin/backup/restore", "alice", map[string]any{
		"name": name, "auth": testAccount().Auth, "confirm": "RESTORE",
	}); w.Code != http.StatusConflict {
		t.Fatalf("concurrent restore = %d, want 409", w.Code)
	}

	// 8. Delete saved backup.
	if w, _ := e.do("POST", "/admin/backups/delete", "alice", map[string]any{"name": name, "auth": testAccount().Auth}); w.Code != http.StatusNoContent {
		t.Fatalf("delete saved backup = %d, want 204", w.Code)
	}
}

func TestAdminSingleSessionPolicy(t *testing.T) {
	e := newNotifyEnv(t)
	settings, err := newSettingsStore(e.db, nil)
	if err != nil {
		t.Fatal(err)
	}
	var disconnected []string
	auth := &authHandlers{
		db:       e.db,
		settings: settings,
		limiter:  newAuthLimiter(false),
		disconnectSession: func(hash string) {
			disconnected = append(disconnected, hash)
		},
	}
	bob := e.users["bob"]
	origTok := e.toks["bob"]

	// Default (single_session=off): new login keeps existing session valid.
	rec1 := httptest.NewRecorder()
	req1 := httptest.NewRequest("POST", "/auth/login", nil)
	auth.startSession(rec1, req1, bob)
	if rec1.Code != http.StatusOK {
		t.Fatalf("startSession (multi-device) = %d", rec1.Code)
	}
	if _, err := e.db.ValidateSession(origTok); err != nil {
		t.Fatalf("orig session should remain valid in multi-device mode: %v", err)
	}
	if len(disconnected) != 0 {
		t.Fatalf("unexpected disconnects in multi-device mode: %v", disconnected)
	}

	// Enable single_session=on: new login revokes and disconnects all prior sessions.
	if err := settings.set("single_session", "on"); err != nil {
		t.Fatal(err)
	}
	rec2 := httptest.NewRecorder()
	req2 := httptest.NewRequest("POST", "/auth/login", nil)
	auth.startSession(rec2, req2, bob)
	if rec2.Code != http.StatusOK {
		t.Fatalf("startSession (single-session) = %d", rec2.Code)
	}
	if _, err := e.db.ValidateSession(origTok); err == nil {
		t.Fatalf("orig session should be revoked when single_session=on")
	}
	if len(disconnected) < 2 {
		t.Fatalf("expected prior sessions disconnected, got %d", len(disconnected))
	}
	// The newly issued session cookie must remain valid.
	var newTok string
	for _, c := range rec2.Result().Cookies() {
		if c.Name == sessionCookie {
			newTok = c.Value
		}
	}
	if newTok == "" {
		t.Fatal("expected new session cookie")
	}
	if _, err := e.db.ValidateSession(newTok); err != nil {
		t.Fatalf("new session should be valid: %v", err)
	}
}
