// Package update checks GitHub Releases for newer versions of a hytte binary
// (hytte, hytte-tui, hytte-bot) and updates the running binary in place after
// verifying its Ed25519-signed SHA-256 checksums.
package update

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	defaultRepo       = "hytte-chat/hytte"
	defaultBinaryName = "hytte"
	checksumAsset     = "checksums.txt"
	checksumSigAsset  = "checksums.txt.sig"
	maxArchiveBytes   = 200 << 20 // 200 MiB
)

// ReleasePubKeyHex is the hex-encoded 32-byte Ed25519 public key used to verify
// checksums.txt.sig on GitHub Releases (HYT-03). Can be overridden at build time
// with -ldflags "-X hyttechat.com/hytte/pkg/update.ReleasePubKeyHex=<64-hex>".
var ReleasePubKeyHex = "790aeec464373a158ce257bb90adc5b84c3a2e8c7b56fbdd9f71078ac79a0825"

var allowedHosts = map[string]bool{
	"api.github.com":                       true,
	"github.com":                           true,
	"objects.githubusercontent.com":        true,
	"release-assets.githubusercontent.com": true,
}

var ansiRE = regexp.MustCompile(`\x1b(?:\[[0-9;?]*[ -/]*[@-~]|\][^\x07\x1b]*(?:\x07|\x1b\\)|[@-Z\\-_])`)

// Release is the subset of the GitHub Releases API response we use.
type Release struct {
	TagName    string  `json:"tag_name"`
	Body       string  `json:"body"`
	Draft      bool    `json:"draft"`
	Prerelease bool    `json:"prerelease"`
	Assets     []Asset `json:"assets"`
}

// Asset is one downloadable file attached to a GitHub release.
type Asset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

// Client talks to GitHub Releases for one hytte binary. Zero value targets
// hytte-chat/hytte ("hytte"). For companion binaries set Repo and BinaryName
// (e.g. Repo: "hytte-chat/hytte-tui", BinaryName: "hytte-tui").
type Client struct {
	Repo         string            // GitHub "owner/repo" (default "hytte-chat/hytte")
	BinaryName   string            // Executable name without .exe (default "hytte")
	AssetPrefix  string            // Archive name prefix (default BinaryName + "_")
	PubKeyHex    string            // Optional hex Ed25519 pubkey override
	LatestURL    string            // Optional explicit API URL override
	ReleasesURL  string            // Optional explicit releases list URL override
	HTTPClient   *http.Client      // Optional HTTP client
	GOOS         string            // Target OS override (tests)
	GOARCH       string            // Target arch override (tests)
	PubKey       ed25519.PublicKey // Direct pubkey override (tests)
	AllowAnyHost bool              // Allow non-GitHub URLs (tests only)
}

func (c *Client) repo() string {
	if c != nil && strings.TrimSpace(c.Repo) != "" {
		return strings.TrimSpace(c.Repo)
	}
	return defaultRepo
}

func (c *Client) binaryName() string {
	if c != nil && strings.TrimSpace(c.BinaryName) != "" {
		return strings.TrimSpace(c.BinaryName)
	}
	return defaultBinaryName
}

func (c *Client) assetPrefix() string {
	if c != nil && strings.TrimSpace(c.AssetPrefix) != "" {
		return strings.TrimSpace(c.AssetPrefix)
	}
	return c.binaryName() + "_"
}

func (c *Client) pubKey() (ed25519.PublicKey, error) {
	if c != nil && len(c.PubKey) == ed25519.PublicKeySize {
		return c.PubKey, nil
	}
	hexKey := ReleasePubKeyHex
	if c != nil && strings.TrimSpace(c.PubKeyHex) != "" {
		hexKey = c.PubKeyHex
	}
	if strings.TrimSpace(hexKey) == "" {
		return nil, errors.New("release signature verification key is not configured in this build")
	}
	b, err := hex.DecodeString(strings.TrimSpace(hexKey))
	if err != nil || len(b) != ed25519.PublicKeySize {
		return nil, errors.New("invalid embedded release public key")
	}
	return ed25519.PublicKey(b), nil
}

func (c *Client) latestURL() string {
	if c != nil && c.LatestURL != "" {
		return c.LatestURL
	}
	return "https://api.github.com/repos/" + c.repo() + "/releases/latest"
}

func (c *Client) releasesURL() string {
	if c != nil && c.ReleasesURL != "" {
		return c.ReleasesURL
	}
	return "https://api.github.com/repos/" + c.repo() + "/releases?per_page=50"
}

