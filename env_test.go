package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hyttechat.com/hytte/internal/server"
)

func TestParseEnv(t *testing.T) {
	input := "\uFEFF" + strings.Join([]string{
		"# full-line comment",
		"   # indented comment",
		"",
		"HYTTE_DOMAIN=chat.example.com",
		"export HYTTE_PORT=9000",
		"export_dir=/tmp/out",
		"HYTTE_TUNNEL_TOKEN=\"tok_abc#123\" # inline comment",
		"GIPHY_API_KEY='single#quote\\nliteral'   # comment",
		"UNQUOTED_HASH=foo#bar # real comment",
		"ESCAPED=\"a\\\"b\\\\c\\nd\\te\"",
		"EMPTY=",
		"HYTTE_DOMAIN=override.example.com",
	}, "\r\n")

	got, err := parseEnv(strings.NewReader(input))
	if err != nil {
		t.Fatalf("parseEnv failed: %v", err)
	}

	want := map[string]string{
		"HYTTE_DOMAIN":       "override.example.com",
		"HYTTE_PORT":         "9000",
		"export_dir":         "/tmp/out",
		"HYTTE_TUNNEL_TOKEN": "tok_abc#123",
		"GIPHY_API_KEY":      `single#quote\nliteral`,
		"UNQUOTED_HASH":      "foo#bar",
		"ESCAPED":            "a\"b\\c\nd\te",
		"EMPTY":              "",
	}
	for k, w := range want {
		if got[k] != w {
			t.Errorf("key %q = %q, want %q", k, got[k], w)
		}
	}
	if len(got) != len(want) {
		t.Errorf("got %d keys, want %d: %v", len(got), len(want), got)
	}
}

func TestParseEnvErrors(t *testing.T) {
	cases := []struct {
		name  string
		input string
	}{
		{"missing equals", "NO_EQUALS"},
		{"empty key", "=value"},
		{"space in key", "BAD KEY=value"},
		{"unterminated double quote", `KEY="unterminated`},
		{"unterminated single quote", `KEY='unterminated`},
		{"trailing after double quote", `KEY="val" extra`},
		{"trailing after single quote", `KEY='val' extra`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := parseEnv(strings.NewReader(tc.input)); err == nil {
				t.Errorf("expected error for %q, got nil", tc.input)
			}
		})
	}
}

