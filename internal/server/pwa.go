package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"path"
	"sort"
	"strings"
)

// Progressive web app (Phase 9): the service worker at /sw.js (push, app
// shell, offline page) and the manifest. Both get the static version
// stamped in, so any front-end change makes the browser update the worker
// and drop the old shell cache.

func pwaRoutes(mux *http.ServeMux, version string, brand *brandStore) error {
	shell, err := shellFiles(version)
	if err != nil {
		return err
	}
	list, _ := json.Marshal(shell)
	sw, err := stamped("static/js/sw.js", "text/javascript; charset=utf-8", version, map[string]string{"__SHELL__": string(list)})
	if err != nil {
		return err
	}
	manifestSrc, err := fs.ReadFile(staticFS, "static/manifest.webmanifest")
	if err != nil {
		return fmt.Errorf("static/manifest.webmanifest: %w", err)
	}
	manifestBase := bytes.ReplaceAll(manifestSrc, []byte("__V__"), []byte(version))
	offline, err := stamped("static/offline.html", "text/html; charset=utf-8", version, nil)
	if err != nil {
		return err
	}
	mux.HandleFunc("GET /sw.js", sw)
	mux.HandleFunc("GET /manifest.webmanifest", func(w http.ResponseWriter, r *http.Request) {
		body := manifestBase
		if brand != nil {
			b := brand.get()
			if b.Name != "" && b.Name != "hytte" {
				var doc map[string]any
				if json.Unmarshal(manifestBase, &doc) == nil {
					doc["name"] = b.Name
					doc["short_name"] = b.Name
					if b.Welcome != "" {
						doc["description"] = b.Welcome
					}
					if enc, err := json.Marshal(doc); err == nil {
						body = enc
					}
				}
			}
		}
		w.Header().Set("Content-Type", "application/manifest+json")
		w.Header().Set("Cache-Control", "no-cache")
		w.Write(body)
	})
	// More specific than GET /static/, so __V__ in offline.html is replaced
	// and its stylesheet/scripts hit the service worker's versioned cache.
	mux.HandleFunc("GET /static/offline.html", offline)
	return nil
}

// shellFiles are the versioned URLs the service worker caches on install:
// everything the pages load, so the app opens instantly and offline shows
// a page of its own. No messages: they stay on the server (D9.1).
func shellFiles(version string) ([]string, error) {
	var out []string
	err := fs.WalkDir(staticFS, "static", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel := strings.TrimPrefix(p, "static/")
		switch {
		case strings.HasPrefix(rel, "templates/"), rel == "js/sw.js", rel == "manifest.webmanifest",
			path.Ext(rel) == ".woff": // the .woff2 is what browsers load
			return nil
		}
		out = append(out, "/static/"+rel+"?v="+version)
		return nil
	})
	sort.Strings(out)
	return out, err
}

// stamped serves an embedded file with __V__ (and other markers) replaced,
// uncached so updates are seen at once.
func stamped(name, ctype, version string, extra map[string]string) (http.HandlerFunc, error) {
	src, err := fs.ReadFile(staticFS, name)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	body := bytes.ReplaceAll(src, []byte("__V__"), []byte(version))
	for k, v := range extra {
		body = bytes.ReplaceAll(body, []byte(k), []byte(v))
	}
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", ctype)
		w.Header().Set("Cache-Control", "no-cache")
		w.Write(body)
	}, nil
}
