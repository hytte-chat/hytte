package server

import (
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"hyttechat.com/hytte/internal/backup"
	"hyttechat.com/hytte/internal/db"
)

const maxRestoreUploadBytes = 1 << 30 // 1 GiB cap for uploaded backup archives

var errRestoreInProgress = errors.New("a restore is already in progress")

func (h *adminHandlers) requireOwner(w http.ResponseWriter, s db.Session, action string) bool {
	if ok, _ := h.db.IsOwner(s.ID); !ok {
		jsonError(w, http.StatusForbidden, "only an owner can "+action)
		return false
	}
	return true
}

func (h *adminHandlers) backupList(w http.ResponseWriter, r *http.Request, s db.Session) {
	if !h.requireOwner(w, s, "manage backups") {
		return
	}
	dir := strings.TrimSpace(h.backupDir)
	list := []backup.BackupInfo{}
	if dir != "" {
		var err error
		list, err = backup.List(dir)
		if err != nil {
			h.fail(w, "Listing backups", err)
			return
		}
	}
	interval := ""
	if h.backupInterval > 0 {
		interval = h.backupInterval.String()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"backupDirConfigured": dir != "",
		"interval":            interval,
		"keep":                h.backupKeep,
		"canRestore":          h.triggerRestore != nil,
		"backups":             list,
	})
}

