package server

import (
	"net/http"
	"strings"
	"testing"

	"hyttechat.com/hytte/internal/db"
	"hyttechat.com/hytte/internal/ws"
)

func newAdminEnv(t *testing.T, locked map[string]string) (*notifyEnv, *settingsStore) {
	t.Helper()
	e := newNotifyEnv(t) // alice (first account: admin), bob, carol
	settings, err := newSettingsStore(e.db, locked)
	if err != nil {
		t.Fatal(err)
	}
	hub := ws.NewHub(e.chat, "")
	go hub.Run()
	auth := &authHandlers{db: e.db, settings: settings}
	adminRoutes(e.mux, &adminHandlers{
		auth: auth, db: e.db, chat: e.chat, hub: hub, settings: settings, avatarDir: t.TempDir(),
		setupURL: func(_ *http.Request, token string) string { return "https://chat.test/auth/setup#" + token },
	})
	e.mux.HandleFunc("GET /gated", auth.requireAuth(auth.requireMFASetUp(func(w http.ResponseWriter, r *http.Request) {}), false))
	return e, settings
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
