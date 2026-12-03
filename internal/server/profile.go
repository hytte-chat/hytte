package server

import (
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"hyttechat.com/hytte/internal/db"
)

var avatarNameRE = regexp.MustCompile(`^[0-9a-f]{32}\.(jpg|png)$`)

func avatarPath(name string) string {
	if name == "" {
		return ""
	}
	return "/avatars/" + name
}

// profileRoutes mounts profile editing, avatar upload/removal, and avatar
// serving (Phase 6). Profiles and avatars are server metadata and stay
// unencrypted.
func profileRoutes(mux *http.ServeMux, auth *authHandlers, database *db.DB, avatarDir string, profileChanged func(int64)) {
	notify := func(userID int64) {
		if profileChanged != nil {
			profileChanged(userID)
		}
	}

	mux.HandleFunc("POST /profile", func(w http.ResponseWriter, r *http.Request) {
		s, _, ok := auth.session(w, r)
		if !ok {
			return
		}
		var in db.Profile
		if !readJSON(w, r, &in) {
			return
		}
		if err := database.UpdateProfile(s.ID, in); err != nil {
			if errors.Is(err, db.ErrBadProfile) {
				jsonError(w, http.StatusBadRequest, err.Error())
				return
			}
			log.Printf("Updating profile for %s: %v", s.Username, err)
			jsonError(w, http.StatusInternalServerError, "saving profile failed")
			return
		}
		notify(s.ID)
		p, av, err := database.GetProfile(s.ID)
		if err != nil {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		writeJSON(w, http.StatusOK, struct {
			db.Profile
			Avatar string `json:"avatar,omitempty"`
		}{p, avatarPath(av)})
	})

	mux.HandleFunc("POST /profile/avatar", func(w http.ResponseWriter, r *http.Request) {
		s, _, ok := auth.session(w, r)
		if !ok {
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxAvatarBytes+(64<<10))
		reader, err := r.MultipartReader()
		if err != nil {
			jsonError(w, http.StatusBadRequest, "expected multipart upload")
			return
		}
		for {
			part, err := reader.NextPart()
			if err == io.EOF {
				break
			}
			if err != nil {
				var maxErr *http.MaxBytesError
				if errors.As(err, &maxErr) {
					jsonError(w, http.StatusRequestEntityTooLarge, errAvatarTooLarge.Error())
					return
				}
				jsonError(w, http.StatusBadRequest, "invalid upload")
				return
			}
			if part.FileName() == "" && part.FormName() != "avatar" {
				continue
			}
			encoded, ext, err := encodeAvatar(part)
			if err != nil {
				var maxErr *http.MaxBytesError
				if errors.Is(err, errAvatarTooLarge) || errors.As(err, &maxErr) {
					jsonError(w, http.StatusRequestEntityTooLarge, errAvatarTooLarge.Error())
					return
				}
				jsonError(w, http.StatusBadRequest, err.Error())
				return
			}
			tok, err := db.RandomToken()
			if err != nil {
				jsonError(w, http.StatusInternalServerError, "internal error")
				return
			}
			filename := tok + ext
			dstPath := filepath.Join(avatarDir, filename)
			if err := os.WriteFile(dstPath, encoded, 0o600); err != nil {
				log.Printf("Writing avatar: %v", err)
				jsonError(w, http.StatusInternalServerError, "saving avatar failed")
				return
			}
			old, err := database.SetAvatar(s.ID, filename)
			if err != nil {
				_ = os.Remove(dstPath)
				log.Printf("Setting avatar for %s: %v", s.Username, err)
				jsonError(w, http.StatusInternalServerError, "saving avatar failed")
				return
			}
			if old != "" && old != filename && avatarNameRE.MatchString(old) {
				_ = os.Remove(filepath.Join(avatarDir, old))
			}
			notify(s.ID)
			writeJSON(w, http.StatusOK, map[string]string{"avatar": avatarPath(filename)})
			return
		}
		jsonError(w, http.StatusBadRequest, "no image supplied")
	})

	mux.HandleFunc("POST /profile/avatar/delete", func(w http.ResponseWriter, r *http.Request) {
		s, _, ok := auth.session(w, r)
		if !ok {
			return
		}
		old, err := database.SetAvatar(s.ID, "")
		if err != nil {
			log.Printf("Clearing avatar for %s: %v", s.Username, err)
			jsonError(w, http.StatusInternalServerError, "removing avatar failed")
			return
		}
		if old != "" && avatarNameRE.MatchString(old) {
			_ = os.Remove(filepath.Join(avatarDir, old))
		}
		notify(s.ID)
		w.WriteHeader(http.StatusNoContent)
	})

	mux.HandleFunc("GET /avatars/{file}", auth.requireAuth(func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("file")
		if !avatarNameRE.MatchString(name) {
			http.NotFound(w, r)
			return
		}
		ct := "image/jpeg"
		if strings.HasSuffix(name, ".png") {
			ct = "image/png"
		}
		h := w.Header()
		h.Set("Content-Type", ct)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
		h.Set("Cache-Control", "private, max-age=31536000, immutable")
		http.ServeFile(w, r, filepath.Join(avatarDir, name))
	}, false))
}
