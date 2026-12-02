package ws

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"hyttechat.com/hytte/internal/chat"
	"hyttechat.com/hytte/internal/db"
)

// fakeConn is a Conn whose Read blocks until Close is called, like a real
// idle socket.
type fakeConn struct {
	once   sync.Once
	closed chan struct{}
}

func newFakeConn() *fakeConn { return &fakeConn{closed: make(chan struct{})} }

func (f *fakeConn) Read(ctx context.Context) (websocket.MessageType, []byte, error) {
	<-f.closed
	return 0, nil, errors.New("closed")
}

func (f *fakeConn) Close(websocket.StatusCode, string) error {
	f.once.Do(func() { close(f.closed) })
	return nil
}

func (f *fakeConn) Write(context.Context, websocket.MessageType, []byte) error { return nil }

func (f *fakeConn) isClosed() bool {
	select {
	case <-f.closed:
		return true
	default:
		return false
	}
}

// connect registers a client for userID the way ServeWS does.
func connect(h *Hub, userID int64) (*Client, *fakeConn) {
	return connectAs(h, userID, "")
}

func connectAs(h *Hub, userID int64, name string) (*Client, *fakeConn) {
	conn := newFakeConn()
	c := &Client{hub: h, conn: conn, send: make(chan []byte, 16), UserID: userID, Username: name, active: true}
	h.register <- c
	go c.writePump()
	go c.readPump()
	return c, conn
}

func (h *Hub) clientCount() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.clients)
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// Logout and password changes call DisconnectUser so that a socket opened
// on a now-revoked session can't keep acting as the user.
func TestDisconnectUserClosesOnlyThatUsersSockets(t *testing.T) {
	h := NewHub(nil, "")
	go h.Run()

	_, alice1 := connect(h, 1)
	_, alice2 := connect(h, 1)
	_, bob := connect(h, 2)
	waitFor(t, "3 clients registered", func() bool { return h.clientCount() == 3 })

	h.DisconnectUser(1)

	waitFor(t, "alice's sockets closed", func() bool { return alice1.isClosed() && alice2.isClosed() })
	waitFor(t, "alice's clients unregistered", func() bool { return h.clientCount() == 1 })
	if bob.isClosed() {
		t.Fatal("bob's socket was closed by alice's disconnect")
	}

	// Disconnecting a user with no open sockets is a harmless no-op.
	h.DisconnectUser(99)
	if h.clientCount() != 1 {
		t.Fatalf("client count = %d, want 1", h.clientCount())
	}
}

