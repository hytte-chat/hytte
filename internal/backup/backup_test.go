package backup

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hyttechat.com/hytte/internal/db"
)

func seedDataDir(t *testing.T) (string, *db.DB) {
	t.Helper()
	dataDir := filepath.Join(t.TempDir(), "data")
	for _, sub := range []string{"uploads", "avatars", "emoji", "brand"} {
		if err := os.MkdirAll(filepath.Join(dataDir, sub), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	database, err := db.Open(filepath.Join(dataDir, "hytte.db"))
	if err != nil {
		t.Fatal(err)
	}
	u, _, err := database.CreatePendingUser("alice")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.AddMessage(db.GeneralID, 0, u.ID, "E2:test-ciphertext-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := database.AddScheduled(u.ID, db.GeneralID, 0, "E2:test-scheduled-1", time.Now().Add(time.Hour).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	uploadName := "0123456789abcdef0123456789abcdef"
	uploadBytes := []byte("encrypted-upload-payload")
	if err := os.WriteFile(filepath.Join(dataDir, "uploads", uploadName), uploadBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := database.RecordUpload(uploadName, u.ID, db.GeneralID, int64(len(uploadBytes))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "avatars", "alice.png"), []byte("avatar-bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "emoji", "party.png"), []byte("emoji-bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "brand", "logo.png"), []byte("logo-bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	return dataDir, database
}

func TestHotBackupAndRestoreRoundTrip(t *testing.T) {
	ctx := context.Background()
	srcDir, srcDB := seedDataDir(t)
	defer srcDB.Close()

	// Keep srcDB open with active WAL writes while taking an external CLI-style backup (DB == nil).
	archivePath := filepath.Join(t.TempDir(), "snapshot.tar.gz")
	fixedTime := time.Date(2026, 12, 17, 8, 0, 0, 0, time.UTC)
	manifest, err := Create(ctx, CreateOptions{
		DataDir:      srcDir,
		OutputPath:   archivePath,
		HytteVersion: "v1.4.0-test",
		Now:          fixedTime,
	})
	if err != nil {
		t.Fatalf("Create hot backup failed: %v", err)
	}
	if manifest.HytteVersion != "v1.4.0-test" || manifest.SchemaVersion != db.CurrentSchemaVersion() {
		t.Fatalf("unexpected manifest metadata: %+v", manifest)
	}
	for _, want := range []string{"hytte.db", "uploads/0123456789abcdef0123456789abcdef", "avatars/alice.png", "emoji/party.png", "brand/logo.png"} {
		if _, ok := manifest.Files[want]; !ok {
			t.Errorf("manifest missing %s: %+v", want, manifest.Files)
		}
	}
	st, err := os.Stat(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	if perm := st.Mode().Perm(); perm != 0o600 {
		t.Errorf("archive permissions = %04o, want 0600", perm)
	}

	// Restore into a brand-new directory.
	dstDir := filepath.Join(t.TempDir(), "restored")
	restoredManifest, err := Restore(ctx, RestoreOptions{
		ArchivePath: archivePath,
		DataDir:     dstDir,
	})
	if err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if restoredManifest.SchemaVersion != manifest.SchemaVersion {
		t.Errorf("restored schemaVersion = %d, want %d", restoredManifest.SchemaVersion, manifest.SchemaVersion)
	}

	// Verify 0700 directory and 0600 file permissions.
	dirInfo, err := os.Stat(dstDir)
	if err != nil {
		t.Fatal(err)
	}
	if perm := dirInfo.Mode().Perm(); perm != 0o700 {
		t.Errorf("restored data dir mode = %04o, want 0700", perm)
	}
	for _, rel := range []string{"hytte.db", "uploads/0123456789abcdef0123456789abcdef", "avatars/alice.png", "emoji/party.png", "brand/logo.png"} {
		fi, err := os.Stat(filepath.Join(dstDir, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("missing restored file %s: %v", rel, err)
		}
		if perm := fi.Mode().Perm(); perm != 0o600 {
			t.Errorf("restored file %s mode = %04o, want 0600", rel, perm)
		}
	}
	gotUpload, err := os.ReadFile(filepath.Join(dstDir, "uploads", "0123456789abcdef0123456789abcdef"))
	if err != nil || string(gotUpload) != "encrypted-upload-payload" {
		t.Fatalf("restored upload = %q, err = %v", gotUpload, err)
	}

	// Open the restored DB and verify records survived intact.
	restoredDB, err := db.Open(filepath.Join(dstDir, "hytte.db"))
	if err != nil {
		t.Fatalf("opening restored DB: %v", err)
	}
	defer restoredDB.Close()

	u, err := restoredDB.UserByName("alice")
	if err != nil {
		t.Fatalf("UserByName(alice) in restored DB: %v", err)
	}
	msgs, totalBytes, err := restoredDB.MetricsCounts(ctx)
	if err != nil {
		t.Fatalf("MetricsCounts: %v", err)
	}
	if msgs != 1 || totalBytes != int64(len("encrypted-upload-payload")) || u.Username != "alice" {
		t.Errorf("restored counts: msgs=%d bytes=%d user=%q", msgs, totalBytes, u.Username)
	}
	// Scheduled messages (1.3) are part of the backup.
	if sched, err := restoredDB.ListScheduled(u.ID); err != nil || len(sched) != 1 || sched[0].Content != "E2:test-scheduled-1" {
		t.Errorf("restored scheduled messages: %+v %v", sched, err)
	}
}

func TestRestoreRefusesNonEmptyWithoutForce(t *testing.T) {
	ctx := context.Background()
	srcDir, srcDB := seedDataDir(t)
	archivePath := filepath.Join(t.TempDir(), "inproc.tar.gz")
	if _, err := Create(ctx, CreateOptions{
		DataDir:    srcDir,
		DB:         srcDB,
		OutputPath: archivePath,
	}); err != nil {
		srcDB.Close()
		t.Fatalf("in-process Create failed: %v", err)
	}
	srcDB.Close()

	dstDir := filepath.Join(t.TempDir(), "existing")
	if err := os.MkdirAll(filepath.Join(dstDir, "uploads"), 0o700); err != nil {
		t.Fatal(err)
	}
	staleUpload := filepath.Join(dstDir, "uploads", "stale")
	if err := os.WriteFile(staleUpload, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dstDir, "hytte.db-wal"), []byte("stale-wal"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Must refuse without Force.
	if _, err := Restore(ctx, RestoreOptions{ArchivePath: archivePath, DataDir: dstDir}); err == nil {
		t.Fatal("expected Restore to refuse non-empty directory without --force")
	}
	if _, err := os.Stat(staleUpload); err != nil {
		t.Fatalf("failed Restore modified existing directory: %v", err)
	}

	// Succeeds with Force and removes stale uploads & WAL sidecars.
	if _, err := Restore(ctx, RestoreOptions{ArchivePath: archivePath, DataDir: dstDir, Force: true}); err != nil {
		t.Fatalf("Restore with Force failed: %v", err)
	}
	if _, err := os.Stat(staleUpload); !os.IsNotExist(err) {
		t.Errorf("expected stale upload to be replaced on --force restore")
	}
	if _, err := os.Stat(filepath.Join(dstDir, "hytte.db-wal")); !os.IsNotExist(err) {
		t.Errorf("expected stale WAL file to be removed on --force restore")
	}
}

func TestRestoreRejectsTamperedOrUnsafeArchives(t *testing.T) {
	ctx := context.Background()
	srcDir, srcDB := seedDataDir(t)
	validArchive := filepath.Join(t.TempDir(), "valid.tar.gz")
	if _, err := Create(ctx, CreateOptions{DataDir: srcDir, DB: srcDB, OutputPath: validArchive}); err != nil {
		srcDB.Close()
		t.Fatal(err)
	}
	srcDB.Close()

	// 1. Corrupt an upload file inside the archive so its SHA-256 fails verification.
	corruptArchive := rewriteArchive(t, validArchive, func(name string, body []byte) (string, []byte) {
		if strings.HasPrefix(name, "uploads/") {
			return name, []byte("tampered-ciphertext!!")
		}
		return name, body
	}, nil)
	target1 := filepath.Join(t.TempDir(), "target1")
	if _, err := Restore(ctx, RestoreOptions{ArchivePath: corruptArchive, DataDir: target1}); err == nil || (!strings.Contains(err.Error(), "mismatch")) {
		t.Fatalf("expected checksum/size mismatch error, got: %v", err)
	}
	if _, err := os.Stat(target1); !os.IsNotExist(err) {
		t.Errorf("expected failed restore into new path to clean up empty dir, stat err = %v", err)
	}

	// 2. Path traversal entry ("../escape").
	traversalArchive := buildCustomArchive(t, func(tw *tar.Writer) {
		_ = tw.WriteHeader(&tar.Header{Name: "../escape", Mode: 0o600, Size: 4, Typeflag: tar.TypeReg})
		_, _ = tw.Write([]byte("evil"))
	})
	if _, err := Restore(ctx, RestoreOptions{ArchivePath: traversalArchive, DataDir: filepath.Join(t.TempDir(), "t2")}); err == nil {
		t.Fatal("expected path traversal archive to be rejected")
	}

	// 3. Symlink entry.
	symlinkArchive := buildCustomArchive(t, func(tw *tar.Writer) {
		_ = tw.WriteHeader(&tar.Header{Name: "uploads/link", Linkname: "/etc/passwd", Mode: 0o777, Typeflag: tar.TypeSymlink})
	})
	if _, err := Restore(ctx, RestoreOptions{ArchivePath: symlinkArchive, DataDir: filepath.Join(t.TempDir(), "t3")}); err == nil {
		t.Fatal("expected symlink archive to be rejected")
	}

	// 4. Future schema version in manifest.
	futureArchive := rewriteArchive(t, validArchive, func(name string, body []byte) (string, []byte) {
		if name == "manifest.json" {
			var m Manifest
			_ = json.Unmarshal(body, &m)
			m.SchemaVersion = db.CurrentSchemaVersion() + 99
			out, _ := json.Marshal(m)
			return name, out
		}
		return name, body
	}, nil)
	if _, err := Restore(ctx, RestoreOptions{ArchivePath: futureArchive, DataDir: filepath.Join(t.TempDir(), "t4")}); err == nil || !strings.Contains(err.Error(), "newer than supported") {
		t.Fatalf("expected future schema rejection, got: %v", err)
	}

	// 5. Extra unverified file not listed in manifest.json.
	extraFileArchive := rewriteArchive(t, validArchive, nil, func(tw *tar.Writer) {
		b := []byte("unlisted")
		_ = tw.WriteHeader(&tar.Header{Name: "avatars/unlisted.png", Mode: 0o600, Size: int64(len(b)), Typeflag: tar.TypeReg})
		_, _ = tw.Write(b)
	})
	if _, err := Restore(ctx, RestoreOptions{ArchivePath: extraFileArchive, DataDir: filepath.Join(t.TempDir(), "t5")}); err == nil {
		t.Fatal("expected unlisted file in archive to be rejected")
	}
}

func TestScheduledBackupsAndPrune(t *testing.T) {
	ctx := context.Background()
	srcDir, srcDB := seedDataDir(t)
	defer srcDB.Close()

	backupDir := filepath.Join(t.TempDir(), "backups")
	if err := os.MkdirAll(backupDir, 0o700); err != nil {
		t.Fatal(err)
	}
	// Unrelated file in backupDir must never be deleted by Prune.
	keepNote := filepath.Join(backupDir, "README.txt")
	if err := os.WriteFile(keepNote, []byte("manual note"), 0o600); err != nil {
		t.Fatal(err)
	}

	opts := ScheduleOptions{
		DataDir:      srcDir,
		DB:           srcDB,
		BackupDir:    backupDir,
		Keep:         2,
		HytteVersion: "v1.4.0",
	}
	base := time.Date(2026, 12, 17, 1, 0, 0, 0, time.UTC)
	var created []string
	for i := 0; i < 4; i++ {
		p, err := RunScheduledOnce(ctx, opts, base.Add(time.Duration(i)*time.Hour))
		if err != nil {
			t.Fatalf("RunScheduledOnce %d: %v", i, err)
		}
		created = append(created, filepath.Base(p))
	}

	remaining, err := listScheduledBackups(backupDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(remaining) != 2 {
		t.Fatalf("remaining backups = %v, want 2 newest", remaining)
	}
	if remaining[0] != created[2] || remaining[1] != created[3] {
		t.Errorf("remaining = %v, want [%s %s]", remaining, created[2], created[3])
	}
	if _, err := os.Stat(keepNote); err != nil {
		t.Errorf("unrelated file removed by Prune: %v", err)
	}
}

func buildCustomArchive(t *testing.T, fn func(*tar.Writer)) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "custom.tar.gz")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	gzw := gzip.NewWriter(f)
	tw := tar.NewWriter(gzw)
	fn(tw)
	_ = tw.Close()
	_ = gzw.Close()
	_ = f.Close()
	return p
}

func rewriteArchive(t *testing.T, src string, mutate func(string, []byte) (string, []byte), appendFn func(*tar.Writer)) string {
	t.Helper()
	in, err := os.Open(src)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	gzr, err := gzip.NewReader(in)
	if err != nil {
		t.Fatal(err)
	}
	defer gzr.Close()
	tr := tar.NewReader(gzr)

	type entry struct {
		name string
		body []byte
	}
	var entries []entry
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		if _, err := io.Copy(&buf, tr); err != nil {
			t.Fatal(err)
		}
		name, body := hdr.Name, buf.Bytes()
		if mutate != nil {
			name, body = mutate(name, body)
		}
		entries = append(entries, entry{name: name, body: body})
	}

	// Ensure sha256 import stays used if helper extended.
	_ = hex.EncodeToString(sha256.New().Sum(nil))

	return buildCustomArchive(t, func(tw *tar.Writer) {
		for _, e := range entries {
			_ = tw.WriteHeader(&tar.Header{
				Name:     e.name,
				Mode:     0o600,
				Size:     int64(len(e.body)),
				ModTime:  time.Now().UTC(),
				Typeflag: tar.TypeReg,
			})
			_, _ = tw.Write(e.body)
		}
		if appendFn != nil {
			appendFn(tw)
		}
	})
}

// A small archive that expands far beyond its size (gzip bomb) is refused
// before it fills the disk.
func TestRestoreRefusesGzipBomb(t *testing.T) {
	old := restoreMinBudget
	restoreMinBudget = 1 << 20
	t.Cleanup(func() { restoreMinBudget = old })
	zeros := make([]byte, 8<<20) // compresses to a few KB
	bomb := buildCustomArchive(t, func(tw *tar.Writer) {
		_ = tw.WriteHeader(&tar.Header{Name: "uploads/" + strings.Repeat("a", 32), Mode: 0o600, Size: int64(len(zeros)), Typeflag: tar.TypeReg})
		_, _ = tw.Write(zeros)
	})
	_, err := Restore(context.Background(), RestoreOptions{ArchivePath: bomb, DataDir: filepath.Join(t.TempDir(), "t")})
	if !errors.Is(err, errRestoreTooLarge) {
		t.Fatalf("gzip bomb: %v", err)
	}
}