func (h *adminHandlers) backupDownloadLive(w http.ResponseWriter, r *http.Request, s db.Session) {
	if !h.requireOwner(w, s, "download backups") {
		return
	}
	if strings.TrimSpace(h.dataDir) == "" {
		jsonError(w, http.StatusInternalServerError, "backup unavailable")
		return
	}
	var in struct {
		Auth string `json:"auth"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if h.auth != nil && !h.auth.stepUp(w, r, s.ID, in.Auth) {
		return
	}

	tmpDir, err := os.MkdirTemp("", "hytte-admin-bak-*")
	if err != nil {
		h.fail(w, "Creating backup", err)
		return
	}
	defer os.RemoveAll(tmpDir)
	_ = os.Chmod(tmpDir, 0o700)

	now := time.Now().UTC()
	filename := fmt.Sprintf("hytte-backup-%s.tar.gz", now.Format("20060102-150405Z"))
	outPath := filepath.Join(tmpDir, filename)

	manifest, err := backup.Create(r.Context(), backup.CreateOptions{
		DataDir:      h.dataDir,
		DB:           h.db,
		OutputPath:   outPath,
		HytteVersion: h.version,
		Now:          now,
	})
	if err != nil {
		h.fail(w, "Creating backup", err)
		return
	}

	h.audit(s, "backup download", filename, fmt.Sprintf("schema=%d files=%d", manifest.SchemaVersion, len(manifest.Files)))
	streamBackupFile(w, outPath, filename)
}

func (h *adminHandlers) backupCreateSaved(w http.ResponseWriter, r *http.Request, s db.Session) {
	if !h.requireOwner(w, s, "create backups") {
		return
	}
	dir := strings.TrimSpace(h.backupDir)
	if dir == "" {
		jsonError(w, http.StatusBadRequest, "no --backup-dir configured on this server")
		return
	}
	var in struct {
		Auth string `json:"auth"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if h.auth != nil && !h.auth.stepUp(w, r, s.ID, in.Auth) {
		return
	}

	outPath, err := backup.RunScheduledOnce(r.Context(), backup.ScheduleOptions{
		DataDir:      h.dataDir,
		DB:           h.db,
		BackupDir:    dir,
		Keep:         h.backupKeep,
		HytteVersion: h.version,
	}, time.Now().UTC())
	if err != nil {
		h.fail(w, "Creating backup", err)
		return
	}

	name := filepath.Base(outPath)
	h.audit(s, "backup create", name, "")
	list, err := backup.List(dir)
	if err != nil {
		h.fail(w, "Listing backups", err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"name":    name,
		"backups": list,
	})
}

func (h *adminHandlers) backupDownloadSaved(w http.ResponseWriter, r *http.Request, s db.Session) {
	if !h.requireOwner(w, s, "download backups") {
		return
	}
	dir := strings.TrimSpace(h.backupDir)
	if dir == "" {
		jsonError(w, http.StatusBadRequest, "no --backup-dir configured on this server")
		return
	}
	var in struct {
		Name string `json:"name"`
		Auth string `json:"auth"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if !backup.SafeBackupName(in.Name) {
		jsonError(w, http.StatusBadRequest, "invalid backup filename")
		return
	}
	if h.auth != nil && !h.auth.stepUp(w, r, s.ID, in.Auth) {
		return
	}

	fullPath := filepath.Join(dir, in.Name)
	if _, err := os.Stat(fullPath); errors.Is(err, os.ErrNotExist) {
		jsonError(w, http.StatusNotFound, "backup not found")
		return
	} else if err != nil {
		h.fail(w, "Opening backup", err)
		return
	}
	h.audit(s, "backup download", in.Name, "saved")
	streamBackupFile(w, fullPath, in.Name)
}

func (h *adminHandlers) backupDeleteSaved(w http.ResponseWriter, r *http.Request, s db.Session) {
	if !h.requireOwner(w, s, "delete backups") {
		return
	}
	dir := strings.TrimSpace(h.backupDir)
	if dir == "" {
		jsonError(w, http.StatusBadRequest, "no --backup-dir configured on this server")
		return
	}
	var in struct {
		Name string `json:"name"`
		Auth string `json:"auth"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if !backup.SafeBackupName(in.Name) {
		jsonError(w, http.StatusBadRequest, "invalid backup filename")
		return
	}
	if h.auth != nil && !h.auth.stepUp(w, r, s.ID, in.Auth) {
		return
	}

	fullPath := filepath.Join(dir, in.Name)
	if err := os.Remove(fullPath); errors.Is(err, os.ErrNotExist) {
		jsonError(w, http.StatusNotFound, "backup not found")
		return
	} else if err != nil {
		h.fail(w, "Deleting backup", err)
		return
	}
	h.audit(s, "backup delete", in.Name, "")
	w.WriteHeader(http.StatusNoContent)
}

func (h *adminHandlers) backupRestore(w http.ResponseWriter, r *http.Request, s db.Session) {
	if !h.requireOwner(w, s, "restore backups") {
		return
	}
	if h.triggerRestore == nil {
		jsonError(w, http.StatusServiceUnavailable, "live restore is unavailable in this mode")
		return
	}

	var (
		archivePath string
		removeAfter bool
		targetLabel string
		authKey     string
		confirm     string
	)
	cleanupArchive := func() {
		if removeAfter && archivePath != "" {
			_ = os.Remove(archivePath)
		}
	}

	ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	if strings.HasPrefix(ct, "multipart/form-data") {
		r.Body = http.MaxBytesReader(w, r.Body, maxRestoreUploadBytes+(1<<20))
		mr, err := r.MultipartReader()
		if err != nil {
			jsonError(w, http.StatusBadRequest, "invalid multipart upload")
			return
		}
		for {
			part, err := mr.NextPart()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				cleanupArchive()
				var maxErr *http.MaxBytesError
				if errors.As(err, &maxErr) {
					jsonError(w, http.StatusRequestEntityTooLarge, "backup archive exceeds maximum upload size (1 GiB)")
				} else {
					jsonError(w, http.StatusBadRequest, "reading upload failed")
				}
				return
			}
			switch part.FormName() {
			case "auth":
				b, _ := io.ReadAll(io.LimitReader(part, 4096))
				authKey = string(b)
			case "confirm":
				b, _ := io.ReadAll(io.LimitReader(part, 64))
				confirm = strings.TrimSpace(string(b))
			case "file":
				if archivePath != "" {
					part.Close()
					continue
				}
				tmp, err := os.CreateTemp("", "hytte-restore-upload-*.tar.gz")
				if err != nil {
					part.Close()
					cleanupArchive()
					h.fail(w, "Staging backup upload", err)
					return
				}
				archivePath = tmp.Name()
				removeAfter = true
				targetLabel = filepath.Base(strings.TrimSpace(part.FileName()))
				if targetLabel == "" || targetLabel == "." || targetLabel == "/" {
					targetLabel = "uploaded.tar.gz"
				}
				_ = tmp.Chmod(0o600)
				_, copyErr := io.Copy(tmp, part)
				closeErr := tmp.Close()
				part.Close()
				if copyErr != nil || closeErr != nil {
					cleanupArchive()
					var maxErr *http.MaxBytesError
					if errors.As(copyErr, &maxErr) {
						jsonError(w, http.StatusRequestEntityTooLarge, "backup archive exceeds maximum upload size (1 GiB)")
					} else {
						jsonError(w, http.StatusBadRequest, "receiving backup archive failed")
					}
					return
				}
				continue
			}
			part.Close()
		}
		if archivePath == "" {
			jsonError(w, http.StatusBadRequest, "missing backup archive file")
			return
		}
	} else {
		var in struct {
			Name    string `json:"name"`
			Auth    string `json:"auth"`
			Confirm string `json:"confirm"`
		}
		if !readJSON(w, r, &in) {
			return
		}
		dir := strings.TrimSpace(h.backupDir)
		if dir == "" {
			jsonError(w, http.StatusBadRequest, "no --backup-dir configured on this server")
			return
		}
		if !backup.SafeBackupName(in.Name) {
			jsonError(w, http.StatusBadRequest, "invalid backup filename")
			return
		}
		archivePath = filepath.Join(dir, in.Name)
		if _, err := os.Stat(archivePath); errors.Is(err, os.ErrNotExist) {
			jsonError(w, http.StatusNotFound, "backup not found")
			return
		} else if err != nil {
			h.fail(w, "Opening backup", err)
			return
		}
		targetLabel = in.Name
		authKey = in.Auth
		confirm = strings.TrimSpace(in.Confirm)
	}

	if confirm != "RESTORE" {
		cleanupArchive()
		jsonError(w, http.StatusBadRequest, "confirmation required (type RESTORE)")
		return
	}
	if h.auth != nil && !h.auth.stepUp(w, r, s.ID, authKey) {
		cleanupArchive()
		return
	}

	manifest, err := backup.Verify(r.Context(), archivePath)
	if err != nil {
		cleanupArchive()
		jsonError(w, http.StatusBadRequest, "invalid backup archive: "+err.Error())
		return
	}

	h.audit(s, "backup restore", targetLabel, fmt.Sprintf("schema=%d files=%d", manifest.SchemaVersion, len(manifest.Files)))
	log.Printf("Admin restore initiated by %q from %s (schema v%d, %d files)", s.Username, targetLabel, manifest.SchemaVersion, len(manifest.Files))

	if err := h.triggerRestore(archivePath, removeAfter); err != nil {
		cleanupArchive()
		if errors.Is(err, errRestoreInProgress) {
			jsonError(w, http.StatusConflict, err.Error())
			return
		}
		h.fail(w, "Starting restore", err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"restarting": true,
		"manifest":   manifest,
	})
}

func streamBackupFile(w http.ResponseWriter, filePath, downloadName string) {
	f, err := os.Open(filePath)
	if err != nil {
		jsonError(w, http.StatusInternalServerError, "opening backup failed")
		return
	}
	defer f.Close()
	if st, err := f.Stat(); err == nil {
		w.Header().Set("Content-Length", fmt.Sprintf("%d", st.Size()))
	}
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", downloadName))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = io.Copy(w, f)
}
