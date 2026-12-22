package ws

import (
	"encoding/json"
	"log"
	"sync"

	"hyttechat.com/hytte/internal/chat"
	"hyttechat.com/hytte/internal/db"
)

// Presence states, per user across all their open tabs.
const (
	StatusActive    = "active"
	StatusAway      = "away"
	StatusOffline   = "offline"
	maxConnsPerUser = 10 // HYT-08b
)

// Hub maintains the set of active clients and routes events to them. All
// client and presence state is changed only inside Run.
type Hub struct {
	clients           map[*Client]bool
	broadcast         chan outbound
	register          chan *Client
	unregister        chan *Client
	direct            chan directMsg
	disconnectUser    chan int64
	disconnectSession chan string
	setActive         chan activeChange
	stop              chan struct{}
	done              chan struct{}
	closeOnce         sync.Once
	mu                sync.RWMutex
	// presence is each connected user's last announced status.
	presence map[int64]userPresence
	chat     *chat.Chat
	// giphyKey enables /giphy when non-empty.
	giphyKey string
	limiter  *wsLimiter
	huddles  *huddleRegistry
	// schedMu serializes SendScheduled.
	schedMu sync.Mutex
	// OnPost, when set before Run, learns about every new message (push
	// notifications). It must not block.
	OnPost func(authorID int64, m chat.Message, ch chat.Channel)
	// SignMedia, when set, signs a same-origin short-lived proxy URL for
	// Giphy picker previews so browsers never fetch external images directly.
	SignMedia func(userID int64, rawURL string) string
}

type userPresence struct {
	name   string
	status string
}

// outbound is an event for every client whose user is in to (nil: everyone).
type outbound struct {
	data []byte
	to   map[int64]bool
}

// directMsg is a packet for a single client (e.g. an error only the sender
// should see). It is routed through Run so it can't race with the hub
// closing that client's send channel.
type directMsg struct {
	client *Client
	data   []byte
}

type activeChange struct {
	client *Client
	active bool
}

// NewHub will create a new hub
func NewHub(ch *chat.Chat, giphyKey string) *Hub {
	return &Hub{
		broadcast:         make(chan outbound),
		direct:            make(chan directMsg),
		giphyKey:          giphyKey,
		register:          make(chan *Client),
		unregister:        make(chan *Client),
		disconnectUser:    make(chan int64),
		disconnectSession: make(chan string),
		setActive:         make(chan activeChange),
		stop:              make(chan struct{}),
		done:              make(chan struct{}),
		clients:           make(map[*Client]bool),
		presence:          make(map[int64]userPresence),
		chat:              ch,
		limiter:           newWSLimiter(),
		huddles:           newHuddleRegistry(),
	}
}

// DisconnectUser closes every open socket belonging to userID. The browser
// reconnects automatically, and that reconnect goes through requireAuth, so a
// socket whose session was revoked (logout, password change) gets a 401 and
// stays closed, while a still-valid session simply reconnects. Safe to call
// from any goroutine; it blocks only until the hub loop picks it up.
func (h *Hub) DisconnectUser(userID int64) {
	select {
	case h.disconnectUser <- userID:
	case <-h.stop:
	}
}

// DisconnectSession closes only open sockets belonging to a single revoked
// session (identified by db.TokenHash(token)), leaving other devices connected.
func (h *Hub) DisconnectSession(sessionHash string) {
	if sessionHash == "" {
		return
	}
	select {
	case h.disconnectSession <- sessionHash:
	case <-h.stop:
	}
}

// Close shuts down the hub loop and closes every connected WebSocket client.
// Used during graceful in-process server reloads (e.g. Admin UI restore).
func (h *Hub) Close() {
	h.closeOnce.Do(func() {
		close(h.stop)
	})
	<-h.done
}

// Presence returns every connected user's status by username.
func (h *Hub) Presence() map[string]string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := make(map[string]string, len(h.presence))
	for _, p := range h.presence {
		out[p.name] = p.status
	}
	return out
}

// Stats returns the current count of open WebSocket connections and distinct
// connected users (Phase 4.2 /metrics).
func (h *Hub) Stats() (connections int, activeUsers int) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	seen := make(map[int64]struct{}, len(h.clients))
	for c := range h.clients {
		seen[c.UserID] = struct{}{}
	}
	return len(h.clients), len(seen)
}

// UserActive reports whether userID has a tab open that is in use (D8.3:
// push waits while the desktop is active).
func (h *Hub) UserActive(userID int64) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.presence[userID].status == StatusActive
}

// SendUser sends an event to every open tab of userID.
func (h *Hub) SendUser(userID int64, v any) {
	h.send(v, map[int64]bool{userID: true})
}

// BroadcastCustomEmoji announces the updated custom server emoji list to all
// connected clients (Phase 2.3).
func (h *Hub) BroadcastCustomEmoji(list []db.CustomEmoji) {
	if list == nil {
		list = []db.CustomEmoji{}
	}
	h.send(struct {
		Type  string           `json:"type"`
		Emoji []db.CustomEmoji `json:"emoji"`
	}{"customEmoji", list}, nil)
}

