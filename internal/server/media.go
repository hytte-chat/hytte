package server

import (
	"errors"
	"net/http"

	"hyttechat.com/hytte/internal/unfurl"
)

// mediaRoutes mounts link previews and the media proxy (Phase 5). The
// sender's browser asks for a preview, fetches its image through the proxy,
// encrypts it and puts everything into the encrypted message: readers never
// make the server fetch anything, except a video they press play on.
func mediaRoutes(mux *http.ServeMux, auth *authHandlers, svc *unfurl.Service) {
	mux.HandleFunc("POST /media/unfurl", func(w http.ResponseWriter, r *http.Request) {
		s, _, ok := auth.session(w, r)
		if !ok {
			return
		}
		var in struct {
			URL string `json:"url"`
		}
		if !readJSON(w, r, &in) {
			return
		}
		p, err := svc.Unfurl(r.Context(), s.ID, in.URL)
		switch {
		case err == nil:
			w.Header().Set("Cache-Control", "no-store")
			writeJSON(w, http.StatusOK, p)
		case errors.Is(err, unfurl.ErrRateLimited):
			jsonError(w, http.StatusTooManyRequests, err.Error())
		default:
			// Unreachable, blocked or nothing to show: the same answer, so
			// the endpoint doesn't double as a network scanner.
			jsonError(w, http.StatusUnprocessableEntity, "no preview")
		}
	})

	mux.HandleFunc("GET "+unfurl.ProxyPath, auth.requireAuth(func(w http.ResponseWriter, r *http.Request) {
		s, _ := sessionFrom(r)
		svc.ServeProxy(w, r, s.ID)
	}, false))
}

// securityHeaders adds a strict Content-Security-Policy and friends to every
// response (D5.6). Scripts and styles come only from /static (no inline
// code); WebAssembly is allowed for Argon2; media is local, blob: (decrypted
// files) or data: (pasted images); the only frame is a YouTube player the
// user clicked.
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; "+
			"script-src 'self' 'wasm-unsafe-eval'; "+
			"style-src 'self'; "+
			"img-src 'self' blob: data:; "+
			"media-src 'self' blob:; "+
			"font-src 'self'; "+
			"connect-src 'self' ws://"+r.Host+" wss://"+r.Host+"; "+
			"frame-src https://www.youtube-nocookie.com; "+
			"object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=()")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		next.ServeHTTP(w, r)
	})
}
