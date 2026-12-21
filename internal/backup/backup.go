// Package backup creates and restores crash-consistent hot snapshots of a
// hytte data directory (SQLite VACUUM INTO + encrypted uploads, avatars,
// custom emoji, branding assets, and a SHA-256 verified manifest).
package backup

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"hyttechat.com/hytte/internal/db"
)

const (
	ManifestFormat  = 1
	maxManifestSize = 16 << 20 // 16 MiB safety cap for manifest.json
	backupPrefix    = "hytte-backup-"
	backupSuffix    = ".tar.gz"
)

// assetDirs lists the data-directory subdirectories included in backups.
var assetDirs = []string{"uploads", "avatars", "emoji", "brand"}

// FileEntry records the byte size and hex SHA-256 digest of one archived file.
type FileEntry struct {
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// Manifest is stored as manifest.json inside every backup archive.
type Manifest struct {
	Format        int                  `json:"format"`
	HytteVersion  string               `json:"hytteVersion"`
	SchemaVersion int                  `json:"schemaVersion"`
	CreatedAt     string               `json:"createdAt"`
	Files         map[string]FileEntry `json:"files"`
}

// CreateOptions configures a hot backup run.
type CreateOptions struct {
	DataDir      string
	DBPath       string    // defaults to <DataDir>/hytte.db when DB is nil
	DB           *db.DB    // optional in-process open DB handle
	OutputPath   string    // destination .tar.gz path
	HytteVersion string    // build version recorded in manifest.json
	Now          time.Time // optional clock override for tests
}

// RestoreOptions configures a backup restore into DataDir.
type RestoreOptions struct {
	ArchivePath string
	DataDir     string
	DBPath      string // defaults to <DataDir>/hytte.db
	Force       bool   // allow overwriting a non-empty DataDir / existing DB
}

// ScheduleOptions configures periodic automatic backups.
type ScheduleOptions struct {
	DataDir      string
	DB           *db.DB
	BackupDir    string
	Interval     time.Duration
	Keep         int
	HytteVersion string
}

// Create writes a crash-consistent .tar.gz backup archive atomically to
// opts.OutputPath. Safe to call while hytte is actively serving traffic.
func Create(ctx context.Context, opts CreateOptions) (*Manifest, error) {
	if strings.TrimSpace(opts.DataDir) == "" {
		return nil, errors.New("data directory is required")
	}
	if strings.TrimSpace(opts.OutputPath) == "" {
		return nil, errors.New("backup output path is required")
	}
	now := opts.Now.UTC()
	if opts.Now.IsZero() {
		now = time.Now().UTC()
	}

	absOut, err := filepath.Abs(opts.OutputPath)
	if err != nil {
		return nil, fmt.Errorf("resolving output path: %w", err)
	}
	outDir := filepath.Dir(absOut)
	if err := os.MkdirAll(outDir, 0o700); err != nil {
		return nil, fmt.Errorf("creating backup output directory: %w", err)
	}

	// Stage the SQLite VACUUM INTO snapshot in a private 0700 temp directory.
	snapDir, err := os.MkdirTemp(outDir, ".hytte-snap-*")
	if err != nil {
		return nil, fmt.Errorf("creating snapshot temp dir: %w", err)
	}
	defer os.RemoveAll(snapDir)
	_ = os.Chmod(snapDir, 0o700)

	snapDB := filepath.Join(snapDir, "hytte.db")
	var schemaVer int
	if opts.DB != nil {
		schemaVer, err = opts.DB.UserVersion()
		if err != nil {
			return nil, fmt.Errorf("reading schema version: %w", err)
		}
		if err := opts.DB.VacuumInto(ctx, snapDB); err != nil {
			return nil, err
		}
	} else {
		srcDB := opts.DBPath
		if srcDB == "" {
			srcDB = filepath.Join(opts.DataDir, "hytte.db")
		}
		schemaVer, err = db.SnapshotFile(ctx, srcDB, snapDB)
		if err != nil {
			return nil, err
		}
	}

	tmpOut, err := os.CreateTemp(outDir, ".hytte-backup-*.tar.gz.tmp")
	if err != nil {
		return nil, fmt.Errorf("creating temp archive: %w", err)
	}
	tmpOutPath := tmpOut.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			tmpOut.Close()
			_ = os.Remove(tmpOutPath)
		}
	}()
	if err := tmpOut.Chmod(0o600); err != nil {
		return nil, fmt.Errorf("chmod temp archive: %w", err)
	}

	gzw := gzip.NewWriter(tmpOut)
	tw := tar.NewWriter(gzw)

	files := make(map[string]FileEntry)

	// 1. Archive the consistent SQLite snapshot and free the temporary DB copy.
	dbEntry, err := writeFileToTar(tw, snapDB, "hytte.db", now)
	if err != nil {
		return nil, fmt.Errorf("archiving hytte.db: %w", err)
	}
	files["hytte.db"] = dbEntry
	_ = os.Remove(snapDB)

	// 2. Archive asset directories (uploads, avatars, emoji, brand).
	for _, sub := range assetDirs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		dirPath := filepath.Join(opts.DataDir, sub)
		entries, err := os.ReadDir(dirPath)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return nil, fmt.Errorf("reading %s: %w", dirPath, err)
		}
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
		for _, ent := range entries {
			name := ent.Name()
			if strings.HasPrefix(name, ".") || ent.IsDir() {
				continue
			}
			if ent.Type()&os.ModeSymlink != 0 {
				continue
			}
			full := filepath.Join(dirPath, name)
			archName := path.Join(sub, name)
			fe, ok, err := writeOptionalFileToTar(tw, full, archName)
			if err != nil {
				return nil, fmt.Errorf("archiving %s: %w", archName, err)
			}
			if ok {
				files[archName] = fe
			}
		}
	}

	ver := opts.HytteVersion
	if ver == "" {
		ver = "dev"
	}
	manifest := &Manifest{
		Format:        ManifestFormat,
		HytteVersion:  ver,
		SchemaVersion: schemaVer,
		CreatedAt:     now.Format(time.RFC3339),
		Files:         files,
	}
	mBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("marshaling manifest: %w", err)
	}
	mBytes = append(mBytes, '\n')
	if err := tw.WriteHeader(&tar.Header{
		Name:     "manifest.json",
		Mode:     0o600,
		Size:     int64(len(mBytes)),
		ModTime:  now,
		Typeflag: tar.TypeReg,
	}); err != nil {
		return nil, fmt.Errorf("writing manifest header: %w", err)
	}
	if _, err := tw.Write(mBytes); err != nil {
		return nil, fmt.Errorf("writing manifest body: %w", err)
	}

	if err := tw.Close(); err != nil {
		return nil, fmt.Errorf("closing tar archive: %w", err)
	}
	if err := gzw.Close(); err != nil {
		return nil, fmt.Errorf("closing gzip stream: %w", err)
	}
	if err := tmpOut.Sync(); err != nil {
		return nil, fmt.Errorf("syncing archive: %w", err)
	}
	if err := tmpOut.Close(); err != nil {
		return nil, fmt.Errorf("closing archive file: %w", err)
	}
	if err := os.Rename(tmpOutPath, absOut); err != nil {
		return nil, fmt.Errorf("moving backup into place: %w", err)
	}
	_ = os.Chmod(absOut, 0o600)
	cleanupTmp = false
	return manifest, nil
}

