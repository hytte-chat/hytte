package ws

import (
	"log"
	"time"

	"hyttechat.com/hytte/internal/chat"
	"hyttechat.com/hytte/internal/db"
)

// Scheduled send (1.3): the sender's tabs keep their list of scheduled
// messages in sync through these events. Nobody else learns about a
// scheduled message until it is posted.

type scheduledListEvent struct {
	Type  string                `json:"type"` // "scheduledList"
	Items []db.ScheduledMessage `json:"items"`
}

type scheduledItemEvent struct {
	Type string              `json:"type"` // "scheduledItem"
	Item db.ScheduledMessage `json:"item"`
}

type scheduledRemovedEvent struct {
	Type    string `json:"type"` // "scheduledRemoved"
	ID      int64  `json:"id"`
	Message int    `json:"message,omitempty"` // the posted message, if it was sent
	Channel int64  `json:"channel,omitempty"`
}

// posted announces a new message (and its updated thread root) to the
// channel and to OnPost.
func (h *Hub) posted(authorID int64, m chat.Message, root *chat.Message, ch chat.Channel) {
	h.send(event("chatMessage", m), audience(ch))
	if root != nil {
		h.send(event("chatThread", *root), audience(ch))
	}
	if h.OnPost != nil {
		h.OnPost(authorID, m, ch)
	}
}

// SendScheduled posts the scheduled messages that are due and tells their
// senders. The server calls it on a timer; it is safe to call concurrently
// (a message is posted once however often it runs).
func (h *Hub) SendScheduled(now time.Time) {
	h.schedMu.Lock()
	defer h.schedMu.Unlock()
	sent, changed, err := h.chat.SendDue(now)
	if err != nil {
		log.Printf("Sending scheduled messages failed: %v", err)
	}
	for _, d := range sent {
		h.posted(d.AuthorID, d.Message, d.Root, d.Channel)
		h.SendUser(d.AuthorID, scheduledRemovedEvent{Type: "scheduledRemoved", ID: d.ScheduledID, Message: d.Message.ID, Channel: d.Channel.ID})
	}
	for _, s := range changed {
		h.SendUser(s.UserID, scheduledItemEvent{Type: "scheduledItem", Item: s})
	}
}

func (c *Client) handleScheduledPacket(packet Packet, decode func(any) bool) bool {
	ch := c.hub.chat
	switch packet.Type {
	case "listScheduled":
		items, err := ch.ListScheduled(c.UserID)
		if err != nil {
			c.fail("Loading scheduled messages", err)
			return true
		}
		c.sendDirect(scheduledListEvent{Type: "scheduledList", Items: items})

	case "scheduleMessage":
		if !c.hub.limiter.allow(c.UserID, "schedule", 30, 10) {
			c.sendError("scheduling messages too quickly — slow down")
			return true
		}
		var in struct {
			Channel int64  `json:"channel"`
			Parent  int    `json:"parent"`
			Content string `json:"content"`
			SendAt  int64  `json:"sendAt"`
		}
		if !decode(&in) || in.Content == "" {
			return true
		}
		s, err := ch.Schedule(c.UserID, in.Channel, in.Parent, in.Content, in.SendAt)
		if err != nil {
			c.failKeyed("Scheduling", in.Channel, err)
			return true
		}
		c.hub.SendUser(c.UserID, scheduledItemEvent{Type: "scheduledItem", Item: s})
		c.hub.sendDueSoon(s)

	case "editScheduled", "rescheduleMessage":
		if !c.hub.limiter.allow(c.UserID, "schedule", 30, 10) {
			c.sendError("changing scheduled messages too quickly — slow down")
			return true
		}
		var in struct {
			ID      int64  `json:"id"`
			Content string `json:"content"`
			SendAt  int64  `json:"sendAt"`
		}
		if !decode(&in) {
			return true
		}
		if packet.Type == "rescheduleMessage" {
			in.Content = ""
		}
		s, err := ch.EditScheduled(c.UserID, in.ID, in.Content, in.SendAt)
		if err != nil {
			c.fail("Changing the scheduled message", err)
			return true
		}
		c.hub.SendUser(c.UserID, scheduledItemEvent{Type: "scheduledItem", Item: s})
		c.hub.sendDueSoon(s)

	case "cancelScheduled":
		var in struct {
			ID int64 `json:"id"`
		}
		if !decode(&in) {
			return true
		}
		if err := ch.CancelScheduled(c.UserID, in.ID); err != nil {
			c.fail("Cancelling the scheduled message", err)
			return true
		}
		c.hub.SendUser(c.UserID, scheduledRemovedEvent{Type: "scheduledRemoved", ID: in.ID})

	default:
		return false
	}
	return true
}

// sendDueSoon posts s right away when its time has already come ("send
// now", or re-encrypted after it was due) instead of waiting for the timer.
func (h *Hub) sendDueSoon(s db.ScheduledMessage) {
	if s.SendAt <= time.Now().UnixMilli() {
		go h.SendScheduled(time.Now())
	}
}
