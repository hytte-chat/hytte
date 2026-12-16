package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"hyttechat.com/hytte/internal/db"
	"hyttechat.com/hytte/internal/mail"
)

// jpegWithExif builds a valid JPEG containing a synthetic APP1 EXIF segment
// so tests can verify that encodeAvatar strips all metadata.
func jpegWithExif(t *testing.T, w, h int, secret string) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{R: 80, G: 140, B: 200, A: 255})
		}
	}
	var raw bytes.Buffer
	if err := jpeg.Encode(&raw, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	b := raw.Bytes()
	payload := append([]byte("Exif\x00\x00"), []byte(secret)...)
	var app1 bytes.Buffer
	app1.Write([]byte{0xff, 0xe1})
	var sz [2]byte
	binary.BigEndian.PutUint16(sz[:], uint16(len(payload)+2))
	app1.Write(sz[:])
	app1.Write(payload)

	var out bytes.Buffer
	out.Write(b[:2]) // SOI (FF D8)
	out.Write(app1.Bytes())
	out.Write(b[2:])
	return out.Bytes()
}

func TestEncodeAvatarStripsExifAndResizes(t *testing.T) {
	const gpsSecret = "ExifSecretGPS:59.9139N,10.7522E"
	in := jpegWithExif(t, 600, 400, gpsSecret)
	if !bytes.Contains(in, []byte(gpsSecret)) {
		t.Fatal("fixture missing EXIF marker")
	}

	out, ext, err := encodeAvatar(bytes.NewReader(in))
	if err != nil || ext != ".jpg" {
		t.Fatalf("encodeAvatar = ext=%q err=%v", ext, err)
	}
	if bytes.Contains(out, []byte(gpsSecret)) || bytes.Contains(out, []byte("Exif")) {
		t.Error("EXIF metadata survived avatar re-encoding")
	}
	cfg, fmtName, err := image.DecodeConfig(bytes.NewReader(out))
	if err != nil || fmtName != "jpeg" || cfg.Width != 256 || cfg.Height != 256 {
		t.Fatalf("decoded = %dx%d %s, %v", cfg.Width, cfg.Height, fmtName, err)
	}

	// Transparent non-square PNG stays PNG and becomes 256x256.
	alphaImg := image.NewNRGBA(image.Rect(0, 0, 500, 300))
	alphaImg.SetNRGBA(250, 150, color.NRGBA{R: 255, G: 0, B: 0, A: 128})
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, alphaImg); err != nil {
		t.Fatal(err)
	}
	outPNG, ext, err := encodeAvatar(&pngBuf)
	if err != nil || ext != ".png" {
		t.Fatalf("transparent PNG = ext=%q err=%v", ext, err)
	}
	cfg, fmtName, err = image.DecodeConfig(bytes.NewReader(outPNG))
	if err != nil || fmtName != "png" || cfg.Width != 256 || cfg.Height != 256 {
		t.Fatalf("PNG decoded = %dx%d %s, %v", cfg.Width, cfg.Height, fmtName, err)
	}

	if _, _, err := encodeAvatar(strings.NewReader("not an image")); err == nil {
		t.Error("garbage accepted as avatar")
	}
}

