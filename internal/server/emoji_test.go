package server

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"hyttechat.com/hytte/internal/db"
)

func makeTestPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.NRGBA{R: 136, G: 192, B: 208, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestEncodeCustomEmoji(t *testing.T) {
	// Large PNG gets scaled down to <=128x128 preserving aspect ratio.
	big := makeTestPNG(t, 256, 128)
	data, ctype, ext, err := encodeCustomEmoji(bytes.NewReader(big))
	if err != nil {
		t.Fatalf("encodeCustomEmoji: %v", err)
	}
	if ctype != "image/png" || ext != ".png" {
		t.Fatalf("got ctype=%q ext=%q", ctype, ext)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width != 128 || cfg.Height != 64 {
		t.Fatalf("resized dims = %dx%d err=%v, want 128x64", cfg.Width, cfg.Height, err)
	}

	// SVG / non-image data is rejected.
	if _, _, _, err := encodeCustomEmoji(bytes.NewBufferString(`<svg onload="alert(1)"/>`)); err == nil {
		t.Fatal("expected SVG to be rejected")
	}

	// Over 256 KiB rejected.
	if _, _, _, err := encodeCustomEmoji(bytes.NewReader(make([]byte, maxEmojiBytes+10))); err == nil {
		t.Fatal("expected oversized upload to be rejected")
	}
}

func TestEmojiRoutesPolicyAndServing(t *testing.T) {
	database, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })

	alice, err := database.CreateUser("alice", testAccount()) // admin
	if err != nil {
		t.Fatal(err)
	}
	bob, err := database.CreateUser("bob", testAccount()) // regular user
	if err != nil {
		t.Fatal(err)
	}
	aTok, err := database.CreateSession(alice.ID)
	if err != nil {
		t.Fatal(err)
	}
	aSess, err := database.ValidateSession(aTok)
	if err != nil {
		t.Fatal(err)
	}
	aCSRF := aSess.CSRFToken
	bTok, err := database.CreateSession(bob.ID)
	if err != nil {
		t.Fatal(err)
	}
	bSess, err := database.ValidateSession(bTok)
	if err != nil {
		t.Fatal(err)
	}
	bCSRF := bSess.CSRFToken

	mux := http.NewServeMux()
	auth := &authHandlers{db: database}
	emojiDir := t.TempDir()
	broadcasts := 0
	emojiRoutes(mux, auth, database, emojiDir, func([]db.CustomEmoji) { broadcasts++ })

	upload := func(tok, csrfTok, name string) *httptest.ResponseRecorder {
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		_ = mw.WriteField("name", name)
		fw, _ := mw.CreateFormFile("file", name+".png")
		_, _ = fw.Write(makeTestPNG(t, 64, 64))
		mw.Close()
		req := httptest.NewRequest("POST", "/emoji", &body)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		req.Header.Set("X-CSRF-Token", csrfTok)
		req.AddCookie(&http.Cookie{Name: sessionCookie, Value: tok})
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}

	// By default custom_emoji is "admins" -> Bob gets 403, Alice gets 201.
	if rec := upload(bTok, bCSRF, "cabin_fire"); rec.Code != http.StatusForbidden {
		t.Fatalf("bob upload under admins-only = %d, want 403", rec.Code)
	}
	if rec := upload(aTok, aCSRF, "cabin_fire"); rec.Code != http.StatusCreated {
		t.Fatalf("alice upload = %d (%s), want 201", rec.Code, rec.Body.String())
	}
	if broadcasts != 1 {
		t.Fatalf("broadcasts = %d, want 1", broadcasts)
	}

	// Serving returns PNG with nosniff + sandbox CSP.
	req := httptest.NewRequest("GET", "/emoji/cabin_fire", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: bTok})
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/png" || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("GET /emoji/cabin_fire: code=%d ct=%q nosniff=%q", rec.Code, rec.Header().Get("Content-Type"), rec.Header().Get("X-Content-Type-Options"))
	}

	// Bob can't delete Alice's emoji, Alice can.
	delReq := httptest.NewRequest("DELETE", "/emoji/cabin_fire", nil)
	delReq.Header.Set("X-CSRF-Token", bCSRF)
	delReq.AddCookie(&http.Cookie{Name: sessionCookie, Value: bTok})
	delRec := httptest.NewRecorder()
	mux.ServeHTTP(delRec, delReq)
	if delRec.Code != http.StatusForbidden {
		t.Fatalf("bob delete = %d, want 403", delRec.Code)
	}

	delReq = httptest.NewRequest("DELETE", "/emoji/cabin_fire", nil)
	delReq.Header.Set("X-CSRF-Token", aCSRF)
	delReq.AddCookie(&http.Cookie{Name: sessionCookie, Value: aTok})
	delRec = httptest.NewRecorder()
	mux.ServeHTTP(delRec, delReq)
	if delRec.Code != http.StatusNoContent || broadcasts != 2 {
		t.Fatalf("alice delete = %d broadcasts=%d, want 204 / 2", delRec.Code, broadcasts)
	}
}