// ChannelPruned tells channel members that messages older than cutoffMs were
// removed by the retention sweeper so open clients can drop stale entries from
// their DOM and local IndexedDB search index (Phase 3.3).
func (h *Hub) ChannelPruned(ch chat.Channel, cutoffMs int64) {
	h.send(struct {
		Type     string `json:"type"`
		Channel  int64  `json:"channel"`
		CutoffMs int64  `json:"cutoffMs"`
	}{"channelPruned", ch.ID, cutoffMs}, audience(ch))
}

// send queues an event for the given users (nil: everyone).
func (h *Hub) send(v any, to map[int64]bool) {
	data, err := json.Marshal(v)
	if err != nil {
		log.Printf("Unable to marshal event: %v", err)
		return
	}
	select {
	case h.broadcast <- outbound{data: data, to: to}:
	case <-h.stop:
	}
}

// Run runs the hub
func (h *Hub) Run() {
	defer close(h.done)
	for {
		select {
		case <-h.stop:
			h.mu.Lock()
			var targets []*Client
			for client := range h.clients {
				targets = append(targets, client)
				delete(h.clients, client)
				close(client.send)
			}
			h.presence = make(map[int64]userPresence)
			h.mu.Unlock()
			for _, client := range targets {
				client.close()
			}
			return

		case client := <-h.register:
			h.mu.Lock()
			conns := 0
			for c := range h.clients {
				if c.UserID == client.UserID {
					conns++
				}
			}
			if conns >= maxConnsPerUser {
				h.mu.Unlock()
				client.close()
				continue
			}
			h.clients[client] = true
			h.mu.Unlock()
			h.updatePresence(client.UserID, client.Username)

		case client := <-h.unregister:
			h.drop(client)

		case ch := <-h.setActive:
			h.mu.Lock()
			_, ok := h.clients[ch.client]
			if ok {
				ch.client.active = ch.active
			}
			h.mu.Unlock()
			if ok {
				h.updatePresence(ch.client.UserID, ch.client.Username)
			}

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

		case sh := <-h.disconnectSession:
			h.mu.RLock()
			var targets []*Client
			for client := range h.clients {
				if client.sessionHash == sh {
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

		case out := <-h.broadcast:
			h.deliver(out)
		}
	}
}

// deliver hands out an event; clients too slow to keep up are dropped.
func (h *Hub) deliver(out outbound) {
	var stale []*Client
	h.mu.RLock()
	for client := range h.clients {
		if out.to != nil && !out.to[client.UserID] {
			continue
		}
		select {
		case client.send <- out.data:
		default:
			stale = append(stale, client)
		}
	}
	h.mu.RUnlock()
	for _, client := range stale {
		go client.close() // the browser reconnects and resyncs
		h.drop(client)
	}
}

// drop unregisters a client and announces its user's new status.
func (h *Hub) drop(client *Client) {
	h.mu.Lock()
	_, ok := h.clients[client]
	if ok {
		delete(h.clients, client)
		close(client.send)
	}
	h.mu.Unlock()
	if ok {
		if chID, remaining, left := h.huddles.leave(client); left {
			h.announceHuddleFromLoop(chID, remaining)
		}
		h.updatePresence(client.UserID, client.Username)
	}
}

// updatePresence recomputes a user's status from their clients (active if
// any tab is active, away if all are idle, offline if none is open) and
// announces it to everyone when it changed.
func (h *Hub) updatePresence(uid int64, name string) {
	status := StatusOffline
	h.mu.Lock()
	for c := range h.clients {
		if c.UserID != uid {
			continue
		}
		if c.active {
			status = StatusActive
			break
		}
		status = StatusAway
	}
	prev, had := h.presence[uid]
	changed := !had && status != StatusOffline || had && prev.status != status
	if status == StatusOffline {
		delete(h.presence, uid)
	} else {
		h.presence[uid] = userPresence{name: name, status: status}
	}
	h.mu.Unlock()
	if !changed {
		return
	}
	data, _ := json.Marshal(struct {
		Type   string `json:"type"`
		User   string `json:"user"`
		Status string `json:"status"`
	}{"presence", name, status})
	h.deliver(outbound{data: data})
}

// userState is a user as the browser sees it: name, profile metadata,
// presence and public identity keys (oldest first, the last one current).
type userState struct {
	Name            string           `json:"name"`
	FullName        string           `json:"fullName,omitempty"`
	Nickname        string           `json:"nickname,omitempty"`
	Avatar          string           `json:"avatar,omitempty"`
	StatusEmoji     string           `json:"statusEmoji,omitempty"`
	StatusText      string           `json:"statusText,omitempty"`
	StatusExpiresAt int64            `json:"statusExpiresAt,omitempty"`
	Status          string           `json:"status"`
	Keys            []db.IdentityKey `json:"keys"`
	Admin           bool             `json:"admin,omitempty"`
	Bot             bool             `json:"bot,omitempty"`
	Deleted         bool             `json:"deleted,omitempty"`
}

func toUserState(u db.UserInfo, status string) userState {
	if status == "" {
		status = StatusOffline
	}
	av := ""
	if u.Avatar != "" {
		av = "/avatars/" + u.Avatar
	}
	return userState{
		Name:            u.Name,
		FullName:        u.FullName,
		Nickname:        u.Nickname,
		Avatar:          av,
		StatusEmoji:     u.StatusEmoji,
		StatusText:      u.StatusText,
		StatusExpiresAt: u.StatusExpiresAt,
		Status:          status,
		Keys:            u.Keys,
		Admin:           u.Admin,
		Bot:             u.Bot,
		Deleted:         u.Deleted,
	}
}

// users lists every user with presence; self counts as active (it is
// registered right after its hello is built).
func (h *Hub) users(self string) ([]userState, error) {
	all, err := h.chat.Users()
	if err != nil {
		return nil, err
	}
	presence := h.Presence()
	if self != "" {
		presence[self] = StatusActive
	}
	out := make([]userState, len(all))
	for i, u := range all {
		out[i] = toUserState(u, presence[u.Name])
	}
	return out, nil
}

// online returns the IDs of users with at least one open socket.
func (h *Hub) online() []int64 {
	h.mu.RLock()
	defer h.mu.RUnlock()
	seen := map[int64]bool{}
	var out []int64
	for c := range h.clients {
		if !seen[c.UserID] {
			seen[c.UserID] = true
			out = append(out, c.UserID)
		}
	}
	return out
}

// KeysChanged tells the online members of ch about its keys after they
// changed (new channel, rotation, shared keys, membership): each gets the
// channel keys wrapped for them and the key requests they could fulfil.
func (h *Hub) KeysChanged(ch chat.Channel) {
	for _, uid := range h.online() {
		if !ch.HasMember(uid) {
			continue
		}
		keys, err := h.chat.Keys(uid, ch.ID)
		if err != nil {
			log.Printf("Loading channel keys: %v", err)
			continue
		}
		h.send(struct {
			Type    string          `json:"type"`
			Channel int64           `json:"channel"`
			Keys    []db.WrappedKey `json:"keys"`
		}{"channelKeys", ch.ID, keys}, map[int64]bool{uid: true})
	}
	// Only ch's members can fulfil (or have) requests that changed with it,
	// so only they get a refreshed list (L-6: not every online user).
	h.pushKeyRequests(ch.HasMember)
}

// pushKeyRequests sends online users (those passing only, if set) the key
// requests they can fulfil.
func (h *Hub) pushKeyRequests(only func(int64) bool) {
	for _, uid := range h.online() {
		if only != nil && !only(uid) {
			continue
		}
		reqs, err := h.chat.KeyRequests(uid)
		if err != nil {
			log.Printf("Loading key requests: %v", err)
			continue
		}
		h.send(struct {
			Type     string          `json:"type"`
			Requests []db.KeyRequest `json:"requests"`
		}{"keyRequests", reqs}, map[int64]bool{uid: true})
	}
}

// UserChanged announces a new user or a user's new identity to everyone and
// refreshes key requests (members' browsers then share channel keys with
// the new identity). Safe to call from any goroutine.
func (h *Hub) UserChanged(userID int64) {
	h.announceUser(userID)
	// L-9: a new identity marks the user's keyed channels for rotation;
	// tell members so their clients start the next epoch.
	if chs, err := h.chat.Channels(userID); err == nil {
		for _, ch := range chs {
			if !ch.Rotate {
				continue
			}
			// Re-load without the user's per-user state (unread counts).
			if full, err := h.chat.ChannelByID(ch.ID); err == nil {
				h.send(channelEvent(full), audience(full))
			}
		}
	}
	h.pushKeyRequests(nil)
}

// ProfileChanged announces a user's updated profile/avatar to everyone and
// syncs account preferences across that user's own connected devices.
func (h *Hub) ProfileChanged(userID int64) {
	h.announceUser(userID)
	acc, err := h.chat.Account(userID)
	if err != nil {
		log.Printf("Loading account prefs for %d: %v", userID, err)
		return
	}
	h.send(struct {
		Type         string `json:"type"`
		LinkPreviews bool   `json:"linkPreviews"`
	}{"prefs", acc.LinkPreviews}, map[int64]bool{userID: true})
}

func (h *Hub) announceUser(userID int64) {
	u, err := h.chat.User(userID)
	if err != nil {
		log.Printf("Announcing user %d: %v", userID, err)
		return
	}
	h.send(struct {
		Type string    `json:"type"`
		User userState `json:"user"`
	}{"user", toUserState(u, h.Presence()[u.Name])}, nil)
}
