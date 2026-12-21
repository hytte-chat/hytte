package ws

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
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
	u := mkUser(t, database, "alice")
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

var seed byte

// mkUser creates a set-up user with made-up (but well-formed) keys.
func mkUser(t *testing.T, d *db.DB, name string) db.User {
	t.Helper()
	seed += 10
	fill := func(n int, b byte) string { return base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{b}, n)) }
	u, err := d.CreateUser(name, db.Account{
		Salt: fill(16, seed), KDF: db.DefaultKDF, Auth: fill(32, seed+1), Bundle: "bundle",
		PubDH: fill(32, seed+2), PubSign: fill(32, seed+3),
	})
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func keyID(t *testing.T, d *db.DB, userID int64) int64 {
	t.Helper()
	k, err := d.CurrentKeyID(userID)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// wrappedKey is a well-formed wrapped channel key for recipient.
func wrappedKey(epoch int, recipient int64) map[string]any {
	return map[string]any{"epoch": epoch, "recipient": recipient,
		"wrapped": base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 60))}
}

// envelope is a message envelope as the browser makes it (contents opaque).
var envSeq int

func envelope(epoch int, key int64) string {
	envSeq++
	j := fmt.Sprintf(`{"v":3,"e":%d,"k":%d,"u":"test-%d","q":0,"iv":"aXY=","ct":"Y3Q=","sig":"c2ln"}`, epoch, key, envSeq)
	return "E2:" + base64.StdEncoding.EncodeToString([]byte(j))
}

// envelopeV2 is a legacy envelope, which may no longer be written.
func envelopeV2(epoch int, key int64) string {
	j := fmt.Sprintf(`{"v":2,"e":%d,"k":%d,"iv":"aXY=","ct":"Y3Q=","sig":"c2ln"}`, epoch, key)
	return "E2:" + base64.StdEncoding.EncodeToString([]byte(j))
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

// Private channel and DM events, keys included, reach their members only.
func TestPrivateEventsReachMembersOnly(t *testing.T) {
	database := openDB(t)
	a := mkUser(t, database, "alice")
	b := mkUser(t, database, "bob")
	e := mkUser(t, database, "eve")
	ka, kb := keyID(t, database, a.ID), keyID(t, database, b.ID)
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

	// Alice's browser makes the first key, for both members.
	send(alice, "rotateKey", map[string]any{"channel": id, "from": 0, "keys": []any{wrappedKey(1, ka), wrappedKey(1, kb)}})
	if got := events(eve); len(got["channel"])+len(got["channelKeys"]) != 0 {
		t.Fatalf("eve got key events: %v", got)
	}
	evs = events(bob)
	if len(evs["channelKeys"]) != 1 || len(evs["channelKeys"][0]["keys"].([]any)) != 1 {
		t.Fatalf("bob's keys: %v", evs)
	}
	events(alice)

	send(alice, "newMessage", map[string]any{"channel": id, "content": envelope(1, ka)})
	if got := events(eve); len(got["chatMessage"]) != 0 {
		t.Fatalf("eve got a private message: %v", got)
	}
	if got := events(bob); len(got["chatMessage"]) != 1 {
		t.Fatalf("bob missed the message: %v", got)
	}

	// eve can't post, read history or rotate there either.
	ke := keyID(t, database, e.ID)
	send(eve, "newMessage", map[string]any{"channel": id, "content": envelope(1, ke)})
	send(eve, "history", map[string]any{"channel": id})
	send(eve, "rotateKey", map[string]any{"channel": id, "from": 1, "keys": []any{wrappedKey(2, ke)}})
	if got := events(eve); len(got["chatError"]) != 3 || len(got["history"]) != 0 {
		t.Fatalf("eve's attempts: %v", got)
	}
	if got := events(bob); len(got["chatMessage"])+len(got["channel"]) != 0 {
		t.Fatalf("eve's attempts got through: %v", got)
	}
}

// The server takes only envelopes, for the channel's current key epoch,
// from the sender's own current identity: a stale or buggy client can't
// leak plaintext, and nobody can post under someone else's key.
func TestMessagesMustBeEnvelopes(t *testing.T) {
	database := openDB(t)
	a := mkUser(t, database, "alice")
	b := mkUser(t, database, "bob")
	ka, kb := keyID(t, database, a.ID), keyID(t, database, b.ID)
	h := NewHub(chat.New(database), "")
	go h.Run()
	alice := listener(t, h, a.ID, "alice")
	events(alice)

	// #general has no key yet: nothing can be sent.
	send(alice, "newMessage", map[string]any{"channel": db.GeneralID, "content": envelope(1, ka)})
	if evs := events(alice); len(evs["chatError"]) != 1 || len(evs["channel"]) != 1 {
		t.Fatalf("before the first key: %v", evs)
	}

	send(alice, "rotateKey", map[string]any{"channel": db.GeneralID, "from": 0, "keys": []any{wrappedKey(1, ka), wrappedKey(1, kb)}})
	// A second rotation from the same epoch (another member racing) loses
	// and gets the current channel state back.
	send(alice, "rotateKey", map[string]any{"channel": db.GeneralID, "from": 0, "keys": []any{wrappedKey(1, ka)}})
	evs := events(alice)
	if len(evs["chatError"]) != 1 || len(evs["channel"]) != 2 || len(evs["channelKeys"]) != 1 {
		t.Fatalf("rotations: %v", evs)
	}

	for _, content := range []string{
		"oops, plaintext",
		"ENC:old-passphrase-format",
		envelope(1, kb),   // bob's key
		envelope(2, ka),   // an epoch that doesn't exist
		envelopeV2(1, ka), // legacy v2: readable, but no longer writable
	} {
		send(alice, "newMessage", map[string]any{"channel": db.GeneralID, "content": content})
	}
	send(alice, "newMessage", map[string]any{"channel": db.GeneralID, "content": envelope(1, ka)})
	evs = events(alice)
	if len(evs["chatError"]) != 5 || len(evs["chatMessage"]) != 1 {
		t.Fatalf("got %v", evs)
	}
	id := int(evs["chatMessage"][0]["id"].(float64))

	// Edits follow the same rules.
	send(alice, "editMessage", map[string]any{"id": id, "content": "plain edit"})
	send(alice, "editMessage", map[string]any{"id": id, "content": envelope(1, ka)})
	if evs = events(alice); len(evs["chatError"]) != 1 || len(evs["chatEdit"]) != 1 {
		t.Fatalf("edits: %v", evs)
	}

	// Reactions are a tag and an encrypted emoji, never the emoji itself.
	tag := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1}, 16))
	enc := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{2}, 32))
	send(alice, "react", map[string]any{"id": id, "tag": "👍", "enc": enc})
	send(alice, "react", map[string]any{"id": id, "tag": tag, "enc": "👍"})
	send(alice, "react", map[string]any{"id": id, "tag": tag, "enc": enc})
	evs = events(alice)
	if len(evs["chatError"]) != 2 || len(evs["chatReaction"]) != 1 {
		t.Fatalf("reactions: %v", evs)
	}
}

