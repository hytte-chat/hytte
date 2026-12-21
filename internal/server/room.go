package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"regexp"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

const (
	maxDisposableRooms        = 256
	maxPeersPerDisposableRoom = 32
	// 8 MiB frame cap holds a 5 MiB raw image after base64 + AES-GCM + JSON overhead.
	maxRoomFrameBytes = 8 << 20
	// Hard per-client queued send budget so a slow reader can never pin unbounded RAM.
	maxRoomClientQueuedBytes = 16 << 20
	// Frames larger than 256 KiB are serialized through a small semaphore and cost
	// extra rate-limit tokens so concurrent image bursts cannot OOM a 1 GB VPS.
	roomLargeFrameThreshold = 256 << 10
	maxRoomConcurrentLarge  = 4
	roomWriteTimeout        = 10 * time.Second
	// maxRoomConnsPerOwner caps one member's (or one guest IP's) open room
	// connections, so a single person can't take all room slots (L-5).
	maxRoomConnsPerOwner = 8
)

var (
	roomIDRE             = regexp.MustCompile(`^[0-9a-f]{32}$`)
	errTooManyRooms      = errors.New("server disposable room limit reached")
	errDisposableRoomCap = errors.New("this disposable room is full")
)

type roomClient struct {
	id          string
	conn        *websocket.Conn
	send        chan []byte
	queuedBytes atomic.Int64
	closeOnce   sync.Once
	closed      bool
}

func (c *roomClient) enqueue(data []byte) bool {
	if c.closed {
		return false
	}
	n := int64(len(data))
	if c.queuedBytes.Add(n) > maxRoomClientQueuedBytes {
		c.queuedBytes.Add(-n)
		return false
	}
	select {
	case c.send <- data:
		return true
	default:
		c.queuedBytes.Add(-n)
		return false
	}
}

func (c *roomClient) closeSend() {
	c.closeOnce.Do(func() {
		c.closed = true
		close(c.send)
	})
}

// roomHub is a purely in-memory blind relay for disposable rooms.
// It stores zero messages in RAM or on disk, never writes to SQLite, and
// automatically deletes a room the instant its last participant disconnects
// or any participant clicks Burn.
type roomHub struct {
	mu       sync.Mutex
	rooms    map[string]map[*roomClient]struct{}
	largeSem chan struct{}
	owners   map[string]int // open connections per member / guest IP
}

func newRoomHub() *roomHub {
	return &roomHub{
		rooms:    make(map[string]map[*roomClient]struct{}),
		largeSem: make(chan struct{}, maxRoomConcurrentLarge),
		owners:   make(map[string]int),
	}
}

// acquireOwner reserves one connection for owner; false at the cap.
func (h *roomHub) acquireOwner(owner string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.owners[owner] >= maxRoomConnsPerOwner {
		return false
	}
	h.owners[owner]++
	return true
}

func (h *roomHub) releaseOwner(owner string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.owners[owner] <= 1 {
		delete(h.owners, owner)
		return
	}
	h.owners[owner]--
}

func newRoomPeerID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func (h *roomHub) join(roomID string, c *roomClient) (int, error) {
	h.mu.Lock()
	room := h.rooms[roomID]
	if room == nil {
		if len(h.rooms) >= maxDisposableRooms {
			h.mu.Unlock()
			return 0, errTooManyRooms
		}
		room = make(map[*roomClient]struct{})
		h.rooms[roomID] = room
	}
	if len(room) >= maxPeersPerDisposableRoom {
		h.mu.Unlock()
		return 0, errDisposableRoomCap
	}
	room[c] = struct{}{}
	count := len(room)

	joinedMsg, _ := json.Marshal(struct {
		Type   string `json:"type"`
		PeerID string `json:"peerId"`
		Count  int    `json:"count"`
	}{"joined", c.id, count})
	peersMsg, _ := json.Marshal(struct {
		Type  string `json:"type"`
		Count int    `json:"count"`
	}{"peers", count})

	c.enqueue(joinedMsg)
	for peer := range room {
		if peer != c {
			peer.enqueue(peersMsg)
		}
	}
	h.mu.Unlock()
	return count, nil
}

func (h *roomHub) leave(roomID string, c *roomClient) {
	h.mu.Lock()
	room := h.rooms[roomID]
	if room == nil {
		h.mu.Unlock()
		return
	}
	if _, ok := room[c]; !ok {
		h.mu.Unlock()
		return
	}
	delete(room, c)
	if len(room) == 0 {
		// Auto-burn: last participant left — wipe the room immediately.
		delete(h.rooms, roomID)
		h.mu.Unlock()
		return
	}
	peersMsg, _ := json.Marshal(struct {
		Type  string `json:"type"`
		Count int    `json:"count"`
	}{"peers", len(room)})
	for peer := range room {
		peer.enqueue(peersMsg)
	}
	h.mu.Unlock()
}

