package server

import (
	"bytes"
	"errors"
	"image"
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
	cfgBrandName    = "brand.name"
	cfgBrandWelcome = "brand.welcome"
	cfgBrandLogo    = "brand.logo"

	defaultBrandName    = "hytte"
	defaultBrandWelcome = "a warm little cabin for your team"
	maxBrandLogoBytes   = 1 << 20 // 1 MiB
	maxBrandLogoDim     = 2048
	brandLogoSize       = 128
)

var brandLogoFileRE = regexp.MustCompile(`^[0-9a-f]{32}\.png$`)

// BrandView is the public workspace branding shown on login, header, and PWA manifest.
type BrandView struct {
	Name    string `json:"name"`
	Welcome string `json:"welcome"`
	LogoURL string `json:"logoUrl,omitempty"`
}

type brandStore struct {
	db  *db.DB
	dir string
}

func newBrandStore(database *db.DB, dir string) *brandStore {
	return &brandStore{db: database, dir: dir}
}

func (b *brandStore) get() BrandView {
	out := BrandView{Name: defaultBrandName, Welcome: defaultBrandWelcome}
	if b == nil || b.db == nil {
		return out
	}
	stored, err := b.db.ConfigAll()
	if err != nil {
		log.Printf("Loading branding config: %v", err)
		return out
	}
	if v := strings.TrimSpace(stored[cfgBrandName]); v != "" {
		out.Name = v
	}
	if v, ok := stored[cfgBrandWelcome]; ok {
		out.Welcome = strings.TrimSpace(v)
	}
	if fn := strings.TrimSpace(stored[cfgBrandLogo]); fn != "" && brandLogoFileRE.MatchString(fn) {
		out.LogoURL = "/brand/logo?v=" + fn[:12]
	}
	return out
}

func (b *brandStore) setText(name, welcome string) error {
	name = strings.TrimSpace(name)
	welcome = strings.TrimSpace(welcome)
	if len(name) > 48 || hasCRLF(name) {
		return errors.New("workspace name must be at most 48 characters")
	}
	if len(welcome) > 200 || hasCRLF(welcome) {
		return errors.New("welcome message must be at most 200 characters")
	}
	if err := b.db.ConfigSet(cfgBrandName, name); err != nil {
		return err
	}
	return b.db.ConfigSet(cfgBrandWelcome, welcome)
}

func encodeBrandLogo(r io.Reader) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(r, maxBrandLogoBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return nil, errors.New("empty image")
	}
	if len(raw) > maxBrandLogoBytes {
		return nil, errors.New("logo is too large (max 1 MiB)")
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || cfg.Width < 1 || cfg.Height < 1 || (format != "png" && format != "webp" && format != "jpeg") {
		return nil, errors.New("unsupported logo format: use PNG, WebP, or JPEG")
	}
	if cfg.Width > maxBrandLogoDim || cfg.Height > maxBrandLogoDim {
		return nil, errors.New("logo dimensions must be at most 2048×2048")
	}
	release, err := decodeSlot()
	if err != nil {
		return nil, err
	}
	defer release()
	src, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, errors.New("could not decode logo image")
	}
	sb := src.Bounds()
	w, h := sb.Dx(), sb.Dy()
	nw, nh := w, h
	if w > brandLogoSize || h > brandLogoSize {
		if w >= h {
			nw = brandLogoSize
			nh = max(1, h*brandLogoSize/w)
		} else {
			nh = brandLogoSize
			nw = max(1, w*brandLogoSize/h)
		}
	}
	dst := image.NewNRGBA(image.Rect(0, 0, nw, nh))
	draw.CatmullRom.Scale(dst, dst.Bounds(), src, sb, draw.Src, nil)
	var out bytes.Buffer
	if err := png.Encode(&out, dst); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func (b *brandStore) setLogo(r io.Reader) (string, error) {
	data, err := encodeBrandLogo(r)
	if err != nil {
		return "", err
	}
	tok, err := db.RandomToken()
	if err != nil {
		return "", err
	}
	fn := tok + ".png"
	if err := os.WriteFile(filepath.Join(b.dir, fn), data, 0o600); err != nil {
		return "", err
	}
	old, _, _ := b.db.ConfigGet(cfgBrandLogo)
	if err := b.db.ConfigSet(cfgBrandLogo, fn); err != nil {
		_ = os.Remove(filepath.Join(b.dir, fn))
		return "", err
	}
	if brandLogoFileRE.MatchString(old) && old != fn {
		_ = os.Remove(filepath.Join(b.dir, old))
	}
	return "/brand/logo?v=" + fn[:12], nil
}

func (b *brandStore) clearLogo() error {
	old, _, _ := b.db.ConfigGet(cfgBrandLogo)
	if err := b.db.ConfigSet(cfgBrandLogo, ""); err != nil {
		return err
	}
	if brandLogoFileRE.MatchString(old) {
		_ = os.Remove(filepath.Join(b.dir, old))
	}
	return nil
}

func (b *brandStore) serveLogo(w http.ResponseWriter, r *http.Request) {
	if b == nil || b.db == nil {
		http.NotFound(w, r)
		return
	}
	fn, ok, err := b.db.ConfigGet(cfgBrandLogo)
	if err != nil || !ok || !brandLogoFileRE.MatchString(fn) {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	http.ServeFile(w, r, filepath.Join(b.dir, fn))
}
