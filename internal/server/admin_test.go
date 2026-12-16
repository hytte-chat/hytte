package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"hyttechat.com/hytte/internal/db"
	"hyttechat.com/hytte/internal/mail"
	"hyttechat.com/hytte/internal/ws"
)

func newAdminMailEnv(t *testing.T, locked map[string]string, smtpDefaults mail.Config) (*notifyEnv, *settingsStore, *mailStore) {
	t.Helper()
	e := newNotifyEnv(t) // alice (first account: admin & owner), bob, carol
	settings, err := newSettingsStore(e.db, locked)
	if err != nil {
		t.Fatal(err)
	}
	mailer := newMailStore(e.db, smtpDefaults, "chat.test")
	hub := ws.NewHub(e.chat, "")
	go hub.Run()
	auth := &authHandlers{db: e.db, settings: settings, limiter: newAuthLimiter(false)}
	adminRoutes(e.mux, &adminHandlers{
		auth: auth, db: e.db, chat: e.chat, hub: hub, settings: settings, mail: mailer, avatarDir: t.TempDir(),
		setupURL: func(_ *http.Request, token string) string { return "https://chat.test/auth/setup#" + token },
	})
	e.mux.HandleFunc("GET /gated", auth.requireAuth(auth.requireMFASetUp(func(w http.ResponseWriter, r *http.Request) {}), false))
	return e, settings, mailer
}

func newAdminEnv(t *testing.T, locked map[string]string) (*notifyEnv, *settingsStore) {
	t.Helper()
	e, s, _ := newAdminMailEnv(t, locked, mail.Config{})
	return e, s
}

func TestAdminOnly(t *testing.T) {
	e, _ := newAdminEnv(t, nil)
	if w, _ := e.do("GET", "/admin/state", "bob", nil); w.Code != http.StatusForbidden {
		t.Errorf("non-admin state: %d", w.Code)
	}
	if w, _ := e.do("POST", "/admin/user", "bob", map[string]any{"id": e.users["carol"].ID, "action": "disable"}); w.Code != http.StatusForbidden {
		t.Errorf("non-admin action: %d", w.Code)
	}
	w, out := e.do("GET", "/admin/state", "alice", nil)
	if w.Code != http.StatusOK || len(out["users"].([]any)) != 3 {
		t.Fatalf("admin state: %d %v", w.Code, out)
	}
}

func TestAdminUserActions(t *testing.T) {
	e, _ := newAdminEnv(t, nil)
	bob, carol := e.users["bob"].ID, e.users["carol"].ID
	act := func(id int64, action string) int {
		w, _ := e.do("POST", "/admin/user", "alice", map[string]any{"id": id, "action": action})
		return w.Code
	}
	actAuth := func(actor string, id int64, action string) int {
		w, _ := e.do("POST", "/admin/user", actor, map[string]any{"id": id, "action": action, "auth": testAccount().Auth})
		return w.Code
	}
	if c := actAuth("alice", e.users["alice"].ID, "disable"); c != http.StatusBadRequest {
		t.Errorf("disable self: %d", c)
	}
	// HYT-14: promote without step-up auth is rejected.
	if c := act(bob, "promote"); c != http.StatusBadRequest {
		t.Fatalf("promote without step-up = %d, want 400", c)
	}
	if c := actAuth("alice", bob, "promote"); c != http.StatusNoContent {
		t.Fatalf("promote: %d", c)
	}
	if ok, _ := e.db.IsAdmin(bob); !ok {
		t.Error("bob not admin")
	}
	// HYT-14: regular admin bob cannot target owner alice.
	if c := actAuth("bob", e.users["alice"].ID, "demote"); c != http.StatusForbidden {
		t.Errorf("regular admin demoting owner = %d, want 403", c)
	}
	if c := act(carol, "disable"); c != http.StatusNoContent {
		t.Fatalf("disable: %d", c)
	}
	if _, err := e.db.ValidateSession(e.toks["carol"]); err == nil {
		t.Error("disabled user's session still valid")
	}
	w, out := e.do("POST", "/admin/user", "alice", map[string]any{"id": carol, "action": "setup-link"})
	if w.Code != http.StatusOK || !strings.HasPrefix(out["link"].(string), "https://chat.test/auth/setup#") {
		t.Errorf("setup link: %d %v", w.Code, out)
	}
	w, out = e.do("POST", "/admin/user", "alice", map[string]any{"action": "create", "name": "dave"})
	if w.Code != http.StatusOK || out["link"] == nil {
		t.Errorf("create: %d %v", w.Code, out)
	}
	// bob is an admin, so deleting bob requires step-up auth (HYT-14).
	if c := actAuth("alice", bob, "delete"); c != http.StatusNoContent {
		t.Fatalf("delete: %d", c)
	}
	if c := act(bob, "enable"); c != http.StatusNotFound {
		t.Errorf("act on deleted user: %d", c)
	}
	_, out = e.do("GET", "/admin/state", "alice", nil)
	var actions []string
	for _, a := range out["audit"].([]any) {
		actions = append(actions, a.(map[string]any)["action"].(string))
	}
	if strings.Join(actions, ",") != "delete,create user,setup-link,disable,promote" {
		t.Errorf("audit = %v", actions)
	}
}

