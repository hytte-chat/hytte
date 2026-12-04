package server

import (
	"crypto/tls"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"hyttechat.com/hytte/internal/certs"
	"hyttechat.com/hytte/internal/chat"
	"hyttechat.com/hytte/internal/db"
	"hyttechat.com/hytte/internal/push"
	"hyttechat.com/hytte/internal/tunnel"
	"hyttechat.com/hytte/internal/unfurl"
	"hyttechat.com/hytte/internal/ws"
)

//go:embed static
var staticFS embed.FS

type PageData struct {
	CSRFToken         string
	Username          string
	ChatUpload        bool
	PersistChatImages bool
	Giphy             bool
	V                 string // static asset version for cache busting
	AppVersion        string // hytte release/build version shown in the UI
	MaxUpload         int64
	// MFARequired: the server requires MFA and this user has none yet; the
	// app shows only the setup (D10.3 "require MFA").
	MFARequired bool
}

// uploadNameRE matches stored upload names (db.RandomToken).
var uploadNameRE = regexp.MustCompile(`^[0-9a-f]{32}$`)

func mustTemplate(name, path string) *template.Template {
	data, err := fs.ReadFile(staticFS, path)
	if err != nil {
		log.Fatalf("Failed to read template %s: %v", path, err)
	}
	t, err := template.New(name).Parse(string(data))
	if err != nil {
		log.Fatalf("Failed to parse template %s: %v", path, err)
	}
	return t
}

// createUser adds an account without a password and prints its setup link:
// the user sets the password in the browser, which creates their keys.
func createUser(cfg Config, database *db.DB, username string) error {
	u, token, err := database.CreatePendingUser(username)
	if err != nil {
		return err
	}
	scheme := "http"
	if cfg.TLS {
		scheme = "https"
	}
	fmt.Printf("Created user %q. Send them this setup link (valid for %s, works once):\n\n  %s://%s/auth/setup#%s\n\n"+
		"Replace the host with the address people use (e.g. the tunnel URL).\n",
		u.Username, db.SetupTTL, scheme, displayAddr(cfg.Bind, cfg.Port), token)
	return nil
}

// Config is everything Run needs; main fills it from the command line.
type Config struct {
	Port             int
	Bind             string
	Version          string
	DataDir          string
	DBPath           string // default <DataDir>/hytte.db
	OpenRegistration bool
	// RegistrationFlag: -r was given, so it sets and locks the setting
	// (D10.3); otherwise the admin panel decides.
	RegistrationFlag bool
	RequireMFA       bool
	RequireMFAFlag   bool
	PersistImages    bool
	GiphyKey         string
	MaxUpload        int64
	Domain           string
	Tunnel           bool
	TunnelToken      string

	TLS         bool
	CertFile    string
	KeyFile     string
	LetsEncrypt bool
	LEDomains   []string
	LEEmail     string
	LEHTTPPort  int
	LETLSPort   int
	LEStaging   bool
}

func (c *Config) dbPath() string {
	if c.DBPath != "" {
		return c.DBPath
	}
	return filepath.Join(c.DataDir, "hytte.db")
}

// CreateUser adds an account without a password and prints its setup link.
func CreateUser(cfg Config, username string) error {
	database, err := openDB(cfg)
	if err != nil {
		return err
	}
	defer database.Close()
	return createUser(cfg, database, username)
}

// ResetMFA removes all second factors (TOTP, passkeys/security keys, backup
// codes) and active sessions of username.
func ResetMFA(cfg Config, username string) error {
	database, err := openDB(cfg)
	if err != nil {
		return err
	}
	defer database.Close()
	u, err := database.UserByName(username)
	if err != nil {
		return fmt.Errorf("user %q: %w", username, err)
	}
	if err := database.ResetMFA(u.ID); err != nil {
		return err
	}
	fmt.Printf("Removed all MFA factors and active sessions for %q.\n", u.Username)
	return nil
}

// openDB opens the database. One from before E2E v2 (plaintext or
// passphrase channels) can't be converted: db.Open sets it aside, and the
// uploads next to it (stored unencrypted back then) go with it.
func openDB(cfg Config) (*db.DB, error) {
	if err := os.MkdirAll(cfg.DataDir, 0o755); err != nil {
		return nil, fmt.Errorf("creating data directory: %w", err)
	}
	database, replaced, err := db.OpenReport(cfg.dbPath())
	if err != nil {
		return nil, fmt.Errorf("opening database: %w", err)
	}
	if replaced {
		uploads := filepath.Join(cfg.DataDir, "uploads")
		if _, err := os.Stat(uploads); err == nil {
			if err := os.Rename(uploads, uploads+db.LegacySuffix); err != nil {
				log.Printf("Moving old uploads aside: %v", err)
			}
		}
		log.Printf("This database was made by an older hytte without always-on end-to-end encryption. "+
			"It was moved to %s (and old uploads to uploads%s); hytte starts with a fresh one: everyone registers again.",
			cfg.dbPath()+db.LegacySuffix, db.LegacySuffix)
	}
	return database, nil
}

