package ws

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strconv"
	"sync"
	"time"

	"hyttechat.com/hytte/internal/chat"
)

const (
	// MaxHuddlePeers caps full-mesh P2P huddle size per room so browsers don't
	// melt under quadratic WebRTC peer connections.
	MaxHuddlePeers = 12
	// MaxHuddleConnsPerUser caps how many simultaneous devices/tabs a single
	// account can connect to one huddle (e.g. one audio device + one presenter).
	MaxHuddleConnsPerUser = 2
	maxSDPBytes           = 64 << 10 // 64 KiB
	maxICEBytes           = 4 << 10  // 4 KiB
)

// HuddlePeer is one connected browser tab inside a channel's huddle.
type HuddlePeer struct {
	PeerID    string `json:"peerId"`
	User      string `json:"user"`
	Muted     bool   `json:"muted"`
	Cam       bool   `json:"cam"`
	Screen    bool   `json:"screen"`
	Speaking  bool   `json:"speaking"`
	Companion bool   `json:"companion,omitempty"`
	JoinedAt  int64  `json:"joinedAt"`
}

type huddleRoomUpdate struct {
	channelID int64
	peers     []HuddlePeer
}

type replacedHuddleClient struct {
	client    *Client
	channelID int64
}

type huddleEntry struct {
	client *Client
	peer   HuddlePeer
}

// huddleRegistry keeps ephemeral in-memory room state for active audio/video
// huddles. No database persistence is needed: rooms are created on first join
// and deleted automatically when the last participant leaves or disconnects.
type huddleRegistry struct {
	mu     sync.RWMutex
	rooms  map[int64]map[string]*huddleEntry // channelID -> peerID -> entry
	byConn map[*Client]huddleMembership
}

type huddleMembership struct {
	channel int64
	peerID  string
}

func newHuddleRegistry() *huddleRegistry {
	return &huddleRegistry{
		rooms:  map[int64]map[string]*huddleEntry{},
		byConn: map[*Client]huddleMembership{},
	}
}

func newPeerID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func snapshotRoomLocked(room map[string]*huddleEntry) []HuddlePeer {
	if len(room) == 0 {
		return []HuddlePeer{}
	}
	out := make([]HuddlePeer, 0, len(room))
	for _, e := range room {
		out = append(out, e.peer)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].JoinedAt != out[j].JoinedAt {
			return out[i].JoinedAt < out[j].JoinedAt
		}
		return out[i].PeerID < out[j].PeerID
	})
	return out
}

// join places client into channelID's huddle (leaving any previous huddle this
// socket was in). When replaceOther is true, any other active huddle sockets
// belonging to c.UserID are evicted cleanly so the huddle moves to this device.
// Otherwise a single user may hold at most MaxHuddleConnsPerUser connections
// per room (e.g. one audio device + one companion/presenter).
func (r *huddleRegistry) join(c *Client, channelID int64, muted, cam, replaceOther, companion bool) (
	peerID string,
	existing []HuddlePeer,
	updated []HuddlePeer,
	otherUpdates []huddleRoomUpdate,
	replaced []replacedHuddleClient,
	full bool,
	userLimit bool,
) {
	r.mu.Lock()
	defer r.mu.Unlock()

	changedRooms := map[int64]bool{}

	if replaceOther {
		for other, mem := range r.byConn {
			if other == c || other.UserID != c.UserID {
				continue
			}
			delete(r.byConn, other)
			if oldRoom := r.rooms[mem.channel]; oldRoom != nil {
				delete(oldRoom, mem.peerID)
				if len(oldRoom) == 0 {
					delete(r.rooms, mem.channel)
				}
			}
			replaced = append(replaced, replacedHuddleClient{client: other, channelID: mem.channel})
			if mem.channel != channelID {
				changedRooms[mem.channel] = true
			}
		}
	}

	if cur, ok := r.byConn[c]; ok {
		if cur.channel == channelID {
			room := r.rooms[channelID]
			peers := snapshotRoomLocked(room)
			ex := make([]HuddlePeer, 0, len(peers))
			for _, p := range peers {
				if p.PeerID != cur.peerID {
					ex = append(ex, p)
				}
			}
			for chID := range changedRooms {
				otherUpdates = append(otherUpdates, huddleRoomUpdate{channelID: chID, peers: snapshotRoomLocked(r.rooms[chID])})
			}
			return cur.peerID, ex, peers, otherUpdates, replaced, false, false
		}
		// Leave previous room first.
		prevCh := cur.channel
		if oldRoom := r.rooms[prevCh]; oldRoom != nil {
			delete(oldRoom, cur.peerID)
			if len(oldRoom) == 0 {
				delete(r.rooms, prevCh)
			}
		}
		delete(r.byConn, c)
		changedRooms[prevCh] = true
	}

	room := r.rooms[channelID]
	sameUserCount := 0
	for _, e := range room {
		if e.client.UserID == c.UserID {
			sameUserCount++
		}
	}
	if sameUserCount >= MaxHuddleConnsPerUser {
		for chID := range changedRooms {
			otherUpdates = append(otherUpdates, huddleRoomUpdate{channelID: chID, peers: snapshotRoomLocked(r.rooms[chID])})
		}
		return "", nil, nil, otherUpdates, replaced, false, true
	}
	if len(room) >= MaxHuddlePeers {
		for chID := range changedRooms {
			otherUpdates = append(otherUpdates, huddleRoomUpdate{channelID: chID, peers: snapshotRoomLocked(r.rooms[chID])})
		}
		return "", nil, nil, otherUpdates, replaced, true, false
	}
	if sameUserCount > 0 {
		companion = true
	}
	if room == nil {
		room = map[string]*huddleEntry{}
		r.rooms[channelID] = room
	}
	existing = snapshotRoomLocked(room)

	peerID = newPeerID()
	entry := &huddleEntry{
		client: c,
		peer: HuddlePeer{
			PeerID:    peerID,
			User:      c.Username,
			Muted:     muted,
			Cam:       cam,
			Companion: companion,
			JoinedAt:  time.Now().UnixMilli(),
		},
	}
	room[peerID] = entry
	r.byConn[c] = huddleMembership{channel: channelID, peerID: peerID}
	updated = snapshotRoomLocked(room)
	for chID := range changedRooms {
		otherUpdates = append(otherUpdates, huddleRoomUpdate{channelID: chID, peers: snapshotRoomLocked(r.rooms[chID])})
	}
	return peerID, existing, updated, otherUpdates, replaced, false, false
}

