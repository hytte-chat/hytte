// Package mail sends transactional email (setup/invite links and email
// address verifications) over SMTP. It never touches message content, which
// stays end-to-end encrypted in the browser.
package mail

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"html"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	gomail "github.com/wneessen/go-mail"
)

// TLS modes for the SMTP connection.
const (
	TLSStartTLS = "starttls" // STARTTLS on a plaintext port (usually 587)
	TLSImplicit = "tls"      // implicit TLS from connect (usually 465)
	TLSNone     = "none"     // no TLS (localhost relays / testing only)
)

// Config is the effective SMTP configuration, merged from database settings
// (admin panel) and environment defaults.
type Config struct {
	Enabled  bool
	Host     string
	Port     int
	Username string
	Password string
	From     string // envelope/header From address
	FromName string // optional display name
	TLS      string // one of the TLS* constants; defaults to STARTTLS
}

// Message is a multipart transactional email with both a plain-text fallback
// and a styled HTML body.
type Message struct {
	Subject string
	Text    string
	HTML    string
}

// Configured reports whether enough is set to attempt sending.
func (c Config) Configured() bool {
	return c.Enabled && c.Host != "" && c.Port > 0 && c.From != ""
}

// ValidTLS reports whether mode is a recognised TLS mode ("" means default).
func ValidTLS(mode string) bool {
	switch mode {
	case "", TLSStartTLS, TLSImplicit, TLSNone:
		return true
	}
	return false
}

func (c Config) client() (*gomail.Client, error) {
	opts := []gomail.Option{
		gomail.WithPort(c.Port),
		gomail.WithTimeout(15 * time.Second),
	}
	switch c.TLS {
	case TLSImplicit:
		opts = append(opts, gomail.WithSSL())
	case TLSNone:
		opts = append(opts, gomail.WithTLSPolicy(gomail.NoTLS))
	default: // STARTTLS, mandatory
		opts = append(opts,
			gomail.WithTLSPolicy(gomail.TLSMandatory),
			gomail.WithTLSConfig(&tls.Config{ServerName: c.Host, MinVersion: tls.VersionTLS12}),
		)
	}
	if c.Username != "" {
		opts = append(opts, gomail.WithSMTPAuth(gomail.SMTPAuthPlain),
			gomail.WithUsername(c.Username), gomail.WithPassword(c.Password))
	} else {
		opts = append(opts, gomail.WithSMTPAuth(gomail.SMTPAuthNoAuth))
	}
	return gomail.NewClient(c.Host, opts...)
}

// buildMsg constructs a gomail.Msg with plain-text body and optional HTML
// alternative (multipart/alternative).
func (c Config) buildMsg(to string, msg Message) (*gomail.Msg, error) {
	m := gomail.NewMsg()
	var err error
	if c.FromName != "" {
		err = m.FromFormat(c.FromName, c.From)
	} else {
		err = m.From(c.From)
	}
	if err != nil {
		return nil, fmt.Errorf("from address %q: %w", c.From, err)
	}
	if err := m.To(to); err != nil {
		return nil, fmt.Errorf("recipient %q: %w", to, err)
	}
	m.Subject(msg.Subject)
	m.SetBodyString(gomail.TypeTextPlain, msg.Text)
	if msg.HTML != "" {
		m.AddAlternativeString(gomail.TypeTextHTML, msg.HTML)
	}
	return m, nil
}

// SendMessage delivers a multipart plain-text + HTML message. It never panics
// on a misconfigured server.
func (c Config) SendMessage(ctx context.Context, to string, msg Message) error {
	if !c.Configured() {
		return errors.New("email is not configured")
	}
	if strings.TrimSpace(to) == "" {
		return errors.New("no recipient address")
	}
	m, err := c.buildMsg(to, msg)
	if err != nil {
		return err
	}
	cl, err := c.client()
	if err != nil {
		return fmt.Errorf("smtp client: %w", err)
	}
	if err := cl.DialAndSendWithContext(ctx, m); err != nil {
		return fmt.Errorf("sending email: %w", err)
	}
	return nil
}

// Send delivers a plain-text-only message.
func (c Config) Send(ctx context.Context, to, subject, body string) error {
	return c.SendMessage(ctx, to, Message{Subject: subject, Text: body})
}