func (h *roomHub) relay(roomID string, from *roomClient, iv, ct string) {
	msg, err := json.Marshal(struct {
		Type string `json:"type"`
		From string `json:"from"`
		TS   int64  `json:"ts"`
		IV   string `json:"iv"`
		CT   string `json:"ct"`
	}{"relay", from.id, time.Now().UnixMilli(), iv, ct})
	if err != nil {
		return
	}

	h.mu.Lock()
	room := h.rooms[roomID]
	for peer := range room {
		if !peer.enqueue(msg) {
			delete(room, peer)
			peer.closeSend()
		}
	}
	if room != nil && len(room) == 0 {
		delete(h.rooms, roomID)
	}
	h.mu.Unlock()
}

func (h *roomHub) burn(roomID string, from *roomClient, iv, ct string) {
	msg, _ := json.Marshal(struct {
		Type string `json:"type"`
		From string `json:"from"`
		TS   int64  `json:"ts"`
		IV   string `json:"iv,omitempty"`
		CT   string `json:"ct,omitempty"`
	}{"burned", from.id, time.Now().UnixMilli(), iv, ct})

	h.mu.Lock()
	room := h.rooms[roomID]
	if room == nil {
		h.mu.Unlock()
		return
	}
	delete(h.rooms, roomID)
	targets := make([]*roomClient, 0, len(room))
	for peer := range room {
		peer.enqueue(msg)
		peer.closeSend()
		targets = append(targets, peer)
	}
	h.mu.Unlock()

	for _, peer := range targets {
		go func(p *roomClient) {
			time.Sleep(150 * time.Millisecond)
			_ = p.conn.Close(websocket.StatusNormalClosure, "room burned")
		}(peer)
	}
}

func (h *roomHub) activeCount() (rooms, peers int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	rooms = len(h.rooms)
	for _, r := range h.rooms {
		peers += len(r)
	}
	return rooms, peers
}

func (h *roomHub) Close() {
	h.mu.Lock()
	var targets []*roomClient
	for id, room := range h.rooms {
		for peer := range room {
			peer.closeSend()
			targets = append(targets, peer)
		}
		delete(h.rooms, id)
	}
	h.mu.Unlock()
	for _, p := range targets {
		_ = p.conn.Close(websocket.StatusGoingAway, "server restarting")
	}
}

type roomPageData struct {
	V         string
	Brand     BrandView
	Username  string
	Disabled  bool
	NeedLogin bool
	Policy    string
}

type roomHandlers struct {
	auth          *authHandlers
	settings      *settingsStore
	brand         *brandStore
	rooms         *roomHub
	tmpl          *template.Template
	staticVersion string
}

func roomRoutes(mux *http.ServeMux, h *roomHandlers) {
	mux.HandleFunc("GET /room", h.page)
	mux.HandleFunc("GET /room/ws", h.serveWS)
}

func (h *roomHandlers) policy() string {
	if h.settings == nil {
		return "members"
	}
	p := h.settings.get().DisposableRooms
	if p == "" {
		return "members"
	}
	return p
}

func (h *roomHandlers) page(w http.ResponseWriter, r *http.Request) {
	pol := h.policy()
	data := roomPageData{
		V:      h.staticVersion,
		Brand:  BrandView{Name: defaultBrandName, Welcome: defaultBrandWelcome},
		Policy: pol,
	}
	if h.brand != nil {
		data.Brand = h.brand.get()
	}

	if pol == "off" {
		data.Disabled = true
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusForbidden)
		_ = h.tmpl.Execute(w, data)
		return
	}

	if h.auth != nil {
		if s, _, ok := h.auth.currentSession(r); ok && !s.IsBot && !h.auth.mfaMissing(s) {
			data.Username = s.Username
		}
	}
	if pol == "members" && data.Username == "" {
		data.NeedLogin = true
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if err := h.tmpl.Execute(w, data); err != nil {
		log.Printf("Room template error: %v", err)
	}
}