func (c *Client) httpClient(timeout time.Duration) *http.Client {
	var base *http.Client
	if c != nil && c.HTTPClient != nil {
		cp := *c.HTTPClient
		base = &cp
	} else {
		base = &http.Client{Timeout: timeout}
	}
	if c == nil || !c.AllowAnyHost {
		base.CheckRedirect = func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("too many redirects")
			}
			return checkDownloadURL(req.URL.String())
		}
	}
	return base
}

func checkDownloadURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || !allowedHosts[strings.ToLower(u.Hostname())] {
		return fmt.Errorf("disallowed update download URL: %q", raw)
	}
	return nil
}

func sanitizeTerminal(s string) string {
	s = ansiRE.ReplaceAllString(s, "")
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r == '\n' || r == '\t' || (r >= 0x20 && r != 0x7f && (r < 0x80 || r > 0x9f)) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func (c *Client) goos() string {
	if c != nil && c.GOOS != "" {
		return c.GOOS
	}
	return runtime.GOOS
}

func (c *Client) goarch() string {
	if c != nil && c.GOARCH != "" {
		return c.GOARCH
	}
	return runtime.GOARCH
}

// Check queries LatestURL and reports whether a newer release is available.
// Dev builds ("dev", "dev-...") return ("", nil) so local runs stay quiet.
func (c *Client) Check(ctx context.Context, current string) (string, error) {
	if isDev(current) {
		return "", nil
	}
	rel, err := c.fetchLatest(ctx, current)
	if err != nil {
		return "", err
	}
	if isNewer(rel.TagName, current) {
		return rel.TagName, nil
	}
	return "", nil
}

// Run updates the currently running executable in place and prints progress to out.
func (c *Client) Run(ctx context.Context, current string, out io.Writer) error {
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("locating current binary: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	return c.UpdateTo(ctx, current, exe, out)
}

// UpdateTo downloads, verifies and installs the latest release over targetPath.
func (c *Client) UpdateTo(ctx context.Context, current, targetPath string, out io.Writer) error {
	name := c.binaryName()
	rel, err := c.fetchLatest(ctx, current)
	if err != nil {
		return fmt.Errorf("checking latest release: %w", err)
	}
	if !isDev(current) && !isNewer(rel.TagName, current) {
		fmt.Fprintf(out, "%s is already up to date (%s).\n", name, current)
		return nil
	}

	asset, err := findAsset(rel.Assets, c.assetPrefix(), rel.TagName, c.goos(), c.goarch())
	if err != nil {
		return err
	}
	expectedSum, err := c.fetchChecksum(ctx, rel.Assets, asset.Name, current)
	if err != nil {
		return err
	}

	fmt.Fprintf(out, "Updating %s %s → %s (%s)...\n", name, current, rel.TagName, asset.Name)
	archive, err := c.download(ctx, asset.BrowserDownloadURL, current, 5*time.Minute, maxArchiveBytes)
	if err != nil {
		return fmt.Errorf("downloading %s: %w", asset.Name, err)
	}
	sum := sha256.Sum256(archive)
	if !bytes.Equal(sum[:], expectedSum) {
		return fmt.Errorf("checksum mismatch for %s: expected %x, got %x", asset.Name, expectedSum, sum[:])
	}
	fmt.Fprintf(out, "Checksum verified (%x).\n", sum[:8])

	binName := name
	if c.goos() == "windows" {
		binName = name + ".exe"
	}
	var bin []byte
	if strings.HasSuffix(asset.Name, ".zip") {
		bin, err = extractZip(archive, binName)
	} else {
		bin, err = extractTarGz(archive, binName)
	}
	if err != nil {
		return fmt.Errorf("extracting %s: %w", asset.Name, err)
	}

	if err := replaceBinary(targetPath, name, bin); err != nil {
		if errors.Is(err, os.ErrPermission) {
			return fmt.Errorf("writing %s: %w (try running with sudo)", targetPath, err)
		}
		return fmt.Errorf("replacing %s: %w", targetPath, err)
	}

	fmt.Fprintf(out, "Updated %s to %s.\n", name, rel.TagName)
	notes := c.changelogsBetween(ctx, current, rel)
	printChangelogs(out, current, rel.TagName, notes)
	return nil
}

func (c *Client) changelogsBetween(ctx context.Context, current string, target *Release) []Release {
	fallback := []Release{*target}
	if isDev(current) {
		return fallback
	}
	data, err := c.download(ctx, c.releasesURL(), current, 15*time.Second, 4<<20)
	if err != nil {
		return fallback
	}
	var all []Release
	if err := json.Unmarshal(data, &all); err != nil {
		return fallback
	}
	var between []Release
	for _, r := range all {
		if r.Draft || r.Prerelease || r.TagName == "" {
			continue
		}
		if isNewer(r.TagName, current) && !isNewer(r.TagName, target.TagName) {
			between = append(between, r)
		}
	}
	if len(between) == 0 {
		return fallback
	}
	sort.Slice(between, func(i, j int) bool {
		return isNewer(between[j].TagName, between[i].TagName)
	})
	return between
}

func printChangelogs(out io.Writer, current, target string, notes []Release) {
	var parts []string
	for _, n := range notes {
		body := strings.TrimSpace(sanitizeTerminal(n.Body))
		if body == "" {
			continue
		}
		parts = append(parts, fmt.Sprintf("## %s\n%s", sanitizeTerminal(n.TagName), body))
	}
	if len(parts) == 0 {
		return
	}
	fmt.Fprintf(out, "\nChangelog %s → %s:\n\n%s\n", sanitizeTerminal(current), sanitizeTerminal(target), strings.Join(parts, "\n\n"))
}

func (c *Client) fetchLatest(ctx context.Context, current string) (*Release, error) {
	data, err := c.download(ctx, c.latestURL(), current, 10*time.Second, 2<<20)
	if err != nil {
		return nil, err
	}
	var rel Release
	if err := json.Unmarshal(data, &rel); err != nil {
		return nil, fmt.Errorf("parsing release metadata: %w", err)
	}
	if rel.TagName == "" {
		return nil, errors.New("release metadata missing tag_name")
	}
	return &rel, nil
}

func (c *Client) fetchChecksum(ctx context.Context, assets []Asset, assetName, current string) ([]byte, error) {
	pub, err := c.pubKey()
	if err != nil {
		return nil, err
	}
	var sumURL, sigURL string
	for _, a := range assets {
		switch a.Name {
		case checksumAsset:
			sumURL = a.BrowserDownloadURL
		case checksumSigAsset:
			sigURL = a.BrowserDownloadURL
		}
	}
	if sumURL == "" {
		return nil, fmt.Errorf("release has no %s", checksumAsset)
	}
	if sigURL == "" {
		return nil, fmt.Errorf("release has no %s signature", checksumSigAsset)
	}
	data, err := c.download(ctx, sumURL, current, 30*time.Second, 256<<10)
	if err != nil {
		return nil, fmt.Errorf("downloading %s: %w", checksumAsset, err)
	}
	sigRaw, err := c.download(ctx, sigURL, current, 30*time.Second, 4<<10)
	if err != nil {
		return nil, fmt.Errorf("downloading %s: %w", checksumSigAsset, err)
	}
	sig, err := decodeEd25519Sig(sigRaw)
	if err != nil || !ed25519.Verify(pub, data, sig) {
		return nil, fmt.Errorf("release signature verification failed for %s", checksumAsset)
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && fields[1] == assetName {
			sum, err := hex.DecodeString(fields[0])
			if err != nil || len(sum) != sha256.Size {
				return nil, fmt.Errorf("invalid SHA-256 for %s in %s", assetName, checksumAsset)
			}
			return sum, nil
		}
	}
	return nil, fmt.Errorf("no checksum for %s in %s", assetName, checksumAsset)
}

func decodeEd25519Sig(raw []byte) ([]byte, error) {
	if len(raw) == ed25519.SignatureSize {
		return raw, nil
	}
	s := strings.TrimSpace(string(raw))
	if b, err := base64.StdEncoding.DecodeString(s); err == nil && len(b) == ed25519.SignatureSize {
		return b, nil
	}
	if b, err := hex.DecodeString(s); err == nil && len(b) == ed25519.SignatureSize {
		return b, nil
	}
	return nil, errors.New("invalid signature encoding")
}

func (c *Client) download(ctx context.Context, rawURL, current string, timeout time.Duration, limit int64) ([]byte, error) {
	if c == nil || !c.AllowAnyHost {
		if err := checkDownloadURL(rawURL); err != nil {
			return nil, err
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", c.binaryName()+"/"+current)
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := c.httpClient(timeout).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d from %s", resp.StatusCode, rawURL)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("response from %s exceeds %d bytes", rawURL, limit)
	}
	return data, nil
}

// findAsset finds the archive named exactly by the GoReleaser template
// <prefix><version>_<os>_<arch>[v7].tar.gz (or .zip on Windows) for the
// release's tag. The name, with project and version, is what the signed
// checksums.txt vouches for, so an old signed build (rollback) or another
// project's build can't be passed off as this release (M-6).
func findAsset(assets []Asset, prefix, tag, goos, goarch string) (Asset, error) {
	if _, ok := parseSemver(tag); !ok {
		return Asset{}, fmt.Errorf("release tag %q is not a version", tag)
	}
	version := strings.TrimPrefix(strings.TrimSpace(tag), "v")
	for _, r := range version {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '.' || r == '-' || r == '+') {
			return Asset{}, fmt.Errorf("release tag %q is not a version", tag)
		}
	}
	arch := goarch
	if arch == "arm" {
		arch = "armv7"
	}
	ext := ".tar.gz"
	if goos == "windows" {
		ext = ".zip"
	}
	want := fmt.Sprintf("%s%s_%s_%s%s", prefix, version, goos, arch, ext)
	for _, a := range assets {
		if a.Name == want {
			return a, nil
		}
	}
	return Asset{}, fmt.Errorf("no release asset %s for %s/%s", want, goos, arch)
}

func extractTarGz(archive []byte, binName string) ([]byte, error) {
	gz, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return nil, err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		if hdr.Typeflag == tar.TypeReg && path.Base(hdr.Name) == binName {
			return io.ReadAll(io.LimitReader(tr, maxArchiveBytes))
		}
	}
	return nil, fmt.Errorf("%s not found in archive", binName)
}

func extractZip(archive []byte, binName string) ([]byte, error) {
	zr, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		return nil, err
	}
	for _, f := range zr.File {
		if !f.FileInfo().IsDir() && path.Base(f.Name) == binName {
			rc, err := f.Open()
			if err != nil {
				return nil, err
			}
			defer rc.Close()
			return io.ReadAll(io.LimitReader(rc, maxArchiveBytes))
		}
	}
	return nil, fmt.Errorf("%s not found in zip archive", binName)
}

