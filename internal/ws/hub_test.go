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
	"github.com/patrickhener/hytte/internal/chat"
	"github.com/patrickhener/hytte/internal/db"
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
	conn := newFakeConn()
	c := &Client{hub: h, conn: conn, send: make(chan []byte, 16), UserID: userID}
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
	database, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	u, err := database.CreateUser("alice", "password123")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.AddMessage(u.ID, "keep me"); err != nil {
		t.Fatal(err)
	}

	h := NewHub(chat.New(database), "")
	go h.Run()
	c := &Client{hub: h, conn: newFakeConn(), send: make(chan []byte, 16), UserID: u.ID}
	c.dispatchReadPump(Packet{Type: "clearChat", Content: json.RawMessage(`{}`)})

	msgs, err := database.GetMessages()
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 1 {
		t.Fatalf("messages after clearChat = %d, want 1", len(msgs))
	}
}