// GreetName capitalizes the first letter of username for a friendly greeting
// (e.g. "tester" -> "Tester", "Tester" -> "Tester").
func GreetName(username string) string {
	username = strings.TrimSpace(username)
	if username == "" {
		return "there"
	}
	r, size := utf8.DecodeRuneInString(username)
	if r == utf8.RuneError {
		return username
	}
	return string(unicode.ToUpper(r)) + username[size:]
}

type cardSpec struct {
	Domain   string
	Prehead  string
	Greeting string
	Intro    string
	Details  [][2]string // label, value (monospace)
	CTALabel string
	CTAURL   string
	Callout  string
	Footer   string
}

func renderCard(s cardSpec) string {
	esc := html.EscapeString
	domainBadge := ""
	if s.Domain != "" {
		domainBadge = `<td align="right" valign="middle" style="padding-left:12px;">` +
			`<span style="display:inline-block;padding:4px 10px;border-radius:999px;background-color:#2e3440;border:1px solid #4c566a;color:#88c0d0;font-family:'Fira Code',Consolas,'Liberation Mono',Menlo,monospace;font-size:12px;line-height:1.4;">` +
			esc(s.Domain) + `</span></td>`
	}

	var detailsHTML strings.Builder
	if len(s.Details) > 0 {
		detailsHTML.WriteString(`<table role="presentation" width="100%" cellpadding="0" cellspacing="0" style="margin:20px 0;background-color:#3b4252;border:1px solid #434c5e;border-radius:8px;">`)
		for i, kv := range s.Details {
			border := ""
			if i > 0 {
				border = "border-top:1px solid #434c5e;"
			}
			detailsHTML.WriteString(`<tr>` +
				`<td style="padding:10px 14px;` + border + `color:#aeb6c2;font-size:13px;width:110px;">` + esc(kv[0]) + `</td>` +
				`<td style="padding:10px 14px;` + border + `color:#ebcb8b;font-family:'Fira Code',Consolas,'Liberation Mono',Menlo,monospace;font-size:13px;font-weight:600;word-break:break-all;">` + esc(kv[1]) + `</td>` +
				`</tr>`)
		}
		detailsHTML.WriteString(`</table>`)
	}

	ctaHTML := ""
	if s.CTAURL != "" && s.CTALabel != "" {
		u := esc(s.CTAURL)
		ctaHTML = `<table role="presentation" cellpadding="0" cellspacing="0" style="margin:24px 0 18px 0;">` +
			`<tr><td align="center" bgcolor="#88c0d0" style="border-radius:8px;background-color:#88c0d0;">` +
			`<a href="` + u + `" target="_blank" rel="noopener" style="display:inline-block;padding:12px 24px;color:#2e3440;font-family:'Segoe UI',-apple-system,BlinkMacSystemFont,Roboto,Helvetica,Arial,sans-serif;font-size:15px;font-weight:700;text-decoration:none;border-radius:8px;">` +
			esc(s.CTALabel) + ` &rarr;</a></td></tr></table>` +
			`<p style="margin:0 0 6px 0;color:#aeb6c2;font-size:12px;line-height:1.5;">Button not working? Copy and paste this one-time link into your browser:</p>` +
			`<div style="padding:10px 12px;background-color:#242933;border:1px solid #434c5e;border-radius:6px;color:#88c0d0;font-family:'Fira Code',Consolas,'Liberation Mono',Menlo,monospace;font-size:12px;line-height:1.5;word-break:break-all;">` +
			u + `</div>`
	}

	calloutHTML := ""
	if s.Callout != "" {
		calloutHTML = `<div style="margin-top:22px;padding:11px 14px;background-color:#3b4252;border-left:3px solid #ebcb8b;border-radius:0 6px 6px 0;color:#d8dee9;font-size:13px;line-height:1.55;">` +
			esc(s.Callout) + `</div>`
	}

	// Cabin mark SVG (Nord Frost outline #88c0d0 + glowing amber window #ebcb8b).
	const cabinMark = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" width="24" height="24" style="display:block;">` +
		`<path d="M12 3 L21 10 V17.5 A1.5 1.5 0 0 1 19.5 19 H10.5 L6.5 22 V19 H4.5 A1.5 1.5 0 0 1 3 17.5 V10 Z M16.5 6.5 V4 H19 V8.4" fill="none" stroke="#88c0d0" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"/>` +
		`<rect x="9.25" y="11" width="5.5" height="4.5" rx="1" fill="#ebcb8b"/></svg>`

	return `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="UTF-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="color-scheme" content="dark light">
<title>hytte</title>
</head>
<body style="margin:0;padding:0;background-color:#242933;color:#eceff4;font-family:'Segoe UI',-apple-system,BlinkMacSystemFont,Roboto,Helvetica,Arial,sans-serif;-webkit-font-smoothing:antialiased;">
<div style="display:none;max-height:0;overflow:hidden;opacity:0;">` + esc(s.Prehead) + `</div>
<table role="presentation" width="100%" cellpadding="0" cellspacing="0" bgcolor="#242933" style="background-color:#242933;padding:32px 14px;">
  <tr>
    <td align="center">
      <table role="presentation" width="100%" cellpadding="0" cellspacing="0" bgcolor="#2e3440" style="max-width:540px;background-color:#2e3440;border:1px solid #434c5e;border-radius:12px;overflow:hidden;box-shadow:0 8px 28px rgba(0,0,0,0.35);">
        <tr>
          <td height="4" bgcolor="#88c0d0" style="height:4px;line-height:4px;font-size:0;background-color:#88c0d0;background-image:linear-gradient(90deg,#88c0d0 0%,#81a1c1 65%,#ebcb8b 100%);">&nbsp;</td>
        </tr>
        <tr>
          <td bgcolor="#3b4252" style="padding:20px 26px;background-color:#3b4252;border-bottom:1px solid #434c5e;">
            <table role="presentation" width="100%" cellpadding="0" cellspacing="0">
              <tr>
                <td width="40" valign="middle">
                  <div style="width:36px;height:36px;border-radius:8px;background-color:#2e3440;border:1px solid #4c566a;text-align:center;line-height:36px;padding:6px;box-sizing:border-box;">` + cabinMark + `</div>
                </td>
                <td valign="middle" style="padding-left:10px;">
                  <div style="color:#eceff4;font-size:19px;font-weight:700;letter-spacing:-0.02em;line-height:1.2;">hytte</div>
                  <div style="color:#aeb6c2;font-size:12px;line-height:1.3;">a warm little cabin for your team</div>
                </td>` + domainBadge + `
              </tr>
            </table>
          </td>
        </tr>
        <tr>
          <td style="padding:26px;">
            <h1 style="margin:0 0 12px 0;color:#eceff4;font-size:20px;font-weight:700;line-height:1.3;">` + esc(s.Greeting) + `</h1>
            <p style="margin:0;color:#d8dee9;font-size:15px;line-height:1.6;">` + esc(s.Intro) + `</p>` +
		detailsHTML.String() +
		ctaHTML +
		calloutHTML + `
          </td>
        </tr>
        <tr>
          <td bgcolor="#292e39" style="padding:15px 26px;background-color:#292e39;border-top:1px solid #434c5e;color:#aeb6c2;font-size:12px;line-height:1.5;">` +
		esc(s.Footer) + `</td>
        </tr>
      </table>
    </td>
  </tr>
</table>
</body>
</html>`
}