func (h *roomHandlers) serveWS(w http.ResponseWriter, r *http.Request) {
	pol := h.policy()
	if pol == "off" {
		http.Error(w, "disposable rooms are disabled", http.StatusForbidden)
		return
	}

	owner := "" // whose connection this is, for the per-owner cap
	if pol == "members" {
		if h.auth == nil {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		s, _, ok := h.auth.currentSession(r)
		if !ok {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if s.IsBot || h.auth.mfaMissing(s) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		owner = fmt.Sprintf("u:%d", s.ID)
	}
	if h.auth != nil && h.auth.limiter != nil {
		if !h.auth.rateLimitIP(w, r, "room-ws", 30, 10) {
			return
		}
		if owner == "" {
			owner = "ip:" + h.auth.limiter.clientIP(r)
		}
	}
	if owner == "" {
		owner = "ip:" + hostOnly(r.RemoteAddr)
	}
	if !h.rooms.acquireOwner(owner) {
		http.Error(w, "too many open disposable rooms", http.StatusTooManyRequests)
		return
	}
	defer h.rooms.releaseOwner(owner)

	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	conn.SetReadLimit(maxRoomFrameBytes)

	// L-10: the room id comes in the first frame, never in the URL, so it
	// doesn't land in proxy or access logs (it is derived from the room
	// password, and a weak password could be guessed from it offline).
	roomID, ok := readRoomJoin(r.Context(), conn)
	if !ok {
		_ = conn.Close(websocket.StatusPolicyViolation, "invalid room id")
		return
	}

	client := &roomClient{
		id:   newRoomPeerID(),
		conn: conn,
		send: make(chan []byte, 32),
	}

	if _, err := h.rooms.join(roomID, client); err != nil {
		_ = conn.Close(websocket.StatusTryAgainLater, err.Error())
		return
	}

	doneWrite := make(chan struct{})
	go func() {
		defer close(doneWrite)
		for payload := range client.send {
			wctx, cancel := context.WithTimeout(context.Background(), roomWriteTimeout)
			err := conn.Write(wctx, websocket.MessageText, payload)
			cancel()
			client.queuedBytes.Add(-int64(len(payload)))
			if err != nil {
				return
			}
		}
	}()

	defer func() {
		h.rooms.leave(roomID, client)
		client.closeSend()
		<-doneWrite
		_ = conn.Close(websocket.StatusNormalClosure, "")
	}()

	// Simple per-connection token bucket (60/min, burst 20) to prevent relay spam.
	tokens := 20.0
	lastTick := time.Now()
	const refillPerSec = 1.0
	const burstMax = 20.0

	for {
		_, raw, err := conn.Read(r.Context())
		if err != nil {
			return
		}
		now := time.Now()
		tokens += now.Sub(lastTick).Seconds() * refillPerSec
		if tokens > burstMax {
			tokens = burstMax
		}
		lastTick = now
		cost := 1.0
		isLarge := len(raw) > roomLargeFrameThreshold
		if isLarge {
			cost = 5.0
		}
		if tokens < cost {
			errMsg, _ := json.Marshal(map[string]string{"type": "error", "error": "sending too quickly — slow down"})
			client.enqueue(errMsg)
			continue
		}
		tokens -= cost

		var pkt struct {
			Type string `json:"type"`
			IV   string `json:"iv"`
			CT   string `json:"ct"`
		}
		if err := json.Unmarshal(raw, &pkt); err != nil {
			continue
		}
		switch pkt.Type {
		case "relay":
			if pkt.IV == "" || pkt.CT == "" || len(pkt.IV) > 64 {
				continue
			}
			if isLarge {
				select {
				case h.rooms.largeSem <- struct{}{}:
					h.rooms.relay(roomID, client, pkt.IV, pkt.CT)
					<-h.rooms.largeSem
				case <-r.Context().Done():
					return
				}
			} else {
				h.rooms.relay(roomID, client, pkt.IV, pkt.CT)
			}
		case "burn":
			h.rooms.burn(roomID, client, pkt.IV, pkt.CT)
			return
		}
	}
}

// roomJoinTimeout bounds how long a new room connection may take to say
// which room it wants.
const roomJoinTimeout = 10 * time.Second

func readRoomJoin(ctx context.Context, conn *websocket.Conn) (string, bool) {
	ctx, cancel := context.WithTimeout(ctx, roomJoinTimeout)
	defer cancel()
	_, raw, err := conn.Read(ctx)
	if err != nil {
		return "", false
	}
	var join struct {
		Type   string `json:"type"`
		RoomID string `json:"roomId"`
	}
	if json.Unmarshal(raw, &join) != nil || join.Type != "join" || !roomIDRE.MatchString(join.RoomID) {
		return "", false
	}
	return join.RoomID, true
}
