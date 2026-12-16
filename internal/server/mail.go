package server

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"hyttechat.com/hytte/internal/db"
	"hyttechat.com/hytte/internal/mail"
)

// Config keys stored in the generic config table (migration 14).
const (
	cfgSMTPEnabled  = "smtp.enabled"
	cfgSMTPHost     = "smtp.host"
	cfgSMTPPort     = "smtp.port"
	cfgSMTPUsername = "smtp.username"
	cfgSMTPPassword = "smtp.password"
	cfgSMTPFrom     = "smtp.from"
	cfgSMTPFromName = "smtp.from_name"
	cfgSMTPTLS      = "smtp.tls"
)

var errBadSMTP = errors.New("invalid SMTP configuration")

// mailStore merges environment defaults with owner-configured overrides saved
// in the database. The password is write-only over the HTTP API (never returned
// in GET /admin/state).
type mailStore struct {
	db       *db.DB
	defaults mail.Config
	domain   string
	sendFn   func(ctx context.Context, cfg mail.Config, to string, msg mail.Message) error
}

func newMailStore(database *db.DB, defaults mail.Config, domain string) *mailStore {
	defaults.Host = strings.TrimSpace(defaults.Host)
	defaults.Username = strings.TrimSpace(defaults.Username)
	defaults.From = strings.TrimSpace(defaults.From)
	defaults.FromName = strings.TrimSpace(defaults.FromName)
	defaults.TLS = strings.ToLower(strings.TrimSpace(defaults.TLS))
	if defaults.TLS == "" || !mail.ValidTLS(defaults.TLS) {
		defaults.TLS = mail.TLSStartTLS
	}
	if defaults.Port <= 0 {
		defaults.Port = defaultSMTPPort(defaults.TLS)
	}
	return &mailStore{db: database, defaults: defaults, domain: domain}
}

func defaultSMTPPort(tlsMode string) int {
	if tlsMode == mail.TLSImplicit {
		return 465
	}
	return 587
}

// smtpView is the safe representation exposed to the admin panel. The password
// itself is never included — only whether one is configured.
type smtpView struct {
	Enabled     bool   `json:"enabled"`
	Configured  bool   `json:"configured"`
	Host        string `json:"host"`
	Port        int    `json:"port"`
	Username    string `json:"username"`
	HasPassword bool   `json:"hasPassword"`
	From        string `json:"from"`
	FromName    string `json:"fromName"`
	TLS         string `json:"tls"`
}

// smtpInput is the payload accepted by POST /admin/smtp.
// Password is optional: leaving it empty preserves the existing password unless
// ClearPassword is true.
type smtpInput struct {
	Enabled       bool   `json:"enabled"`
	Host          string `json:"host"`
	Port          int    `json:"port"`
	Username      string `json:"username"`
	Password      string `json:"password"`
	ClearPassword bool   `json:"clearPassword"`
	From          string `json:"from"`
	FromName      string `json:"fromName"`
	TLS           string `json:"tls"`
	Auth          string `json:"auth"`
}

func (m *mailStore) get() mail.Config {
	out := m.defaults
	stored, err := m.db.ConfigAll()
	if err != nil {
		log.Printf("Loading SMTP config: %v", err)
		return out
	}
	if v, ok := stored[cfgSMTPEnabled]; ok {
		out.Enabled = v == "on"
	}
	if v, ok := stored[cfgSMTPHost]; ok {
		out.Host = v
	}
	if v, ok := stored[cfgSMTPPort]; ok {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 65535 {
			out.Port = n
		}
	}
	if v, ok := stored[cfgSMTPUsername]; ok {
		out.Username = v
	}
	if v, ok := stored[cfgSMTPPassword]; ok {
		out.Password = v
	}
	if v, ok := stored[cfgSMTPFrom]; ok {
		out.From = v
	}
	if v, ok := stored[cfgSMTPFromName]; ok {
		out.FromName = v
	}
	if v, ok := stored[cfgSMTPTLS]; ok && v != "" && mail.ValidTLS(v) {
		out.TLS = v
	}
	return out
}

func (m *mailStore) view() smtpView {
	c := m.get()
	return smtpView{
		Enabled:     c.Enabled,
		Configured:  c.Configured(),
		Host:        c.Host,
		Port:        c.Port,
		Username:    c.Username,
		HasPassword: c.Password != "",
		From:        c.From,
		FromName:    c.FromName,
		TLS:         c.TLS,
	}
}

