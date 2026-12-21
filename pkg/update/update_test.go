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

func TestFindAssetCompanionBinaries(t *testing.T) {
	assets := []Asset{
		{Name: "hytte-tui_0.2.0_linux_amd64.tar.gz"},
		{Name: "hytte-tui_0.2.0_linux_armv7.tar.gz"},
		{Name: "hytte-tui_0.2.0_darwin_arm64.tar.gz"},
		{Name: "hytte-tui_0.2.0_windows_amd64.zip"},
		{Name: "hytte-bot_0.2.0_linux_amd64.tar.gz"},
		{Name: "checksums.txt"},
	}
	for _, tc := range []struct{ prefix, os, arch, want string }{
		{"hytte-tui_", "linux", "amd64", "hytte-tui_0.2.0_linux_amd64.tar.gz"},
		{"hytte-tui_", "linux", "arm", "hytte-tui_0.2.0_linux_armv7.tar.gz"},
		{"hytte-tui_", "darwin", "arm64", "hytte-tui_0.2.0_darwin_arm64.tar.gz"},
		{"hytte-tui_", "windows", "amd64", "hytte-tui_0.2.0_windows_amd64.zip"},
		{"hytte-bot_", "linux", "amd64", "hytte-bot_0.2.0_linux_amd64.tar.gz"},
	} {
		a, err := findAsset(assets, tc.prefix, "v0.2.0", tc.os, tc.arch)
		if err != nil || a.Name != tc.want {
			t.Errorf("findAsset(%s, %s/%s) = (%q, %v), want %q", tc.prefix, tc.os, tc.arch, a.Name, err, tc.want)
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

func TestUpdateCompanionBinary(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	newBin := []byte("#!/bin/sh\necho hytte-tui v0.3.0\n")
	archive := makeTarGz(t, "hytte-tui", newBin)
	sum := sha256.Sum256(archive)
	checksums := hex.EncodeToString(sum[:]) + "  hytte-tui_0.3.0_linux_amd64.tar.gz\n"
	sig := base64.StdEncoding.EncodeToString(ed25519.Sign(priv, []byte(checksums)))

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest":
			_ = json.NewEncoder(w).Encode(Release{
				TagName: "v0.3.0",
				Body:    "- Added self-update\x1b[31mRED\x1b[0m",
				Assets: []Asset{
					{Name: "hytte-tui_0.3.0_linux_amd64.tar.gz", BrowserDownloadURL: srv.URL + "/archive"},
					{Name: "checksums.txt", BrowserDownloadURL: srv.URL + "/checksums"},
					{Name: "checksums.txt.sig", BrowserDownloadURL: srv.URL + "/checksums.sig"},
				},
			})
		case "/releases":
			_ = json.NewEncoder(w).Encode([]Release{
				{TagName: "v0.3.0", Body: "- Added self-update"},
				{TagName: "v0.2.0", Body: "- Previous release"},
			})
		case "/archive":
			_, _ = w.Write(archive)
		case "/checksums":
			_, _ = w.Write([]byte(checksums))
		case "/checksums.sig":
			_, _ = w.Write([]byte(sig))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := &Client{
		Repo:         "hytte-chat/hytte-tui",
		BinaryName:   "hytte-tui",
		LatestURL:    srv.URL + "/latest",
		ReleasesURL:  srv.URL + "/releases",
		GOOS:         "linux",
		GOARCH:       "amd64",
		PubKey:       pub,
		AllowAnyHost: true,
	}

	if got, err := c.Check(context.Background(), "v0.2.0"); err != nil || got != "v0.3.0" {
		t.Fatalf("Check(v0.2.0) = (%q, %v), want (v0.3.0, nil)", got, err)
	}
	if got, err := c.Check(context.Background(), "dev"); err != nil || got != "" {
		t.Fatalf("Check(dev) = (%q, %v), want ('', nil)", got, err)
	}

	target := filepath.Join(t.TempDir(), "hytte-tui")
	if err := os.WriteFile(target, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := c.UpdateTo(context.Background(), "v0.2.0", target, &out); err != nil {
		t.Fatalf("UpdateTo: %v", err)
	}
	gotBin, err := os.ReadFile(target)
	if err != nil || !bytes.Equal(gotBin, newBin) {
		t.Fatalf("replaced binary mismatch: got %q, err %v", gotBin, err)
	}
	if !strings.Contains(out.String(), "Updated hytte-tui to v0.3.0.") {
		t.Fatalf("unexpected output: %s", out.String())
	}
	if strings.Contains(out.String(), "\x1b[") {
		t.Fatalf("ANSI escape leaked into output: %q", out.String())
	}

	// Tampered checksum with old signature must fail signature verification (HYT-03).
	checksums = strings.Repeat("0", 64) + "  hytte-tui_0.3.0_linux_amd64.tar.gz\n"
	if err := c.UpdateTo(context.Background(), "v0.2.0", target, &out); err == nil || !strings.Contains(err.Error(), "signature verification failed") {
		t.Fatalf("expected signature verification error, got %v", err)
	}

	// Valid signature over wrong checksum must still fail checksum verification.
	sig = base64.StdEncoding.EncodeToString(ed25519.Sign(priv, []byte(checksums)))
	if err := c.UpdateTo(context.Background(), "v0.2.0", target, &out); err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("expected checksum mismatch error, got %v", err)
	}

	// Verify zip extraction for Windows hytte-bot.
	z := makeZip(t, "hytte-bot.exe", []byte("MZ-bot"))
	extracted, err := extractZip(z, "hytte-bot.exe")
	if err != nil || string(extracted) != "MZ-bot" {
		t.Fatalf("extractZip = (%q, %v)", extracted, err)
	}
}

func TestCheckDownloadURL(t *testing.T) {
	if err := checkDownloadURL("https://github.com/hytte-chat/hytte-tui/releases/download/v0.2.0/checksums.txt"); err != nil {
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

func TestDefaultRepoURLs(t *testing.T) {
	c := &Client{Repo: "hytte-chat/hytte-bot", BinaryName: "hytte-bot"}
	if got := c.latestURL(); got != "https://api.github.com/repos/hytte-chat/hytte-bot/releases/latest" {
		t.Fatalf("latestURL = %q", got)
	}
	if got := c.releasesURL(); got != "https://api.github.com/repos/hytte-chat/hytte-bot/releases?per_page=50" {
		t.Fatalf("releasesURL = %q", got)
	}
	if got := c.assetPrefix(); got != "hytte-bot_" {
		t.Fatalf("assetPrefix = %q", got)
	}
}

// M-6: an asset of another version or project, even listed in a validly
// signed checksums.txt, is never installed as this release.
func TestFindAssetExactVersionAndProject(t *testing.T) {
	assets := []Asset{
		{Name: "hytte_1.0.0_linux_amd64.tar.gz"},     // old, vulnerable build re-uploaded
		{Name: "hytte-bot_9.9.9_linux_amd64.tar.gz"}, // other project, same key
		{Name: "hytte_9.9.9_linux_amd64.tar.gz.bak"},
		{Name: "xhytte_9.9.9_linux_amd64.tar.gz"},
	}
	if a, err := findAsset(assets, "hytte_", "v9.9.9", "linux", "amd64"); err == nil {
		t.Fatalf("rollback / replay accepted: %s", a.Name)
	}
	assets = append(assets, Asset{Name: "hytte_9.9.9_linux_amd64.tar.gz"})
	if a, err := findAsset(assets, "hytte_", "v9.9.9", "linux", "amd64"); err != nil || a.Name != "hytte_9.9.9_linux_amd64.tar.gz" {
		t.Fatalf("exact asset = %q, %v", a.Name, err)
	}
	for _, tag := range []string{"latest", "v9.9", "v9.9.9/../x", ""} {
		if _, err := findAsset(assets, "hytte_", tag, "linux", "amd64"); err == nil {
			t.Errorf("tag %q accepted", tag)
		}
	}
}