func TestAdminSettingsLockedByFlag(t *testing.T) {
	e, settings := newAdminEnv(t, map[string]string{db.SettingRegistration: "on"})
	if !settings.get().Registration {
		t.Error("flag didn't set registration")
	}
	set := func(name, value string) int {
		w, _ := e.do("POST", "/admin/setting", "alice", map[string]any{"name": name, "value": value})
		return w.Code
	}
	if c := set(db.SettingRegistration, "off"); c != http.StatusBadRequest {
		t.Errorf("change locked setting: %d", c)
	}
	if c := set(db.SettingBroadcast, "bogus"); c != http.StatusBadRequest {
		t.Errorf("invalid value: %d", c)
	}
	if c := set(db.SettingChannelCreation, "admins"); c != http.StatusNoContent {
		t.Fatalf("set: %d", c)
	}
	// D10.3 channel creation: enforced by the chat rules.
	if _, err := e.chat.CreateChannel(e.users["bob"].ID, db.NewChannel{Name: "x", Kind: db.KindChannel}, nil); err == nil {
		t.Error("non-admin created a channel")
	}
	if _, err := e.chat.CreateChannel(e.users["alice"].ID, db.NewChannel{Name: "x", Kind: db.KindChannel}, nil); err != nil {
		t.Errorf("admin create: %v", err)
	}
}

func TestRequireMFA(t *testing.T) {
	e, _ := newAdminEnv(t, nil)
	if w, _ := e.do("GET", "/gated", "bob", nil); w.Code != http.StatusOK {
		t.Fatalf("before: %d", w.Code)
	}
	if w, _ := e.do("POST", "/admin/setting", "alice", map[string]any{"name": db.SettingRequireMFA, "value": "on"}); w.Code != http.StatusNoContent {
		t.Fatalf("set: %d", w.Code)
	}
	if w, _ := e.do("GET", "/gated", "bob", nil); w.Code != http.StatusForbidden {
		t.Errorf("without MFA: %d", w.Code)
	}
	// Admins without MFA can't use the panel either, except to turn it off
	// they'd have to set MFA up first, like everyone.
	if w, _ := e.do("GET", "/admin/state", "alice", nil); w.Code != http.StatusForbidden {
		t.Errorf("admin without MFA: %d", w.Code)
	}
}

