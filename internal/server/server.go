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

	"github.com/patrickhener/hytte/internal/certs"
	"github.com/patrickhener/hytte/internal/chat"
	"github.com/patrickhener/hytte/internal/db"
	"github.com/patrickhener/hytte/internal/tunnel"
	"github.com/patrickhener/hytte/internal/ws"
)

//go:embed static
var staticFS embed.FS

type ChatMessage struct {
	ID            int
	Author        string
	Content       string
	Time          string
	Edited        bool
	ReactionsJSON string
}

type PageData struct {
	CSRFToken         string
	Username          string
	ChatUpload        bool
	PersistChatImages bool
	E2E               bool
	Giphy             bool
	V                 string // static asset version for cache busting
	Chat              []ChatMessage
	MaxUpload         int64
}

func isImageFilename(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp", ".svg", ".avif":
		return true
	default:
		return false
	}
}

// legacyUploadRE matches files uploaded before uploads moved into their own
// subdirectory ("<unixnano>-<name>" directly in the data dir).
var legacyUploadRE = regexp.MustCompile(`^\d{16,}-`)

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

func createUser(database *db.DB, username string) error {
	password, err := db.RandomPassword()
	if err != nil {
		return err
	}
	u, err := database.CreateUser(username, password)
	if err != nil {
		return err
	}
	fmt.Printf("Created user %q\nInitial password: %s\n(Change it after the first login via the key icon in the top bar.)\n", u.Username, password)
	return nil
}

// Config is everything Run needs; main fills it from the command line.
type Config struct {
	Port             int
	Bind             string
	DataDir          string
	DBPath           string // default <DataDir>/hytte.db
	OpenRegistration bool
	PersistImages    bool
	E2E              bool
	GiphyKey         string
	MaxUpload        int64
	Tunnel           bool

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

// CreateUser adds an account with a random initial password and prints it.
func CreateUser(cfg Config, username string) error {
	database, err := openDB(cfg)
	if err != nil {
		return err
	}
	defer database.Close()
	return createUser(database, username)
}

func openDB(cfg Config) (*db.DB, error) {
	if err := os.MkdirAll(cfg.DataDir, 0o755); err != nil {
		return nil, fmt.Errorf("creating data directory: %w", err)
	}
	database, err := db.Open(cfg.dbPath())
	if err != nil {
		return nil, fmt.Errorf("opening database: %w", err)
	}
	return database, nil
}

// Run serves hytte until the server fails.
func Run(cfg Config) error {
	uploadDir := filepath.Join(cfg.DataDir, "uploads")
	if err := os.MkdirAll(uploadDir, 0o755); err != nil {
		return fmt.Errorf("creating upload directory: %w", err)
	}

	database, err := openDB(cfg)
	if err != nil {
		return err
	}
	defer database.Close()

	ch := chat.New(database)
	hub := ws.NewHub(ch, cfg.GiphyKey)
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
		staticVersion:    static.version,
		db:               database,
		tmpl:             mustTemplate("login", "static/templates/login.html"),
		openRegistration: cfg.OpenRegistration,
		secureCookies:    cfg.TLS,
		disconnectUser:   hub.DisconnectUser,
	}

	// Current public tunnel hostname (free tunnel domains rotate).
	var tunnelHost atomic.Value
	tunnelHost.Store("")
	auth.httpsHost = func(host string) bool {
		h, _ := tunnelHost.Load().(string)
		return h != "" && strings.EqualFold(host, h)
	}

	mux := http.NewServeMux()

	// Auth
	mux.HandleFunc("GET /auth/login", auth.loginPage)
	mux.HandleFunc("POST /auth/login", auth.login)
	if cfg.OpenRegistration {
		mux.HandleFunc("POST /auth/register", auth.register)
	}
	mux.HandleFunc("POST /auth/logout", auth.logout)
	mux.HandleFunc("POST /auth/change-password", auth.changePassword)

	// WebSocket
	mux.HandleFunc("GET /ws", auth.requireAuth(func(w http.ResponseWriter, r *http.Request) {
		s, _ := sessionFrom(r)
		ws.ServeWS(hub, w, r, s.ID, s.Username)
	}, false))

	// Chat download
	mux.HandleFunc("GET /chat/download", auth.requireAuth(func(w http.ResponseWriter, r *http.Request) {
		content, err := ch.Download()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		filename := fmt.Sprintf("%d-chat.json", time.Now().Unix())
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename))
		w.Write(content)
	}, false))

	// Chat upload
	mux.HandleFunc("POST /chat/upload", auth.requireAuth(func(w http.ResponseWriter, r *http.Request) {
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

			slice := strings.Split(part.FileName(), "/")
			clean := filepath.Base(slice[len(slice)-1])
			if clean == "" || clean == "." || clean == ".." {
				http.Error(w, "invalid filename", http.StatusBadRequest)
				return
			}
			stored := fmt.Sprintf("%d-%s", time.Now().UnixNano(), clean)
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

			link := "/uploads/" + url.PathEscape(stored)
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]any{
				"url":     link,
				"name":    clean,
				"isImage": isImageFilename(clean),
			})
			return
		}

		http.Error(w, "no file supplied", http.StatusBadRequest)
	}, false))

	// Serve individual uploaded files. No directory listing — only files that
	// were uploaded through chat are accessible by their exact name. Uploads
	// live in their own subdirectory so the database next to them can never
	// be served.
	mux.HandleFunc("GET /uploads/{file}", auth.requireAuth(func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("file")
		if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
			http.NotFound(w, r)
			return
		}
		path := filepath.Join(uploadDir, name)
		if _, err := os.Stat(path); err != nil && legacyUploadRE.MatchString(name) {
			path = filepath.Join(cfg.DataDir, name)
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		http.ServeFile(w, r, path)
	}, false))

	// Serve embedded static files (public: the login page needs the CSS)
	mux.Handle("GET /static/", http.StripPrefix("/static/", static))

	// Index page
	mux.HandleFunc("GET /{$}", auth.requireAuth(func(w http.ResponseWriter, r *http.Request) {
		s, _ := sessionFrom(r)
		messages, err := ch.GetEntries()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		chatMessages := make([]ChatMessage, len(messages))
		for i, m := range messages {
			reactionsJSON := "{}"
			if m.Reactions != nil {
				b, err := json.Marshal(m.Reactions)
				if err == nil {
					reactionsJSON = string(b)
				}
			}
			chatMessages[i] = ChatMessage{
				ID:            m.ID,
				Author:        m.Author,
				Content:       m.Content,
				Time:          m.Time,
				Edited:        m.Edited,
				ReactionsJSON: reactionsJSON,
			}
		}

		data := PageData{
			CSRFToken:         s.CSRFToken,
			Username:          s.Username,
			ChatUpload:        true,
			PersistChatImages: cfg.PersistImages,
			E2E:               cfg.E2E,
			Giphy:             cfg.GiphyKey != "",
			V:                 static.version,
			Chat:              chatMessages,
			MaxUpload:         cfg.MaxUpload,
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
		Handler:           mux,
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
			err := tunnel.Run(cfg.Bind, cfg.Port, cfg.TLS, knownHosts, func(u string) {
				tunnelHost.Store(strings.TrimPrefix(u, "https://"))
				log.Printf("Public tunnel URL: %s", u)
			})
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
