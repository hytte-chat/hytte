package server

import (
	"cmp"
	"context"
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
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"hyttechat.com/hytte/internal/backup"
	"hyttechat.com/hytte/internal/certs"
	"hyttechat.com/hytte/internal/chat"
	"hyttechat.com/hytte/internal/db"
	"hyttechat.com/hytte/internal/mail"
	"hyttechat.com/hytte/internal/oidc"
	"hyttechat.com/hytte/internal/push"
	"hyttechat.com/hytte/internal/tunnel"
	"hyttechat.com/hytte/internal/turn"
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
	MFARequired   bool
	NeedsE2ESetup bool
	SetupNoticeAt int64
	SetupNoticeBy string
	Brand         BrandView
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
	TrustProxy       bool
	// TrustedProxies replaces DefaultTrustedProxies for --trust-proxy
	// (--trusted-proxies). Loopback is always trusted.
	TrustedProxies []netip.Prefix

	TLS         bool
	CertFile    string
	KeyFile     string
	LetsEncrypt bool
	LEDomains   []string
	LEEmail     string
	LEHTTPPort  int
	LETLSPort   int
	LEStaging   bool

	SMTP           mail.Config
	SMTPEnabledSet bool

	OIDC            oidc.Config
	OIDCEnabledSet  bool
	AllowLocalLogin bool

	// Phase 4: operations, automatic backups & observability.
	MetricsBind    string
	BackupDir      string
	BackupInterval time.Duration
	BackupKeep     int

	// Phase 6: WebRTC audio/video huddles (STUN/TURN & optional embedded relay).
	Huddle HuddleConfig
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
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return nil, fmt.Errorf("creating data directory: %w", err)
	}
	_ = os.Chmod(cfg.DataDir, 0o700)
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

type restoreRequest struct {
	archivePath string
	removeAfter bool
}

// Run serves hytte until the server fails. When an owner initiates a verified
// backup restore from the Admin UI, Run cleanly shuts down listeners and closes
// SQLite, atomically restores the archive, and reloads in-process.
func Run(cfg Config) error {
	// Current public tunnel hostname (free tunnel domains rotate). Kept outside
	// the reload loop so a live backup restore preserves any active tunnel.
	var tunnelHost atomic.Value
	tunnelHost.Store("")
	if cfg.Tunnel && cfg.Domain != "" {
		tunnelHost.Store(cfg.Domain)
	}
	tunnelStarted := false

	for {
		req, err := runServerOnce(cfg, &tunnelHost, &tunnelStarted)
		if req == nil {
			return err
		}
		log.Printf("Applying backup restore from %s...", req.archivePath)
		manifest, rErr := backup.Restore(context.Background(), backup.RestoreOptions{
			ArchivePath: req.archivePath,
			DataDir:     cfg.DataDir,
			DBPath:      cfg.dbPath(),
			Force:       true,
		})
		if req.removeAfter {
			_ = os.Remove(req.archivePath)
		}
		if rErr != nil {
			log.Printf("Backup restore failed (original data preserved): %v", rErr)
		} else {
			log.Printf("Backup restored successfully (schema v%d, %d files); reloading server...",
				manifest.SchemaVersion, len(manifest.Files))
		}
	}
}

// linkBuilders returns how hytte builds absolute links (L-4). publicURL
// prefers the configured origin (--domain, then the live tunnel host) over
// the request's Host header, which the client picks. emailURL is for links
// mailed to an address the requester may not own: it is never built from
// the Host header, so a verification mail can't be made to point at an
// attacker's site, and is "" when hytte has no fixed public address.
func linkBuilders(domain string, tunnelHost *atomic.Value, secure func(*http.Request) bool) (publicURL, emailURL func(*http.Request, string) string) {
	canonicalHost := func() (host string, https bool) {
		if domain != "" {
			return domain, false
		}
		if tunnelHost != nil {
			if h, _ := tunnelHost.Load().(string); h != "" {
				return h, true
			}
		}
		return "", false
	}
	publicURL = func(r *http.Request, tail string) string {
		scheme := "http"
		if secure(r) {
			scheme = "https"
		}
		host, https := canonicalHost()
		if host == "" {
			host = r.Host
		} else if https {
			scheme = "https"
		}
		return scheme + "://" + host + tail
	}
	emailURL = func(r *http.Request, tail string) string {
		if h, _ := canonicalHost(); h == "" {
			return ""
		}
		return publicURL(r, tail)
	}
	return publicURL, emailURL
}