func TestReportFlow(t *testing.T) {
	e, _ := newAdminEnv(t, nil)
	bob := e.users["bob"]
	m, err := e.db.AddMessage(db.GeneralID, 0, bob.ID, "E2:x")
	if err != nil {
		t.Fatal(err)
	}
	// Carol can report it; someone who can't read the channel can't.
	if _, err := e.chat.Report(e.users["carol"].ID, "carol", m.ID, "spam", "buy now"); err != nil {
		t.Fatal(err)
	}
	_, out := e.do("GET", "/admin/state", "alice", nil)
	reps := out["reports"].([]any)
	if len(reps) != 1 || reps[0].(map[string]any)["content"] != "buy now" {
		t.Fatalf("reports = %v", reps)
	}
	id := reps[0].(map[string]any)["id"]
	if w, _ := e.do("POST", "/admin/report", "alice", map[string]any{"id": id, "action": "remove"}); w.Code != http.StatusNoContent {
		t.Fatalf("remove: %d", w.Code)
	}
	if _, err := e.db.GetMessage(m.ID); err == nil {
		t.Error("message still there")
	}
	if n, _ := e.db.OpenReportCount(); n != 0 {
		t.Errorf("open reports = %d", n)
	}
}

// The search indexer reads threads in the background: that must not mark
// them read (Phase 11), while opening a thread does.
func TestIndexHistoryIsQuiet(t *testing.T) {
	e, _ := newAdminEnv(t, nil)
	alice, bob := e.users["alice"], e.users["bob"]
	root, _ := e.db.AddMessage(db.GeneralID, 0, bob.ID, "E2:root")
	e.db.SetFollow(root.ID, alice.ID, true)
	e.db.AddMessage(db.GeneralID, root.ID, bob.ID, "E2:reply")
	unread := func() int {
		r, _ := e.db.GetMessage(root.ID)
		r.Replies = 1
		msgs := []db.Message{r}
		if err := e.db.FillThreadUnread(alice.ID, db.KindChannel, msgs); err != nil {
			t.Fatal(err)
		}
		return msgs[0].UnreadReplies
	}
	if n := unread(); n != 1 {
		t.Fatalf("unread before = %d", n)
	}
	if _, _, _, err := e.chat.IndexHistory(alice.ID, db.GeneralID, root.ID, 0, 100); err != nil {
		t.Fatal(err)
	}
	if n := unread(); n != 1 {
		t.Errorf("indexing marked the thread read: unread = %d", n)
	}
	e.chat.History(alice.ID, db.GeneralID, root.ID, 0, 100)
	if n := unread(); n != 0 {
		t.Errorf("opening the thread: unread = %d", n)
	}
}