// Run serves hytte until the server fails.
func Run(cfg Config) error {
	uploadDir := filepath.Join(cfg.DataDir, "uploads")
	if err := os.MkdirAll(uploadDir, 0o755); err != nil {
		return fmt.Errorf("creating upload directory: %w", err)
	}
	avatarDir := filepath.Join(cfg.DataDir, "avatars")
	if err := os.MkdirAll(avatarDir, 0o755); err != nil {
		return fmt.Errorf("creating avatar directory: %w", err)
	}

	database, err := openDB(cfg)
	if err != nil {
		return err
	}
	defer database.Close()
	settings, err := newSettingsStore(database, lockedSettings(cfg))
	if err != nil {
		return err
	}
	if !settings.get().Registration {
		if users, err := database.Users(); err == nil && len(users) == 0 {
			log.Printf("No accounts yet and sign-up is off: create the first one with `hytte -u NAME` (same -d/--db), or start with -r. The first account is the admin.")
		}
	}

	ch := chat.New(database)
	hub := ws.NewHub(ch, cfg.GiphyKey)
	vapid, err := vapidKeys(database)
	if err != nil {
		return fmt.Errorf("push keys: %w", err)
	}
	notify := newNotifier(database, &push.Sender{Keys: vapid, Subject: vapidSubject(cfg.Domain)}, hub.UserActive)
	hub.OnPost = notify.posted
	go hub.Run()

	staticSub, err := fs.Sub(staticFS, "static")
	if err != nil {
		return err
	}
	static, err := newStaticHandler(staticSub)
	if err != nil {
		return fmt.Errorf("preparing static files: %w", err)
	}

	indexTmpl := mustTemplate("index", "static/templates/index.html")
	auth := &authHandlers{
		staticVersion:  static.version,
		db:             database,
		tmpl:           mustTemplate("login", "static/templates/login.html"),
		settings:       settings,
		secureCookies:  cfg.TLS,
		domain:         cfg.Domain,
		quickTunnel:    cfg.Tunnel && cfg.TunnelToken == "" && cfg.Domain == "",
		mfa:            newMFAStore(),
		disconnectUser: hub.DisconnectUser,
		userChanged:    hub.UserChanged,
	}

	// Current public tunnel hostname (free tunnel domains rotate).
	var tunnelHost atomic.Value
	tunnelHost.Store("")
	if cfg.Tunnel && cfg.Domain != "" {
		tunnelHost.Store(cfg.Domain)
	}
	auth.httpsHost = func(host string) bool {
		h, _ := tunnelHost.Load().(string)
		return h != "" && strings.EqualFold(hostOnly(host), h)
	}

	mux := http.NewServeMux()

	mediaKey, err := database.Secret("media-proxy")
	if err != nil {
		return fmt.Errorf("media proxy key: %w", err)
	}
	mediaRoutes(mux, auth, unfurl.New(database, mediaKey))
	profileRoutes(mux, auth, database, avatarDir, hub.ProfileChanged)
	notifyRoutes(mux, &notifyHandlers{auth: auth, db: database, chat: ch, vapid: vapid, changed: hub.SendUser})
	if err := pwaRoutes(mux, static.version); err != nil {
		return err
	}
	adminRoutes(mux, &adminHandlers{
		auth: auth, db: database, chat: ch, hub: hub, settings: settings, avatarDir: avatarDir,
		setupURL: func(r *http.Request, token string) string {
			scheme := "http"
			if auth.secure(r) {
				scheme = "https"
			}
			return scheme + "://" + r.Host + "/auth/setup#" + token
		},
	})

	// Auth (JSON; the browser derives keys from the password, see e2e.js)
	mux.HandleFunc("GET /auth/login", auth.loginPage)
	mux.HandleFunc("GET /auth/setup", auth.setupPage)
	mux.HandleFunc("POST /auth/prelogin", auth.prelogin)
	mux.HandleFunc("POST /auth/login", auth.login)
	mux.HandleFunc("POST /auth/login/totp", auth.loginTOTP)
	mux.HandleFunc("POST /auth/login/webauthn/begin", auth.loginWebAuthnBegin)
	mux.HandleFunc("POST /auth/login/webauthn/finish", auth.loginWebAuthnFinish)
	mux.HandleFunc("POST /auth/passkey/begin", auth.passkeyBegin)
	mux.HandleFunc("POST /auth/passkey/finish", auth.passkeyFinish)
	mux.HandleFunc("POST /auth/register", auth.register)
	mux.HandleFunc("POST /auth/setup/info", auth.setupInfo)
	mux.HandleFunc("POST /auth/setup", auth.setup)
	mux.HandleFunc("POST /auth/keys", auth.keys)
	mux.HandleFunc("POST /auth/recovery", auth.setRecovery)
	mux.HandleFunc("POST /auth/logout", auth.logout)
	mux.HandleFunc("POST /auth/change-password", auth.changePassword)
	mux.HandleFunc("GET /auth/mfa", auth.requireAuth(auth.mfaStatus, false))
	mux.HandleFunc("POST /auth/mfa/totp/begin", auth.totpBegin)
	mux.HandleFunc("POST /auth/mfa/totp/finish", auth.totpFinish)
	mux.HandleFunc("POST /auth/mfa/totp/delete", auth.totpDelete)
	mux.HandleFunc("POST /auth/mfa/recovery", auth.regenBackupCodes)
	mux.HandleFunc("POST /auth/mfa/webauthn/begin", auth.webAuthnRegBegin)
	mux.HandleFunc("POST /auth/mfa/webauthn/finish", auth.webAuthnRegFinish)
	mux.HandleFunc("POST /auth/mfa/webauthn/prf", auth.webAuthnSetPRF)
	mux.HandleFunc("POST /auth/mfa/webauthn/delete", auth.webAuthnDelete)

	// WebSocket
	mux.HandleFunc("GET /ws", auth.requireAuth(auth.requireMFASetUp(func(w http.ResponseWriter, r *http.Request) {
		s, _ := sessionFrom(r)
		ws.ServeWS(hub, w, r, s.ID, s.Username)
	}), false))

	// Chat download: one channel, access-checked, as stored (ciphertext).
	// The browser decrypts it into its "Export" file.
	mux.HandleFunc("GET /chat/download", auth.requireAuth(auth.requireMFASetUp(func(w http.ResponseWriter, r *http.Request) {
		s, _ := sessionFrom(r)
		id, _ := strconv.ParseInt(r.URL.Query().Get("channel"), 10, 64)
		if id == 0 {
			id = db.GeneralID
		}
		content, name, err := ch.Download(s.ID, id)
		if errors.Is(err, chat.ErrForbidden) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			log.Printf("Export failed: %v", err)
			http.Error(w, "export failed", http.StatusInternalServerError)
			return
		}
		filename := fmt.Sprintf("%d-%s.json", time.Now().Unix(), name)
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename))
		w.Write(content)
	}), false))

	// Chat upload
	mux.HandleFunc("POST /chat/upload", auth.requireAuth(auth.requireMFASetUp(func(w http.ResponseWriter, r *http.Request) {
		s, _ := sessionFrom(r)
		if r.Header.Get("X-CSRF-Token") == "" || !checkCSRF(r, s) {
			http.Error(w, "invalid CSRF token", http.StatusForbidden)
			return
		}

		if cfg.MaxUpload > 0 {
			r.Body = http.MaxBytesReader(w, r.Body, cfg.MaxUpload)
		}

		reader, err := r.MultipartReader()
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		for {
			part, err := reader.NextPart()
			if err == io.EOF {
				break
			}
			if err != nil {
				http.Error(w, fmt.Sprintf("reading upload: %v", err), http.StatusBadRequest)
				return
			}
			if part.FileName() == "" {
				continue
			}

			// Uploads are encrypted in the browser; the real name, type and
			// key travel inside the encrypted message. A random name keeps
			// the URL unguessable on top.
			stored, err := db.RandomToken()
			if err != nil {
				http.Error(w, "internal error", http.StatusInternalServerError)
				return
			}
			finalPath := filepath.Join(uploadDir, stored)

			dst, err := os.Create(finalPath)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			if _, err := io.Copy(dst, part); err != nil {
				dst.Close()
				os.Remove(finalPath)
				var maxErr *http.MaxBytesError
				if errors.As(err, &maxErr) {
					http.Error(w, fmt.Sprintf("upload exceeds size limit (%d bytes)", cfg.MaxUpload), http.StatusRequestEntityTooLarge)
				} else {
					http.Error(w, fmt.Sprintf("writing upload: %v", err), http.StatusInternalServerError)
				}
				return
			}
			dst.Close()

			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]any{"url": "/uploads/" + url.PathEscape(stored)})
			return
		}

		http.Error(w, "no file supplied", http.StatusBadRequest)
	}), false))

	// Serve individual uploaded (encrypted) files. No directory listing:
	// only files uploaded through chat are reachable, by their exact random
	// name. Uploads live in their own subdirectory so the database next to
	// them can never be served.
	mux.HandleFunc("GET /uploads/{file}", auth.requireAuth(func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("file")
		if !uploadNameRE.MatchString(name) {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
		http.ServeFile(w, r, filepath.Join(uploadDir, name))
	}, false))

	// Serve embedded static files (public: the login page needs the CSS)
	mux.Handle("GET /static/", http.StripPrefix("/static/", static))

	// Index page
	mux.HandleFunc("GET /{$}", auth.requireAuth(func(w http.ResponseWriter, r *http.Request) {
		s, _ := sessionFrom(r)
		data := PageData{
			CSRFToken:         s.CSRFToken,
			Username:          s.Username,
			ChatUpload:        true,
			PersistChatImages: cfg.PersistImages,
			Giphy:             cfg.GiphyKey != "",
			V:                 static.version,
			AppVersion:        cfg.Version,
			MaxUpload:         cfg.MaxUpload,
			MFARequired:       auth.mfaMissing(s.ID),
		}

		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		if err := indexTmpl.Execute(w, data); err != nil {
			log.Printf("Template error: %v", err)
		}
	}, true))

	addr := fmt.Sprintf("%s:%d", cfg.Bind, cfg.Port)
	srv := &http.Server{
		Addr:              addr,
		Handler:           securityHeaders(mux),
		ReadHeaderTimeout: 10 * time.Second,
		// Browsers reject a self-signed certificate until the user trusts
		// it, and each rejected handshake would otherwise be logged.
		ErrorLog: log.New(dropLines{log.Writer(), "remote error: tls: unknown certificate"}, "", log.LstdFlags),
	}

	scheme := "http"
	if cfg.TLS {
		scheme = "https"
		tlsConf, err := serverTLSConfig(cfg.CertFile, cfg.KeyFile, cfg.LetsEncrypt, certs.LetsEncryptConfig{
			Dir:        filepath.Join(cfg.DataDir, "tls", "letsencrypt"),
			Email:      cfg.LEEmail,
			Domains:    cfg.LEDomains,
			HTTPPort:   cfg.LEHTTPPort,
			TLSPort:    cfg.LETLSPort,
			Staging:    cfg.LEStaging,
			ServerPort: cfg.Port,
		}, filepath.Join(cfg.DataDir, "tls"), cfg.Bind)
		if err != nil {
			return fmt.Errorf("TLS: %w", err)
		}
		srv.TLSConfig = tlsConf
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	log.Printf("hytte listening on %s://%s", scheme, displayAddr(cfg.Bind, cfg.Port))

	if cfg.Tunnel {
		knownHosts := filepath.Join(cfg.DataDir, "known_hosts")
		go func() {
			var err error
			if cfg.TunnelToken != "" {
				err = tunnel.RunNamed(cfg.TunnelToken, cfg.Domain, func(u string) {
					tunnelHost.Store(strings.TrimPrefix(u, "https://"))
					log.Printf("Public tunnel URL: %s", u)
				})
			} else {
				err = tunnel.Run(cfg.Bind, cfg.Port, cfg.TLS, knownHosts, func(u string) {
					tunnelHost.Store(strings.TrimPrefix(u, "https://"))
					log.Printf("Public tunnel URL: %s", u)
				})
			}
			log.Fatalf("tunnel: %v", err)
		}()
	}

	if cfg.TLS {
		return srv.ServeTLS(ln, "", "")
	}
	return srv.Serve(ln)
}