func writeFileToTar(tw *tar.Writer, srcPath, archName string, fallbackMod time.Time) (FileEntry, error) {
	f, err := os.Open(srcPath)
	if err != nil {
		return FileEntry{}, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return FileEntry{}, err
	}
	if !st.Mode().IsRegular() {
		return FileEntry{}, fmt.Errorf("%s is not a regular file", srcPath)
	}
	mod := st.ModTime().UTC()
	if mod.IsZero() {
		mod = fallbackMod
	}
	if err := tw.WriteHeader(&tar.Header{
		Name:     archName,
		Mode:     0o600,
		Size:     st.Size(),
		ModTime:  mod,
		Typeflag: tar.TypeReg,
	}); err != nil {
		return FileEntry{}, err
	}
	h := sha256.New()
	n, err := io.CopyN(io.MultiWriter(tw, h), f, st.Size())
	if err != nil {
		return FileEntry{}, err
	}
	return FileEntry{
		Size:   n,
		SHA256: hex.EncodeToString(h.Sum(nil)),
	}, nil
}

// writeOptionalFileToTar archives srcPath if it still exists (a concurrent
// retention or orphan cleanup during a hot backup may delete a file mid-scan).
func writeOptionalFileToTar(tw *tar.Writer, srcPath, archName string) (FileEntry, bool, error) {
	f, err := os.Open(srcPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return FileEntry{}, false, nil
		}
		return FileEntry{}, false, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return FileEntry{}, false, nil
		}
		return FileEntry{}, false, err
	}
	if !st.Mode().IsRegular() {
		return FileEntry{}, false, nil
	}
	if err := tw.WriteHeader(&tar.Header{
		Name:     archName,
		Mode:     0o600,
		Size:     st.Size(),
		ModTime:  st.ModTime().UTC(),
		Typeflag: tar.TypeReg,
	}); err != nil {
		return FileEntry{}, false, err
	}
	h := sha256.New()
	n, err := io.CopyN(io.MultiWriter(tw, h), f, st.Size())
	if err != nil {
		return FileEntry{}, false, err
	}
	return FileEntry{
		Size:   n,
		SHA256: hex.EncodeToString(h.Sum(nil)),
	}, true, nil
}

