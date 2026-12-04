package update

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIsNewer(t *testing.T) {
	cases := []struct {
		cand, cur string
		want      bool
	}{
		{"v0.1.0", "v0.1.0", false},
		{"v0.1.0", "v0.1.0-rc.1", true},
		{"v0.1.0-rc.2", "v0.1.0-rc.1", true},
		{"v0.1.0-rc.1", "v0.1.0", false},
		{"v0.2.0", "v0.1.9", true},
		{"v1.0.0", "v0.9.9", true},
		{"v0.1.0", "v0.2.0", false},
		{"not-semver", "v0.1.0", false},
		{"v0.1.0", "not-semver", false},
	}
	for _, tc := range cases {
		if got := isNewer(tc.cand, tc.cur); got != tc.want {
			t.Errorf("isNewer(%q, %q) = %v, want %v", tc.cand, tc.cur, got, tc.want)
		}
	}
}

func TestFindAsset(t *testing.T) {
	assets := []Asset{
		{Name: "hytte_0.1.0_linux_amd64.tar.gz"},
		{Name: "hytte_0.1.0_linux_armv7.tar.gz"},
		{Name: "hytte_0.1.0_darwin_arm64.tar.gz"},
		{Name: "hytte_0.1.0_windows_amd64.zip"},
		{Name: "checksums.txt"},
	}
	for _, tc := range []struct{ os, arch, want string }{
		{"linux", "amd64", "hytte_0.1.0_linux_amd64.tar.gz"},
		{"linux", "arm", "hytte_0.1.0_linux_armv7.tar.gz"},
		{"darwin", "arm64", "hytte_0.1.0_darwin_arm64.tar.gz"},
		{"windows", "amd64", "hytte_0.1.0_windows_amd64.zip"},
	} {
		a, err := findAsset(assets, tc.os, tc.arch)
		if err != nil || a.Name != tc.want {
			t.Errorf("findAsset(%s/%s) = (%q, %v), want %q", tc.os, tc.arch, a.Name, err, tc.want)
		}
	}
}

func makeTarGz(t *testing.T, name string, content []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(content))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func makeZip(t *testing.T, name string, content []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestCheckAndUpdateTo(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	newBin := []byte("#!/bin/sh\necho hytte v1.0.0\n")
	archive := makeTarGz(t, "hytte", newBin)
	sum := sha256.Sum256(archive)
	checksums := hex.EncodeToString(sum[:]) + "  hytte_1.0.0_linux_amd64.tar.gz\n"
	sig := base64.StdEncoding.EncodeToString(ed25519.Sign(priv, []byte(checksums)))

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest":
			_ = json.NewEncoder(w).Encode(Release{
				TagName: "v1.0.2",
				Body:    "- Bug fixes in 1.0.2\x1b[31mRED\x1b[0m",
				Assets: []Asset{
					{Name: "hytte_1.0.0_linux_amd64.tar.gz", BrowserDownloadURL: srv.URL + "/archive"},
					{Name: "checksums.txt", BrowserDownloadURL: srv.URL + "/checksums"},
					{Name: "checksums.txt.sig", BrowserDownloadURL: srv.URL + "/checksums.sig"},
				},
			})
		case "/releases":
			_ = json.NewEncoder(w).Encode([]Release{
				{TagName: "v1.0.2", Body: "- Bug fixes in 1.0.2\x1b[31mRED\x1b[0m"},
				{TagName: "v1.0.2-rc.1", Body: "- RC skipped", Prerelease: true},
				{TagName: "v1.0.1", Body: "- Improvements in 1.0.1"},
				{TagName: "v1.0.0", Body: "- Initial release"},
			})
		case "/archive":
			w.Write(archive)
		case "/checksums":
			w.Write([]byte(checksums))
		case "/checksums.sig":
			w.Write([]byte(sig))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := &Client{
		LatestURL:    srv.URL + "/latest",
		ReleasesURL:  srv.URL + "/releases",
		HTTPClient:   srv.Client(),
		GOOS:         "linux",
		GOARCH:       "amd64",
		PubKey:       pub,
		AllowAnyHost: true,
	}

	// Dev builds stay quiet on Check.
	if got, err := c.Check(context.Background(), "dev-abc123"); err != nil || got != "" {
		t.Fatalf("dev Check = (%q, %v), want empty", got, err)
	}
	// Older version sees v1.0.2.
	if got, err := c.Check(context.Background(), "v1.0.0"); err != nil || got != "v1.0.2" {
		t.Fatalf("Check(v1.0.0) = (%q, %v), want v1.0.2", got, err)
	}
	// Same version sees nothing.
	if got, err := c.Check(context.Background(), "v1.0.2"); err != nil || got != "" {
		t.Fatalf("Check(v1.0.2) = (%q, %v), want empty", got, err)
	}

	target := filepath.Join(t.TempDir(), "hytte")
	if err := os.WriteFile(target, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := c.UpdateTo(context.Background(), "v1.0.0", target, &out); err != nil {
		t.Fatalf("UpdateTo: %v", err)
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, newBin) {
		t.Fatalf("updated binary = %q, want %q", got, newBin)
	}
	s := out.String()
	i1 := strings.Index(s, "## v1.0.1")
	i2 := strings.Index(s, "## v1.0.2")
	if i1 < 0 || i2 < 0 || i1 > i2 {
		t.Errorf("expected v1.0.1 then v1.0.2 in changelog output:\n%s", s)
	}
	if strings.Contains(s, "Initial release") || strings.Contains(s, "RC skipped") {
		t.Errorf("unexpected release in changelog output:\n%s", s)
	}
	if strings.Contains(s, "\x1b") {
		t.Errorf("ANSI escape sequence was not stripped from changelog:\n%q", s)
	}

	// Tampered checksum with old signature must fail signature verification (HYT-03).
	checksums = strings.Repeat("0", 64) + "  hytte_1.0.0_linux_amd64.tar.gz\n"
	if err := c.UpdateTo(context.Background(), "v1.0.0", target, &out); err == nil || !strings.Contains(err.Error(), "signature verification failed") {
		t.Fatalf("expected signature verification error, got %v", err)
	}

	// Valid signature over wrong checksum must still fail checksum verification.
	sig = base64.StdEncoding.EncodeToString(ed25519.Sign(priv, []byte(checksums)))
	if err := c.UpdateTo(context.Background(), "v1.0.0", target, &out); err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("expected checksum mismatch error, got %v", err)
	}
}

func TestCheckDownloadURL(t *testing.T) {
	if err := checkDownloadURL("https://github.com/hytte-chat/hytte/releases/download/v1.0.0/checksums.txt"); err != nil {
		t.Errorf("github.com rejected: %v", err)
	}
	for _, bad := range []string{
		"http://github.com/hytte-chat/hytte/releases/download/v1.0.0/checksums.txt",
		"https://evil.example/hytte.tar.gz",
	} {
		if err := checkDownloadURL(bad); err == nil {
			t.Errorf("expected rejection for %q", bad)
		}
	}
}

func TestExtractZip(t *testing.T) {
	want := []byte("MZ-fake-exe")
	z := makeZip(t, "hytte.exe", want)
	got, err := extractZip(z, "hytte.exe")
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("extractZip = (%q, %v), want %q", got, err, want)
	}
}