// leave removes client from whichever huddle it is currently in.
func (r *huddleRegistry) leave(c *Client) (channelID int64, remaining []HuddlePeer, ok bool) {
	r.mu.Lock()
	defer r.mu.Unlock()

	cur, found := r.byConn[c]
	if !found {
		return 0, nil, false
	}
	delete(r.byConn, c)
	room := r.rooms[cur.channel]
	if room != nil {
		delete(room, cur.peerID)
		if len(room) == 0 {
			delete(r.rooms, cur.channel)
		}
	}
	return cur.channel, snapshotRoomLocked(room), true
}

// evictUser removes all sockets belonging to userID from channelID's huddle
// (e.g. when a member is removed from a private channel).
func (r *huddleRegistry) evictUser(channelID, userID int64) (remaining []HuddlePeer, evicted []*Client) {
	r.mu.Lock()
	defer r.mu.Unlock()

	room := r.rooms[channelID]
	if len(room) == 0 {
		return nil, nil
	}
	for pid, e := range room {
		if e.client.UserID == userID {
			delete(room, pid)
			delete(r.byConn, e.client)
			evicted = append(evicted, e.client)
		}
	}
	if len(evicted) == 0 {
		return nil, nil
	}
	if len(room) == 0 {
		delete(r.rooms, channelID)
	}
	return snapshotRoomLocked(room), evicted
}

// updateMedia updates mute/cam/screen/speaking flags for client in channelID.
func (r *huddleRegistry) updateMedia(c *Client, channelID int64, muted, cam, screen, speaking bool) (peers []HuddlePeer, ok bool) {
	r.mu.Lock()
	defer r.mu.Unlock()

	cur, found := r.byConn[c]
	if !found || cur.channel != channelID {
		return nil, false
	}
	room := r.rooms[channelID]
	entry := room[cur.peerID]
	if entry == nil {
		return nil, false
	}
	entry.peer.Muted = muted
	entry.peer.Cam = cam
	entry.peer.Screen = screen
	entry.peer.Speaking = speaking
	return snapshotRoomLocked(room), true
}

// relayTarget checks that sender c is in channelID and targetPeerID is another
// peer in the exact same room, returning sender's peerID and target's *Client.
func (r *huddleRegistry) relayTarget(c *Client, channelID int64, targetPeerID string) (fromPeerID string, target *Client, ok bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	cur, found := r.byConn[c]
	if !found || cur.channel != channelID || targetPeerID == "" || targetPeerID == cur.peerID {
		return "", nil, false
	}
	room := r.rooms[channelID]
	dst := room[targetPeerID]
	if dst == nil {
		return "", nil, false
	}
	return cur.peerID, dst.client, true
}

