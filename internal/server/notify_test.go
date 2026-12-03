package server

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"hyttechat.com/hytte/internal/chat"
	"hyttechat.com/hytte/internal/db"
	"hyttechat.com/hytte/internal/push"
)

type notifyEnv struct {
	t     *testing.T
	db    *db.DB
	chat  *chat.Chat
	mux   *http.ServeMux
	users map[string]db.User
	toks  map[string]string

	mu        sync.Mutex
	announced []int64
}

func newNotifyEnv(t *testing.T) *notifyEnv {
	t.Helper()
	database, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	e := &notifyEnv{t: t, db: database, chat: chat.New(database), users: map[string]db.User{}, toks: map[string]string{}}
	for i, name := range []string{"alice", "bob", "carol"} {
		acc := testAccount()
		fill := func(n int, b byte) string {
			buf := make([]byte, n)
			for j := range buf {
				buf[j] = b
			}
			return base64.StdEncoding.EncodeToString(buf)
		}
		acc.PubDH, acc.PubSign = fill(32, byte(10+i)), fill(32, byte(20+i))
		u, err := database.CreateUser(name, acc)
		if err != nil {
			t.Fatal(err)
		}
		e.users[name] = u
		e.toks[name], _ = database.CreateSession(u.ID)
	}
	vapid, _ := vapidKeys(database)
	e.mux = http.NewServeMux()
	notifyRoutes(e.mux, &notifyHandlers{
		auth: &authHandlers{db: database}, db: database, chat: e.chat, vapid: vapid,
		changed: func(uid int64, _ any) {
			e.mu.Lock()
			e.announced = append(e.announced, uid)
			e.mu.Unlock()
		},
	})
	return e
}

func (e *notifyEnv) do(method, path, who string, body any) (*httptest.ResponseRecorder, map[string]any) {
	e.t.Helper()
	m := &mfaEnv{t: e.t, db: e.db, mux: e.mux}
	return m.do(method, path, body, e.toks[who])
}

func browserKeys(t *testing.T) (string, string) {
	k, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	secret := make([]byte, 16)
	rand.Read(secret)
	return base64.RawURLEncoding.EncodeToString(k.PublicKey().Bytes()), base64.RawURLEncoding.EncodeToString(secret)
}

func TestVAPIDKeysAreStable(t *testing.T) {
	e := newNotifyEnv(t)
	a, err := vapidKeys(e.db)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := vapidKeys(e.db)
	if a.Public() != b.Public() || len(a.Public()) != 87 {
		t.Fatalf("VAPID key changed or malformed: %s / %s", a.Public(), b.Public())
	}
	if vapidSubject("chat.example.com") != "https://chat.example.com" || vapidSubject("") != "https://hyttechat.com" || vapidSubject("localhost") != "https://hyttechat.com" {
		t.Error("VAPID subject")
	}
}

