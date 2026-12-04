// Package update checks GitHub Releases for newer hytte versions and updates
// the running binary in place (--update) after verifying its SHA-256 checksum.
package update

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	defaultLatestURL   = "https://api.github.com/repos/hytte-chat/hytte/releases/latest"
	defaultReleasesURL = "https://api.github.com/repos/hytte-chat/hytte/releases?per_page=50"
	checksumAsset      = "checksums.txt"
	maxArchiveBytes    = 200 << 20 // 200 MiB
)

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

// Client talks to GitHub Releases. Zero value uses the default GitHub API.
type Client struct {
	LatestURL   string
	ReleasesURL string
	HTTPClient  *http.Client
	GOOS        string
	GOARCH      string
}

func (c *Client) latestURL() string {
	if c != nil && c.LatestURL != "" {
		return c.LatestURL
	}
	return defaultLatestURL
}

func (c *Client) releasesURL() string {
	if c != nil && c.ReleasesURL != "" {
		return c.ReleasesURL
	}
	return defaultReleasesURL
}

func (c *Client) httpClient(timeout time.Duration) *http.Client {
	if c != nil && c.HTTPClient != nil {
		return c.HTTPClient
	}
	return &http.Client{Timeout: timeout}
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

// Check returns the latest release tag if it is newer than current.
// Dev builds ("dev", "dev-...") return ("", nil) so local runs stay quiet.
func Check(ctx context.Context, current string) (string, error) {
	return (*Client)(nil).Check(ctx, current)
}

// Check queries LatestURL and reports whether a newer release is available.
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

// Run updates the currently running hytte binary in place and prints progress to out.
func Run(ctx context.Context, current string, out io.Writer) error {
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("locating current binary: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	return (*Client)(nil).UpdateTo(ctx, current, exe, out)
}

// UpdateTo downloads, verifies and installs the latest release over targetPath.
func (c *Client) UpdateTo(ctx context.Context, current, targetPath string, out io.Writer) error {
	rel, err := c.fetchLatest(ctx, current)
	if err != nil {
		return fmt.Errorf("checking latest release: %w", err)
	}
	if !isDev(current) && !isNewer(rel.TagName, current) {
		fmt.Fprintf(out, "hytte is already up to date (%s).\n", current)
		return nil
	}

	asset, err := findAsset(rel.Assets, c.goos(), c.goarch())
	if err != nil {
		return err
	}
	expectedSum, err := c.fetchChecksum(ctx, rel.Assets, asset.Name, current)
	if err != nil {
		return err
	}

	fmt.Fprintf(out, "Updating hytte %s → %s (%s)...\n", current, rel.TagName, asset.Name)
	archive, err := c.download(ctx, asset.BrowserDownloadURL, current, 5*time.Minute, maxArchiveBytes)
	if err != nil {
		return fmt.Errorf("downloading %s: %w", asset.Name, err)
	}
	sum := sha256.Sum256(archive)
	if !bytes.Equal(sum[:], expectedSum) {
		return fmt.Errorf("checksum mismatch for %s: expected %x, got %x", asset.Name, expectedSum, sum[:])
	}
	fmt.Fprintf(out, "Checksum verified (%x).\n", sum[:8])

	binName := "hytte"
	if c.goos() == "windows" {
		binName = "hytte.exe"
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

	if err := replaceBinary(targetPath, bin); err != nil {
		if errors.Is(err, os.ErrPermission) {
			return fmt.Errorf("writing %s: %w (try running with sudo)", targetPath, err)
		}
		return fmt.Errorf("replacing %s: %w", targetPath, err)
	}

	fmt.Fprintf(out, "Updated hytte to %s.\n", rel.TagName)
	notes := c.changelogsBetween(ctx, current, rel)
	printChangelogs(out, current, rel.TagName, notes)
	return nil
}

// changelogsBetween returns all non-draft, non-prerelease releases with
// current < version <= target, ordered oldest to newest. Falls back to just
// target if current is a dev build or the releases list can't be fetched.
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
		body := strings.TrimSpace(n.Body)
		if body == "" {
			continue
		}
		parts = append(parts, fmt.Sprintf("## %s\n%s", n.TagName, body))
	}
	if len(parts) == 0 {
		return
	}
	fmt.Fprintf(out, "\nChangelog %s → %s:\n\n%s\n", current, target, strings.Join(parts, "\n\n"))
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
	var url string
	for _, a := range assets {
		if a.Name == checksumAsset {
			url = a.BrowserDownloadURL
			break
		}
	}
	if url == "" {
		return nil, fmt.Errorf("release has no %s", checksumAsset)
	}
	data, err := c.download(ctx, url, current, 30*time.Second, 256<<10)
	if err != nil {
		return nil, fmt.Errorf("downloading %s: %w", checksumAsset, err)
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

func (c *Client) download(ctx context.Context, url, current string, timeout time.Duration, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "hytte/"+current)
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := c.httpClient(timeout).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d from %s", resp.StatusCode, url)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("response from %s exceeds %d bytes", url, limit)
	}
	return data, nil
}

// findAsset matches the archive name template in .goreleaser.yml:
// hytte_<version>_<os>_<arch>[v7].tar.gz (or .zip on Windows).
func findAsset(assets []Asset, goos, goarch string) (Asset, error) {
	arch := goarch
	if arch == "arm" {
		arch = "armv7"
	}
	ext := ".tar.gz"
	if goos == "windows" {
		ext = ".zip"
	}
	suffix := fmt.Sprintf("_%s_%s%s", goos, arch, ext)
	for _, a := range assets {
		if strings.HasPrefix(a.Name, "hytte_") && strings.HasSuffix(a.Name, suffix) {
			return a, nil
		}
	}
	return Asset{}, fmt.Errorf("no release asset found for %s/%s", goos, arch)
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

func replaceBinary(target string, data []byte) error {
	dir := filepath.Dir(target)
	tmp, err := os.CreateTemp(dir, ".hytte-update-*")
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
func isNewer(candidate, current string) bool {
	a, okA := parseSemver(candidate)
	b, okB := parseSemver(current)
	if !okA || !okB {
		return candidate != "" && candidate != current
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
