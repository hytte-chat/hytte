package mail

import (
	"bufio"
	"context"
	"net"
	"strings"
	"testing"
	"time"
)

func TestConfiguredAndValidTLS(t *testing.T) {
	for _, m := range []string{"", TLSStartTLS, TLSImplicit, TLSNone} {
		if !ValidTLS(m) {
			t.Errorf("ValidTLS(%q) = false, want true", m)
		}
	}
	if ValidTLS("sslv3") {
		t.Error("ValidTLS(sslv3) = true, want false")
	}

	c := Config{Enabled: true, Host: "smtp.example.com", Port: 587, From: "chat@example.com", TLS: TLSStartTLS}
	if !c.Configured() {
		t.Error("expected Configured() = true")
	}
	for _, mod := range []Config{
		{Enabled: false, Host: "smtp.example.com", Port: 587, From: "chat@example.com"},
		{Enabled: true, Host: "", Port: 587, From: "chat@example.com"},
		{Enabled: true, Host: "smtp.example.com", Port: 0, From: "chat@example.com"},
		{Enabled: true, Host: "smtp.example.com", Port: 587, From: ""},
	} {
		if mod.Configured() {
			t.Errorf("Configured() = true for incomplete config %+v", mod)
		}
	}

	for _, tlsMode := range []string{TLSStartTLS, TLSImplicit, TLSNone} {
		cfg := c
		cfg.TLS = tlsMode
		if _, err := cfg.client(); err != nil {
			t.Errorf("client(%s): %v", tlsMode, err)
		}
	}
}

func TestInviteAndVerifyMessages(t *testing.T) {
	if got := GreetName("tester"); got != "Tester" {
		t.Errorf("GreetName(tester) = %q, want Tester", got)
	}
	if got := GreetName("Tester"); got != "Tester" {
		t.Errorf("GreetName(Tester) = %q, want Tester", got)
	}

	msg := InviteMessage("cf.hyttechat.com", "tester", "https://cf.hyttechat.com/auth/setup#tok123", 24*time.Hour)
	if msg.Subject != "Your hytte account on cf.hyttechat.com" {
		t.Errorf("InviteMessage Subject = %q", msg.Subject)
	}
	for _, want := range []string{
		"Hello Tester,",
		"hytte (cf.hyttechat.com)",
		"Username:   tester",
		"1 day (single-use)",
		"https://cf.hyttechat.com/auth/setup#tok123",
	} {
		if !strings.Contains(msg.Text, want) {
			t.Errorf("InviteMessage Text missing %q:\n%s", want, msg.Text)
		}
	}
	for _, want := range []string{
		"Hello Tester,",
		"@tester",
		"#88c0d0",
		"#ebcb8b",
		"#2e3440",
		"Set up your account",
		"https://cf.hyttechat.com/auth/setup#tok123",
	} {
		if !strings.Contains(msg.HTML, want) {
			t.Errorf("InviteMessage HTML missing %q", want)
		}
	}

	vmsg := VerifyEmailMessage("cf.hyttechat.com", "alice", "alice@example.com", "https://cf.hyttechat.com/auth/verify-email#vtok&x=1", 48*time.Hour)
	if !strings.Contains(vmsg.Text, "Hello Alice,") || !strings.Contains(vmsg.Text, "2 days") {
		t.Errorf("VerifyEmailMessage Text:\n%s", vmsg.Text)
	}
	if !strings.Contains(vmsg.HTML, "Verify email address") || !strings.Contains(vmsg.HTML, "vtok&amp;x=1") {
		t.Errorf("VerifyEmailMessage HTML escaping/content:\n%s", vmsg.HTML)
	}

	tmsg := TestMessage("cf.hyttechat.com")
	if tmsg.HTML == "" || tmsg.Text == "" {
		t.Errorf("TestMessage missing HTML or Text")
	}
	body3 := InviteBody("hytte", "bob", "https://chat.example.com/auth/setup#t", 6*time.Hour)
	if !strings.Contains(body3, "6h0m0s") {
		t.Errorf("InviteBody 6h:\n%s", body3)
	}
}

func TestSendLocalSMTP(t *testing.T) {
	var unconfigured Config
	if err := unconfigured.Send(context.Background(), "a@example.com", "sub", "body"); err == nil {
		t.Error("expected error when not configured")
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	received := make(chan string, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		r := bufio.NewReader(conn)
		write := func(line string) { _, _ = conn.Write([]byte(line + "\r\n")) }

		write("220 localhost ESMTP test")
		var data strings.Builder
		inData := false
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			trimmed := strings.TrimRight(line, "\r\n")
			if inData {
				if trimmed == "." {
					inData = false
					write("250 2.0.0 queued")
					continue
				}
				data.WriteString(trimmed + "\n")
				continue
			}
			upper := strings.ToUpper(trimmed)
			switch {
			case strings.HasPrefix(upper, "EHLO"), strings.HasPrefix(upper, "HELO"):
				write("250-localhost")
				write("250 AUTH PLAIN")
			case strings.HasPrefix(upper, "AUTH PLAIN"):
				write("235 2.7.0 Authentication successful")
			case strings.HasPrefix(upper, "MAIL FROM:"):
				write("250 2.1.0 OK")
			case strings.HasPrefix(upper, "RCPT TO:"):
				write("250 2.1.5 OK")
			case upper == "DATA":
				inData = true
				write("354 End data with <CR><LF>.<CR><LF>")
			case upper == "QUIT":
				write("221 2.0.0 Bye")
				received <- data.String()
				return
			default:
				write("250 OK")
			}
		}
	}()

	port := ln.Addr().(*net.TCPAddr).Port
	cfg := Config{
		Enabled:  true,
		Host:     "127.0.0.1",
		Port:     port,
		Username: "mailer",
		Password: "secret",
		From:     "chat@example.com",
		FromName: "hytte chat",
		TLS:      TLSNone,
	}
	if err := cfg.SendMessage(context.Background(), "   ", Message{Subject: "sub", Text: "body"}); err == nil {
		t.Error("expected error for blank recipient")
	}
	if err := cfg.SendMessage(context.Background(), "alice@example.com", InviteMessage("example.com", "alice", "https://chat.example.com/auth/setup#abc", 24*time.Hour)); err != nil {
		t.Fatalf("SendMessage failed: %v", err)
	}

	select {
	case msg := <-received:
		for _, want := range []string{
			"chat@example.com",
			"alice@example.com",
			"Subject: Your hytte account on example.com",
			"multipart/alternative",
			"text/plain",
			"text/html",
			"Hello Alice,",
		} {
			if !strings.Contains(msg, want) {
				t.Errorf("wire message missing %q:\n%s", want, msg)
			}
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for SMTP message")
	}
}
