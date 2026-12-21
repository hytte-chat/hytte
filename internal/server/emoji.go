package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/gif"
	"image/png"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"

	"hyttechat.com/hytte/internal/db"
)

const (
	maxEmojiBytes  = 256 << 10 // 256 KiB upload cap
	maxEmojiSize   = 128       // static PNG/WebP resized to fit 128x128
	maxEmojiDim    = 1024      // guard against decompression bombs
	maxEmojiFrames = 128       // cap animated GIF frames
)

var emojiFileRE = regexp.MustCompile(`^[0-9a-f]{32}\.(png|gif)$`)

var (
	errEmojiTooLarge = errors.New("emoji image is too large (max 256 KiB)")
	errBadEmojiImage = errors.New("unsupported emoji image: use PNG, WebP, or GIF")
)

// encodeCustomEmoji validates and normalizes a custom emoji upload.
// Static PNG/WebP images are resized to fit 128x128 (preserving aspect ratio
// and transparency) and re-encoded as PNG (stripping metadata). GIFs are
// decoded with gif.DecodeAll to verify validity and frame/dimension caps.
func encodeCustomEmoji(r io.Reader) (data []byte, contentType, ext string, err error) {
	raw, err := io.ReadAll(io.LimitReader(r, maxEmojiBytes+1))
	if err != nil {
		return nil, "", "", err
	}
	if len(raw) == 0 {
		return nil, "", "", errBadEmojiImage
	}
	if len(raw) > maxEmojiBytes {
		return nil, "", "", errEmojiTooLarge
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || cfg.Width < 1 || cfg.Height < 1 {
		return nil, "", "", errBadEmojiImage
	}
	if cfg.Width > maxEmojiDim || cfg.Height > maxEmojiDim {
		return nil, "", "", errors.New("emoji dimensions must be at most 1024×1024")
	}
	if format == "gif" {
		// Count frames and their area from the descriptors before decoding
		// anything: 128 full-size frames would be 128 MB of pixels (M-7).
		if err := gifFrameBudget(raw, maxEmojiFrames, maxGIFTotalArea); err != nil {
			if errors.Is(err, errGIFTooLarge) {
				return nil, "", "", errors.New("animated GIF is too large (max 128 frames, 32 megapixels in total)")
			}
			return nil, "", "", errBadEmojiImage
		}
	}
	release, err := decodeSlot()
	if err != nil {
		return nil, "", "", err
	}
	defer release()
	switch format {
	case "gif":
		g, err := gif.DecodeAll(bytes.NewReader(raw))
		if err != nil || len(g.Image) == 0 {
			return nil, "", "", errBadEmojiImage
		}
		if len(g.Image) > maxEmojiFrames {
			return nil, "", "", errors.New("animated GIF has too many frames (max 128)")
		}
		var out bytes.Buffer
		if err := gif.EncodeAll(&out, g); err != nil {
			return nil, "", "", err
		}
		if out.Len() > maxEmojiBytes {
			return nil, "", "", errEmojiTooLarge
		}
		return out.Bytes(), "image/gif", ".gif", nil

	case "png", "webp":
		src, _, err := image.Decode(bytes.NewReader(raw))
		if err != nil {
			return nil, "", "", errBadEmojiImage
		}
		b := src.Bounds()
		w, h := b.Dx(), b.Dy()
		nw, nh := w, h
		if w > maxEmojiSize || h > maxEmojiSize {
			if w >= h {
				nw = maxEmojiSize
				nh = max(1, h*maxEmojiSize/w)
			} else {
				nh = maxEmojiSize
				nw = max(1, w*maxEmojiSize/h)
			}
		}
		dst := image.NewNRGBA(image.Rect(0, 0, nw, nh))
		draw.CatmullRom.Scale(dst, dst.Bounds(), src, b, draw.Src, nil)
		var out bytes.Buffer
		if err := png.Encode(&out, dst); err != nil {
			return nil, "", "", err
		}
		return out.Bytes(), "image/png", ".png", nil

	default:
		return nil, "", "", errBadEmojiImage
	}
}

// emojiRoutes mounts custom server emoji listing, upload, deletion, and serving (Phase 2.3).
func emojiRoutes(mux *http.ServeMux, auth *authHandlers, database *db.DB, emojiDir string, changed func([]db.CustomEmoji)) {
	notify := func() {
		if changed == nil {
			return
		}
		if list, err := database.ListCustomEmoji(); err == nil {
			changed(list)
		}
	}

	mux.HandleFunc("GET /emoji", auth.requireAuth(auth.requireMFASetUp(func(w http.ResponseWriter, r *http.Request) {
		list, err := database.ListCustomEmoji()
		if err != nil {
			http.Error(w, "could not load emoji", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"emoji": list})
	}), false))

	mux.HandleFunc("POST /emoji", func(w http.ResponseWriter, r *http.Request) {
		s, _, ok := auth.session(w, r)
		if !ok {
			return
		}
		if auth.limiter != nil && !auth.limiter.allow(fmt.Sprintf("emoji:%d", s.ID), 10, 5) {
			jsonError(w, http.StatusTooManyRequests, "too many emoji uploads — wait a minute")
			return
		}
		settings, err := database.Settings()
		if err != nil {
			jsonError(w, http.StatusInternalServerError, "failed to load settings")
			return
		}
		if settings.CustomEmoji != "everyone" {
			admin, err := database.IsAdmin(s.ID)
			if err != nil || !admin {
				jsonError(w, http.StatusForbidden, "only admins can upload custom emoji on this server")
				return
			}
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxEmojiBytes+(64<<10))
		if err := r.ParseMultipartForm(maxEmojiBytes); err != nil {
			jsonError(w, http.StatusRequestEntityTooLarge, "upload too large (max 256 KiB)")
			return
		}
		name := strings.ToLower(strings.TrimSpace(r.FormValue("name")))
		if !db.ValidEmojiName(name) {
			jsonError(w, http.StatusBadRequest, db.ErrInvalidEmojiName.Error())
			return
		}
		file, _, err := r.FormFile("file")
		if err != nil {
			jsonError(w, http.StatusBadRequest, "no image supplied")
			return
		}
		defer file.Close()

		data, ctype, ext, err := encodeCustomEmoji(file)
		if err != nil {
			jsonError(w, http.StatusBadRequest, err.Error())
			return
		}
		tok, err := db.RandomToken()
		if err != nil {
			jsonError(w, http.StatusInternalServerError, "failed to allocate filename")
			return
		}
		stored := tok + ext
		fullPath := filepath.Join(emojiDir, stored)
		if err := os.WriteFile(fullPath, data, 0o600); err != nil {
			jsonError(w, http.StatusInternalServerError, "failed to store emoji")
			return
		}
		em, err := database.AddCustomEmoji(name, ctype, stored, s.ID)
		if err != nil {
			_ = os.Remove(fullPath)
			status := http.StatusInternalServerError
			if errors.Is(err, db.ErrInvalidEmojiName) {
				status = http.StatusBadRequest
			} else if errors.Is(err, db.ErrEmojiExists) {
				status = http.StatusConflict
			}
			jsonError(w, status, err.Error())
			return
		}
		_ = database.Audit(s.Username, "emoji_add", ":"+em.Name+":", "")
		notify()
		writeJSON(w, http.StatusCreated, em)
	})

	mux.HandleFunc("DELETE /emoji/{name}", func(w http.ResponseWriter, r *http.Request) {
		s, _, ok := auth.session(w, r)
		if !ok {
			return
		}
		name := strings.ToLower(strings.TrimSpace(r.PathValue("name")))
		em, err := database.GetCustomEmoji(name)
		if errors.Is(err, db.ErrNotFound) {
			jsonError(w, http.StatusNotFound, "emoji not found")
			return
		}
		if err != nil {
			jsonError(w, http.StatusInternalServerError, "failed to look up emoji")
			return
		}
		admin, _ := database.IsAdmin(s.ID)
		if !admin && em.CreatedByID != s.ID {
			jsonError(w, http.StatusForbidden, "forbidden")
			return
		}
		fileName, err := database.DeleteCustomEmoji(em.Name)
		if err != nil {
			jsonError(w, http.StatusInternalServerError, "failed to delete emoji")
			return
		}
		if emojiFileRE.MatchString(fileName) {
			if err := os.Remove(filepath.Join(emojiDir, fileName)); err != nil && !os.IsNotExist(err) {
				log.Printf("Removing custom emoji file %s: %v", fileName, err)
			}
		}
		_ = database.Audit(s.Username, "emoji_delete", ":"+em.Name+":", "")
		notify()
		w.WriteHeader(http.StatusNoContent)
	})

	mux.HandleFunc("GET /emoji/{name}", auth.requireAuth(func(w http.ResponseWriter, r *http.Request) {
		name := strings.ToLower(strings.TrimSpace(r.PathValue("name")))
		if !db.ValidEmojiName(name) {
			http.NotFound(w, r)
			return
		}
		em, err := database.GetCustomEmoji(name)
		if err != nil || !emojiFileRE.MatchString(em.FileName) {
			http.NotFound(w, r)
			return
		}
		// The type follows the validated file suffix, never the stored
		// column; sandbox keeps the file inert even if opened directly.
		ctype := "image/png"
		if strings.HasSuffix(em.FileName, ".gif") {
			ctype = "image/gif"
		}
		w.Header().Set("Content-Type", ctype)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
		w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
		http.ServeFile(w, r, filepath.Join(emojiDir, em.FileName))
	}, false))
}