func TestProfileRoutes(t *testing.T) {
	dir := t.TempDir()
	database, err := db.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })

	avatarDir := filepath.Join(dir, "avatars")
	if err := os.MkdirAll(avatarDir, 0o755); err != nil {
		t.Fatal(err)
	}

	fill := func(n int, b byte) string { return base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{b}, n)) }
	u, err := database.CreateUser("alice", db.Account{
		Salt: fill(16, 1), KDF: db.DefaultKDF, Auth: fill(32, 2), Bundle: "bundle",
		PubDH: fill(32, 3), PubSign: fill(32, 4),
	})
	if err != nil {
		t.Fatal(err)
	}
	tok, _ := database.CreateSession(u.ID)
	sess, _ := database.ValidateSession(tok)

	var notified int
	mux := http.NewServeMux()
	auth := &authHandlers{db: database}
	profileRoutes(mux, auth, database, nil, avatarDir, func(uid int64) {
		if uid == u.ID {
			notified++
		}
	}, nil)
	h := securityHeaders(false, mux)

	upload := func(imgBytes []byte) string {
		t.Helper()
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		fw, err := mw.CreateFormFile("avatar", "me.jpg")
		if err != nil {
			t.Fatal(err)
		}
		fw.Write(imgBytes)
		mw.Close()

		r := httptest.NewRequest("POST", "/profile/avatar", &body)
		r.Header.Set("Content-Type", mw.FormDataContentType())
		r.Header.Set("X-CSRF-Token", sess.CSRFToken)
		r.AddCookie(&http.Cookie{Name: sessionCookie, Value: tok})
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 200 {
			t.Fatalf("upload = %d %s", w.Code, w.Body.String())
		}
		var out map[string]string
		json.Unmarshal(w.Body.Bytes(), &out)
		return out["avatar"]
	}

	av1 := upload(jpegWithExif(t, 400, 300, "secret"))
	if !strings.HasPrefix(av1, "/avatars/") {
		t.Fatalf("avatar URL = %q", av1)
	}
	file1 := filepath.Join(avatarDir, strings.TrimPrefix(av1, "/avatars/"))
	if _, err := os.Stat(file1); err != nil {
		t.Fatalf("stored avatar missing: %v", err)
	}

	// Serving requires auth and sets sandbox CSP.
	r := httptest.NewRequest("GET", av1, nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 401 {
		t.Errorf("unauth avatar GET = %d", w.Code)
	}
	r = httptest.NewRequest("GET", av1, nil)
	r.AddCookie(&http.Cookie{Name: sessionCookie, Value: tok})
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 200 || w.Header().Get("Content-Type") != "image/jpeg" || w.Header().Get("Content-Security-Policy") != "default-src 'none'; sandbox" {
		t.Errorf("auth avatar GET = %d %v", w.Code, w.Header())
	}

	// Path traversal / non-matching names get 404.
	r = httptest.NewRequest("GET", "/avatars/test.db", nil)
	r.AddCookie(&http.Cookie{Name: sessionCookie, Value: tok})
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 404 {
		t.Errorf("non-avatar path = %d", w.Code)
	}

	// Uploading a second avatar removes the first file from disk.
	av2 := upload(jpegWithExif(t, 300, 300, "secret2"))
	if _, err := os.Stat(file1); !os.IsNotExist(err) {
		t.Errorf("previous avatar file still on disk: %v", err)
	}

	// Updating profile fields.
	pBody, _ := json.Marshal(db.Profile{FullName: "Alice Liddell", Nickname: "Ally", LinkPreviews: false})
	r = httptest.NewRequest("POST", "/profile", bytes.NewReader(pBody))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-CSRF-Token", sess.CSRFToken)
	r.AddCookie(&http.Cookie{Name: sessionCookie, Value: tok})
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatalf("POST /profile = %d %s", w.Code, w.Body.String())
	}

	// Deleting avatar clears DB and removes the second file.
	r = httptest.NewRequest("POST", "/profile/avatar/delete", strings.NewReader("{}"))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-CSRF-Token", sess.CSRFToken)
	r.AddCookie(&http.Cookie{Name: sessionCookie, Value: tok})
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 204 {
		t.Fatalf("delete avatar = %d", w.Code)
	}
	file2 := filepath.Join(avatarDir, strings.TrimPrefix(av2, "/avatars/"))
	if _, err := os.Stat(file2); !os.IsNotExist(err) {
		t.Errorf("deleted avatar file still on disk: %v", err)
	}
	if notified != 4 {
		t.Errorf("notified = %d, want 4", notified)
	}
}