// BackupInfo describes one archive stored in the configured backup directory.
type BackupInfo struct {
	Name      string `json:"name"`
	Size      int64  `json:"size"`
	CreatedAt int64  `json:"createdAt"` // unix milliseconds
}

// SafeBackupName reports whether name is a safe automatic backup filename
// (no path separators, hidden prefixes, or unexpected characters).
func SafeBackupName(name string) bool {
	if !strings.HasPrefix(name, backupPrefix) || !strings.HasSuffix(name, backupSuffix) {
		return false
	}
	if strings.ContainsAny(name, `/\`) || strings.Contains(name, "..") {
		return false
	}
	for _, r := range name {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.') {
			return false
		}
	}
	return true
}

// List returns automatic backup archives in backupDir sorted newest-first.
func List(backupDir string) ([]BackupInfo, error) {
	if strings.TrimSpace(backupDir) == "" {
		return []BackupInfo{}, nil
	}
	names, err := listScheduledBackups(backupDir)
	if err != nil {
		return nil, err
	}
	out := make([]BackupInfo, 0, len(names))
	for i := len(names) - 1; i >= 0; i-- {
		name := names[i]
		info, err := os.Stat(filepath.Join(backupDir, name))
		if err != nil || info.IsDir() {
			continue
		}
		out = append(out, BackupInfo{
			Name:      name,
			Size:      info.Size(),
			CreatedAt: info.ModTime().UTC().UnixMilli(),
		})
	}
	return out, nil
}

// Verify extracts archivePath into a temporary directory and checks its tar
// entries, manifest, schema version compatibility, SHA-256 digests, and SQLite
// integrity without touching any live data directory.
func Verify(ctx context.Context, archivePath string) (*Manifest, error) {
	if strings.TrimSpace(archivePath) == "" {
		return nil, errors.New("backup archive path is required")
	}
	stageDir, err := os.MkdirTemp("", ".hytte-verify-*")
	if err != nil {
		return nil, fmt.Errorf("creating verification staging directory: %w", err)
	}
	defer os.RemoveAll(stageDir)
	_ = os.Chmod(stageDir, 0o700)
	return extractAndVerify(ctx, archivePath, stageDir)
}

// Restore extraction limits (Info DoS): a small gzip bomb must not fill
// the disk. Real backups are mostly SQLite plus already-compressed media,
// so they expand far less than restoreMaxRatio.
const (
	restoreMaxFiles    = 1_000_000
	restoreMaxRatio    = 50 // up to 50× the archive size…
	errRestoreTooLarge = restoreError("backup archive expands to more than allowed; it may be corrupt or malicious")
)

// restoreMinBudget is always allowed (4 GiB; a variable for tests).
var restoreMinBudget int64 = 4 << 30

type restoreError string

func (e restoreError) Error() string { return string(e) }

func restoreBudget(archiveSize int64) int64 {
	return max(restoreMinBudget, archiveSize*restoreMaxRatio)
}

func extractAndVerify(ctx context.Context, archivePath, stageDir string) (*Manifest, error) {
	archFile, err := os.Open(archivePath)
	if err != nil {
		return nil, fmt.Errorf("opening backup archive: %w", err)
	}
	defer archFile.Close()
	fi, err := archFile.Stat()
	if err != nil {
		return nil, fmt.Errorf("opening backup archive: %w", err)
	}
	budget := restoreBudget(fi.Size())
	files := 0

	gzr, err := gzip.NewReader(archFile)
	if err != nil {
		return nil, fmt.Errorf("reading gzip stream: %w", err)
	}
	defer gzr.Close()

	for _, sub := range assetDirs {
		p := filepath.Join(stageDir, sub)
		if err := os.MkdirAll(p, 0o700); err != nil {
			return nil, fmt.Errorf("creating staged %s: %w", sub, err)
		}
		_ = os.Chmod(p, 0o700)
	}

	tr := tar.NewReader(gzr)
	seen := make(map[string]bool)
	extracted := make(map[string]FileEntry)
	var manifest Manifest
	hasManifest := false

	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("reading tar archive: %w", err)
		}

		clean, isDir, err := validateArchiveEntry(hdr)
		if err != nil {
			return nil, err
		}
		if isDir {
			continue
		}
		if seen[clean] {
			return nil, fmt.Errorf("duplicate archive entry %q", clean)
		}
		seen[clean] = true
		if files++; files > restoreMaxFiles || hdr.Size < 0 || hdr.Size > budget {
			return nil, errRestoreTooLarge
		}

		if clean == "manifest.json" {
			if hdr.Size > maxManifestSize {
				return nil, fmt.Errorf("manifest.json too large (%d bytes)", hdr.Size)
			}
			raw, err := io.ReadAll(io.LimitReader(tr, maxManifestSize+1))
			if err != nil {
				return nil, fmt.Errorf("reading manifest.json: %w", err)
			}
			if int64(len(raw)) != hdr.Size {
				return nil, errors.New("manifest.json size mismatch")
			}
			if err := json.Unmarshal(raw, &manifest); err != nil {
				return nil, fmt.Errorf("parsing manifest.json: %w", err)
			}
			hasManifest = true
			continue
		}

		dstPath := filepath.Join(stageDir, filepath.FromSlash(clean))
		dst, err := os.OpenFile(dstPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return nil, fmt.Errorf("extracting %s: %w", clean, err)
		}
		h := sha256.New()
		// Copy at most the remaining budget (+1 to notice going over),
		// whatever the header claims.
		n, copyErr := io.Copy(io.MultiWriter(dst, h), io.LimitReader(tr, budget+1))
		if copyErr == nil && n > budget {
			copyErr = errRestoreTooLarge
		}
		budget -= n
		syncErr := dst.Sync()
		closeErr := dst.Close()
		if copyErr != nil {
			return nil, fmt.Errorf("extracting %s: %w", clean, copyErr)
		}
		if syncErr != nil {
			return nil, fmt.Errorf("syncing %s: %w", clean, syncErr)
		}
		if closeErr != nil {
			return nil, fmt.Errorf("closing %s: %w", clean, closeErr)
		}
		_ = os.Chmod(dstPath, 0o600)
		extracted[clean] = FileEntry{
			Size:   n,
			SHA256: hex.EncodeToString(h.Sum(nil)),
		}
	}

	if !hasManifest {
		return nil, errors.New("invalid backup archive: missing manifest.json")
	}
	if manifest.Format != ManifestFormat {
		return nil, fmt.Errorf("unsupported backup manifest format %d (expected %d)", manifest.Format, ManifestFormat)
	}
	if manifest.SchemaVersion <= 0 {
		return nil, fmt.Errorf("invalid schema version %d in manifest", manifest.SchemaVersion)
	}
	if manifest.SchemaVersion > db.CurrentSchemaVersion() {
		return nil, fmt.Errorf("backup schema version %d is newer than supported schema %d (upgrade hytte before restoring)",
			manifest.SchemaVersion, db.CurrentSchemaVersion())
	}
	if _, ok := manifest.Files["hytte.db"]; !ok {
		return nil, errors.New("invalid backup manifest: missing hytte.db entry")
	}
	if len(extracted) != len(manifest.Files) {
		return nil, fmt.Errorf("archive file count mismatch: extracted %d files, manifest lists %d", len(extracted), len(manifest.Files))
	}
	for name, want := range manifest.Files {
		got, ok := extracted[name]
		if !ok {
			return nil, fmt.Errorf("missing file %q declared in manifest", name)
		}
		if got.Size != want.Size {
			return nil, fmt.Errorf("size mismatch for %q: got %d bytes, want %d", name, got.Size, want.Size)
		}
		if !strings.EqualFold(got.SHA256, want.SHA256) {
			return nil, fmt.Errorf("SHA-256 checksum mismatch for %q: got %s, want %s", name, got.SHA256, want.SHA256)
		}
	}

	// Verify the SQLite snapshot is uncorrupted and matches the manifest schema version.
	stagedDB := filepath.Join(stageDir, "hytte.db")
	actualSchema, err := db.VerifySnapshot(ctx, stagedDB)
	if err != nil {
		return nil, fmt.Errorf("verifying restored database: %w", err)
	}
	if actualSchema != manifest.SchemaVersion {
		return nil, fmt.Errorf("database schema version (%d) does not match manifest (%d)", actualSchema, manifest.SchemaVersion)
	}
	return &manifest, nil
}

// Restore verifies a backup archive's manifest, SHA-256 checksums, and SQLite
// integrity before atomically restoring it into opts.DataDir with 0700/0600
// permissions. Refuses to overwrite a non-empty DataDir unless opts.Force is true.
func Restore(ctx context.Context, opts RestoreOptions) (*Manifest, error) {
	if strings.TrimSpace(opts.ArchivePath) == "" {
		return nil, errors.New("backup archive path is required")
	}
	if strings.TrimSpace(opts.DataDir) == "" {
		return nil, errors.New("data directory is required")
	}

	absDataDir, err := filepath.Abs(opts.DataDir)
	if err != nil {
		return nil, fmt.Errorf("resolving data directory: %w", err)
	}
	absDBPath := filepath.Join(absDataDir, "hytte.db")
	if opts.DBPath != "" {
		absDBPath, err = filepath.Abs(opts.DBPath)
		if err != nil {
			return nil, fmt.Errorf("resolving database path: %w", err)
		}
	}

	// Refuse overwriting non-empty targets before creating any directories.
	dataDirExisted := true
	if entries, err := os.ReadDir(absDataDir); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("checking data directory %s: %w", absDataDir, err)
		}
		dataDirExisted = false
	} else if len(entries) > 0 && !opts.Force {
		return nil, fmt.Errorf("data directory %s is not empty (pass --force to overwrite)", opts.DataDir)
	}
	if !opts.Force {
		for _, p := range []string{absDBPath, absDBPath + "-wal", absDBPath + "-shm"} {
			if _, err := os.Stat(p); err == nil {
				return nil, fmt.Errorf("database %s already exists (pass --force to overwrite)", p)
			}
		}
	}

	if err := os.MkdirAll(absDataDir, 0o700); err != nil {
		return nil, fmt.Errorf("creating data directory: %w", err)
	}
	_ = os.Chmod(absDataDir, 0o700)
	restoreSucceeded := false
	defer func() {
		if !restoreSucceeded && !dataDirExisted {
			_ = os.Remove(absDataDir)
		}
	}()

	// Stage inside absDataDir so final swaps are guaranteed same-filesystem
	// renames (including when absDataDir is a Docker /data mount point).
	stageDir, err := os.MkdirTemp(absDataDir, ".hytte-restore-*")
	if err != nil {
		return nil, fmt.Errorf("creating staging directory: %w", err)
	}
	defer os.RemoveAll(stageDir)
	_ = os.Chmod(stageDir, 0o700)

	manifest, err := extractAndVerify(ctx, opts.ArchivePath, stageDir)
	if err != nil {
		return nil, err
	}
	stagedDB := filepath.Join(stageDir, "hytte.db")

	// Atomically swap staged directories and database into place with rollback on failure.
	oldDir, err := os.MkdirTemp(absDataDir, ".hytte-old-*")
	if err != nil {
		return nil, fmt.Errorf("creating rollback directory: %w", err)
	}
	defer os.RemoveAll(oldDir)

	type movedPair struct{ target, backup string }
	var moved []movedPair
	var placed []string
	rollback := func() {
		for i := len(placed) - 1; i >= 0; i-- {
			_ = os.RemoveAll(placed[i])
		}
		for i := len(moved) - 1; i >= 0; i-- {
			_ = os.Rename(moved[i].backup, moved[i].target)
		}
	}

	for _, sub := range assetDirs {
		target := filepath.Join(absDataDir, sub)
		if _, err := os.Lstat(target); err == nil {
			bak := filepath.Join(oldDir, sub)
			if err := os.Rename(target, bak); err != nil {
				rollback()
				return nil, fmt.Errorf("moving existing %s aside: %w", sub, err)
			}
			moved = append(moved, movedPair{target: target, backup: bak})
		}
		if err := os.Rename(filepath.Join(stageDir, sub), target); err != nil {
			rollback()
			return nil, fmt.Errorf("installing restored %s: %w", sub, err)
		}
		placed = append(placed, target)
		_ = os.Chmod(target, 0o700)
	}

	if err := os.MkdirAll(filepath.Dir(absDBPath), 0o700); err != nil {
		rollback()
		return nil, fmt.Errorf("creating database directory: %w", err)
	}
	for i, p := range []string{absDBPath, absDBPath + "-wal", absDBPath + "-shm"} {
		if _, err := os.Lstat(p); err == nil {
			bak := filepath.Join(oldDir, fmt.Sprintf("db-%d", i))
			if err := swapMove(p, bak); err != nil {
				rollback()
				return nil, fmt.Errorf("moving existing %s aside: %w", filepath.Base(p), err)
			}
			moved = append(moved, movedPair{target: p, backup: bak})
		}
	}
	if err := swapMove(stagedDB, absDBPath); err != nil {
		rollback()
		return nil, fmt.Errorf("installing restored database: %w", err)
	}
	_ = os.Chmod(absDBPath, 0o600)

	restoreSucceeded = true
	return manifest, nil
}

func validateArchiveEntry(hdr *tar.Header) (clean string, isDir bool, err error) {
	if hdr.Size < 0 {
		return "", false, fmt.Errorf("invalid negative size in archive entry %q", hdr.Name)
	}
	raw := hdr.Name
	if raw == "" || strings.HasPrefix(raw, "/") || strings.Contains(raw, `\`) {
		return "", false, fmt.Errorf("unsafe archive path %q", raw)
	}
	trimmed := strings.TrimSuffix(raw, "/")
	for _, seg := range strings.Split(trimmed, "/") {
		if seg == "" || seg == "." || seg == ".." || strings.HasPrefix(seg, ".") {
			return "", false, fmt.Errorf("unsafe archive path %q", raw)
		}
	}
	clean = path.Clean(trimmed)

	switch hdr.Typeflag {
	case tar.TypeDir:
		if !isAllowedDir(clean) {
			return "", false, fmt.Errorf("unexpected directory %q in archive", raw)
		}
		return clean, true, nil
	case tar.TypeReg:
		if clean == "manifest.json" || clean == "hytte.db" {
			return clean, false, nil
		}
		dir, base, ok := strings.Cut(clean, "/")
		if !ok || strings.Contains(base, "/") || !isAllowedDir(dir) {
			return "", false, fmt.Errorf("unexpected archive entry %q", raw)
		}
		return clean, false, nil
	default:
		return "", false, fmt.Errorf("unsupported tar entry type %d for %q", hdr.Typeflag, raw)
	}
}

func isAllowedDir(name string) bool {
	for _, d := range assetDirs {
		if name == d {
			return true
		}
	}
	return false
}

// swapMove renames src to dst, falling back to an atomic temp-copy + rename
// when src and dst live on different filesystems (e.g. custom --db path).
func swapMove(src, dst string) error {
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	tmp, err := os.CreateTemp(filepath.Dir(dst), ".hytte-swap-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			tmp.Close()
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		return err
	}
	if _, err := io.Copy(tmp, in); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, dst); err != nil {
		return err
	}
	cleanup = false
	_ = os.Remove(src)
	return nil
}

// ── Scheduled Automatic Backups ─────────────────────────────────────────────

// RunScheduledOnce creates one timestamped backup inside opts.BackupDir and
// prunes older automatic backups beyond opts.Keep (when opts.Keep > 0).
func RunScheduledOnce(ctx context.Context, opts ScheduleOptions, now time.Time) (string, error) {
	if strings.TrimSpace(opts.BackupDir) == "" {
		return "", errors.New("backup directory is required")
	}
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}
	if err := os.MkdirAll(opts.BackupDir, 0o700); err != nil {
		return "", fmt.Errorf("creating backup directory: %w", err)
	}
	_ = os.Chmod(opts.BackupDir, 0o700)

	stamp := now.Format("20060102-150405Z")
	outPath := filepath.Join(opts.BackupDir, backupPrefix+stamp+backupSuffix)
	for seq := 2; ; seq++ {
		if _, err := os.Stat(outPath); errors.Is(err, os.ErrNotExist) {
			break
		}
		outPath = filepath.Join(opts.BackupDir, fmt.Sprintf("%s%s-%d%s", backupPrefix, stamp, seq, backupSuffix))
	}

	if _, err := Create(ctx, CreateOptions{
		DataDir:      opts.DataDir,
		DB:           opts.DB,
		OutputPath:   outPath,
		HytteVersion: opts.HytteVersion,
		Now:          now,
	}); err != nil {
		return "", err
	}
	if opts.Keep > 0 {
		if err := Prune(opts.BackupDir, opts.Keep); err != nil {
			return outPath, fmt.Errorf("pruning old backups: %w", err)
		}
	}
	return outPath, nil
}

// Prune removes the oldest automatic hytte-backup-*.tar.gz files in backupDir
// so at most keep archives remain. Manual files without the prefix/suffix are
// never touched.
func Prune(backupDir string, keep int) error {
	if keep <= 0 {
		return nil
	}
	files, err := listScheduledBackups(backupDir)
	if err != nil || len(files) <= keep {
		return err
	}
	for _, old := range files[:len(files)-keep] {
		if err := os.Remove(filepath.Join(backupDir, old)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// listScheduledBackups returns automatic backup filenames sorted oldest-first.
// Because timestamps use YYYYMMDD-HHMMSSZ, lexical order matches chronological order
// (with modTime tie-breaking for same-second suffixes).
func listScheduledBackups(backupDir string) ([]string, error) {
	entries, err := os.ReadDir(backupDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	type item struct {
		name string
		mod  time.Time
	}
	var items []item
	for _, ent := range entries {
		name := ent.Name()
		if ent.IsDir() || !strings.HasPrefix(name, backupPrefix) || !strings.HasSuffix(name, backupSuffix) {
			continue
		}
		var mod time.Time
		if info, err := ent.Info(); err == nil {
			mod = info.ModTime()
		}
		items = append(items, item{name: name, mod: mod})
	}
	sort.Slice(items, func(i, j int) bool {
		if !items[i].mod.Equal(items[j].mod) && !items[i].mod.IsZero() && !items[j].mod.IsZero() {
			// Primary sort by timestamp prefix in filename; use modTime only for same-second collisions.
			pi := strings.TrimSuffix(strings.TrimPrefix(items[i].name, backupPrefix), backupSuffix)
			pj := strings.TrimSuffix(strings.TrimPrefix(items[j].name, backupPrefix), backupSuffix)
			if len(pi) >= 16 && len(pj) >= 16 && pi[:16] != pj[:16] {
				return pi[:16] < pj[:16]
			}
			return items[i].mod.Before(items[j].mod)
		}
		return items[i].name < items[j].name
	})
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.name
	}
	return out, nil
}

func needsImmediateBackup(backupDir string, interval time.Duration, now time.Time) bool {
	entries, err := os.ReadDir(backupDir)
	if err != nil {
		return true
	}
	var newest time.Time
	for _, ent := range entries {
		name := ent.Name()
		if ent.IsDir() || !strings.HasPrefix(name, backupPrefix) || !strings.HasSuffix(name, backupSuffix) {
			continue
		}
		if info, err := ent.Info(); err == nil && info.ModTime().After(newest) {
			newest = info.ModTime()
		}
	}
	return newest.IsZero() || now.Sub(newest) >= interval
}

// StartScheduler runs periodic hot backups in the background until ctx is canceled.
func StartScheduler(ctx context.Context, opts ScheduleOptions) {
	if strings.TrimSpace(opts.BackupDir) == "" || opts.Interval <= 0 {
		return
	}
	run := func() {
		path, err := RunScheduledOnce(ctx, opts, time.Now().UTC())
		if err != nil {
			log.Printf("Scheduled backup failed: %v", err)
			return
		}
		log.Printf("Saved scheduled backup to %s", path)
	}
	if needsImmediateBackup(opts.BackupDir, opts.Interval, time.Now()) {
		run()
	}
	t := time.NewTicker(opts.Interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			run()
		}
	}
}