func TestLoadEnvFile(t *testing.T) {
	tmp := t.TempDir()
	xdgDir := filepath.Join(tmp, "xdg")
	envPath := filepath.Join(xdgDir, "hytte", "env")
	if err := os.MkdirAll(filepath.Dir(envPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(envPath, []byte("HYTTE_DOMAIN=chat.example.com\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("XDG_CONFIG_HOME", xdgDir)
	vals, loaded, err := loadEnvFile("", false, false)
	if err != nil {
		t.Fatalf("loadEnvFile default failed: %v", err)
	}
	if loaded != envPath {
		t.Errorf("loaded = %q, want %q", loaded, envPath)
	}
	if vals["HYTTE_DOMAIN"] != "chat.example.com" {
		t.Errorf("HYTTE_DOMAIN = %q, want chat.example.com", vals["HYTTE_DOMAIN"])
	}

	// Missing default file is ignored silently.
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "missing-xdg"))
	vals, loaded, err = loadEnvFile("", false, false)
	if err != nil || loaded != "" || vals != nil {
		t.Errorf("missing default: got (%v, %q, %v), want (nil, \"\", nil)", vals, loaded, err)
	}

	// Explicit empty path disables loading even if default exists.
	t.Setenv("XDG_CONFIG_HOME", xdgDir)
	vals, loaded, err = loadEnvFile("", true, false)
	if err != nil || loaded != "" || vals != nil {
		t.Errorf("explicit empty: got (%v, %q, %v), want (nil, \"\", nil)", vals, loaded, err)
	}

	// Explicit missing file returns an error.
	if _, _, err := loadEnvFile(filepath.Join(tmp, "nope"), true, false); err == nil {
		t.Error("expected error for explicit missing file, got nil")
	}

	// World-readable env file is rejected unless allowInsecure is true (HYT-06).
	if err := os.Chmod(envPath, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := loadEnvFile(envPath, true, false); err == nil {
		t.Error("expected error for 0644 env file, got nil")
	}
	if vals, _, err := loadEnvFile(envPath, true, true); err != nil || vals["HYTTE_DOMAIN"] != "chat.example.com" {
		t.Errorf("allowInsecure 0644: got (%v, %v), want loaded values", vals, err)
	}
}

func TestParseEnvDoesNotEchoSecrets(t *testing.T) {
	_, err := parseEnv(strings.NewReader("HYTTE_TUNNEL_TOKEN=\"secret\" SUPER_SECRET_TRAIL\n"))
	if err == nil {
		t.Fatal("expected parse error")
	}
	if strings.Contains(err.Error(), "SUPER_SECRET_TRAIL") {
		t.Errorf("parse error leaked line content: %v", err)
	}
	_, err = parseEnv(strings.NewReader("BAD SECRET_KEY=1\n"))
	if err == nil {
		t.Fatal("expected parse error")
	}
	if strings.Contains(err.Error(), "SECRET_KEY") {
		t.Errorf("parse error leaked key content: %v", err)
	}
}

func TestApplyEnvPrecedenceAndFields(t *testing.T) {
	cfg := server.Config{
		Port:       defaultPort,
		Bind:       defaultBind,
		DataDir:    defaultDataDir,
		MaxUpload:  defaultMaxUpload,
		LEHTTPPort: defaultLEHTTP,
		LETLSPort:  defaultLETLS,
	}
	leDomains := ""

	fileEnv := map[string]string{
		"HYTTE_PORT":              "9000",
		"HYTTE_BIND":              "127.0.0.1",
		"HYTTE_DATA_DIR":          "/var/lib/hytte",
		"HYTTE_DB":                "/tmp/custom.db",
		"HYTTE_MAX_UPLOAD":        "1048576",
		"HYTTE_DOMAIN":            "file.example.com",
		"HYTTE_TUNNEL":            "true",
		"HYTTE_TUNNEL_TOKEN":      "file-token",
		"HYTTE_PERSIST_IMAGES":    "yes",
		"HYTTE_GIPHY_KEY":         "file-giphy",
		"HYTTE_OPEN_REGISTRATION": "on",
		"HYTTE_REQUIRE_MFA":       "1",
		"HYTTE_TLS":               "true",
		"HYTTE_CERT":              "/etc/cert.pem",
		"HYTTE_KEY":               "/etc/key.pem",
		"HYTTE_LETS_ENCRYPT":      "true",
		"HYTTE_LE_DOMAINS":        "a.example.com,b.example.com",
		"HYTTE_LE_EMAIL":          "ops@example.com",
		"HYTTE_LE_HTTP":           "8080",
		"HYTTE_LE_TLS":            "8443",
		"HYTTE_LE_STAGING":        "true",
		"HYTTE_SMTP_HOST":         "smtp.example.com",
		"HYTTE_SMTP_PORT":         "465",
		"HYTTE_SMTP_TLS":          "TLS",
		"HYTTE_SMTP_USER":         "mailer",
		"HYTTE_SMTP_PASS":         "s3cr3t!",
		"HYTTE_SMTP_FROM":         "chat@example.com",
		"HYTTE_SMTP_FROM_NAME":    "hytte notifications",
		"HYTTE_BACKUP_DIR":        "/var/backups/hytte",
		"HYTTE_BACKUP_INTERVAL":   "6h",
		"HYTTE_BACKUP_KEEP":       "14",
		"HYTTE_METRICS_BIND":      "127.0.0.1:9090",
		"HYTTE_STUN_URLS":         "stun:stun.example.com:3478,stun:stun2.example.com:3478",
		"HYTTE_TURN_URL":          "turn:turn.example.com:3478",
		"HYTTE_TURN_SECRET":       "turn-hmac-secret",
		"HYTTE_TURN_USER":         "turnuser",
		"HYTTE_TURN_PASS":         "turnpass",
		"HYTTE_TURN_ENABLE":       "true",
		"HYTTE_TURN_PORT":         "3479",
		"HYTTE_TURN_PUBLIC_IP":    "203.0.113.42",
		"HYTTE_TURN_REALM":        "hytte.example.com",
		"HYTTE_TURN_MIN_PORT":     "49152",
		"HYTTE_TURN_MAX_PORT":     "49200",
	}

	procEnv := map[string]string{
		"HYTTE_DOMAIN":  "proc.example.com", // overrides file
		"GIPHY_API_KEY": "proc-giphy",       // overrides file's HYTTE_GIPHY_KEY
		"HYTTE_PORT":    "",                 // empty string should not override file
	}

	// Simulate -p 7777 and --tunnel=false passed on CLI.
	cfg.Port = 7777
	cfg.Tunnel = false
	setFlags := map[string]bool{
		"p":      true,
		"tunnel": true,
	}

	err := applyEnv(&cfg, &leDomains, setFlags, envSource{
		file: fileEnv,
		lookup: func(k string) (string, bool) {
			v, ok := procEnv[k]
			return v, ok
		},
	})
	if err != nil {
		t.Fatalf("applyEnv failed: %v", err)
	}

	if cfg.Port != 7777 {
		t.Errorf("Port = %d, want 7777 (CLI flag)", cfg.Port)
	}
	if cfg.Tunnel {
		t.Errorf("Tunnel = true, want false (CLI flag)")
	}
	if cfg.Domain != "proc.example.com" {
		t.Errorf("Domain = %q, want proc.example.com (process env)", cfg.Domain)
	}
	if cfg.GiphyKey != "proc-giphy" {
		t.Errorf("GiphyKey = %q, want proc-giphy (process env)", cfg.GiphyKey)
	}
	if cfg.Bind != "127.0.0.1" {
		t.Errorf("Bind = %q, want 127.0.0.1", cfg.Bind)
	}
	if cfg.DataDir != "/var/lib/hytte" {
		t.Errorf("DataDir = %q, want /var/lib/hytte", cfg.DataDir)
	}
	if cfg.DBPath != "/tmp/custom.db" {
		t.Errorf("DBPath = %q, want /tmp/custom.db", cfg.DBPath)
	}
	if cfg.MaxUpload != 1048576 {
		t.Errorf("MaxUpload = %d, want 1048576", cfg.MaxUpload)
	}
	if cfg.TunnelToken != "file-token" {
		t.Errorf("TunnelToken = %q, want file-token", cfg.TunnelToken)
	}
	if !cfg.PersistImages {
		t.Errorf("PersistImages = false, want true")
	}
	if !cfg.OpenRegistration || !cfg.RegistrationFlag {
		t.Errorf("OpenRegistration/RegistrationFlag = %v/%v, want true/true", cfg.OpenRegistration, cfg.RegistrationFlag)
	}
	if !cfg.RequireMFA || !cfg.RequireMFAFlag {
		t.Errorf("RequireMFA/RequireMFAFlag = %v/%v, want true/true", cfg.RequireMFA, cfg.RequireMFAFlag)
	}
	if !cfg.TLS || cfg.CertFile != "/etc/cert.pem" || cfg.KeyFile != "/etc/key.pem" {
		t.Errorf("TLS config mismatch: %+v", cfg)
	}
	if !cfg.LetsEncrypt || leDomains != "a.example.com,b.example.com" || cfg.LEEmail != "ops@example.com" {
		t.Errorf("LE config mismatch: le=%v domains=%q email=%q", cfg.LetsEncrypt, leDomains, cfg.LEEmail)
	}
	if cfg.LEHTTPPort != 8080 || cfg.LETLSPort != 8443 || !cfg.LEStaging {
		t.Errorf("LE ports/staging mismatch: http=%d tls=%d staging=%v", cfg.LEHTTPPort, cfg.LETLSPort, cfg.LEStaging)
	}
	if !cfg.SMTP.Enabled || cfg.SMTP.Host != "smtp.example.com" || cfg.SMTP.Port != 465 || cfg.SMTP.TLS != "tls" ||
		cfg.SMTP.Username != "mailer" || cfg.SMTP.Password != "s3cr3t!" || cfg.SMTP.From != "chat@example.com" || cfg.SMTP.FromName != "hytte notifications" {
		t.Errorf("SMTP config mismatch: %+v", cfg.SMTP)
	}
	if cfg.BackupDir != "/var/backups/hytte" || cfg.BackupInterval != 6*time.Hour || cfg.BackupKeep != 14 || cfg.MetricsBind != "127.0.0.1:9090" {
		t.Errorf("Phase 4 ops config mismatch: dir=%q interval=%s keep=%d metrics=%q",
			cfg.BackupDir, cfg.BackupInterval, cfg.BackupKeep, cfg.MetricsBind)
	}
	if len(cfg.Huddle.STUNURLs) != 2 || cfg.Huddle.STUNURLs[0] != "stun:stun.example.com:3478" ||
		cfg.Huddle.TURNURL != "turn:turn.example.com:3478" || cfg.Huddle.TURNSecret != "turn-hmac-secret" ||
		cfg.Huddle.TURNUser != "turnuser" || cfg.Huddle.TURNPass != "turnpass" ||
		!cfg.Huddle.TURNEnable || cfg.Huddle.TURNPort != 3479 || cfg.Huddle.TURNPublicIP != "203.0.113.42" ||
		cfg.Huddle.TURNRealm != "hytte.example.com" || cfg.Huddle.TURNMinPort != 49152 || cfg.Huddle.TURNMaxPort != 49200 {
		t.Errorf("Phase 6 huddle config mismatch: %+v", cfg.Huddle)
	}
}

func TestApplyEnvInvalidValues(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
	}{
		{"bad port", map[string]string{"HYTTE_PORT": "abc"}},
		{"bad max upload", map[string]string{"HYTTE_MAX_UPLOAD": "big"}},
		{"bad bool", map[string]string{"HYTTE_TUNNEL": "maybe"}},
		{"bad le-http", map[string]string{"HYTTE_LE_HTTP": "nope"}},
		{"bad smtp tls", map[string]string{"HYTTE_SMTP_TLS": "ssl2"}},
		{"bad smtp port", map[string]string{"HYTTE_SMTP_PORT": "70000"}},
		{"bad smtp from", map[string]string{"HYTTE_SMTP_FROM": "not-an-email"}},
		{"bad backup interval", map[string]string{"HYTTE_BACKUP_INTERVAL": "not-a-duration"}},
		{"negative backup interval", map[string]string{"HYTTE_BACKUP_INTERVAL": "-1h"}},
		{"negative backup keep", map[string]string{"HYTTE_BACKUP_KEEP": "-2"}},
		{"bad turn port", map[string]string{"HYTTE_TURN_PORT": "70000"}},
		{"inverted turn port range", map[string]string{"HYTTE_TURN_MIN_PORT": "50000", "HYTTE_TURN_MAX_PORT": "49000"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var cfg server.Config
			var leDomains string
			err := applyEnv(&cfg, &leDomains, nil, envSource{
				file:   tc.env,
				lookup: func(string) (string, bool) { return "", false },
			})
			if err == nil {
				t.Errorf("expected error for %s, got nil", tc.name)
			}
		})
	}
}
