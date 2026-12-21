package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"log"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"hyttechat.com/hytte/internal/db"
	"hyttechat.com/hytte/internal/mail"
	"hyttechat.com/hytte/internal/server"
)

// defaultEnvPath returns the default user env file path:
// $XDG_CONFIG_HOME/hytte/env if XDG_CONFIG_HOME is set, otherwise
// ~/.config/hytte/env.
func defaultEnvPath() string {
	if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
		return filepath.Join(xdg, "hytte", "env")
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".config", "hytte", "env")
}

// loadEnvFile reads KEY=VALUE pairs from an env file.
// When explicit is true, path came from --env-file or HYTTE_ENV_FILE: an empty
// path disables loading, and any open/read error is returned.
// When explicit is false, the default user env path is tried and missing or
// inaccessible files (e.g. systemd ProtectHome=yes) are ignored.
func loadEnvFile(path string, explicit, allowInsecure bool) (map[string]string, string, error) {
	if explicit {
		if path == "" {
			return nil, "", nil
		}
	} else {
		path = defaultEnvPath()
		if path == "" {
			return nil, "", nil
		}
	}

	f, err := os.Open(path)
	if err != nil {
		if !explicit && (errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission)) {
			return nil, "", nil
		}
		return nil, "", fmt.Errorf("read env file %s: %w", path, err)
	}
	defer f.Close()

	if !allowInsecure {
		if err := checkEnvFilePerms(f, path); err != nil {
			return nil, "", err
		}
	}

	vals, err := parseEnv(f)
	if err != nil {
		return nil, "", fmt.Errorf("parse env file %s: %w", path, err)
	}
	return vals, path, nil
}

// parseEnv parses a dotenv / EnvironmentFile stream into key-value pairs.
func parseEnv(r io.Reader) (map[string]string, error) {
	out := make(map[string]string)
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)

	lineNum := 0
	for scanner.Scan() {
		lineNum++
		line := scanner.Text()
		if lineNum == 1 {
			line = strings.TrimPrefix(line, "\uFEFF")
		}
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}

		// Optional leading "export " prefix.
		if strings.HasPrefix(trimmed, "export") && len(trimmed) > 6 && (trimmed[6] == ' ' || trimmed[6] == '\t') {
			trimmed = strings.TrimSpace(trimmed[6:])
		}

		key, rawVal, ok := strings.Cut(trimmed, "=")
		if !ok {
			return nil, fmt.Errorf("line %d: expected KEY=VALUE", lineNum)
		}
		key = strings.TrimSpace(key)
		if key == "" || strings.ContainsAny(key, " \t") {
			return nil, fmt.Errorf("line %d: invalid key name", lineNum)
		}

		val, err := parseEnvValue(rawVal)
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", lineNum, err)
		}
		out[key] = val
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func parseEnvValue(raw string) (string, error) {
	s := strings.TrimLeft(raw, " \t")
	if s == "" {
		return "", nil
	}

	switch s[0] {
	case '"':
		var b strings.Builder
		escaped := false
		for i := 1; i < len(s); i++ {
			c := s[i]
			if escaped {
				switch c {
				case '"', '\\':
					b.WriteByte(c)
				case 'n':
					b.WriteByte('\n')
				case 'r':
					b.WriteByte('\r')
				case 't':
					b.WriteByte('\t')
				default:
					b.WriteByte('\\')
					b.WriteByte(c)
				}
				escaped = false
				continue
			}
			if c == '\\' {
				escaped = true
				continue
			}
			if c == '"' {
				rest := strings.TrimSpace(s[i+1:])
				if rest != "" && !strings.HasPrefix(rest, "#") {
					return "", fmt.Errorf("unexpected trailing characters after closing quote")
				}
				return b.String(), nil
			}
			b.WriteByte(c)
		}
		return "", fmt.Errorf("unterminated double quote")

	case '\'':
		end := strings.IndexByte(s[1:], '\'')
		if end < 0 {
			return "", fmt.Errorf("unterminated single quote")
		}
		val := s[1 : 1+end]
		rest := strings.TrimSpace(s[2+end:])
		if rest != "" && !strings.HasPrefix(rest, "#") {
			return "", fmt.Errorf("unexpected trailing characters %q after closing quote", rest)
		}
		return val, nil

	default:
		// Unquoted value: strip inline comment when preceded by whitespace.
		for i := 0; i < len(s); i++ {
			if s[i] == '#' && i > 0 && (s[i-1] == ' ' || s[i-1] == '\t') {
				s = s[:i]
				break
			}
		}
		return strings.TrimRight(s, " \t"), nil
	}
}