// snapshotForChannels returns active huddle participants keyed by string
// channel ID, strictly filtered to the caller's accessible channels (for hello).
func (r *huddleRegistry) snapshotForChannels(channels []chat.Channel) map[string][]HuddlePeer {
	r.mu.RLock()
	defer r.mu.RUnlock()

	if len(r.rooms) == 0 {
		return nil
	}
	var out map[string][]HuddlePeer
	for _, ch := range channels {
		room := r.rooms[ch.ID]
		if len(room) == 0 {
			continue
		}
		if out == nil {
			out = map[string][]HuddlePeer{}
		}
		out[strconv.FormatInt(ch.ID, 10)] = snapshotRoomLocked(room)
	}
	return out
}

func (r *huddleRegistry) closeRoom(channelID int64) []*Client {
	r.mu.Lock()
	defer r.mu.Unlock()

	room := r.rooms[channelID]
	if len(room) == 0 {
		return nil
	}
	evicted := make([]*Client, 0, len(room))
	for _, e := range room {
		evicted = append(evicted, e.client)
		delete(r.byConn, e.client)
	}
	delete(r.rooms, channelID)
	return evicted
}

func (r *huddleRegistry) stats() (rooms, participants int) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	rooms = len(r.rooms)
	for _, room := range r.rooms {
		participants += len(room)
	}
	return rooms, participants
}

func huddleParticipantsEvent(channelID int64, peers []HuddlePeer) any {
	if peers == nil {
		peers = []HuddlePeer{}
	}
	return struct {
		Type    string       `json:"type"`
		Channel int64        `json:"channel"`
		Peers   []HuddlePeer `json:"peers"`
	}{"huddleParticipants", channelID, peers}
}

// announceHuddleFromLoop broadcasts a huddle update directly from Hub.Run
// without re-entering h.broadcast (avoiding deadlock during disconnect drop).
func (h *Hub) announceHuddleFromLoop(channelID int64, peers []HuddlePeer) {
	cha, err := h.chat.ChannelByID(channelID)
	if err != nil {
		return
	}
	data, err := json.Marshal(huddleParticipantsEvent(channelID, peers))
	if err != nil {
		return
	}
	h.deliver(outbound{data: data, to: audience(cha)})
}

// EvictFromHuddle removes userID from channelID's huddle if present and notifies
// remaining members (called when a user is removed/kicked from a private channel).
func (h *Hub) EvictFromHuddle(ch chat.Channel, userID int64) {
	remaining, evicted := h.huddles.evictUser(ch.ID, userID)
	if len(evicted) == 0 {
		return
	}
	for _, c := range evicted {
		c.sendDirect(struct {
			Type    string `json:"type"`
			Channel int64  `json:"channel"`
			Reason  string `json:"reason"`
		}{"huddleKicked", ch.ID, "You were removed from this conversation"})
	}
	h.send(huddleParticipantsEvent(ch.ID, remaining), audience(ch))
}

// CloseHuddle ends an active huddle on ch (e.g. when the channel is archived or
// deleted) and notifies every participant.
func (h *Hub) CloseHuddle(ch chat.Channel, reason string) {
	evicted := h.huddles.closeRoom(ch.ID)
	if len(evicted) == 0 {
		return
	}
	if reason == "" {
		reason = "This conversation is no longer available"
	}
	for _, c := range evicted {
		c.sendDirect(struct {
			Type    string `json:"type"`
			Channel int64  `json:"channel"`
			Reason  string `json:"reason"`
		}{"huddleKicked", ch.ID, reason})
	}
	h.send(huddleParticipantsEvent(ch.ID, nil), audience(ch))
}

// HuddleStats reports the number of active huddle rooms and total participants.
func (h *Hub) HuddleStats() (rooms, participants int) {
	if h == nil || h.huddles == nil {
		return 0, 0
	}
	return h.huddles.stats()
}