func appLabel(domain string) string {
	if domain != "" {
		return "hytte (" + domain + ")"
	}
	return "hytte"
}

// InviteBody renders the plain-text body of a setup-link email.
func InviteBody(appName, username, link string, validFor time.Duration) string {
	if appName == "" {
		appName = "hytte"
	}
	ttl := roundDuration(validFor)
	var b strings.Builder
	fmt.Fprintf(&b, "Hello %s,\n\n", GreetName(username))
	fmt.Fprintf(&b, "Welcome to %s — your account is ready to set up.\n\n", appName)
	fmt.Fprintf(&b, "  Username:   %s\n", username)
	fmt.Fprintf(&b, "  Expires in: %s (single-use)\n\n", ttl)
	b.WriteString("Open this link to choose your password and unlock your account:\n\n")
	fmt.Fprintf(&b, "  %s\n\n", link)
	b.WriteString("Everything in hytte is end-to-end encrypted in your browser. Your password never leaves your device; it unlocks your encryption keys locally.\n\n")
	b.WriteString("If you didn't expect this email, you can safely ignore it.\n")
	return b.String()
}

// InviteMessage builds the multipart HTML + plain-text setup-link email.
func InviteMessage(domain, username, link string, validFor time.Duration) Message {
	label := appLabel(domain)
	ttl := roundDuration(validFor)
	subject := "Your hytte account"
	if domain != "" {
		subject = "Your hytte account on " + domain
	}
	details := [][2]string{
		{"Username", "@" + username},
	}
	if domain != "" {
		details = append(details, [2]string{"Server", domain})
	}
	details = append(details, [2]string{"Valid for", ttl + " · single-use"})

	return Message{
		Subject: subject,
		Text:    InviteBody(label, username, link, validFor),
		HTML: renderCard(cardSpec{
			Domain:   domain,
			Prehead:  fmt.Sprintf("Set up your @%s account on %s.", username, label),
			Greeting: "Hello " + GreetName(username) + ",",
			Intro:    fmt.Sprintf("You have an account waiting for you on %s. Open the link below to choose your password and generate your encryption keys.", label),
			Details:  details,
			CTALabel: "Set up your account",
			CTAURL:   link,
			Callout:  "End-to-end encrypted in your browser — your password never leaves your device; it unlocks your encryption keys locally.",
			Footer:   fmt.Sprintf("Sent by %s. If you didn't expect this invitation, you can safely ignore this email.", label),
		}),
	}
}