func (m *mailStore) configured() bool {
	return m != nil && m.get().Configured()
}

func hasCRLF(s string) bool {
	return strings.ContainsAny(s, "\r\n")
}

func (m *mailStore) set(in smtpInput) error {
	host := strings.TrimSpace(in.Host)
	user := strings.TrimSpace(in.Username)
	from := strings.TrimSpace(in.From)
	fromName := strings.TrimSpace(in.FromName)
	tlsMode := strings.ToLower(strings.TrimSpace(in.TLS))
	if tlsMode == "" {
		tlsMode = mail.TLSStartTLS
	}
	if !mail.ValidTLS(tlsMode) {
		return fmt.Errorf("%w: TLS mode must be starttls, tls or none", errBadSMTP)
	}
	port := in.Port
	if port == 0 {
		port = defaultSMTPPort(tlsMode)
	}
	if port < 1 || port > 65535 {
		return fmt.Errorf("%w: port must be between 1 and 65535", errBadSMTP)
	}
	if len(host) > 253 || strings.ContainsAny(host, " \t\r\n") {
		return fmt.Errorf("%w: invalid SMTP host", errBadSMTP)
	}
	if len(user) > 254 || hasCRLF(user) {
		return fmt.Errorf("%w: invalid SMTP username", errBadSMTP)
	}
	if len(in.Password) > 512 || hasCRLF(in.Password) {
		return fmt.Errorf("%w: invalid SMTP password", errBadSMTP)
	}
	if len(fromName) > 128 || hasCRLF(fromName) {
		return fmt.Errorf("%w: invalid From display name", errBadSMTP)
	}
	if from != "" && !db.ValidEmail(from) {
		return fmt.Errorf("%w: enter a valid From email address", errBadSMTP)
	}
	if in.Enabled {
		if host == "" {
			return fmt.Errorf("%w: SMTP host is required when email is enabled", errBadSMTP)
		}
		if from == "" {
			return fmt.Errorf("%w: From address is required when email is enabled", errBadSMTP)
		}
	}

	pairs := [][2]string{
		{cfgSMTPEnabled, onOff(in.Enabled)},
		{cfgSMTPHost, host},
		{cfgSMTPPort, strconv.Itoa(port)},
		{cfgSMTPUsername, user},
		{cfgSMTPFrom, from},
		{cfgSMTPFromName, fromName},
		{cfgSMTPTLS, tlsMode},
	}
	if in.Password != "" {
		pairs = append(pairs, [2]string{cfgSMTPPassword, in.Password})
	} else if in.ClearPassword {
		pairs = append(pairs, [2]string{cfgSMTPPassword, ""})
	}
	for _, p := range pairs {
		if err := m.db.ConfigSet(p[0], p[1]); err != nil {
			return err
		}
	}
	return nil
}

func (m *mailStore) deliver(ctx context.Context, cfg mail.Config, to string, msg mail.Message) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var err error
	if m.sendFn != nil {
		err = m.sendFn(ctx, cfg, to, msg)
	} else {
		err = cfg.SendMessage(ctx, to, msg)
	}
	if err != nil && cfg.Password != "" {
		redacted := strings.ReplaceAll(err.Error(), cfg.Password, "[redacted]")
		return errors.New(redacted)
	}
	return err
}

// sendInvite delivers a setup link email using the current effective config.
func (m *mailStore) sendInvite(ctx context.Context, to, username, link string) error {
	cfg := m.get()
	return m.deliver(ctx, cfg, to, mail.InviteMessage(m.domain, username, link, db.SetupTTL))
}

// sendVerifyEmail delivers an email-verification link when a user sets or
// changes their email address in their profile.
func (m *mailStore) sendVerifyEmail(ctx context.Context, to, username, link string) error {
	cfg := m.get()
	return m.deliver(ctx, cfg, to, mail.VerifyEmailMessage(m.domain, username, to, link, db.EmailVerifyTTL))
}

// sendTest delivers a test email using the saved SMTP host/port/from even if
// live invite sending is not yet toggled on, so an owner can verify settings
// before enabling them.
func (m *mailStore) sendTest(ctx context.Context, to string) error {
	cfg := m.get()
	if cfg.Host == "" || cfg.Port <= 0 || cfg.From == "" {
		return fmt.Errorf("%w: save an SMTP host, port and From address first", errBadSMTP)
	}
	cfg.Enabled = true
	return m.deliver(ctx, cfg, to, mail.TestMessage(m.domain))
}
