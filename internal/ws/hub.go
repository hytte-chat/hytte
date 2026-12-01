package ws

import (
	"sync"

	"github.com/patrickhener/hytte/internal/chat"
)

// Hub maintains the set of active clients and broadcasts messages to the
// clients.
type Hub struct {
	clients        map[*Client]bool
	Broadcast      chan []byte
	register       chan *Client
	unregister     chan *Client
	direct         chan directMsg
	disconnectUser chan int64
	mu             sync.RWMutex
	chat           *chat.Chat
	// giphyKey enables /giphy when non-empty.
	giphyKey string
}

// directMsg is a packet for a single client (e.g. an error only the sender
// should see). It is routed through Run so it can't race with the hub
// closing that client's send channel.
type directMsg struct {
	client *Client
	data   []byte
}

// NewHub will create a new hub
func NewHub(ch *chat.Chat, giphyKey string) *Hub {
	return &Hub{
		Broadcast:      make(chan []byte),
		direct:         make(chan directMsg),
		giphyKey:       giphyKey,
		register:       make(chan *Client),
		unregister:     make(chan *Client),
		disconnectUser: make(chan int64),
		clients:        make(map[*Client]bool),
		chat:           ch,
	}
}

// DisconnectUser closes every open socket belonging to userID. The browser
// reconnects automatically, and that reconnect goes through requireAuth, so a
// socket whose session was revoked (logout, password change) gets a 401 and
// stays closed, while a still-valid session simply reconnects. Safe to call
// from any goroutine; it blocks only until the hub loop picks it up.
func (h *Hub) DisconnectUser(userID int64) {
	h.disconnectUser <- userID
}

// Run runs the hub
func (h *Hub) Run() {
	for {
		select {
		case client := <-h.register:
			h.mu.Lock()
			h.clients[client] = true
			h.mu.Unlock()

		case client := <-h.unregister:
			h.mu.Lock()
			if _, ok := h.clients[client]; ok {
				delete(h.clients, client)
				close(client.send)
			}
			h.mu.Unlock()

		case uid := <-h.disconnectUser:
			// Collect matching clients under the lock, then close their
			// sockets outside it. Closing makes readPump error out and send
			// the client to unregister through this same loop, which does the
			// actual cleanup (delete + close(send)) — so we never touch the
			// client map or send channel from here.
			h.mu.RLock()
			var targets []*Client
			for client := range h.clients {
				if client.UserID == uid {
					targets = append(targets, client)
				}
			}
			h.mu.RUnlock()
			for _, client := range targets {
				client.close()
			}

		case dm := <-h.direct:
			h.mu.RLock()
			if _, ok := h.clients[dm.client]; ok {
				select {
				case dm.client.send <- dm.data:
				default:
				}
			}
			h.mu.RUnlock()

		case message := <-h.Broadcast:
			var stale []*Client
			h.mu.RLock()
			for client := range h.clients {
				select {
				case client.send <- message:
				default:
					stale = append(stale, client)
				}
			}
			h.mu.RUnlock()
			if len(stale) > 0 {
				h.mu.Lock()
				for _, client := range stale {
					if _, ok := h.clients[client]; ok {
						delete(h.clients, client)
						close(client.send)
					}
				}
				h.mu.Unlock()
			}
		}
	}
}
