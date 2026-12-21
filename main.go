// Command hytte is a self-hosted team chat in a single binary.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"regexp"
	"runtime/debug"
	"strings"
	"time"

	"hyttechat.com/hytte/internal/backup"
	"hyttechat.com/hytte/internal/banner"
	"hyttechat.com/hytte/internal/server"
	"hyttechat.com/hytte/internal/update"
)

// version is set at build time with -ldflags "-X main.version=v1.2.3";
// otherwise it comes from the module version (go install) or VCS info.
var version = ""

const (
	defaultPort           = 8000
	defaultBind           = "0.0.0.0"
	defaultDataDir        = ".hytte"
	defaultMaxUpload      = 50 * 1024 * 1024
	defaultLEHTTP         = 80
	defaultLETLS          = 443
	defaultBackupInterval = 24 * time.Hour
	defaultBackupKeep     = 7
)

func main() {
	var cfg server.Config
	var leDomains, stunURLs, newUser, newBot, botChannels, resetMFA, makeAdmin, makeOwner, envFile string
	var backupOut, restoreArchive string
	var showVersion, doUpdate, allowInsecureEnv, forceRestore bool

	flag.IntVar(&cfg.Port, "p", defaultPort, "")
	flag.IntVar(&cfg.Port, "port", defaultPort, "")
	flag.StringVar(&cfg.Bind, "b", defaultBind, "")
	flag.StringVar(&cfg.Bind, "bind", defaultBind, "")
	flag.StringVar(&cfg.DataDir, "d", defaultDataDir, "")
	flag.StringVar(&cfg.DataDir, "data-dir", defaultDataDir, "")
	flag.StringVar(&cfg.DBPath, "db", "", "")
	flag.Int64Var(&cfg.MaxUpload, "max-upload", defaultMaxUpload, "")
	flag.StringVar(&cfg.Domain, "domain", "", "")
	flag.BoolVar(&cfg.Tunnel, "t", false, "")
	flag.BoolVar(&cfg.Tunnel, "tunnel", false, "")
	flag.StringVar(&cfg.TunnelToken, "tunnel-token", "", "")
	flag.BoolVar(&cfg.TrustProxy, "trust-proxy", false, "")
	var trustedProxies string
	flag.StringVar(&trustedProxies, "trusted-proxies", "", "")

	flag.BoolVar(&cfg.PersistImages, "i", false, "")
	flag.BoolVar(&cfg.PersistImages, "persist-images", false, "")
	flag.StringVar(&cfg.GiphyKey, "g", "", "")
	flag.StringVar(&cfg.GiphyKey, "giphy-key", "", "")

	flag.BoolVar(&cfg.OpenRegistration, "r", false, "")
	flag.BoolVar(&cfg.OpenRegistration, "open-registration", false, "")
	flag.StringVar(&newUser, "u", "", "")
	flag.StringVar(&newUser, "create-user", "", "")
	flag.StringVar(&newBot, "create-bot", "", "")
	flag.StringVar(&botChannels, "bot-channels", "", "")
	flag.StringVar(&resetMFA, "reset-mfa", "", "")
	flag.StringVar(&makeAdmin, "make-admin", "", "")
	flag.StringVar(&makeOwner, "make-owner", "", "")
	flag.BoolVar(&cfg.RequireMFA, "require-mfa", false, "")

	flag.BoolVar(&cfg.TLS, "s", false, "")
	flag.BoolVar(&cfg.TLS, "tls", false, "")
	flag.StringVar(&cfg.CertFile, "cert", "", "")
	flag.StringVar(&cfg.KeyFile, "key", "", "")
	flag.BoolVar(&cfg.LetsEncrypt, "l", false, "")
	flag.BoolVar(&cfg.LetsEncrypt, "lets-encrypt", false, "")
	flag.StringVar(&leDomains, "le-domains", "", "")
	flag.StringVar(&cfg.LEEmail, "le-email", "", "")
	flag.IntVar(&cfg.LEHTTPPort, "le-http", defaultLEHTTP, "")
	flag.IntVar(&cfg.LETLSPort, "le-tls", defaultLETLS, "")
	flag.BoolVar(&cfg.LEStaging, "le-staging", false, "")

	flag.BoolVar(&cfg.SMTP.Enabled, "smtp-enabled", false, "")
	flag.StringVar(&cfg.SMTP.Host, "smtp-host", "", "")
	flag.IntVar(&cfg.SMTP.Port, "smtp-port", 0, "")
	flag.StringVar(&cfg.SMTP.Username, "smtp-user", "", "")
	flag.StringVar(&cfg.SMTP.From, "smtp-from", "", "")
	flag.StringVar(&cfg.SMTP.FromName, "smtp-from-name", "", "")
	flag.StringVar(&cfg.SMTP.TLS, "smtp-tls", "", "")

	flag.BoolVar(&cfg.OIDC.Enabled, "oidc-enabled", false, "")
	flag.StringVar(&cfg.OIDC.Issuer, "oidc-issuer", "", "")
	flag.StringVar(&cfg.OIDC.ClientID, "oidc-client-id", "", "")
	flag.StringVar(&cfg.OIDC.Scopes, "oidc-scopes", "", "")
	flag.StringVar(&cfg.OIDC.ButtonLabel, "oidc-button-label", "", "")
	flag.BoolVar(&cfg.OIDC.AutoRegister, "oidc-auto-register", false, "")
	flag.StringVar(&cfg.OIDC.AdminClaim, "oidc-admin-claim", "", "")
	flag.StringVar(&cfg.OIDC.AdminValue, "oidc-admin-value", "", "")
	flag.BoolVar(&cfg.OIDC.TrustIdPMFA, "oidc-trust-idp-mfa", false, "")
	flag.BoolVar(&cfg.AllowLocalLogin, "allow-local-login", false, "")

	flag.StringVar(&backupOut, "backup", "", "")
	flag.StringVar(&restoreArchive, "restore", "", "")
	flag.BoolVar(&forceRestore, "force", false, "")
	flag.StringVar(&cfg.BackupDir, "backup-dir", "", "")
	flag.DurationVar(&cfg.BackupInterval, "backup-interval", defaultBackupInterval, "")
	flag.IntVar(&cfg.BackupKeep, "backup-keep", defaultBackupKeep, "")
	flag.StringVar(&cfg.MetricsBind, "metrics-bind", "", "")

	flag.StringVar(&stunURLs, "stun-urls", "", "")
	flag.StringVar(&cfg.Huddle.TURNURL, "turn-url", "", "")
	flag.StringVar(&cfg.Huddle.TURNSecret, "turn-secret", "", "")
	flag.StringVar(&cfg.Huddle.TURNUser, "turn-user", "", "")
	flag.BoolVar(&cfg.Huddle.TURNEnable, "turn-enable", false, "")
	flag.IntVar(&cfg.Huddle.TURNPort, "turn-port", 0, "")
	flag.StringVar(&cfg.Huddle.TURNPublicIP, "turn-public-ip", "", "")
	flag.StringVar(&cfg.Huddle.TURNRealm, "turn-realm", "", "")
	flag.IntVar(&cfg.Huddle.TURNMinPort, "turn-min-port", 0, "")
	flag.IntVar(&cfg.Huddle.TURNMaxPort, "turn-max-port", 0, "")

	flag.StringVar(&envFile, "env-file", "", "")
	flag.BoolVar(&allowInsecureEnv, "allow-insecure-env", false, "")
	var noEnvFile bool
	flag.BoolVar(&noEnvFile, "no-env-file", false, "")
	flag.BoolVar(&showVersion, "v", false, "")
	flag.BoolVar(&showVersion, "version", false, "")
	flag.BoolVar(&doUpdate, "update", false, "")

	flag.Usage = usage
	flag.Parse()

	// Record explicitly provided CLI flags. A registration/MFA flag locks
	// its setting in the admin panel; otherwise the panel decides (D10.3).
	setFlags := make(map[string]bool)
	flag.Visit(func(f *flag.Flag) {
		setFlags[f.Name] = true
		switch f.Name {
		case "r", "open-registration":
			cfg.RegistrationFlag = true
		case "require-mfa":
			cfg.RequireMFAFlag = true
		case "smtp-enabled":
			cfg.SMTPEnabledSet = true
		case "oidc-enabled":
			cfg.OIDCEnabledSet = true
		}
	})

	if flag.NArg() > 0 {
		fmt.Fprintf(os.Stderr, "unexpected argument %q (see %s -h)\n", flag.Arg(0), progName())
		os.Exit(2)
	}
	if showVersion {
		fmt.Println("hytte", buildVersion())
		return
	}
	if doUpdate {
		if err := update.Run(context.Background(), buildVersion(), os.Stdout); err != nil {
			log.Fatalf("Update failed: %v", err)
		}
		return
	}

	// Restrict default permissions for SQLite WAL/SHM and runtime files (HYT-11).
	// Placed after --update so binary replacement preserves executable permissions.
	restrictUmask()

	if noEnvFile && setFlags["env-file"] {
		log.Fatal("--no-env-file and --env-file cannot be used together")
	}
	envExplicit := setFlags["env-file"] || noEnvFile
	if noEnvFile {
		envFile = ""
	}
	if !envExplicit {
		if v, ok := os.LookupEnv("HYTTE_ENV_FILE"); ok && !noEnvFile {
			envFile = v
			envExplicit = true
		}
	}
	fileEnv, loadedEnvPath, err := loadEnvFile(envFile, envExplicit, allowInsecureEnv)
	if err != nil {
		log.Fatal(err)
	}
	if err := applyEnv(&cfg, &leDomains, setFlags, envSource{file: fileEnv}); err != nil {
		log.Fatal(err)
	}
	if setFlags["trusted-proxies"] {
		ps, err := parsePrefixes(trustedProxies)
		if err != nil {
			log.Fatalf("--trusted-proxies: %v", err)
		}
		cfg.TrustedProxies = ps
	}
	if len(cfg.TrustedProxies) > 0 && !cfg.TrustProxy {
		log.Fatal("--trusted-proxies needs --trust-proxy")
	}
	if setFlags["stun-urls"] {
		cfg.Huddle.STUNURLs = splitList(stunURLs)
	}
	if setFlags["turn-secret"] {
		log.Printf("WARNING: --turn-secret exposes the secret in ps/cmdline; prefer HYTTE_TURN_SECRET or ~/.config/hytte/env instead.")
	}

	cfg.LEDomains = splitList(leDomains)
	if (cfg.CertFile == "") != (cfg.KeyFile == "") {
		log.Fatal("--cert and --key must be given together")
	}
	if cfg.LetsEncrypt && cfg.CertFile != "" {
		log.Fatal("--lets-encrypt and --cert/--key are mutually exclusive")
	}
	if cfg.LetsEncrypt && len(cfg.LEDomains) == 0 {
		log.Fatal("--lets-encrypt needs --le-domains")
	}
	if cfg.LetsEncrypt || cfg.CertFile != "" {
		cfg.TLS = true
	}
	cfg.Domain = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(cfg.Domain)), ".")
	if cfg.Domain == "" && len(cfg.LEDomains) > 0 {
		cfg.Domain = strings.TrimSuffix(strings.ToLower(cfg.LEDomains[0]), ".")
	}
	if cfg.Domain != "" && !validDomain(cfg.Domain) {
		log.Fatal("--domain must be a hostname such as chat.example.com (no https://, path, or port)")
	}
	if setFlags["tunnel-token"] {
		log.Printf("WARNING: --tunnel-token is deprecated and exposes the secret in ps/cmdline; use HYTTE_TUNNEL_TOKEN or ~/.config/hytte/env instead.")
	}
	if setFlags["g"] || setFlags["giphy-key"] {
		log.Printf("WARNING: -g/--giphy-key is deprecated and exposes the secret in ps/cmdline; use HYTTE_GIPHY_KEY or ~/.config/hytte/env instead.")
	}
	cfg.TunnelToken = strings.TrimSpace(cfg.TunnelToken)
	if strings.HasPrefix(cfg.TunnelToken, "-") {
		log.Fatal("--tunnel-token expects a token value (or set HYTTE_TUNNEL_TOKEN in the environment)")
	}
	if cfg.TunnelToken != "" {
		cfg.Tunnel = true
		if cfg.Domain == "" {
			log.Fatal("--tunnel-token / HYTTE_TUNNEL_TOKEN requires --domain (e.g. --domain chat.example.com)")
		}
	}

	// L-3: a tunnel reaches hytte over loopback, so don't also listen on
	// every interface unless asked to: a direct connection would bypass the
	// tunnel (and Cloudflare's client IP header). The embedded TURN server
	// still needs the public interfaces.
	if cfg.Tunnel && !setFlags["b"] && !setFlags["bind"] {
		if _, ok := (envSource{file: fileEnv}).get("HYTTE_BIND"); !ok {
			if cfg.Huddle.TURNBind == "" {
				cfg.Huddle.TURNBind = cfg.Bind
			}
			cfg.Bind = "127.0.0.1"
		}
	}

	if forceRestore && restoreArchive == "" {
		log.Fatal("--force can only be used with --restore")
	}
	if botChannels != "" && newBot == "" {
		log.Fatal("--bot-channels can only be used with --create-bot")
	}
	if n := countSet(newUser, newBot, resetMFA, makeAdmin, makeOwner, backupOut, restoreArchive); n > 1 {
		log.Fatal("--create-user, --create-bot, --reset-mfa, --make-admin, --make-owner, --backup and --restore cannot be used together")
	}
	if newBot != "" {
		if err := server.CreateBot(cfg, newBot, splitList(botChannels)); err != nil {
			log.Fatalf("Failed to create bot: %v", err)
		}
		return
	}
	if backupOut != "" {
		m, err := backup.Create(context.Background(), backup.CreateOptions{
			DataDir:      cfg.DataDir,
			DBPath:       cfg.DBPath,
			OutputPath:   backupOut,
			HytteVersion: buildVersion(),
		})
		if err != nil {
			log.Fatalf("Backup failed: %v", err)
		}
		fmt.Printf("Saved hot backup to %s (hytte %s, schema v%d, %d files).\n",
			backupOut, m.HytteVersion, m.SchemaVersion, len(m.Files))
		return
	}
	if restoreArchive != "" {
		m, err := backup.Restore(context.Background(), backup.RestoreOptions{
			ArchivePath: restoreArchive,
			DataDir:     cfg.DataDir,
			DBPath:      cfg.DBPath,
			Force:       forceRestore,
		})
		if err != nil {
			log.Fatalf("Restore failed: %v", err)
		}
		fmt.Printf("Restored backup from %s into %s (hytte %s, schema v%d, %d files).\n",
			restoreArchive, cfg.DataDir, m.HytteVersion, m.SchemaVersion, len(m.Files))
		return
	}
	if makeOwner != "" {
		if err := server.MakeOwner(cfg, makeOwner); err != nil {
			log.Fatalf("Failed to make owner: %v", err)
		}
		return
	}
	if makeAdmin != "" {
		if err := server.MakeAdmin(cfg, makeAdmin); err != nil {
			log.Fatalf("Failed to make admin: %v", err)
		}
		return
	}
	if newUser != "" {
		if err := server.CreateUser(cfg, newUser); err != nil {
			log.Fatalf("Failed to create user: %v", err)
		}
		return
	}
	if resetMFA != "" {
		if err := server.ResetMFA(cfg, resetMFA); err != nil {
			log.Fatalf("Failed to reset MFA: %v", err)
		}
		return
	}

	ver := buildVersion()
	cfg.Version = ver
	banner.Print(os.Stdout, ver, cfg)
	logEnvFile(loadedEnvPath, fileEnv)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if latest, err := update.Check(ctx, ver); err == nil && latest != "" {
			log.Printf("A newer version of hytte (%s) is available (running %s). Run \"hytte --update\" to update.", latest, ver)
		}
	}()
	log.Fatal(server.Run(cfg))
}