func runServerOnce(cfg Config, tunnelHost *atomic.Value, tunnelStarted *bool) (*restoreRequest, error) {
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return nil, fmt.Errorf("creating data directory: %w", err)
	}
	_ = os.Chmod(cfg.DataDir, 0o700)
	uploadDir := filepath.Join(cfg.DataDir, "uploads")
	if err := os.MkdirAll(uploadDir, 0o700); err != nil {
		return nil, fmt.Errorf("creating upload directory: %w", err)
	}
	_ = os.Chmod(uploadDir, 0o700)
	avatarDir := filepath.Join(cfg.DataDir, "avatars")
	if err := os.MkdirAll(avatarDir, 0o700); err != nil {
		return nil, fmt.Errorf("creating avatar directory: %w", err)
	}
	_ = os.Chmod(avatarDir, 0o700)
	emojiDir := filepath.Join(cfg.DataDir, "emoji")
	if err := os.MkdirAll(emojiDir, 0o700); err != nil {
		return nil, fmt.Errorf("creating emoji directory: %w", err)
	}
	_ = os.Chmod(emojiDir, 0o700)
	brandDir := filepath.Join(cfg.DataDir, "brand")
	if err := os.MkdirAll(brandDir, 0o700); err != nil {
		return nil, fmt.Errorf("creating brand directory: %w", err)
	}
	_ = os.Chmod(brandDir, 0o700)

	database, err := openDB(cfg)
	if err != nil {
		return nil, err
	}
	defer database.Close()
	settings, err := newSettingsStore(database, lockedSettings(cfg))
	if err != nil {
		return nil, err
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
		return nil, fmt.Errorf("push keys: %w", err)
	}
	notify := newNotifier(database, &push.Sender{Keys: vapid, Subject: vapidSubject(cfg.Domain)}, hub.UserActive)
	metrics := newMetricsCollector(cfg.Version, database, cfg.dbPath(), hub)
	notify.onSent = metrics.recordPush
	hub.OnPost = notify.posted
	go hub.Run()
	defer hub.Close()

	runCtx, cancelRun := context.WithCancel(context.Background())
	var bgWG sync.WaitGroup
	defer func() {
		cancelRun()
		bgWG.Wait()
	}()

	staticSub, err := fs.Sub(staticFS, "static")
	if err != nil {
		return nil, err
	}
	static, err := newStaticHandler(staticSub)
	if err != nil {
		return nil, fmt.Errorf("preparing static files: %w", err)
	}

	indexTmpl := mustTemplate("index", "static/templates/index.html")
	auth := &authHandlers{
		staticVersion:     static.version,
		db:                database,
		tmpl:              mustTemplate("login", "static/templates/login.html"),
		settings:          settings,
		secureCookies:     cfg.TLS || cfg.Tunnel || (cfg.Domain != "" && cfg.Domain != "localhost"),
		domain:            cfg.Domain,
		quickTunnel:       cfg.Tunnel && cfg.TunnelToken == "" && cfg.Domain == "",
		mfa:               newMFAStore(),
		limiter:           newAuthLimiter(cfg.Tunnel || cfg.TrustProxy),
		disconnectUser:    hub.DisconnectUser,
		disconnectSession: hub.DisconnectSession,
		userChanged:       hub.UserChanged,
		securityAlert:     notify.securityAlert,
		roleChanged: func(userID int64, admin bool) {
			hub.UserChanged(userID)
			hub.SendUser(userID, roleEvent(admin))
		},
	}

	switch {
	case len(cfg.TrustedProxies) > 0:
		auth.limiter.proxies = cfg.TrustedProxies
	case cfg.TrustProxy:
		auth.limiter.proxies = DefaultTrustedProxies
	}
	// --tunnel alone: cloudflared / ssh run on this host, so only loopback.

	auth.httpsHost = func(host string) bool {
		h, _ := tunnelHost.Load().(string)
		return h != "" && strings.EqualFold(hostOnly(host), h)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", healthzHandler(database))

	mediaKey, err := database.Secret("media-proxy")
	if err != nil {
		return nil, fmt.Errorf("media proxy key: %w", err)
	}
	unfurlSvc := unfurl.New(database, mediaKey)
	hub.SignMedia = func(userID int64, rawURL string) string {
		return unfurlSvc.ProxyURLFor(userID, rawURL, 5*time.Minute)
	}
	oidcSecret, err := database.Secret("oidc-state")
	if err != nil {
		return nil, fmt.Errorf("oidc state key: %w", err)
	}
	oidcCfgStore := newOIDCStore(database, cfg.OIDC, cfg.AllowLocalLogin)
	brand := newBrandStore(database, brandDir)
	auth.oidc = oidcCfgStore
	auth.oidcSecret = oidcSecret
	auth.brand = brand

	mailer := newMailStore(database, cfg.SMTP, cfg.Domain)
	publicURL, emailURL := linkBuilders(cfg.Domain, tunnelHost, auth.secure)
	auth.publicURL = publicURL
	mediaRoutes(mux, auth, unfurlSvc)
	profileRoutes(mux, auth, database, mailer, avatarDir, hub.ProfileChanged, func(r *http.Request, token string) string {
		return emailURL(r, "/auth/verify-email#"+token)
	})
	emojiRoutes(mux, auth, database, emojiDir, hub.BroadcastCustomEmoji)
	botRoutes(mux, auth, database, hub.UserChanged, hub.BotCommandsChanged)
	notifyRoutes(mux, &notifyHandlers{auth: auth, db: database, chat: ch, vapid: vapid, changed: hub.SendUser})

	var embeddedTURN *turn.Server
	if cfg.Huddle.TURNEnable {
		realm := strings.TrimSpace(cfg.Huddle.TURNRealm)
		if realm == "" {
			realm = cfg.Domain
		}
		var err error
		embeddedTURN, err = turn.Start(turn.Config{
			Bind:     cmp.Or(cfg.Huddle.TURNBind, cfg.Bind),
			Port:     cfg.Huddle.TURNPort,
			PublicIP: cfg.Huddle.TURNPublicIP,
			Domain:   cfg.Domain,
			Realm:    realm,
			Secret:   cfg.Huddle.TURNSecret,
			MinPort:  uint16(max(0, cfg.Huddle.TURNMinPort)),
			MaxPort:  uint16(max(0, cfg.Huddle.TURNMaxPort)),
		})
		if err != nil {
			return nil, fmt.Errorf("embedded TURN: %w", err)
		}
		defer embeddedTURN.Close()
		log.Printf("Embedded STUN/TURN relay listening on %s:%d (UDP+TCP, public IP %s, realm %s)",
			cfg.Bind, embeddedTURN.Port(), embeddedTURN.PublicIP().String(), embeddedTURN.Realm())
	}
	huddleRoutes(mux, &huddleHandlers{
		auth:         auth,
		cfg:          cfg.Huddle,
		domain:       cfg.Domain,
		embeddedTURN: embeddedTURN,
	})
	rooms := newRoomHub()
	defer rooms.Close()
	roomRoutes(mux, &roomHandlers{
		auth:          auth,
		settings:      settings,
		brand:         brand,
		rooms:         rooms,
		tmpl:          mustTemplate("room", "static/templates/room.html"),
		staticVersion: static.version,
	})
	if err := pwaRoutes(mux, static.version, brand); err != nil {
		return nil, err
	}
	mux.HandleFunc("GET /brand/logo", brand.serveLogo)

	addr := fmt.Sprintf("%s:%d", cfg.Bind, cfg.Port)
	hsts := cfg.TLS || cfg.Tunnel || (cfg.Domain != "" && cfg.Domain != "localhost")
	srv := &http.Server{
		Addr:              addr,
		Handler:           metrics.wrapHTTP(securityHeaders(hsts, mux)),
		ReadHeaderTimeout: 10 * time.Second,
		// Browsers reject a self-signed certificate until the user trusts
		// it, and each rejected handshake would otherwise be logged.
		ErrorLog: log.New(dropLines{log.Writer(), "remote error: tls: unknown certificate"}, "", log.LstdFlags),
	}

	var restoreActive atomic.Bool
	restoreCh := make(chan restoreRequest, 1)
	triggerRestore := func(archivePath string, removeAfter bool) error {
		if !restoreActive.CompareAndSwap(false, true) {
			return errRestoreInProgress
		}
		restoreCh <- restoreRequest{archivePath: archivePath, removeAfter: removeAfter}
		go func() {
			time.Sleep(50 * time.Millisecond)
			shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = srv.Shutdown(shutCtx)
		}()
		return nil
	}

	adminRoutes(mux, &adminHandlers{
		auth: auth, db: database, chat: ch, hub: hub, notify: notify, settings: settings, mail: mailer,
		oidc: oidcCfgStore, brand: brand, dataDir: cfg.DataDir, avatarDir: avatarDir, uploadDir: uploadDir,
		dbPath: cfg.dbPath(), version: cfg.Version, backupDir: cfg.BackupDir, backupInterval: cfg.BackupInterval,
		backupKeep: cfg.BackupKeep, triggerRestore: triggerRestore,
		setupURL: func(r *http.Request, token string) string {
			return publicURL(r, "/auth/setup#"+token)
		},
		inviteURL: func(r *http.Request, token string) string {
			return publicURL(r, "/auth/invite#"+token)
		},
	})

	// Background disappearing-message retention sweeper (Phase 3.3).
	bgWG.Add(1)
	go func() {
		defer bgWG.Done()
		sweep := func() {
			if _, err := database.PruneResolvedReports(time.Now(), db.ResolvedReportTTL); err != nil {
				log.Printf("Pruning resolved reports failed: %v", err)
			}
			pruned, err := database.PruneExpiredMessages(time.Now())
			if err != nil {
				log.Printf("Retention sweep failed: %v", err)
				return
			}
			for _, pr := range pruned {
				for _, fn := range pr.DeletedUploads {
					if uploadNameRE.MatchString(fn) {
						_ = os.Remove(filepath.Join(uploadDir, fn))
					}
				}
				if cha, err := database.GetChannel(pr.ChannelID); err == nil {
					hub.ChannelPruned(cha, pr.CutoffMs)
				}
			}
		}
		sweep()
		t := time.NewTicker(15 * time.Minute)
		defer t.Stop()
		for {
			select {
			case <-runCtx.Done():
				return
			case <-t.C:
				sweep()
			}
		}
	}()

	// Scheduled messages (1.3): post what is due every 15 seconds.
	bgWG.Add(1)
	go func() {
		defer bgWG.Done()
		hub.SendScheduled(time.Now())
		t := time.NewTicker(15 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-runCtx.Done():
				return
			case <-t.C:
				hub.SendScheduled(time.Now())
			}
		}
	}()

	// Background automatic scheduled hot backups (Phase 4.1).
	if strings.TrimSpace(cfg.BackupDir) != "" && cfg.BackupInterval > 0 {
		bgWG.Add(1)
		go func() {
			defer bgWG.Done()
			backup.StartScheduler(runCtx, backup.ScheduleOptions{
				DataDir:      cfg.DataDir,
				DB:           database,
				BackupDir:    cfg.BackupDir,
				Interval:     cfg.BackupInterval,
				Keep:         cfg.BackupKeep,
				HytteVersion: cfg.Version,
			})
		}()
	}

	// Auth (JSON; the browser derives keys from the password, see e2e.js)
	mux.HandleFunc("GET /auth/login", auth.loginPage)
	mux.HandleFunc("GET /auth/setup", auth.setupPage)
	mux.HandleFunc("GET /auth/invite", auth.invitePage)
	mux.HandleFunc("POST /auth/invite/info", auth.inviteInfo)
	mux.HandleFunc("POST /auth/invite/register", auth.inviteRegister)
	mux.HandleFunc("GET /auth/oidc/login", auth.oidcLogin)
	mux.HandleFunc("POST /auth/oidc/link", auth.oidcLink)
	mux.HandleFunc("POST /auth/oidc/mfa", auth.oidcMFA)
	mux.HandleFunc("GET /auth/oidc/callback", auth.oidcCallback)
	mux.HandleFunc("GET /auth/oidc/status", auth.requireAuth(auth.oidcStatus, false))
	mux.HandleFunc("POST /auth/oidc/unlink", auth.oidcUnlink)
	mux.HandleFunc("POST /auth/oidc/setup-keys", auth.oidcSetupKeys)
	mux.HandleFunc("GET /auth/verify-email", auth.verifyEmailPage)
	mux.HandleFunc("POST /auth/verify-email", auth.verifyEmail)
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
	mux.HandleFunc("POST /auth/dismiss-setup-notice", auth.dismissSetupNotice)
	mux.HandleFunc("GET /auth/mfa", auth.requireAuth(auth.mfaStatus, false))
	mux.HandleFunc("POST /auth/mfa/totp/begin", auth.totpBegin)
	mux.HandleFunc("POST /auth/mfa/totp/finish", auth.totpFinish)
	mux.HandleFunc("POST /auth/mfa/totp/delete", auth.totpDelete)
	mux.HandleFunc("POST /auth/mfa/recovery", auth.regenBackupCodes)
	mux.HandleFunc("POST /auth/mfa/webauthn/begin", auth.webAuthnRegBegin)
	mux.HandleFunc("POST /auth/mfa/webauthn/finish", auth.webAuthnRegFinish)
	mux.HandleFunc("POST /auth/mfa/webauthn/prf", auth.webAuthnSetPRF)
	mux.HandleFunc("POST /auth/mfa/webauthn/delete", auth.webAuthnDelete)
	mux.HandleFunc("GET /auth/sessions", auth.requireAuth(auth.requireMFASetUp(auth.listSessions), false))
	mux.HandleFunc("POST /auth/sessions/revoke", auth.revokeSession)
	mux.HandleFunc("POST /auth/sessions/revoke-others", auth.revokeOtherSessions)

	// WebSocket
	mux.HandleFunc("GET /ws", auth.requireAuth(auth.requireMFASetUp(func(w http.ResponseWriter, r *http.Request) {
		s, tok, ok := auth.currentSession(r)
		if !ok {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if s.IsBot {
			if kid, err := database.CurrentKeyID(s.ID); err != nil || kid <= 0 {
				http.Error(w, "bot E2E identity keys not initialized (run hytte-bot init)", http.StatusForbidden)
				return
			}
		}
		var exp time.Time
		if s.ExpiresAt > 0 {
			exp = time.Unix(s.ExpiresAt, 0)
		}
		ws.ServeWS(hub, w, r, s.ID, s.Username, exp, db.TokenHash(tok))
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

	// Chat upload (HYT-08c: hard ceiling, per-user rate limit & storage quota).
	const (
		hardMaxUpload      = 250 << 20 // 250 MiB hard cap even if --max-upload 0
		defaultUploadQuota = 500 << 20 // 500 MiB per user
	)
	mux.HandleFunc("POST /chat/upload", auth.requireAuth(auth.requireMFASetUp(func(w http.ResponseWriter, r *http.Request) {
		s, _ := sessionFrom(r)
		if !s.IsBot && (r.Header.Get("X-CSRF-Token") == "" || !checkCSRF(r, s)) {
			http.Error(w, "invalid CSRF token", http.StatusForbidden)
			return
		}
		if !auth.limiter.allow(fmt.Sprintf("upload:%d", s.ID), 20, 10) {
			http.Error(w, "uploading too quickly — slow down", http.StatusTooManyRequests)
			return
		}

		maxUp := cfg.MaxUpload
		if maxUp <= 0 || maxUp > hardMaxUpload {
			maxUp = hardMaxUpload
		}
		used, err := database.UserUploadBytes(s.ID)
		if err != nil {
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		if used >= defaultUploadQuota {
			http.Error(w, "upload storage quota exceeded", http.StatusRequestEntityTooLarge)
			return
		}
		rem := defaultUploadQuota - used
		if rem < maxUp {
			maxUp = rem
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxUp)

		var chanID int64
		if cid, err := strconv.ParseInt(strings.TrimSpace(r.Header.Get("X-Channel-ID")), 10, 64); err == nil && cid > 0 {
			if _, err := ch.Channel(cid, s.ID); err == nil {
				chanID = cid
			}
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

			dst, err := os.OpenFile(finalPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			written, err := io.Copy(dst, part)
			if err != nil {
				dst.Close()
				os.Remove(finalPath)
				var maxErr *http.MaxBytesError
				if errors.As(err, &maxErr) {
					http.Error(w, fmt.Sprintf("upload exceeds size or quota limit (%d bytes)", maxUp), http.StatusRequestEntityTooLarge)
				} else {
					http.Error(w, fmt.Sprintf("writing upload: %v", err), http.StatusInternalServerError)
				}
				return
			}
			dst.Close()
			if err := database.RecordUpload(stored, s.ID, chanID, written); err != nil {
				log.Printf("Recording upload metadata: %v", err)
			}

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
		noticeAt, noticeBy, _ := database.SetupNotice(s.ID)
		needsKeys, _ := database.UserNeedsKeys(s.ID)
		data := PageData{
			CSRFToken:         s.CSRFToken,
			Username:          s.Username,
			ChatUpload:        true,
			PersistChatImages: cfg.PersistImages,
			Giphy:             cfg.GiphyKey != "",
			V:                 static.version,
			AppVersion:        cfg.Version,
			MaxUpload:         cfg.MaxUpload,
			MFARequired:       auth.mfaMissing(s),
			NeedsE2ESetup:     needsKeys,
			SetupNoticeAt:     noticeAt,
			SetupNoticeBy:     noticeBy,
			Brand:             brand.get(),
		}

		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		if err := indexTmpl.Execute(w, data); err != nil {
			log.Printf("Template error: %v", err)
		}
	}, true))

	if strings.TrimSpace(cfg.MetricsBind) != "" {
		metricsLn, err := net.Listen("tcp", cfg.MetricsBind)
		if err != nil {
			return nil, fmt.Errorf("metrics listener (%s): %w", cfg.MetricsBind, err)
		}
		metricsSrv := &http.Server{
			Handler:           metrics.mux(),
			ReadHeaderTimeout: 5 * time.Second,
		}
		defer metricsSrv.Close()
		log.Printf("Prometheus metrics listening on http://%s/metrics", metricsLn.Addr().String())
		go func() {
			if err := metricsSrv.Serve(metricsLn); err != nil && !errors.Is(err, http.ErrServerClosed) {
				log.Printf("Metrics server stopped: %v", err)
			}
		}()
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
			return nil, fmt.Errorf("TLS: %w", err)
		}
		srv.TLSConfig = tlsConf
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	log.Printf("hytte listening on %s://%s", scheme, displayAddr(cfg.Bind, cfg.Port))

	if cfg.Tunnel && !*tunnelStarted {
		*tunnelStarted = true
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

	var serveErr error
	if cfg.TLS {
		serveErr = srv.ServeTLS(ln, "", "")
	} else {
		serveErr = srv.Serve(ln)
	}
	select {
	case req := <-restoreCh:
		return &req, nil
	default:
		return nil, serveErr
	}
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