func TestNotifySettingsHTTP(t *testing.T) {
	e := newNotifyEnv(t)
	w, out := e.do("GET", "/notify", "bob", nil)
	settings, _ := out["settings"].(map[string]any)
	if w.Code != 200 || settings["push"] != "mentions" || out["vapid"] == "" {
		t.Fatalf("get = %d %v", w.Code, out)
	}
	next := db.DefaultNotifySettings()
	next.Desktop = "all"
	if w, _ := e.do("POST", "/notify", "bob", next); w.Code != 204 {
		t.Fatalf("save = %d", w.Code)
	}
	next.Push = "loud"
	if w, _ := e.do("POST", "/notify", "bob", next); w.Code != 400 {
		t.Fatalf("bad save = %d", w.Code)
	}
	if _, out = e.do("GET", "/notify", "bob", nil); out["settings"].(map[string]any)["desktop"] != "all" {
		t.Fatalf("not saved: %v", out)
	}

	priv, _ := e.db.CreateChannel(db.NewChannel{Name: "sec", Kind: db.KindPrivate, Members: []int64{e.users["bob"].ID}}, e.users["alice"].ID)
	if w, _ := e.do("POST", "/notify/channel", "carol", map[string]any{"channel": priv.ID, "level": "nothing"}); w.Code != 404 {
		t.Fatalf("override for a non-member = %d", w.Code)
	}
	if w, _ := e.do("POST", "/notify/channel", "bob", map[string]any{"channel": priv.ID, "level": "nothing"}); w.Code != 204 {
		t.Fatalf("override = %d", w.Code)
	}
	if _, out = e.do("GET", "/notify", "bob", nil); out["channels"].(map[string]any)[itoa(priv.ID)] != "nothing" {
		t.Fatalf("override not saved: %v", out)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.announced) != 2 {
		t.Errorf("other tabs told %d times, want 2", len(e.announced))
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func TestPushSubscribeHTTP(t *testing.T) {
	e := newNotifyEnv(t)
	p, a := browserKeys(t)
	sub := map[string]any{"endpoint": "https://fcm.googleapis.com/fcm/send/abc", "keys": map[string]string{"p256dh": p, "auth": a}}
	if w, _ := e.do("POST", "/push/subscribe", "bob", sub); w.Code != 204 {
		t.Fatalf("subscribe = %d", w.Code)
	}
	bad := map[string]any{"endpoint": "https://169.254.169.254/latest", "keys": map[string]string{"p256dh": p, "auth": a}}
	if w, _ := e.do("POST", "/push/subscribe", "bob", bad); w.Code != 400 {
		t.Fatalf("subscribe to an arbitrary host = %d (SSRF)", w.Code)
	}
	general, _ := e.db.GetChannel(db.GeneralID)
	if ts, _ := e.db.PushTargets(general, e.users["alice"].ID); len(ts) != 1 || ts[0].UserID != e.users["bob"].ID {
		t.Fatalf("targets = %+v", ts)
	}
	if w, _ := e.do("POST", "/push/unsubscribe", "bob", map[string]string{"endpoint": "https://fcm.googleapis.com/fcm/send/abc"}); w.Code != 204 {
		t.Fatalf("unsubscribe = %d", w.Code)
	}
	if ts, _ := e.db.PushTargets(general, e.users["alice"].ID); len(ts) != 0 {
		t.Fatalf("after unsubscribe = %+v", ts)
	}
}

func TestPushMessageHTTP(t *testing.T) {
	e := newNotifyEnv(t)
	alice, bob := e.users["alice"], e.users["bob"]
	priv, _ := e.db.CreateChannel(db.NewChannel{Name: "sec", Kind: db.KindPrivate, Members: []int64{bob.ID}}, alice.ID)
	root, _ := e.db.AddMessage(priv.ID, 0, alice.ID, "E2:root")
	reply, _ := e.db.AddMessage(priv.ID, root.ID, alice.ID, "E2:reply")
	e.db.SetFollow(root.ID, bob.ID, true)

	q := func(ch int64, id int) string { return "/push/message?c=" + itoa(ch) + "&m=" + strconv.Itoa(id) }
	if w, _ := e.do("GET", q(priv.ID, root.ID), "carol", nil); w.Code != 404 {
		t.Fatalf("non-member = %d", w.Code)
	}
	if w, _ := e.do("GET", q(db.GeneralID, root.ID), "bob", nil); w.Code != 404 {
		t.Fatalf("wrong channel = %d", w.Code)
	}
	if w, _ := e.do("GET", q(priv.ID, root.ID), "", nil); w.Code != 401 {
		t.Fatalf("no session = %d", w.Code)
	}
	w, out := e.do("GET", q(priv.ID, reply.ID), "bob", nil)
	if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("member = %d %v", w.Code, out)
	}
	msg := out["message"].(map[string]any)
	ch := out["channel"].(map[string]any)
	owners := out["owners"].(map[string]any)
	if out["me"] != "bob" || msg["content"] != "E2:reply" || msg["parent"].(float64) != float64(root.ID) ||
		ch["kind"] != "private" || ch["name"] != "sec" || out["authorName"] != "alice" {
		t.Fatalf("response = %v", out)
	}
	if f, _ := msg["followers"].([]any); len(f) == 0 {
		t.Fatalf("reply should carry the thread's followers: %v", msg)
	}
	bobKey, _ := e.db.CurrentKeyID(bob.ID)
	aliceKey, _ := e.db.CurrentKeyID(alice.ID)
	if owners[itoa(bobKey)] == nil || owners[itoa(aliceKey)] == nil {
		t.Fatalf("owners should include the author's and my keys: %v", owners)
	}
	if out["settings"].(map[string]any)["push"] != "mentions" {
		t.Fatalf("settings = %v", out["settings"])
	}
}

type sent struct {
	endpoint string
	wake     push.WakeUp
}

func TestNotifierDispatch(t *testing.T) {
	e := newNotifyEnv(t)
	alice, bob, carol := e.users["alice"], e.users["bob"], e.users["carol"]
	for _, who := range []string{"alice", "bob", "carol"} {
		p, a := browserKeys(t)
		e.db.SavePushSubscription(e.users[who].ID, e.toks[who], "https://fcm.googleapis.com/fcm/send/"+who, p, a)
	}
	var mu sync.Mutex
	var got []sent
	bobSends := 0
	active := map[int64]bool{carol.ID: true}
	n := &notifier{
		db:     e.db,
		active: func(uid int64) bool { mu.Lock(); defer mu.Unlock(); return active[uid] },
		send: func(_ context.Context, sub push.Subscription, v any) error {
			mu.Lock()
			defer mu.Unlock()
			got = append(got, sent{sub.Endpoint, v.(push.WakeUp)})
			if strings.HasSuffix(sub.Endpoint, "/bob") {
				bobSends++
				if bobSends == 2 {
					return push.ErrGone
				}
			}
			return nil
		},
		hold:   80 * time.Millisecond,
		slots:  make(chan struct{}, 2),
		timers: map[*time.Timer]bool{},
	}
	t.Cleanup(n.stop)
	general, _ := e.db.GetChannel(db.GeneralID)
	snapshot := func() []sent {
		mu.Lock()
		defer mu.Unlock()
		return append([]sent(nil), got...)
	}

	// Bob is away: pushed right away. Carol is active: held. Alice wrote it.
	m1, _ := e.db.AddMessage(db.GeneralID, 0, alice.ID, "E2:x")
	n.dispatch(alice.ID, m1, general)
	if s := snapshot(); len(s) != 1 || !strings.HasSuffix(s[0].endpoint, "/bob") || s[0].wake != (push.WakeUp{Channel: db.GeneralID, ID: m1.ID}) {
		t.Fatalf("immediate = %+v", s)
	}
	// Carol reads it within the hold: no push for her.
	e.db.MarkRead(carol.ID, db.GeneralID, m1.ID)
	time.Sleep(200 * time.Millisecond)
	if s := snapshot(); len(s) != 1 {
		t.Fatalf("pushed a message carol had read: %+v", s)
	}

	// Unread after the hold: carol gets it.
	m2, _ := e.db.AddMessage(db.GeneralID, 0, alice.ID, "E2:y")
	n.dispatch(alice.ID, m2, general)
	time.Sleep(200 * time.Millisecond)
	s := snapshot()
	if len(s) != 3 || !strings.HasSuffix(s[2].endpoint, "/carol") || s[2].wake.ID != m2.ID {
		t.Fatalf("held then sent = %+v", s)
	}
	// Bob's push service said "gone" (his 2nd push): his subscription is dropped.
	if ts, _ := e.db.PushTargets(general, alice.ID); len(ts) != 1 || ts[0].UserID != carol.ID {
		t.Fatalf("after gone = %+v", ts)
	}

	// Muted: nothing for anyone.
	e.db.SetChannelNotify(carol.ID, db.GeneralID, db.NotifyNothing)
	mu.Lock()
	active[carol.ID] = false
	mu.Unlock()
	m3, _ := e.db.AddMessage(db.GeneralID, 0, alice.ID, "E2:z")
	n.dispatch(alice.ID, m3, general)
	if s := snapshot(); len(s) != 3 {
		t.Fatalf("pushed to a muted channel: %+v", s)
	}
	_ = bob
}

func TestServiceWorkerVersioned(t *testing.T) {
	h, err := serviceWorker("abc123def456")
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	h(w, httptest.NewRequest("GET", "/sw.js", nil))
	body := w.Body.String()
	if !strings.Contains(body, "e2e.js?v=abc123def456") || strings.Contains(body, "__V__") ||
		!strings.HasPrefix(w.Header().Get("Content-Type"), "text/javascript") || w.Header().Get("Cache-Control") != "no-cache" {
		t.Fatalf("sw.js = %q %v", body[:80], w.Header())
	}
}
