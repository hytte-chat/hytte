package server

import (
	"errors"
	"fmt"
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

type profileView struct {
	db.Profile
	Avatar           string `json:"avatar,omitempty"`
	Email            string `json:"email"`
	EmailVerified    bool   `json:"emailVerified"`
	SMTPConfigured   bool   `json:"smtpConfigured"`
	VerificationSent bool   `json:"verificationSent,omitempty"`
	EmailError       string `json:"emailError,omitempty"`
}

// profileRoutes mounts profile editing, email management/verification, avatar
// upload/removal, and avatar serving (Phase 6 + FEAT-SMTP). Profiles and
// avatars are server metadata and stay unencrypted; email addresses are private
// to the user and server admins.
// errNoMailOrigin: verification links need a fixed public address (L-4).
const errNoMailOrigin = "verification emails need the server's public address: start hytte with --domain (or --tunnel)"

func profileRoutes(mux *http.ServeMux, auth *authHandlers, database *db.DB, mailer *mailStore, avatarDir string, profileChanged func(int64), verifyURL func(r *http.Request, token string) string) {
	notify := func(userID int64) {
		if profileChanged != nil {
			profileChanged(userID)
		}
	}

	buildView := func(userID int64) (profileView, error) {
		p, av, err := database.GetProfile(userID)
		if err != nil {
			return profileView{}, err
		}
		email, verified, err := database.UserEmailStatus(userID)
		if err != nil {
			return profileView{}, err
		}
		return profileView{
			Profile:        p,
			Avatar:         avatarPath(av),
			Email:          email,
			EmailVerified:  verified,
			SMTPConfigured: mailer != nil && mailer.configured(),
		}, nil
	}

	mux.HandleFunc("GET /profile", auth.requireAuth(func(w http.ResponseWriter, r *http.Request) {
		s, ok := sessionFrom(r)
		if !ok {
			jsonError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		v, err := buildView(s.ID)
		if err != nil {
			log.Printf("Loading profile for %s: %v", s.Username, err)
			jsonError(w, http.StatusInternalServerError, "loading profile failed")
			return
		}
		writeJSON(w, http.StatusOK, v)
	}, false))

	mux.HandleFunc("POST /profile", func(w http.ResponseWriter, r *http.Request) {
		s, _, ok := auth.session(w, r)
		if !ok {
			return
		}
		var in struct {
			db.Profile
			Email *string `json:"email"`
		}
		if !readJSON(w, r, &in) {
			return
		}
		var newEmail string
		if in.Email != nil {
			newEmail = strings.TrimSpace(*in.Email)
			if !db.ValidEmail(newEmail) {
				jsonError(w, http.StatusBadRequest, db.ErrBadEmail.Error())
				return
			}
			curEmail, _, _ := database.UserEmailStatus(s.ID)
			if newEmail != "" && !strings.EqualFold(newEmail, curEmail) && mailer != nil && mailer.configured() {
				if auth.limiter != nil && !auth.limiter.allow(fmt.Sprintf("email-verify:%d", s.ID), 5, 3) {
					jsonError(w, http.StatusTooManyRequests, "too many verification emails — wait a minute and try again")
					return
				}
			}
		}
		if err := database.UpdateProfile(s.ID, in.Profile); err != nil {
			if errors.Is(err, db.ErrBadProfile) {
				jsonError(w, http.StatusBadRequest, err.Error())
				return
			}
			log.Printf("Updating profile for %s: %v", s.Username, err)
			jsonError(w, http.StatusInternalServerError, "saving profile failed")
			return
		}
		var verifySent bool
		var emailErr string
		if in.Email != nil {
			changed, _, err := database.SetUserEmail(s.ID, newEmail)
			if err != nil {
				if errors.Is(err, db.ErrBadEmail) {
					jsonError(w, http.StatusBadRequest, err.Error())
					return
				}
				log.Printf("Updating email for %s: %v", s.Username, err)
				jsonError(w, http.StatusInternalServerError, "saving email failed")
				return
			}
			if changed && newEmail != "" && mailer != nil && mailer.configured() && verifyURL != nil {
				tok, addr, err := database.NewEmailVerifyToken(s.ID)
				if verifyURL(r, "") == "" {
					emailErr = errNoMailOrigin
				} else if err != nil {
					log.Printf("Creating verification token for %s: %v", s.Username, err)
					emailErr = "could not create verification link"
				} else if err := mailer.sendVerifyEmail(r.Context(), addr, s.Username, verifyURL(r, tok)); err != nil {
					log.Printf("Sending verification email for %s: %v", s.Username, err)
					emailErr = err.Error()
				} else {
					verifySent = true
				}
			}
		}
		notify(s.ID)
		v, err := buildView(s.ID)
		if err != nil {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		v.VerificationSent = verifySent
		v.EmailError = emailErr
		writeJSON(w, http.StatusOK, v)
	})

	mux.HandleFunc("POST /profile/email/verify", func(w http.ResponseWriter, r *http.Request) {
		s, _, ok := auth.session(w, r)
		if !ok {
			return
		}
		email, verified, err := database.UserEmailStatus(s.ID)
		if err != nil {
			jsonError(w, http.StatusInternalServerError, "internal error")
			return
		}
		if email == "" {
			jsonError(w, http.StatusBadRequest, "save an email address in your profile first")
			return
		}
		if verified {
			jsonError(w, http.StatusBadRequest, "your email address is already verified")
			return
		}
		if mailer == nil || !mailer.configured() || verifyURL == nil {
			jsonError(w, http.StatusBadRequest, "email delivery (SMTP) is not configured on this server")
			return
		}
		if verifyURL(r, "") == "" {
			jsonError(w, http.StatusBadRequest, errNoMailOrigin)
			return
		}
		if auth.limiter != nil && !auth.limiter.allow(fmt.Sprintf("email-verify:%d", s.ID), 5, 3) {
			jsonError(w, http.StatusTooManyRequests, "too many verification emails — wait a minute and try again")
			return
		}
		tok, addr, err := database.NewEmailVerifyToken(s.ID)
		if err != nil {
			log.Printf("Creating verification token for %s: %v", s.Username, err)
			jsonError(w, http.StatusInternalServerError, "could not create verification link")
			return
		}
		if err := mailer.sendVerifyEmail(r.Context(), addr, s.Username, verifyURL(r, tok)); err != nil {
			log.Printf("Resending verification email for %s: %v", s.Username, err)
			jsonError(w, http.StatusBadGateway, err.Error())
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})

	mux.HandleFunc("POST /profile/avatar", func(w http.ResponseWriter, r *http.Request) {
		s, _, ok := auth.session(w, r)
		if !ok {
			return
		}
		if auth.limiter != nil && !auth.limiter.allow(fmt.Sprintf("avatar:%d", s.ID), 6, 3) {
			jsonError(w, http.StatusTooManyRequests, "too many avatar changes — wait a minute")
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
