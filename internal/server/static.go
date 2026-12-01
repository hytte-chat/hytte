package server

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"
)

// staticHandler serves the embedded static files with caching and
// precompressed gzip. Over a slow link (e.g. a free tunnel) this is the
// difference between a page that loads once and one that crawls every time.
type staticHandler struct {
	fsys    fs.FS
	files   http.Handler
	gz      map[string][]byte // path -> gzipped bytes, for compressible types
	version string            // content hash of all static files
}

var compressible = map[string]bool{".css": true, ".js": true, ".json": true, ".svg": true, ".html": true}

func newStaticHandler(fsys fs.FS) (*staticHandler, error) {
	h := &staticHandler{fsys: fsys, files: http.FileServer(http.FS(fsys)), gz: map[string][]byte{}}
	sum := sha256.New()
	err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		sum.Write([]byte(p))
		sum.Write(data)
		if compressible[path.Ext(p)] {
			var buf bytes.Buffer
			zw, _ := gzip.NewWriterLevel(&buf, gzip.BestCompression)
			zw.Write(data)
			zw.Close()
			h.gz[p] = buf.Bytes()
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	h.version = hex.EncodeToString(sum.Sum(nil))[:12]
	return h, nil
}

// ServeHTTP expects the "/static/" prefix already stripped.
func (h *staticHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")

	switch {
	case r.URL.Query().Get("v") == h.version:
		// Versioned URL: the content can never change under it.
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	case strings.HasPrefix(p, "fonts/") || strings.HasPrefix(p, "images/"):
		w.Header().Set("Cache-Control", "public, max-age=604800")
	default:
		w.Header().Set("Cache-Control", "no-cache")
	}

	if gz, ok := h.gz[p]; ok {
		w.Header().Add("Vary", "Accept-Encoding")
		if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			ctype := mime.TypeByExtension(path.Ext(p))
			if ctype == "" {
				ctype = "application/octet-stream"
			}
			w.Header().Set("Content-Type", ctype)
			w.Header().Set("Content-Encoding", "gzip")
			w.Header().Set("ETag", `"`+h.version+`-gz"`)
			if r.Header.Get("If-None-Match") == `"`+h.version+`-gz"` {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Write(gz)
			return
		}
	}
	h.files.ServeHTTP(w, r)
}
