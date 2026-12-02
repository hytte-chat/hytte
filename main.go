// Command hytte is a self-hosted team chat in a single binary.
package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"regexp"
	"runtime/debug"
	"strings"

	"hyttechat.com/hytte/internal/banner"
	"hyttechat.com/hytte/internal/server"
)

// version is set at build time with -ldflags "-X main.version=v1.2.3";
// otherwise it comes from the module version (go install) or VCS info.
var version = ""

const (
	defaultPort      = 8000
	defaultBind      = "0.0.0.0"
	defaultDataDir   = ".hytte"
	defaultMaxUpload = 50 * 1024 * 1024
	defaultLEHTTP    = 80
	defaultLETLS     = 443
)

func main() {
	var cfg server.Config
	var leDomains, newUser string
	var showVersion bool

	flag.IntVar(&cfg.Port, "p", defaultPort, "")
	flag.IntVar(&cfg.Port, "port", defaultPort, "")
	flag.StringVar(&cfg.Bind, "b", defaultBind, "")
	flag.StringVar(&cfg.Bind, "bind", defaultBind, "")
	flag.StringVar(&cfg.DataDir, "d", defaultDataDir, "")
	flag.StringVar(&cfg.DataDir, "data-dir", defaultDataDir, "")
	flag.StringVar(&cfg.DBPath, "db", "", "")
	flag.Int64Var(&cfg.MaxUpload, "max-upload", defaultMaxUpload, "")
	flag.BoolVar(&cfg.Tunnel, "t", false, "")
	flag.BoolVar(&cfg.Tunnel, "tunnel", false, "")

	flag.BoolVar(&cfg.E2E, "e2e", false, "")
	flag.BoolVar(&cfg.PersistImages, "persist-images", false, "")
	flag.StringVar(&cfg.GiphyKey, "giphy-key", os.Getenv("GIPHY_API_KEY"), "")

	flag.BoolVar(&cfg.OpenRegistration, "open-registration", true, "")
	flag.StringVar(&newUser, "create-user", "", "")

	flag.BoolVar(&cfg.TLS, "tls", false, "")
	flag.StringVar(&cfg.CertFile, "cert", "", "")
	flag.StringVar(&cfg.KeyFile, "key", "", "")
	flag.BoolVar(&cfg.LetsEncrypt, "lets-encrypt", false, "")
	flag.StringVar(&leDomains, "le-domains", "", "")
	flag.StringVar(&cfg.LEEmail, "le-email", "", "")
	flag.IntVar(&cfg.LEHTTPPort, "le-http", defaultLEHTTP, "")
	flag.IntVar(&cfg.LETLSPort, "le-tls", defaultLETLS, "")
	flag.BoolVar(&cfg.LEStaging, "le-staging", false, "")

	flag.BoolVar(&showVersion, "v", false, "")
	flag.BoolVar(&showVersion, "version", false, "")

	flag.Usage = usage
	flag.Parse()

	if flag.NArg() > 0 {
		fmt.Fprintf(os.Stderr, "unexpected argument %q (see %s -h)\n", flag.Arg(0), progName())
		os.Exit(2)
	}
	if showVersion {
		fmt.Println("hytte", buildVersion())
		return
	}

	// A tunnel means a third party terminates TLS and could read every
	// message, so new channels are encrypted by default unless --e2e was
	// given explicitly (--e2e=false opts out).
	e2eSet := false
	flag.Visit(func(f *flag.Flag) { e2eSet = e2eSet || f.Name == "e2e" })
	if cfg.Tunnel && !e2eSet {
		cfg.E2E = true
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

	if newUser != "" {
		if err := server.CreateUser(cfg, newUser); err != nil {
			log.Fatalf("Failed to create user: %v", err)
		}
		return
	}

	banner.Print(os.Stdout, buildVersion(), cfg)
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
  -t, --tunnel             Public HTTPS URL via a Cloudflare quick tunnel if
                           cloudflared is installed (fast), else localhost.run (slow)

Chat options:
      --e2e                New channels are end-to-end encrypted by default (each with
                           its own passphrase; needs HTTPS or localhost). On by
                           default with --tunnel; --e2e=false turns that off
      --persist-images     Write pasted images to disk instead of inlining them
      --giphy-key          Giphy API key, enables /giphy             (env: GIPHY_API_KEY)

Account options:
      --open-registration  Allow sign-up on the login page           (default: true)
                           Use --open-registration=false to disable
      --create-user NAME   Create a user with a random initial password, print it and exit

TLS options:
      --tls                Serve HTTPS with a self-signed certificate
                           (generated once, kept in <data-dir>/tls)
      --cert, --key        Serve HTTPS with your own certificate and key
      --lets-encrypt       Serve HTTPS with a Let's Encrypt certificate (auto-renewed)
      --le-domains         Domain(s) for Let's Encrypt               (comma separated)
      --le-email           Contact email for the Let's Encrypt account (optional)
      --le-http            Local port for the HTTP-01 challenge      (default: %[6]d)
      --le-tls             Local port for the TLS-ALPN-01 challenge  (default: %[7]d)
      --le-staging         Use the Let's Encrypt staging CA for testing

Misc options:
  -v, --version            Print the version and exit
  -h, --help               Show this help

Usage examples:
  Start with default values:     %[1]s
  Public URL, encrypted chat:    %[1]s -t --e2e
  Self-signed HTTPS:             %[1]s --tls
  Self-signed HTTPS + tunnel:    %[1]s --tls -t
  Your own certificate:          %[1]s --cert server.crt --key server.key
  Let's Encrypt:                 %[1]s -p 443 --lets-encrypt --le-domains chat.example.com
  Invite-only:                   %[1]s --open-registration=false
  Add a user:                    %[1]s --create-user alice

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

var pseudoVersion = regexp.MustCompile(`\d{14}-[0-9a-f]{12}`)

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
