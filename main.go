package main

import (
	"embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"github.com/patrickhener/hytte/chat"
	"github.com/patrickhener/hytte/db"
	"github.com/patrickhener/hytte/tunnel"
	"github.com/patrickhener/hytte/ws"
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

func main() {
	port := flag.Int("p", 8000, "listen port")
	bind := flag.String("b", "0.0.0.0", "bind address")
	persistImages := flag.Bool("persist-images", false, "write pasted images to disk instead of inlining as base64")
	dataDir := flag.String("data-dir", ".hytte", "data directory for uploads and the database")
	dbPath := flag.String("db", "", "SQLite database path (default <data-dir>/hytte.db)")
	openRegistration := flag.Bool("open-registration", true, "allow anyone to register an account on the login page")
	newUser := flag.String("create-user", "", "create a user with a random initial password, print it, and exit")
	e2e := flag.Bool("e2e", false, "end-to-end encrypt messages in the browser with a shared room passphrase")
	giphyKey := flag.String("giphy-key", os.Getenv("GIPHY_API_KEY"), "Giphy API key enabling /giphy (env GIPHY_API_KEY)")
	maxUpload := flag.Int64("max-upload", 50*1024*1024, "max upload size in bytes")
	tunnelOn := flag.Bool("tunnel", false, "expose the server on a public HTTPS URL (Cloudflare quick tunnel if cloudflared is installed, else localhost.run)")
	flag.BoolVar(tunnelOn, "t", false, "shorthand for --tunnel")
	tls := flag.Bool("tls", false, "enable TLS")
	certFile := flag.String("cert", "", "TLS certificate file")
	keyFile := flag.String("key", "", "TLS key file")
	flag.Parse()

	if *tunnelOn && *tls {
		log.Fatal("--tunnel terminates TLS at localhost.run and forwards plain HTTP; drop --tls")
	}
	if *dbPath == "" {
		*dbPath = filepath.Join(*dataDir, "hytte.db")
	}
	uploadDir := filepath.Join(*dataDir, "uploads")
	if err := os.MkdirAll(uploadDir, 0o755); err != nil {
		log.Fatalf("Failed to create upload directory: %v", err)
	}

	database, err := db.Open(*dbPath)
	if err != nil {
		log.Fatalf("Failed to open database: %v", err)
	}
	defer database.Close()

	if *newUser != "" {
		if err := createUser(database, *newUser); err != nil {
			database.Close()
			log.Fatalf("Failed to create user: %v", err)
		}
		return
	}

	ch := chat.New(database)
	hub := ws.NewHub(ch, *giphyKey)
	go hub.Run()

	staticSub, err := fs.Sub(staticFS, "static")
	if err != nil {
		log.Fatalf("Failed to create static sub FS: %v", err)
	}
	static, err := newStaticHandler(staticSub)
	if err != nil {
		log.Fatalf("Failed to prepare static files: %v", err)
	}

	indexTmpl := mustTemplate("index", "static/templates/index.html")
	auth := &authHandlers{
		staticVersion:    static.version,
		db:               database,
		tmpl:             mustTemplate("login", "static/templates/login.html"),
		openRegistration: *openRegistration,
		secureCookies:    *tls,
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
	if *openRegistration {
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

		if *maxUpload > 0 {
			r.Body = http.MaxBytesReader(w, r.Body, *maxUpload)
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
					http.Error(w, fmt.Sprintf("upload exceeds size limit (%d bytes)", *maxUpload), http.StatusRequestEntityTooLarge)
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
			path = filepath.Join(*dataDir, name)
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
			PersistChatImages: *persistImages,
			E2E:               *e2e,
			Giphy:             *giphyKey != "",
			V:                 static.version,
			Chat:              chatMessages,
			MaxUpload:         *maxUpload,
		}

		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		if err := indexTmpl.Execute(w, data); err != nil {
			log.Printf("Template error: %v", err)
		}
	}, true))

	addr := fmt.Sprintf("%s:%d", *bind, *port)
	server := &http.Server{
		Addr:              addr,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}

	scheme := "http"
	if *tls {
		scheme = "https"
	}
	log.Printf("hytte listening on %s://%s (db %s, registration open: %v, e2e: %v, giphy: %v)",
		scheme, addr, *dbPath, *openRegistration, *e2e, *giphyKey != "")

	if *tunnelOn {
		knownHosts := filepath.Join(*dataDir, "known_hosts")
		go func() {
			err := tunnel.Run(*bind, *port, knownHosts, func(u string) {
				tunnelHost.Store(strings.TrimPrefix(u, "https://"))
				log.Printf("Public tunnel URL: %s", u)
			})
			log.Fatalf("tunnel: %v", err)
		}()
	}

	if *tls {
		if *certFile == "" || *keyFile == "" {
			log.Fatal("TLS requires --cert and --key")
		}
		log.Fatal(server.ListenAndServeTLS(*certFile, *keyFile))
	} else {
		log.Fatal(server.ListenAndServe())
	}
}