func (c *Client) handleHuddlePacket(packet Packet, decode func(any) bool) bool {
	ch := c.hub.chat

	switch packet.Type {
	case "huddleJoin":
		if !c.hub.limiter.allow(c.UserID, "huddleJoin", 20, 6) {
			c.sendError("joining huddles too quickly — slow down")
			return true
		}
		var in struct {
			Channel      int64 `json:"channel"`
			Muted        bool  `json:"muted"`
			Cam          bool  `json:"cam"`
			ReplaceOther bool  `json:"replaceOther"`
			Companion    bool  `json:"companion"`
		}
		if !decode(&in) || in.Channel <= 0 {
			return true
		}
		// Bots cannot join audio/video huddles.
		if flags, err := ch.Flags(c.UserID); err == nil && flags.Bot {
			c.fail("Joining huddle", chat.ErrForbidden)
			return true
		}
		cha, err := ch.Channel(in.Channel, c.UserID)
		if err != nil {
			c.fail("Joining huddle", err)
			return true
		}
		peerID, existing, updated, otherUpdates, replaced, full, userLimit := c.hub.huddles.join(
			c, cha.ID, in.Muted, in.Cam, in.ReplaceOther, in.Companion,
		)
		for _, rep := range replaced {
			rep.client.sendDirect(struct {
				Type    string `json:"type"`
				Channel int64  `json:"channel"`
				Reason  string `json:"reason"`
			}{"huddleKicked", rep.channelID, "Huddle moved to another device"})
		}
		for _, upd := range otherUpdates {
			if prevCha, err := ch.ChannelByID(upd.channelID); err == nil {
				c.hub.send(huddleParticipantsEvent(upd.channelID, upd.peers), audience(prevCha))
			}
		}
		if userLimit {
			c.sendError("you can join a huddle from at most 2 devices at once (move the huddle here to switch devices)")
			return true
		}
		if full {
			c.sendError("this huddle is full (maximum 12 participants)")
			return true
		}
		c.sendDirect(struct {
			Type    string       `json:"type"`
			Channel int64        `json:"channel"`
			PeerID  string       `json:"peerId"`
			Peers   []HuddlePeer `json:"peers"`
		}{"huddleJoined", cha.ID, peerID, existing})
		c.hub.send(huddleParticipantsEvent(cha.ID, updated), audience(cha))
		return true

	case "huddleLeave":
		chID, remaining, ok := c.hub.huddles.leave(c)
		if !ok {
			return true
		}
		if cha, err := ch.ChannelByID(chID); err == nil {
			c.hub.send(huddleParticipantsEvent(chID, remaining), audience(cha))
		}
		return true

	case "huddleMediaState":
		if !c.hub.limiter.allow(c.UserID, "huddleMedia", 120, 20) {
			return true
		}
		var in struct {
			Channel  int64 `json:"channel"`
			Muted    bool  `json:"muted"`
			Cam      bool  `json:"cam"`
			Screen   bool  `json:"screen"`
			Speaking bool  `json:"speaking"`
		}
		if !decode(&in) || in.Channel <= 0 {
			return true
		}
		cha, err := ch.Channel(in.Channel, c.UserID)
		if err != nil {
			return true
		}
		if peers, ok := c.hub.huddles.updateMedia(c, cha.ID, in.Muted, in.Cam, in.Screen, in.Speaking); ok {
			c.hub.send(huddleParticipantsEvent(cha.ID, peers), audience(cha))
		}
		return true

	case "huddleOffer", "huddleAnswer":
		if !c.hub.limiter.allow(c.UserID, "huddleSig", 300, 80) {
			c.sendError("huddle signaling rate limit exceeded")
			return true
		}
		if len(packet.Content) > maxSDPBytes {
			c.sendError("huddle SDP payload too large")
			return true
		}
		var in struct {
			Channel int64           `json:"channel"`
			To      string          `json:"to"`
			SDP     json.RawMessage `json:"sdp"`
		}
		if !decode(&in) || in.Channel <= 0 || in.To == "" || len(in.SDP) == 0 {
			return true
		}
		if _, err := ch.Channel(in.Channel, c.UserID); err != nil {
			return true
		}
		fromPeer, target, ok := c.hub.huddles.relayTarget(c, in.Channel, in.To)
		if !ok {
			return true
		}
		target.sendDirect(struct {
			Type     string          `json:"type"`
			Channel  int64           `json:"channel"`
			From     string          `json:"from"`
			FromUser string          `json:"fromUser"`
			SDP      json.RawMessage `json:"sdp"`
		}{packet.Type, in.Channel, fromPeer, c.Username, in.SDP})
		return true

	case "huddleICE":
		if !c.hub.limiter.allow(c.UserID, "huddleSig", 300, 80) {
			return true
		}
		if len(packet.Content) > maxICEBytes {
			return true
		}
		var in struct {
			Channel   int64           `json:"channel"`
			To        string          `json:"to"`
			Candidate json.RawMessage `json:"candidate"`
		}
		if !decode(&in) || in.Channel <= 0 || in.To == "" || len(in.Candidate) == 0 {
			return true
		}
		if _, err := ch.Channel(in.Channel, c.UserID); err != nil {
			return true
		}
		fromPeer, target, ok := c.hub.huddles.relayTarget(c, in.Channel, in.To)
		if !ok {
			return true
		}
		target.sendDirect(struct {
			Type      string          `json:"type"`
			Channel   int64           `json:"channel"`
			From      string          `json:"from"`
			FromUser  string          `json:"fromUser"`
			Candidate json.RawMessage `json:"candidate"`
		}{"huddleICE", in.Channel, fromPeer, c.Username, in.Candidate})
		return true
	}
	return false
}