// clearChat used to let any user wipe the whole history. The handler is
// gone; the packet must now be ignored like any unknown type.
func TestClearChatPacketIsIgnored(t *testing.T) {
	database := openDB(t)
	u, err := database.CreateUser("alice", "password123")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.AddMessage(db.GeneralID, 0, u.ID, "keep me"); err != nil {
		t.Fatal(err)
	}

	h := NewHub(chat.New(database), "")
	go h.Run()
	c := &Client{hub: h, conn: newFakeConn(), send: make(chan []byte, 16), UserID: u.ID}
	c.dispatchReadPump(Packet{Type: "clearChat", Content: json.RawMessage(`{}`)})

	msgs, _, err := database.History(db.GeneralID, 0, 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 1 {
		t.Fatalf("messages after clearChat = %d, want 1", len(msgs))
	}
}

func openDB(t *testing.T) *db.DB {
	t.Helper()
	database, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	return database
}

// listener is a registered client whose outgoing events the test reads
// straight from its send channel (no writePump).
func listener(t *testing.T, h *Hub, id int64, name string) *Client {
	t.Helper()
	c := &Client{hub: h, conn: newFakeConn(), send: make(chan []byte, 64), UserID: id, Username: name, active: true}
	h.register <- c
	return c
}

// events drains what c received so far, keyed by type.
func events(c *Client) map[string][]map[string]any {
	time.Sleep(50 * time.Millisecond) // let the hub loop deliver
	out := map[string][]map[string]any{}
	for {
		select {
		case data := <-c.send:
			var m map[string]any
			json.Unmarshal(data, &m)
			typ, _ := m["type"].(string)
			out[typ] = append(out[typ], m)
		default:
			return out
		}
	}
}

func send(c *Client, typ string, v any) {
	data, _ := json.Marshal(v)
	c.dispatchReadPump(Packet{Type: typ, Content: data})
}

// Private channel and DM events reach their members only.
func TestPrivateEventsReachMembersOnly(t *testing.T) {
	database := openDB(t)
	a, _ := database.CreateUser("alice", "password123")
	b, _ := database.CreateUser("bob", "password123")
	e, _ := database.CreateUser("eve", "password123")
	h := NewHub(chat.New(database), "")
	go h.Run()
	alice := listener(t, h, a.ID, "alice")
	bob := listener(t, h, b.ID, "bob")
	eve := listener(t, h, e.ID, "eve")
	events(alice)
	events(bob)
	events(eve)

	send(alice, "createChannel", map[string]any{"name": "secret", "private": true, "members": []string{"bob"}})
	if got := events(eve); len(got["channel"]) != 0 {
		t.Fatalf("eve learned about the private channel: %v", got)
	}
	evs := events(bob)
	if len(evs["channel"]) != 1 {
		t.Fatalf("bob got %v", evs)
	}
	id := int64(evs["channel"][0]["channel"].(map[string]any)["id"].(float64))
	events(alice)

	send(alice, "newMessage", map[string]any{"channel": id, "content": "psst"})
	if got := events(eve); len(got["chatMessage"]) != 0 {
		t.Fatalf("eve got a private message: %v", got)
	}
	if got := events(bob); len(got["chatMessage"]) != 1 {
		t.Fatalf("bob missed the message: %v", got)
	}

	// eve can't post, read history or react there either.
	send(eve, "newMessage", map[string]any{"channel": id, "content": "let me in"})
	send(eve, "history", map[string]any{"channel": id})
	if got := events(eve); len(got["chatError"]) != 2 || len(got["history"]) != 0 {
		t.Fatalf("eve's attempts: %v", got)
	}
	if got := events(bob); len(got["chatMessage"]) != 0 {
		t.Fatalf("eve's message got through: %v", got)
	}
}

// An E2E channel refuses plaintext, so a stale client can't leak a message.
func TestE2EChannelRejectsPlaintext(t *testing.T) {
	database := openDB(t)
	a, _ := database.CreateUser("alice", "password123")
	h := NewHub(chat.New(database), "")
	go h.Run()
	alice := listener(t, h, a.ID, "alice")
	send(alice, "createChannel", map[string]any{
		"name": "sec", "e2e": true, "salt": "AAAAAAAAAAAAAAAAAAAAAA==", "check": "ENC:check",
	})
	evs := events(alice)
	if len(evs["channel"]) != 1 {
		t.Fatalf("create: %v", evs)
	}
	id := evs["channel"][0]["channel"].(map[string]any)["id"]

	send(alice, "newMessage", map[string]any{"channel": id, "content": "oops, plaintext"})
	send(alice, "newMessage", map[string]any{"channel": id, "content": "ENC:ciphertext"})
	evs = events(alice)
	if len(evs["chatError"]) != 1 || len(evs["chatMessage"]) != 1 {
		t.Fatalf("got %v", evs)
	}
}

func TestPresence(t *testing.T) {
	database := openDB(t)
	h := NewHub(chat.New(database), "")
	go h.Run()
	bob := listener(t, h, 2, "bob")
	events(bob)

	status := func() string {
		evs := events(bob)["presence"]
		if len(evs) == 0 {
			return ""
		}
		return evs[len(evs)-1]["status"].(string)
	}
	a1, conn1 := connectAs(h, 1, "alice")
	alice := func() string { return h.Presence()["alice"] }
	waitFor(t, "alice online", func() bool { return alice() == StatusActive })

	h.setActive <- activeChange{a1, false}
	waitFor(t, "alice away", func() bool { return alice() == StatusAway })
	events(bob)

	// A second, active tab makes her active again; closing both: offline.
	_, conn2 := connectAs(h, 1, "alice")
	waitFor(t, "alice active", func() bool { return alice() == StatusActive })
	conn1.Close(0, "")
	conn2.Close(0, "")
	waitFor(t, "alice offline", func() bool { return alice() == "" })
	if s := status(); s != StatusOffline {
		t.Errorf("bob saw last status %q, want offline", s)
	}
}

func TestBroadcastMentionFollowsAndThreadReads(t *testing.T) {
	database := openDB(t)
	a, _ := database.CreateUser("alice", "password123")
	b, _ := database.CreateUser("bob", "password123")
	ch := chat.New(database)
	h := NewHub(ch, "")
	go h.Run()
	alice := listener(t, h, a.ID, "alice")
	bob := listener(t, h, b.ID, "bob")
	events(alice)
	events(bob)

	send(alice, "newMessage", map[string]any{"channel": db.GeneralID, "content": "thread root"})
	evs := events(bob)
	rootID := int(evs["chatMessage"][0]["id"].(float64))

	// Bob explicitly unfollows, then Alice sends @channel in a reply.
	send(bob, "follow", map[string]any{"id": rootID, "follow": false})
	events(bob)
	send(alice, "newMessage", map[string]any{"channel": db.GeneralID, "parent": rootID, "content": "hey @channel"})
	evs = events(bob)
	if len(evs["chatMessage"]) != 1 {
		t.Fatalf("bob missed reply: %v", evs)
	}
	followers := evs["chatMessage"][0]["followers"].([]any)
	foundBob := false
	for _, f := range followers {
		if f == "bob" {
			foundBob = true
		}
	}
	if !foundBob {
		t.Fatalf("bob was not re-followed by @channel: %v", followers)
	}

	// Bob has 1 unread thread reply until he loads the thread history.
	cs, _ := ch.Channels(b.ID)
	if cs[0].ThreadUnread != 1 || cs[0].UnreadThread != rootID {
		t.Fatalf("bob ThreadUnread = %d (thread=%d), want 1 (%d)", cs[0].ThreadUnread, cs[0].UnreadThread, rootID)
	}
	send(bob, "history", map[string]any{"channel": db.GeneralID, "parent": rootID, "limit": 50})
	events(bob)
	cs, _ = ch.Channels(b.ID)
	if cs[0].ThreadUnread != 0 {
		t.Fatalf("bob ThreadUnread after history = %d, want 0", cs[0].ThreadUnread)
	}
}