func usage() {
	w := flag.CommandLine.Output()
	banner.Art(w, buildVersion())
	fmt.Fprintf(w, `
Usage: %[1]s [options]

Server options:
  -p, --port               Port to listen on                         (default: %[2]d)
  -b, --bind               Address to bind to                        (default: %[3]s)
  -d, --data-dir           Directory for the database and uploads    (default: %[4]s)
      --db                 SQLite database path                      (default: <data-dir>/hytte.db)
      --max-upload         Max upload size in bytes, 0 = unlimited   (default: %[5]d = 50 MiB)
      --domain             Stable public hostname (enables passkeys; defaults to first --le-domains)
  -t, --tunnel             Public HTTPS URL via a Cloudflare quick tunnel if
                           cloudflared is installed (fast), else localhost.run (slow)
      --tunnel-token       Named Cloudflare tunnel token (implies --tunnel, needs --domain;
                           env: HYTTE_TUNNEL_TOKEN, kept out of ps)
      --trust-proxy        Behind a reverse proxy: believe its CF-Connecting-IP / X-Forwarded-For /
                           X-Forwarded-Proto headers, but only from loopback and private networks
      --trusted-proxies    With --trust-proxy: the proxies' IPs/CIDRs instead of private networks
                           (comma-separated; loopback is always trusted; env: HYTTE_TRUSTED_PROXIES)

Chat options:
  -i, --persist-images     Upload pasted images (encrypted) instead of inlining them
  -g, --giphy-key          Giphy API key, enables /giphy             (env: GIPHY_API_KEY)

Account options:
  -r, --open-registration  Let anyone sign up on the login page      (default: admin panel,
                           invite-only until changed there; the flag locks it)
      --require-mfa        Every account must set up two-factor authentication
                           (default: admin panel; the flag locks it)
  -u, --create-user NAME   Create a user, print a one-time setup link and exit
      --create-bot NAME    Create a bot account, print its bearer token and exit
      --bot-channels LIST  Initial channel(s) for --create-bot       (comma separated)
      --make-admin NAME    Make a user an admin and exit (the first account is one)
      --make-owner NAME    Make a user an instance owner and exit (the first account is one)
      --reset-mfa NAME     Remove a user's MFA (TOTP, passkeys, backup codes) and exit

TLS options:
  -s, --tls                Serve HTTPS with a self-signed certificate
                           (generated once, kept in <data-dir>/tls)
      --cert, --key        Serve HTTPS with your own certificate and key
  -l, --lets-encrypt       Serve HTTPS with a Let's Encrypt certificate (auto-renewed)
      --le-domains         Domain(s) for Let's Encrypt               (comma separated)
      --le-email           Contact email for the Let's Encrypt account (optional)
      --le-http            Local port for the HTTP-01 challenge      (default: %[6]d)
      --le-tls             Local port for the TLS-ALPN-01 challenge  (default: %[7]d)
      --le-staging         Use the Let's Encrypt staging CA for testing

Email options (defaults for invite/setup links; editable in Admin → Settings):
      --smtp-host          SMTP server hostname                      (env: HYTTE_SMTP_HOST)
      --smtp-port          SMTP server port                          (default: 587, or 465 for tls)
      --smtp-tls           SMTP encryption: starttls, tls, or none   (default: starttls)
      --smtp-user          SMTP auth username                        (env: HYTTE_SMTP_USER; password via HYTTE_SMTP_PASS or Admin UI)
      --smtp-from          From email address for setup-link emails  (env: HYTTE_SMTP_FROM)
      --smtp-from-name     Optional From display name                (env: HYTTE_SMTP_FROM_NAME)
      --smtp-enabled       Enable emailing setup links on startup    (default: auto when host+from set)

SSO / OIDC options (Keycloak, Authentik, Authelia, Pocket ID; editable in Admin → Settings):
      --oidc-enabled       Enable OIDC / SSO sign-in                 (default: auto when issuer+client-id set)
      --oidc-issuer        OIDC issuer URL                           (env: HYTTE_OIDC_ISSUER)
      --oidc-client-id     OIDC client ID                            (env: HYTTE_OIDC_CLIENT_ID; secret via HYTTE_OIDC_CLIENT_SECRET or Admin UI)
      --oidc-scopes        Space-separated scopes                    (default: openid profile email)
      --oidc-button-label  Login button label                        (default: Sign in with SSO)
      --oidc-auto-register Auto-create accounts on first SSO login   (default: true)
      --oidc-admin-claim   ID token claim path for admin mapping     (e.g. realm_access.roles or groups)
      --oidc-admin-value   Claim value that grants admin role
      --oidc-trust-idp-mfa Satisfy --require-mfa via IdP MFA         (default: false)
      --allow-local-login  Allow password sign-in alongside SSO      (default: true)

Operations, backups & observability:
      --backup FILE        Create a crash-consistent hot backup (.tar.gz) and exit
      --restore FILE       Verify and restore a backup archive into --data-dir and exit
      --force              Allow --restore to overwrite a non-empty --data-dir
      --backup-dir DIR     Automatic scheduled hot backups directory (env: HYTTE_BACKUP_DIR)
      --backup-interval    Scheduled backup interval                 (default: 24h)
      --backup-keep        Scheduled backup archives to retain       (default: 7)
      --metrics-bind ADDR  Internal Prometheus /metrics bind address (e.g. 127.0.0.1:9090;
                           env: HYTTE_METRICS_BIND; /healthz is always served)

Audio & video huddle options (WebRTC STUN/TURN):
      --stun-urls LIST     Comma-separated STUN URLs (default: stun:stun.cloudflare.com:3478;
                           set to "none" to disable public STUN)
      --turn-url URL(S)    External TURN URL(s), comma-separated (e.g. turn:turn.example.com:3478)
      --turn-secret STR    Shared secret for time-limited TURN REST credentials (prefer HYTTE_TURN_SECRET)
      --turn-user NAME     Static TURN username when not using --turn-secret (password: HYTTE_TURN_PASS)
      --turn-enable        Run the embedded pure-Go STUN/TURN server inside hytte
      --turn-port PORT     Embedded TURN UDP+TCP listen port         (default: 3478)
      --turn-public-ip IP  Public IP advertised by embedded TURN     (or resolved from --domain)
      --turn-realm NAME    Embedded TURN realm                       (default: --domain or hytte)
      --turn-min-port N    Optional embedded TURN UDP relay min port
      --turn-max-port N    Optional embedded TURN UDP relay max port

Misc options:
      --env-file           Env file to load                          (default: ~/.config/hytte/env,
                           or $XDG_CONFIG_HOME/hytte/env; env: HYTTE_ENV_FILE)
      --allow-insecure-env Allow loading an env file with mode broader than 0600 or another owner
      --no-env-file        Don't load any env file (only flags and the process environment)
      --update             Update hytte to the latest release in place and exit
  -v, --version            Print the version and exit
  -h, --help               Show this help

Environment:
  Every option above can also be set via HYTTE_<FLAG> (e.g. HYTTE_DOMAIN,
  HYTTE_TUNNEL_TOKEN, HYTTE_GIPHY_KEY or GIPHY_API_KEY, HYTTE_PORT).
  hytte automatically reads ~/.config/hytte/env ($XDG_CONFIG_HOME/hytte/env)
  if present. Precedence: CLI flags > environment > env file > defaults.

Everything is end-to-end encrypted in the browser, which needs a secure
origin: open hytte via https:// (--tls, --tunnel, a reverse proxy) or on
http://localhost. A plain http:// LAN address can't run the encryption.

Usage examples:
  Start (invite-only):           %[1]s
  Add a user:                    %[1]s -u alice
  Make them an admin:            %[1]s --make-admin alice
  Open sign-up:                  %[1]s -r
  Public URL:                    %[1]s -t
  Self-signed HTTPS:             %[1]s -s
  Self-signed HTTPS + tunnel:    %[1]s -s -t
  Named Cloudflare tunnel:       HYTTE_TUNNEL_TOKEN=… %[1]s --domain chat.example.com
  Your own certificate:          %[1]s --cert server.crt --key server.key
  Let's Encrypt:                 %[1]s -p 443 -l --le-domains chat.example.com

`, progName(), defaultPort, defaultBind, defaultDataDir, defaultMaxUpload, defaultLEHTTP, defaultLETLS)
}