func TestAdminSMTPConfigAndInvites(t *testing.T) {
	const envSecret = "super-secret-smtp-pass"
	e, _, mailer := newAdminMailEnv(t, nil, mail.Config{
		Host:     "env.smtp.test",
		Port:     587,
		Username: "env-user",
		Password: envSecret,
		From:     "env@chat.test",
		TLS:      mail.TLSStartTLS,
	})

	type sentMail struct {
		cfg mail.Config
		to  string
		msg mail.Message
	}
	var sent []sentMail
	var sendErr error
	mailer.sendFn = func(_ context.Context, cfg mail.Config, to string, msg mail.Message) error {
		if sendErr != nil {
			return sendErr
		}
		sent = append(sent, sentMail{cfg: cfg, to: to, msg: msg})
		return nil
	}

	// Verify /admin/state exposes hasPassword=true but NEVER leaks the secret itself.
	w, stateOut := e.do("GET", "/admin/state", "alice", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("state: %d", w.Code)
	}
	rawState, _ := json.Marshal(stateOut)
	if strings.Contains(string(rawState), envSecret) {
		t.Fatalf("/admin/state leaked SMTP password: %s", rawState)
	}
	smtpState := stateOut["smtp"].(map[string]any)
	if smtpState["hasPassword"] != true || smtpState["host"] != "env.smtp.test" || stateOut["isOwner"] != true {
		t.Fatalf("unexpected smtp state: %v (isOwner=%v)", smtpState, stateOut["isOwner"])
	}

	// Promote bob to regular admin; bob can view state (isOwner=false) but cannot save or test SMTP.
	if w, _ := e.do("POST", "/admin/user", "alice", map[string]any{
		"id": e.users["bob"].ID, "action": "promote", "auth": testAccount().Auth,
	}); w.Code != http.StatusNoContent {
		t.Fatalf("promote bob: %d", w.Code)
	}
	_, bobState := e.do("GET", "/admin/state", "bob", nil)
	if bobState["isOwner"] != false {
		t.Errorf("bob isOwner = %v, want false", bobState["isOwner"])
	}
	if w, _ := e.do("POST", "/admin/smtp", "bob", map[string]any{
		"enabled": true, "host": "evil.test", "port": 587, "from": "a@chat.test", "auth": testAccount().Auth,
	}); w.Code != http.StatusForbidden {
		t.Errorf("non-owner POST /admin/smtp = %d, want 403", w.Code)
	}
	if w, _ := e.do("POST", "/admin/smtp/test", "bob", map[string]any{"to": "bob@chat.test"}); w.Code != http.StatusForbidden {
		t.Errorf("non-owner POST /admin/smtp/test = %d, want 403", w.Code)
	}

	// Non-admin carol gets 403 too.
	if w, _ := e.do("POST", "/admin/smtp", "carol", map[string]any{"enabled": false}); w.Code != http.StatusForbidden {
		t.Errorf("non-admin POST /admin/smtp = %d, want 403", w.Code)
	}

	// Owner without step-up auth is rejected.
	if w, _ := e.do("POST", "/admin/smtp", "alice", map[string]any{
		"enabled": true, "host": "smtp.chat.test", "port": 465, "tls": "tls", "from": "noreply@chat.test",
	}); w.Code != http.StatusBadRequest {
		t.Errorf("owner POST /admin/smtp without step-up = %d, want 400", w.Code)
	}

	// Owner with valid step-up saves overrides while leaving password blank (keeps env default).
	if w, _ := e.do("POST", "/admin/smtp", "alice", map[string]any{
		"enabled":  true,
		"host":     "smtp.chat.test",
		"port":     465,
		"tls":      "tls",
		"username": "mailer@chat.test",
		"from":     "noreply@chat.test",
		"fromName": "hytte team",
		"auth":     testAccount().Auth,
	}); w.Code != http.StatusNoContent {
		t.Fatalf("owner save /admin/smtp: %d %s", w.Code, w.Body.String())
	}

	// Send test email as owner (uses preserved envSecret).
	if w, _ := e.do("POST", "/admin/smtp/test", "alice", map[string]any{"to": "owner@chat.test"}); w.Code != http.StatusNoContent {
		t.Fatalf("POST /admin/smtp/test: %d %s", w.Code, w.Body.String())
	}
	if len(sent) != 1 || sent[0].to != "owner@chat.test" || sent[0].cfg.Password != envSecret || sent[0].cfg.Host != "smtp.chat.test" {
		t.Fatalf("test email mismatch: %+v", sent)
	}

	// Owner sets a new password in the UI; it overrides envSecret and is never leaked in /admin/state.
	const uiSecret = "ui-updated-smtp-pass!"
	if w, _ := e.do("POST", "/admin/smtp", "alice", map[string]any{
		"enabled":  true,
		"host":     "smtp.chat.test",
		"port":     465,
		"tls":      "tls",
		"username": "mailer@chat.test",
		"password": uiSecret,
		"from":     "noreply@chat.test",
		"fromName": "hytte team",
		"auth":     testAccount().Auth,
	}); w.Code != http.StatusNoContent {
		t.Fatalf("owner update password /admin/smtp: %d %s", w.Code, w.Body.String())
	}
	_, afterPWState := e.do("GET", "/admin/state", "alice", nil)
	rawAfterPW, _ := json.Marshal(afterPWState)
	if strings.Contains(string(rawAfterPW), uiSecret) {
		t.Fatalf("/admin/state leaked UI-saved SMTP password: %s", rawAfterPW)
	}
	if afterPWState["smtp"].(map[string]any)["hasPassword"] != true || mailer.get().Password != uiSecret {
		t.Fatalf("expected UI password active, got hasPassword=%v", afterPWState["smtp"])
	}

	// Subsequent save with blank password preserves uiSecret.
	if w, _ := e.do("POST", "/admin/smtp", "alice", map[string]any{
		"enabled":  true,
		"host":     "smtp.chat.test",
		"port":     465,
		"tls":      "tls",
		"username": "mailer@chat.test",
		"from":     "noreply@chat.test",
		"fromName": "hytte chat",
		"auth":     testAccount().Auth,
	}); w.Code != http.StatusNoContent || mailer.get().Password != uiSecret {
		t.Fatalf("blank password save clobbered uiSecret: code=%d", w.Code)
	}

	// Create with malformed email must fail BEFORE creating the pending user.
	if w, _ := e.do("POST", "/admin/user", "alice", map[string]any{
		"action": "create", "name": "dave", "email": "not-an-email",
	}); w.Code != http.StatusBadRequest {
		t.Fatalf("create bad email = %d, want 400", w.Code)
	}
	if _, err := e.db.UserByName("dave"); !errors.Is(err, db.ErrNotFound) {
		t.Fatalf("dave should not exist after bad email, got err=%v", err)
	}

	// Create with valid email stores email, sends invite, and returns link + emailed=true.
	w, createOut := e.do("POST", "/admin/user", "alice", map[string]any{
		"action": "create", "name": "dave", "email": "dave@example.com",
	})
	if w.Code != http.StatusOK || createOut["emailed"] != true || createOut["email"] != "dave@example.com" {
		t.Fatalf("create with email: %d %v", w.Code, createOut)
	}
	link := createOut["link"].(string)
	if len(sent) != 2 || sent[1].to != "dave@example.com" || sent[1].cfg.Password != uiSecret ||
		!strings.Contains(sent[1].msg.Text, link) || !strings.Contains(sent[1].msg.HTML, link) ||
		!strings.Contains(sent[1].msg.HTML, "Hello Dave,") {
		t.Fatalf("invite email not sent with setup link + HTML: %+v", sent)
	}

	// Re-issuing setup-link uses stored email automatically.
	dave, err := e.db.UserByName("dave")
	if err != nil {
		t.Fatal(err)
	}
	w, resendOut := e.do("POST", "/admin/user", "alice", map[string]any{
		"id": dave.ID, "action": "setup-link",
	})
	if w.Code != http.StatusOK || resendOut["emailed"] != true {
		t.Fatalf("resend setup-link: %d %v", w.Code, resendOut)
	}
	if len(sent) != 3 || sent[2].to != "dave@example.com" || !strings.Contains(sent[2].msg.HTML, resendOut["link"].(string)) {
		t.Fatalf("resent email mismatch: %+v", sent)
	}

	// Best-effort delivery: SMTP failure never blocks user creation and redacts password from errors.
	sendErr = errors.New("auth failed for " + uiSecret)
	w, failOut := e.do("POST", "/admin/user", "alice", map[string]any{
		"action": "create", "name": "erin", "email": "erin@example.com",
	})
	if w.Code != http.StatusOK || failOut["emailed"] != false || failOut["link"] == nil {
		t.Fatalf("best-effort create on SMTP error: %d %v", w.Code, failOut)
	}
	errMsg, _ := failOut["emailError"].(string)
	if errMsg == "" || strings.Contains(errMsg, uiSecret) {
		t.Errorf("emailError = %q (expected non-empty with secret redacted)", errMsg)
	}

	// Clearing the password explicitly via clearPassword=true removes it.
	if w, _ := e.do("POST", "/admin/smtp", "alice", map[string]any{
		"enabled":       true,
		"host":          "smtp.chat.test",
		"port":          587,
		"tls":           "none",
		"clearPassword": true,
		"from":          "noreply@chat.test",
		"auth":          testAccount().Auth,
	}); w.Code != http.StatusNoContent {
		t.Fatalf("clearPassword /admin/smtp: %d", w.Code)
	}
	if mailer.get().Password != "" || mailer.view().HasPassword {
		t.Errorf("expected cleared password, got hasPassword=%v", mailer.view().HasPassword)
	}
}