type envSource struct {
	file   map[string]string
	lookup func(string) (string, bool)
}

func (e envSource) get(keys ...string) (string, bool) {
	lookup := e.lookup
	if lookup == nil {
		lookup = os.LookupEnv
	}
	for _, k := range keys {
		if v, ok := lookup(k); ok && strings.TrimSpace(v) != "" {
			return v, true
		}
	}
	for _, k := range keys {
		if v, ok := e.file[k]; ok && strings.TrimSpace(v) != "" {
			return v, true
		}
	}
	return "", false
}

func parseEnvBool(s string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "1", "t", "true", "yes", "on":
		return true, nil
	case "0", "f", "false", "no", "off":
		return false, nil
	}
	return false, fmt.Errorf("invalid boolean %q (expected true/false)", s)
}

// applyEnv fills cfg and leDomains from process environment variables and the
// loaded env file for any flag not explicitly provided on the command line.
// Precedence: CLI flags > process environment > env file > defaults.
// parsePrefixes parses a comma/space separated list of CIDRs or single IPs.
func parsePrefixes(s string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, f := range splitList(s) {
		if p, err := netip.ParsePrefix(f); err == nil {
			out = append(out, p.Masked())
			continue
		}
		ip, err := netip.ParseAddr(f)
		if err != nil {
			return nil, fmt.Errorf("%q is not an IP address or CIDR", f)
		}
		out = append(out, netip.PrefixFrom(ip, ip.BitLen()))
	}
	return out, nil
}

