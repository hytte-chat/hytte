package ws

import (
	"log"

	"hyttechat.com/hytte/internal/chat"
)

// Live updates for admin actions (Phase 10). Safe to call from any goroutine.

// Broadcast sends an event to every connected browser.
func (h *Hub) Broadcast(v any) { h.send(v, nil) }

// SendUsers sends an event to every open tab of the given users.
func (h *Hub) SendUsers(ids []int64, v any) {
	if len(ids) == 0 {
		return
	}
	to := make(map[int64]bool, len(ids))
	for _, id := range ids {
		to[id] = true
	}
	h.send(v, to)
}

// ChannelUpdated sends a channel's new state (renamed, restored) to its members.
func (h *Hub) ChannelUpdated(ch chat.Channel) {
	h.send(channelEvent(ch), audience(ch))
	h.KeysChanged(ch)
}

// ChannelRemoved tells a channel's members it's gone (archived, deleted).
func (h *Hub) ChannelRemoved(ch chat.Channel) {
	h.CloseHuddle(ch, "This channel was archived or deleted")
	h.send(removedEvent(ch.ID), audience(ch))
}

// MessageRemoved tells a channel's members a message was deleted.
func (h *Hub) MessageRemoved(m chat.Message, root *chat.Message, ch chat.Channel) {
	if ch.ID == 0 {
		return
	}
	h.send(deleteEvent(m), audience(ch))
	if root != nil {
		h.send(event("chatThread", *root), audience(ch))
	}
}

// AccountRemoved closes a disabled or deleted user's sockets and announces
// their new state; dms are the conversations deleted with the account and
// left the channels they were taken out of.
func (h *Hub) AccountRemoved(userID int64, dms []chat.Channel, left []chat.Channel) {
	h.DisconnectUser(userID)
	for _, ch := range dms {
		h.ChannelRemoved(ch)
	}
	for _, ch := range left {
		h.send(channelEvent(ch), audience(ch))
		h.KeysChanged(ch)
	}
	h.UserChanged(userID)
}

func removedEvent(id int64) any {
	return struct {
		Type string `json:"type"`
		ID   int64  `json:"id"`
	}{"channelRemoved", id}
}

func deleteEvent(m chat.Message) any {
	return struct {
		Type    string `json:"type"`
		ID      int    `json:"id"`
		Channel int64  `json:"channel"`
		Parent  int    `json:"parent,omitempty"`
	}{"chatDelete", m.ID, m.Channel, m.Parent}
}

// ReportsChanged sends admins the number of open reports.
func (h *Hub) ReportsChanged() {
	n, err := h.chat.OpenReports()
	if err != nil {
		log.Printf("Counting reports: %v", err)
		return
	}
	ids, err := h.chat.AdminIDs()
	if err != nil {
		log.Printf("Listing admins: %v", err)
		return
	}
	h.SendUsers(ids, struct {
		Type  string `json:"type"`
		Count int    `json:"count"`
	}{"reports", n})
}