func TestProfileEmailVerificationFlow(t *testing.T) {
	dir := t.TempDir()
	database, err := db.Open(filepath.Join(dir, "test.db"))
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
	tok, _ := database.CreateSession(u.ID)
	sess, _ := database.ValidateSession(tok)

	mailer := newMailStore(database, mail.Config{
		Enabled: true,
		Host:    "smtp.chat.test",
		Port:    587,
		From:    "noreply@chat.test",
		TLS:     mail.TLSStartTLS,
	}, "chat.test")
	var sent []mail.Message
	mailer.sendFn = func(_ context.Context, _ mail.Config, _ string, msg mail.Message) error {
		sent = append(sent, msg)
		return nil
	}

	mux := http.NewServeMux()
	auth := &authHandlers{db: database, limiter: newAuthLimiter(false)}
	profileRoutes(mux, auth, database, mailer, filepath.Join(dir, "avatars"), nil, func(_ *http.Request, token string) string {
		return "https://chat.test/auth/verify-email#" + token
	})
	mux.HandleFunc("POST /auth/verify-email", auth.verifyEmail)
	h := securityHeaders(false, mux)

	doJSON := func(method, path string, body any) (*httptest.ResponseRecorder, map[string]any) {
		t.Helper()
		var buf bytes.Buffer
		if body != nil {
			json.NewEncoder(&buf).Encode(body)
		}
		r := httptest.NewRequest(method, path, &buf)
		if body != nil {
			r.Header.Set("Content-Type", "application/json")
		}
		r.Header.Set("X-CSRF-Token", sess.CSRFToken)
		r.AddCookie(&http.Cookie{Name: sessionCookie, Value: tok})
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w, out
	}

	// 1. Initial GET /profile has empty unverified email and smtpConfigured=true.
	w, out := doJSON("GET", "/profile", nil)
	if w.Code != 200 || out["email"] != "" || out["emailVerified"] != false || out["smtpConfigured"] != true {
		t.Fatalf("GET /profile = %d %v", w.Code, out)
	}

	// 2. Saving a new email sends a verification email and marks emailVerified=false.
	w, out = doJSON("POST", "/profile", map[string]any{
		"fullName": "Alice", "nickname": "Ally", "linkPreviews": true, "email": "alice@example.com",
	})
	if w.Code != 200 || out["email"] != "alice@example.com" || out["emailVerified"] != false || out["verificationSent"] != true {
		t.Fatalf("POST /profile set email = %d %v", w.Code, out)
	}
	if len(sent) != 1 || !strings.Contains(sent[0].HTML, "Hello Alice,") {
		t.Fatalf("expected 1 verification email, got %d", len(sent))
	}

	// Extract token from emailed plain-text link and verify via POST /auth/verify-email.
	const prefix = "https://chat.test/auth/verify-email#"
	idx := strings.Index(sent[0].Text, prefix)
	if idx < 0 {
		t.Fatalf("verification link missing from email:\n%s", sent[0].Text)
	}
	vtok := strings.Fields(sent[0].Text[idx+len(prefix):])[0]
	w, vout := doJSON("POST", "/auth/verify-email", map[string]any{"token": vtok})
	if w.Code != 200 || vout["email"] != "alice@example.com" || vout["username"] != "alice" {
		t.Fatalf("POST /auth/verify-email = %d %v", w.Code, vout)
	}

	// 3. Profile now shows verified=true, and saving non-email fields keeps it verified without re-emailing.
	w, out = doJSON("POST", "/profile", map[string]any{
		"fullName": "Alice L.", "nickname": "Ally", "linkPreviews": true, "email": "alice@example.com",
	})
	if w.Code != 200 || out["emailVerified"] != true || len(sent) != 1 {
		t.Fatalf("POST /profile same email = %d %v (sent=%d)", w.Code, out, len(sent))
	}

	// 4. Changing to a new email resets verified=false and sends a new verification link; resend works too.
	w, out = doJSON("POST", "/profile", map[string]any{
		"fullName": "Alice L.", "nickname": "Ally", "linkPreviews": true, "email": "alice@new.test",
	})
	if w.Code != 200 || out["emailVerified"] != false || out["verificationSent"] != true || len(sent) != 2 {
		t.Fatalf("POST /profile changed email = %d %v (sent=%d)", w.Code, out, len(sent))
	}
	w, _ = doJSON("POST", "/profile/email/verify", map[string]any{})
	if w.Code != 204 || len(sent) != 3 {
		t.Fatalf("POST /profile/email/verify = %d (sent=%d)", w.Code, len(sent))
	}
}