func applyEnv(cfg *server.Config, leDomains *string, setFlags map[string]bool, env envSource) error {
	isSet := func(names ...string) bool {
		for _, n := range names {
			if setFlags[n] {
				return true
			}
		}
		return false
	}

	setStr := func(dst *string, flags []string, keys ...string) {
		if isSet(flags...) {
			return
		}
		if v, ok := env.get(keys...); ok {
			*dst = v
		}
	}

	setInt := func(dst *int, flags []string, key string) error {
		if isSet(flags...) {
			return nil
		}
		if v, ok := env.get(key); ok {
			n, err := strconv.Atoi(strings.TrimSpace(v))
			if err != nil {
				return fmt.Errorf("invalid %s: %w", key, err)
			}
			*dst = n
		}
		return nil
	}

	setInt64 := func(dst *int64, flags []string, key string) error {
		if isSet(flags...) {
			return nil
		}
		if v, ok := env.get(key); ok {
			n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
			if err != nil {
				return fmt.Errorf("invalid %s: %w", key, err)
			}
			*dst = n
		}
		return nil
	}

	setBool := func(dst *bool, flags []string, key string) (bool, error) {
		if isSet(flags...) {
			return false, nil
		}
		if v, ok := env.get(key); ok {
			b, err := parseEnvBool(v)
			if err != nil {
				return false, fmt.Errorf("invalid %s: %w", key, err)
			}
			*dst = b
			return true, nil
		}
		return false, nil
	}

	setDuration := func(dst *time.Duration, flags []string, key string) error {
		if isSet(flags...) {
			return nil
		}
		if v, ok := env.get(key); ok {
			d, err := time.ParseDuration(strings.TrimSpace(v))
			if err != nil {
				return fmt.Errorf("invalid %s: %w", key, err)
			}
			*dst = d
		}
		return nil
	}

	if err := setInt(&cfg.Port, []string{"p", "port"}, "HYTTE_PORT"); err != nil {
		return err
	}
	setStr(&cfg.Bind, []string{"b", "bind"}, "HYTTE_BIND")
	setStr(&cfg.DataDir, []string{"d", "data-dir"}, "HYTTE_DATA_DIR")
	setStr(&cfg.DBPath, []string{"db"}, "HYTTE_DB")
	if err := setInt64(&cfg.MaxUpload, []string{"max-upload"}, "HYTTE_MAX_UPLOAD"); err != nil {
		return err
	}
	setStr(&cfg.Domain, []string{"domain"}, "HYTTE_DOMAIN")
	if _, err := setBool(&cfg.Tunnel, []string{"t", "tunnel"}, "HYTTE_TUNNEL"); err != nil {
		return err
	}
	setStr(&cfg.TunnelToken, []string{"tunnel-token"}, "HYTTE_TUNNEL_TOKEN")
	if _, err := setBool(&cfg.TrustProxy, []string{"trust-proxy"}, "HYTTE_TRUST_PROXY"); err != nil {
		return err
	}
	var proxies string
	setStr(&proxies, []string{"trusted-proxies"}, "HYTTE_TRUSTED_PROXIES")
	if proxies != "" {
		ps, err := parsePrefixes(proxies)
		if err != nil {
			return fmt.Errorf("HYTTE_TRUSTED_PROXIES: %w", err)
		}
		cfg.TrustedProxies = ps
	}

	if _, err := setBool(&cfg.PersistImages, []string{"i", "persist-images"}, "HYTTE_PERSIST_IMAGES"); err != nil {
		return err
	}
	setStr(&cfg.GiphyKey, []string{"g", "giphy-key"}, "HYTTE_GIPHY_KEY", "GIPHY_API_KEY")

	if applied, err := setBool(&cfg.OpenRegistration, []string{"r", "open-registration"}, "HYTTE_OPEN_REGISTRATION"); err != nil {
		return err
	} else if applied {
		cfg.RegistrationFlag = true
	}
	if applied, err := setBool(&cfg.RequireMFA, []string{"require-mfa"}, "HYTTE_REQUIRE_MFA"); err != nil {
		return err
	} else if applied {
		cfg.RequireMFAFlag = true
	}

	if _, err := setBool(&cfg.TLS, []string{"s", "tls"}, "HYTTE_TLS"); err != nil {
		return err
	}
	setStr(&cfg.CertFile, []string{"cert"}, "HYTTE_CERT")
	setStr(&cfg.KeyFile, []string{"key"}, "HYTTE_KEY")
	if _, err := setBool(&cfg.LetsEncrypt, []string{"l", "lets-encrypt"}, "HYTTE_LETS_ENCRYPT"); err != nil {
		return err
	}
	setStr(leDomains, []string{"le-domains"}, "HYTTE_LE_DOMAINS")
	setStr(&cfg.LEEmail, []string{"le-email"}, "HYTTE_LE_EMAIL")
	if err := setInt(&cfg.LEHTTPPort, []string{"le-http"}, "HYTTE_LE_HTTP"); err != nil {
		return err
	}
	if err := setInt(&cfg.LETLSPort, []string{"le-tls"}, "HYTTE_LE_TLS"); err != nil {
		return err
	}
	if _, err := setBool(&cfg.LEStaging, []string{"le-staging"}, "HYTTE_LE_STAGING"); err != nil {
		return err
	}

	if applied, err := setBool(&cfg.SMTP.Enabled, []string{"smtp-enabled"}, "HYTTE_SMTP_ENABLED"); err != nil {
		return err
	} else if applied {
		cfg.SMTPEnabledSet = true
	}
	setStr(&cfg.SMTP.Host, []string{"smtp-host"}, "HYTTE_SMTP_HOST")
	if err := setInt(&cfg.SMTP.Port, []string{"smtp-port"}, "HYTTE_SMTP_PORT"); err != nil {
		return err
	}
	setStr(&cfg.SMTP.Username, []string{"smtp-user"}, "HYTTE_SMTP_USER", "HYTTE_SMTP_USERNAME")
	setStr(&cfg.SMTP.Password, nil, "HYTTE_SMTP_PASS", "HYTTE_SMTP_PASSWORD")
	setStr(&cfg.SMTP.From, []string{"smtp-from"}, "HYTTE_SMTP_FROM")
	setStr(&cfg.SMTP.FromName, []string{"smtp-from-name"}, "HYTTE_SMTP_FROM_NAME")
	setStr(&cfg.SMTP.TLS, []string{"smtp-tls"}, "HYTTE_SMTP_TLS")

	cfg.SMTP.Host = strings.TrimSpace(cfg.SMTP.Host)
	cfg.SMTP.Username = strings.TrimSpace(cfg.SMTP.Username)
	cfg.SMTP.From = strings.TrimSpace(cfg.SMTP.From)
	cfg.SMTP.FromName = strings.TrimSpace(cfg.SMTP.FromName)
	cfg.SMTP.TLS = strings.ToLower(strings.TrimSpace(cfg.SMTP.TLS))
	if !mail.ValidTLS(cfg.SMTP.TLS) {
		return fmt.Errorf("invalid SMTP TLS mode %q (expected starttls, tls, or none)", cfg.SMTP.TLS)
	}
	if cfg.SMTP.Port < 0 || cfg.SMTP.Port > 65535 {
		return fmt.Errorf("invalid SMTP port %d (expected 1..65535)", cfg.SMTP.Port)
	}
	if cfg.SMTP.From != "" && !db.ValidEmail(cfg.SMTP.From) {
		return fmt.Errorf("invalid SMTP From address %q", cfg.SMTP.From)
	}
	if !cfg.SMTPEnabledSet && cfg.SMTP.Host != "" && cfg.SMTP.From != "" {
		cfg.SMTP.Enabled = true
	}

	if applied, err := setBool(&cfg.OIDC.Enabled, []string{"oidc-enabled"}, "HYTTE_OIDC_ENABLED"); err != nil {
		return err
	} else if applied {
		cfg.OIDCEnabledSet = true
	}
	setStr(&cfg.OIDC.Issuer, []string{"oidc-issuer"}, "HYTTE_OIDC_ISSUER")
	setStr(&cfg.OIDC.ClientID, []string{"oidc-client-id"}, "HYTTE_OIDC_CLIENT_ID")
	setStr(&cfg.OIDC.ClientSecret, nil, "HYTTE_OIDC_CLIENT_SECRET")
	setStr(&cfg.OIDC.Scopes, []string{"oidc-scopes"}, "HYTTE_OIDC_SCOPES")
	setStr(&cfg.OIDC.ButtonLabel, []string{"oidc-button-label"}, "HYTTE_OIDC_BUTTON_LABEL")
	if _, err := setBool(&cfg.OIDC.AutoRegister, []string{"oidc-auto-register"}, "HYTTE_OIDC_AUTO_REGISTER"); err != nil {
		return err
	}
	setStr(&cfg.OIDC.AdminClaim, []string{"oidc-admin-claim"}, "HYTTE_OIDC_ADMIN_CLAIM")
	setStr(&cfg.OIDC.AdminValue, []string{"oidc-admin-value"}, "HYTTE_OIDC_ADMIN_VALUE")
	if _, err := setBool(&cfg.OIDC.TrustIdPMFA, []string{"oidc-trust-idp-mfa"}, "HYTTE_OIDC_TRUST_IDP_MFA"); err != nil {
		return err
	}
	if _, err := setBool(&cfg.AllowLocalLogin, []string{"allow-local-login"}, "HYTTE_ALLOW_LOCAL_LOGIN"); err != nil {
		return err
	}
	cfg.OIDC.Issuer = strings.TrimRight(strings.TrimSpace(cfg.OIDC.Issuer), "/")
	cfg.OIDC.ClientID = strings.TrimSpace(cfg.OIDC.ClientID)
	if !cfg.OIDCEnabledSet && cfg.OIDC.Issuer != "" && cfg.OIDC.ClientID != "" {
		cfg.OIDC.Enabled = true
	}

	setStr(&cfg.BackupDir, []string{"backup-dir"}, "HYTTE_BACKUP_DIR")
	if err := setDuration(&cfg.BackupInterval, []string{"backup-interval"}, "HYTTE_BACKUP_INTERVAL"); err != nil {
		return err
	}
	if err := setInt(&cfg.BackupKeep, []string{"backup-keep"}, "HYTTE_BACKUP_KEEP"); err != nil {
		return err
	}
	setStr(&cfg.MetricsBind, []string{"metrics-bind"}, "HYTTE_METRICS_BIND")
	cfg.BackupDir = strings.TrimSpace(cfg.BackupDir)
	cfg.MetricsBind = strings.TrimSpace(cfg.MetricsBind)
	if cfg.BackupInterval < 0 {
		return fmt.Errorf("invalid backup interval %s (must be >= 0)", cfg.BackupInterval)
	}
	if cfg.BackupKeep < 0 {
		return fmt.Errorf("invalid backup keep count %d (must be >= 0)", cfg.BackupKeep)
	}

	if !isSet("stun-urls") {
		if v, ok := env.get("HYTTE_STUN_URLS"); ok {
			cfg.Huddle.STUNURLs = splitList(v)
		}
	}
	setStr(&cfg.Huddle.TURNURL, []string{"turn-url"}, "HYTTE_TURN_URL")
	setStr(&cfg.Huddle.TURNSecret, []string{"turn-secret"}, "HYTTE_TURN_SECRET")
	setStr(&cfg.Huddle.TURNUser, []string{"turn-user"}, "HYTTE_TURN_USER")
	setStr(&cfg.Huddle.TURNPass, nil, "HYTTE_TURN_PASS", "HYTTE_TURN_PASSWORD")
	if _, err := setBool(&cfg.Huddle.TURNEnable, []string{"turn-enable"}, "HYTTE_TURN_ENABLE"); err != nil {
		return err
	}
	if err := setInt(&cfg.Huddle.TURNPort, []string{"turn-port"}, "HYTTE_TURN_PORT"); err != nil {
		return err
	}
	setStr(&cfg.Huddle.TURNPublicIP, []string{"turn-public-ip"}, "HYTTE_TURN_PUBLIC_IP")
	setStr(&cfg.Huddle.TURNRealm, []string{"turn-realm"}, "HYTTE_TURN_REALM")
	if err := setInt(&cfg.Huddle.TURNMinPort, []string{"turn-min-port"}, "HYTTE_TURN_MIN_PORT"); err != nil {
		return err
	}
	if err := setInt(&cfg.Huddle.TURNMaxPort, []string{"turn-max-port"}, "HYTTE_TURN_MAX_PORT"); err != nil {
		return err
	}
	if cfg.Huddle.TURNPort < 0 || cfg.Huddle.TURNPort > 65535 {
		return fmt.Errorf("invalid TURN port %d (expected 1..65535)", cfg.Huddle.TURNPort)
	}
	if cfg.Huddle.TURNMinPort < 0 || cfg.Huddle.TURNMinPort > 65535 || cfg.Huddle.TURNMaxPort < 0 || cfg.Huddle.TURNMaxPort > 65535 {
		return fmt.Errorf("invalid TURN relay port range %d..%d (expected 1..65535)", cfg.Huddle.TURNMinPort, cfg.Huddle.TURNMaxPort)
	}
	if cfg.Huddle.TURNMinPort > 0 && cfg.Huddle.TURNMaxPort > 0 && cfg.Huddle.TURNMinPort > cfg.Huddle.TURNMaxPort {
		return fmt.Errorf("invalid TURN relay port range %d..%d (min > max)", cfg.Huddle.TURNMinPort, cfg.Huddle.TURNMaxPort)
	}

	return nil
}