func progName() string {
	name := os.Args[0]
	if i := strings.LastIndexAny(name, `/\`); i >= 0 {
		name = name[i+1:]
	}
	if strings.HasPrefix(os.Args[0], "/tmp/") || strings.Contains(os.Args[0], "go-build") {
		return "hytte" // go run
	}
	return "./" + name
}

func buildVersion() string {
	if version != "" {
		return version
	}
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "dev"
	}
	// A tagged build reports its tag. Untagged builds get a pseudo-version
	// like v0.0.0-20261130142103-fa13c6ad99b7, shown as dev-<commit> instead.
	if v := info.Main.Version; v != "" && v != "(devel)" && !pseudoVersion.MatchString(v) {
		return v
	}
	rev, dirty := "", false
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			rev = s.Value
		case "vcs.modified":
			dirty = s.Value == "true"
		}
	}
	if rev == "" {
		return "dev"
	}
	if len(rev) > 7 {
		rev = rev[:7]
	}
	if dirty {
		rev += "-dirty"
	}
	return "dev-" + rev
}

var (
	pseudoVersion = regexp.MustCompile(`\d{14}-[0-9a-f]{12}`)
	domainRE      = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)*$`)
)

func validDomain(d string) bool {
	return len(d) <= 253 && domainRE.MatchString(d)
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func countSet(vals ...string) int {
	n := 0
	for _, v := range vals {
		if v != "" {
			n++
		}
	}
	return n
}