// A member who lacks a channel key is asked for; another member's browser
// shares it, and the requester gets it pushed.
func TestKeyRequestsAreFulfilled(t *testing.T) {
	database := openDB(t)
	a := mkUser(t, database, "alice")
	ka := keyID(t, database, a.ID)
	h := NewHub(chat.New(database), "")
	go h.Run()
	alice := listener(t, h, a.ID, "alice")
	events(alice)

	// Alice makes #general's epoch 1 key (she is the only member so far).
	send(alice, "rotateKey", map[string]any{"channel": db.GeneralID, "from": 0, "keys": []any{wrappedKey(1, ka)}})
	events(alice)

	// Bob registers afterwards and lacks epoch 1 -> alice gets a key request.
	b := mkUser(t, database, "bob")
	kb := keyID(t, database, b.ID)
	bob := listener(t, h, b.ID, "bob")
	events(bob)
	h.UserChanged(b.ID)

	evs := events(alice)
	reqs := evs["keyRequests"]
	if len(reqs) == 0 {
		t.Fatalf("alice got no key requests: %v", evs)
	}
	last := reqs[len(reqs)-1]["requests"].([]any)
	if len(last) != 1 || int64(last[0].(map[string]any)["key"].(float64)) != kb {
		t.Fatalf("requests = %v", last)
	}
	events(bob)

	send(alice, "shareKeys", map[string]any{"channel": db.GeneralID, "keys": []any{wrappedKey(1, kb)}})
	evs = events(bob)
	if len(evs["channelKeys"]) != 1 || len(evs["channelKeys"][0]["keys"].([]any)) != 1 {
		t.Fatalf("bob after sharing: %v", evs)
	}
	reqs = events(alice)["keyRequests"]
	if len(reqs) == 0 || len(reqs[len(reqs)-1]["requests"].([]any)) != 0 {
		t.Fatalf("request not cleared: %v", reqs)
	}
	// Bob can send now.
	send(bob, "newMessage", map[string]any{"channel": db.GeneralID, "content": envelope(1, kb)})
	if evs := events(alice); len(evs["chatMessage"]) != 1 {
		t.Fatalf("bob's message: %v", evs)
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

// The server can't read mentions: a mentioned user's browser follows the
// thread itself. Loading a thread's history marks its replies read.
func TestFollowAndThreadReads(t *testing.T) {
	database := openDB(t)
	a := mkUser(t, database, "alice")
	b := mkUser(t, database, "bob")
	ka, kb := keyID(t, database, a.ID), keyID(t, database, b.ID)
	ch := chat.New(database)
	h := NewHub(ch, "")
	go h.Run()
	alice := listener(t, h, a.ID, "alice")
	bob := listener(t, h, b.ID, "bob")
	events(alice)
	events(bob)
	send(alice, "rotateKey", map[string]any{"channel": db.GeneralID, "from": 0, "keys": []any{wrappedKey(1, ka), wrappedKey(1, kb)}})
	events(alice)
	events(bob)

	send(alice, "newMessage", map[string]any{"channel": db.GeneralID, "content": envelope(1, ka)})
	evs := events(bob)
	rootID := int(evs["chatMessage"][0]["id"].(float64))

	// Bob unfollows; a reply mentioning him makes his browser follow again.
	send(bob, "follow", map[string]any{"id": rootID, "follow": false})
	events(bob)
	send(alice, "newMessage", map[string]any{"channel": db.GeneralID, "parent": rootID, "content": envelope(1, ka)})
	if evs = events(bob); len(evs["chatMessage"]) != 1 {
		t.Fatalf("bob missed reply: %v", evs)
	}
	send(bob, "follow", map[string]any{"id": rootID, "follow": true})
	evs = events(bob)
	if len(evs["chatThread"]) == 0 {
		t.Fatalf("follow: %v", evs)
	}
	followers := evs["chatThread"][0]["followers"].([]any)
	foundBob := false
	for _, f := range followers {
		if f == "bob" {
			foundBob = true
		}
	}
	if !foundBob {
		t.Fatalf("bob is not following: %v", followers)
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