func replaceBinary(target, name string, data []byte) error {
	dir := filepath.Dir(target)
	tmp, err := os.CreateTemp(dir, "."+name+"-update-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o755); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}

	if runtime.GOOS == "windows" {
		old := target + ".old"
		_ = os.Remove(old)
		if err := os.Rename(target, old); err != nil {
			return err
		}
		if err := os.Rename(tmpPath, target); err != nil {
			_ = os.Rename(old, target)
			return err
		}
		cleanup = false
		return nil
	}
	if err := os.Rename(tmpPath, target); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func isDev(v string) bool {
	return v == "" || v == "dev" || strings.HasPrefix(v, "dev-")
}

type semver struct {
	major, minor, patch int
	pre                 string
}

func parseSemver(s string) (semver, bool) {
	s = strings.TrimPrefix(strings.TrimSpace(s), "v")
	var pre string
	if i := strings.IndexByte(s, '-'); i >= 0 {
		pre = s[i+1:]
		s = s[:i]
	}
	if i := strings.IndexByte(s, '+'); i >= 0 {
		s = s[:i]
	}
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return semver{}, false
	}
	maj, err1 := strconv.Atoi(parts[0])
	min, err2 := strconv.Atoi(parts[1])
	pat, err3 := strconv.Atoi(parts[2])
	if err1 != nil || err2 != nil || err3 != nil || maj < 0 || min < 0 || pat < 0 {
		return semver{}, false
	}
	return semver{maj, min, pat, pre}, true
}

// isNewer reports whether candidate is strictly newer than current.
// Non-semver strings are refused (fail closed, HYT-03).
func isNewer(candidate, current string) bool {
	a, okA := parseSemver(candidate)
	b, okB := parseSemver(current)
	if !okA || !okB {
		return false
	}
	if a.major != b.major {
		return a.major > b.major
	}
	if a.minor != b.minor {
		return a.minor > b.minor
	}
	if a.patch != b.patch {
		return a.patch > b.patch
	}
	// Release > prerelease of the same version (v0.1.0 > v0.1.0-rc.1).
	if a.pre == "" && b.pre != "" {
		return true
	}
	if a.pre != "" && b.pre == "" {
		return false
	}
	return a.pre > b.pre
}