// VerifyEmailMessage builds the multipart HTML + plain-text email-verification
// message sent when a user sets or changes their email address in Profile.
func VerifyEmailMessage(domain, username, email, link string, validFor time.Duration) Message {
	label := appLabel(domain)
	ttl := roundDuration(validFor)
	subject := "Verify your email address on hytte"
	if domain != "" {
		subject = "Verify your email address on " + domain
	}

	var tb strings.Builder
	fmt.Fprintf(&tb, "Hello %s,\n\n", GreetName(username))
	fmt.Fprintf(&tb, "Please confirm %s as the email address for your @%s account on %s.\n\n", email, username, label)
	fmt.Fprintf(&tb, "Open this verification link (valid for %s, works once):\n\n", ttl)
	fmt.Fprintf(&tb, "  %s\n\n", link)
	tb.WriteString("Until verified, hytte will not send notifications to this address.\n")
	tb.WriteString("If you didn't request this change, you can safely ignore this email.\n")

	details := [][2]string{
		{"Account", "@" + username},
		{"Email", email},
		{"Valid for", ttl + " · single-use"},
	}
	return Message{
		Subject: subject,
		Text:    tb.String(),
		HTML: renderCard(cardSpec{
			Domain:   domain,
			Prehead:  fmt.Sprintf("Confirm %s for @%s on %s.", email, username, label),
			Greeting: "Hello " + GreetName(username) + ",",
			Intro:    fmt.Sprintf("Confirm this email address for your account on %s so it can be used for account recovery links and future notifications.", label),
			Details:  details,
			CTALabel: "Verify email address",
			CTAURL:   link,
			Callout:  "Your conversations remain end-to-end encrypted in your browser — hytte never includes message content in emails.",
			Footer:   fmt.Sprintf("Sent by %s. If you didn't add this email address, you can safely ignore this message.", label),
		}),
	}
}

// TestMessage builds the multipart HTML + plain-text SMTP verification email.
func TestMessage(domain string) Message {
	label := appLabel(domain)
	subject := "hytte SMTP test"
	if domain != "" {
		subject = "hytte SMTP test (" + domain + ")"
	}
	text := fmt.Sprintf("Hello from %s,\n\nThis is a test email confirming your SMTP settings are working. Setup links and email verifications are ready to send.\n", label)
	details := [][2]string{{"Status", "SMTP delivery working"}}
	if domain != "" {
		details = append(details, [2]string{"Server", domain})
	}
	return Message{
		Subject: subject,
		Text:    text,
		HTML: renderCard(cardSpec{
			Domain:   domain,
			Prehead:  fmt.Sprintf("SMTP delivery is working on %s.", label),
			Greeting: "SMTP is ready,",
			Intro:    fmt.Sprintf("Your %s server connected to SMTP and delivered this test message. One-time setup links and email verifications are ready to go.", label),
			Details:  details,
			Callout:  "Message content stays end-to-end encrypted in the browser and is never sent over email.",
			Footer:   fmt.Sprintf("Test message triggered from the admin panel on %s.", label),
		}),
	}
}

func roundDuration(d time.Duration) string {
	if d%(24*time.Hour) == 0 {
		days := int(d / (24 * time.Hour))
		if days == 1 {
			return "1 day"
		}
		return fmt.Sprintf("%d days", days)
	}
	return d.Round(time.Hour).String()
}