// securityEnvKeys change who can reach or sign in to the server. When an env
// file sets them, startup says so loudly: a file someone else dropped into
// ~/.config/hytte must not silently open the server up.
var securityEnvKeys = []string{
	"HYTTE_TUNNEL", "HYTTE_TUNNEL_TOKEN", "HYTTE_BIND", "HYTTE_DOMAIN",
	"HYTTE_OPEN_REGISTRATION", "HYTTE_REQUIRE_MFA", "HYTTE_TRUST_PROXY", "HYTTE_TRUSTED_PROXIES",
	"HYTTE_ALLOW_LOCAL_LOGIN", "HYTTE_OIDC_ENABLED", "HYTTE_OIDC_ISSUER", "HYTTE_OIDC_AUTO_REGISTER",
	"HYTTE_OIDC_TRUST_IDP_MFA", "HYTTE_OIDC_ADMIN_CLAIM", "HYTTE_OIDC_ADMIN_VALUE",
	"HYTTE_TURN_ENABLE", "HYTTE_METRICS_BIND", "HYTTE_DATA_DIR", "HYTTE_DB",
}

// envSummary lists which security-relevant settings came from the env file,
// with values (none of these is a secret; a tunnel token is only named).
func envSummary(file map[string]string) []string {
	var out []string
	for _, k := range securityEnvKeys {
		v, ok := file[k]
		if !ok || strings.TrimSpace(v) == "" {
			continue
		}
		if _, set := os.LookupEnv(k); set {
			continue // the process environment wins; not from the file
		}
		if k == "HYTTE_TUNNEL_TOKEN" {
			v = "(set)"
		}
		out = append(out, k+"="+v)
	}
	return out
}

func logEnvFile(path string, file map[string]string) {
	if path == "" {
		return
	}
	log.Printf("Loaded environment from %s (%d settings; --no-env-file to skip it)", path, len(file))
	for _, kv := range envSummary(file) {
		log.Printf("  env file sets %s", kv)
	}
}