// displayAddr turns a wildcard bind address into one a browser can open.
func displayAddr(bind string, port int) string {
	if bind == "" || bind == "0.0.0.0" || bind == "::" {
		bind = "localhost"
	}
	return net.JoinHostPort(bind, strconv.Itoa(port))
}

// serverTLSConfig picks the certificate source: Let's Encrypt, a
// user-supplied pair, or a self-signed certificate kept in selfSignedDir.
func serverTLSConfig(certFile, keyFile string, letsEncrypt bool, le certs.LetsEncryptConfig, selfSignedDir, bind string) (*tls.Config, error) {
	conf := &tls.Config{MinVersion: tls.VersionTLS12}
	switch {
	case letsEncrypt:
		m, err := certs.NewLetsEncrypt(le)
		if err != nil {
			return nil, err
		}
		go m.RenewLoop()
		conf.GetCertificate = m.GetCertificate
	case certFile != "":
		c, err := certs.LoadPair(certFile, keyFile)
		if err != nil {
			return nil, err
		}
		conf.Certificates = []tls.Certificate{c}
	default:
		c, err := certs.SelfSigned(selfSignedDir, bind)
		if err != nil {
			return nil, err
		}
		conf.Certificates = []tls.Certificate{c}
	}
	return conf, nil
}

// dropLines forwards log output to w, except lines containing substr.
type dropLines struct {
	w      io.Writer
	substr string
}

func (d dropLines) Write(p []byte) (int, error) {
	if strings.Contains(string(p), d.substr) {
		return len(p), nil
	}
	return d.w.Write(p)
}
