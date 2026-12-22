package ws

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"time"

	"github.com/coder/websocket"
	"hyttechat.com/hytte/internal/chat"
	"hyttechat.com/hytte/internal/db"
)

const wsReadLimit = 1 << 20 // 1 MiB (HYT-08a)

// typingEvery and presenceEvery throttle noisy broadcast events per client.
const (
	typingEvery   = 2 * time.Second
	presenceEvery = 5 * time.Second
)

// Packet defines a packet struct
type Packet struct {
	Type    string `json:"type"`
	Content json.RawMessage
}

// Conn is the interface for a websocket connection.
type Conn interface {
	Read(ctx context.Context) (websocket.MessageType, []byte, error)
	Close(code websocket.StatusCode, reason string) error
	Write(ctx context.Context, tp websocket.MessageType, data []byte) error
}

// Client is a middleman between the websocket connection and the hub.
type Client struct {
	hub  *Hub
	conn Conn
	send chan []byte
	// UserID and Username are the authenticated identity from the session
	// cookie at upgrade time. Client-sent author fields are never trusted.
	UserID   int64
	Username string

	// active is false while the user is idle (owned by the hub loop).
	active       bool
	lastTyping   time.Time // only touched by readPump
	lastPresence time.Time // only touched by readPump (HYT-08b)
	sessionExp   time.Time // natural session expiry (HYT-16)
	sessionHash  string    // hashed session token for per-device revocation (Phase 3.1)
}

// close terminates the socket. readPump's Read then returns an error, which
// unregisters the client through the hub loop. Called by the hub to force a
// disconnect (e.g. after logout or a password change).
func (c *Client) close() {
	c.conn.Close(websocket.StatusPolicyViolation, "session ended")
}

func (c *Client) readPump() {
	defer func() {
		select {
		case c.hub.unregister <- c:
		case <-c.hub.stop:
		}
		c.conn.Close(websocket.StatusNormalClosure, "")
	}()

	for {
		ctx := context.Background()
		var cancel context.CancelFunc
		if !c.sessionExp.IsZero() {
			if time.Now().After(c.sessionExp) {
				c.conn.Close(websocket.StatusPolicyViolation, "session expired")
				break
			}
			ctx, cancel = context.WithDeadline(ctx, c.sessionExp)
		}
		_, data, err := c.conn.Read(ctx)
		if cancel != nil {
			cancel()
		}
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) {
				c.conn.Close(websocket.StatusPolicyViolation, "session expired")
			}
			break
		}
		var packet Packet
		if err := json.Unmarshal(data, &packet); err != nil {
			continue
		}
		c.dispatchReadPump(packet)
	}
}

// fail reports err to the sender: rule violations verbatim, anything else
// as a generic message (and logged).
func (c *Client) fail(what string, err error) {
	var msg string
	switch {
	case errors.Is(err, chat.ErrForbidden), errors.Is(err, chat.ErrNotEncrypted),
		errors.Is(err, chat.ErrKeyChanged), errors.Is(err, chat.ErrBadReaction),
		errors.Is(err, chat.ErrNotPrivate), errors.Is(err, chat.ErrCantLeave),
		errors.Is(err, db.ErrInvalidChannelName), errors.Is(err, db.ErrChannelExists),
		errors.Is(err, db.ErrGroupSize), errors.Is(err, db.ErrBadKeys),
		errors.Is(err, chat.ErrAdminsOnly), errors.Is(err, db.ErrBadReport),
		errors.Is(err, chat.ErrTooLarge), errors.Is(err, db.ErrPollClosed), errors.Is(err, chat.ErrTooMany), errors.Is(err, chat.ErrBotVote),
		errors.Is(err, db.ErrNotPoll), errors.Is(err, db.ErrBadProfile),
		errors.Is(err, db.ErrBadRetention), errors.Is(err, db.ErrBadPrefs),
		errors.Is(err, db.ErrTooManyScheduled), errors.Is(err, db.ErrBadSendAt),
		errors.Is(err, db.ErrBadGroup), errors.Is(err, db.ErrGroupHandle), errors.Is(err, db.ErrGroupReserved),
		errors.Is(err, db.ErrTooManyGroups), errors.Is(err, db.ErrGroupTooLarge), errors.Is(err, db.ErrGroupForbidden),
		errors.Is(err, chat.ErrBotGroups):
		msg = err.Error()
	case errors.Is(err, db.ErrNotFound):
		msg = what + ": not found"
	default:
		log.Printf("%s failed for %s: %v", what, c.Username, err)
		msg = what + " failed"
	}
	c.sendError(msg)
}

// failKeyed is fail for actions that depend on the channel key: when the key
// changed meanwhile, the sender gets the channel's current state so the
// browser can catch up and retry.
func (c *Client) failKeyed(what string, channelID int64, err error) {
	if errors.Is(err, chat.ErrKeyChanged) && channelID != 0 {
		if cha, err2 := c.hub.chat.Channel(channelID, c.UserID); err2 == nil {
			c.sendDirect(channelEvent(cha))
		}
	}
	c.fail(what, err)
}

func (c *Client) dispatchReadPump(packet Packet) {
	decode := func(v any) bool {
		if err := json.Unmarshal(packet.Content, v); err != nil {
			log.Printf("Error reading %s packet: %v", packet.Type, err)
			return false
		}
		return true
	}
	ch := c.hub.chat

	switch packet.Type {
	case "newMessage":
		if !c.hub.limiter.allow(c.UserID, "msg", 60, 20) {
			c.sendError("sending messages too quickly — slow down")
			return
		}
		var in struct {
			Channel int64  `json:"channel"`
			Parent  int    `json:"parent"`
			Content string `json:"content"`
		}
		if !decode(&in) || in.Content == "" {
			return
		}
		m, root, cha, err := ch.Post(c.UserID, in.Channel, in.Parent, in.Content)
		if err != nil {
			c.failKeyed("Sending", in.Channel, err)
			return
		}
		c.hub.posted(c.UserID, m, root, cha)

	case "editMessage":
		if !c.hub.limiter.allow(c.UserID, "msg", 60, 20) {
			c.sendError("editing messages too quickly — slow down")
			return
		}
		var in struct {
			ID      int    `json:"id"`
			Content string `json:"content"`
		}
		if !decode(&in) {
			return
		}
		m, cha, err := ch.Edit(c.UserID, in.ID, in.Content)
		if err != nil {
			c.failKeyed("Editing", 0, err)
			return
		}
		c.hub.send(event("chatEdit", m), audience(cha))

	case "react":
		if !c.hub.limiter.allow(c.UserID, "react", 120, 30) {
			c.sendError("reacting too quickly — slow down")
			return
		}
		var in struct {
			ID  int    `json:"id"`
			Tag string `json:"tag"`
			Enc string `json:"enc"`
		}
		if !decode(&in) {
			return
		}
		m, cha, err := ch.React(c.UserID, in.ID, in.Tag, in.Enc)
		if err != nil {
			c.fail("Reacting", err)
			return
		}
		c.hub.send(event("chatReaction", m), audience(cha))

	case "delMessage":
		var id int
		if !decode(&id) {
			return
		}
		m, root, cha, err := ch.Delete(c.UserID, id)
		if err != nil {
			c.fail("Deleting", err)
			return
		}
		c.hub.send(deleteEvent(m), audience(cha))
		if root != nil {
			c.hub.send(event("chatThread", *root), audience(cha))
		}
		if m.Pinned {
			if count, err := ch.PinCount(cha.ID); err == nil {
				c.hub.send(struct {
					Type      string `json:"type"`
					Channel   int64  `json:"channel"`
					MessageID int    `json:"messageId"`
					Pinned    bool   `json:"pinned"`
					PinCount  int    `json:"pinCount"`
				}{"channelPin", cha.ID, m.ID, false, count}, audience(cha))
			}
		}

	case "history":
		var in struct {
			Channel int64 `json:"channel"`
			Parent  int   `json:"parent"`
			Before  int   `json:"before"`
			Limit   int   `json:"limit"`
			// Tag "index": the search indexer reading in the background
			// (echoed back so the browser routes the answer to it).
			Tag string `json:"tag"`
		}
		if !decode(&in) {
			return
		}
		history := ch.History
		if in.Tag == "index" {
			history = ch.IndexHistory
		}
		msgs, more, root, err := history(c.UserID, in.Channel, in.Parent, in.Before, in.Limit)
		if err != nil {
			if in.Tag == "index" {
				// Not the user's doing: no error toast. The browser skips it.
				c.sendDirect(struct {
					Type    string `json:"type"`
					Channel int64  `json:"channel"`
					Parent  int    `json:"parent,omitempty"`
					Before  int    `json:"before,omitempty"`
					Tag     string `json:"tag"`
					Failed  bool   `json:"failed"`
				}{"history", in.Channel, in.Parent, in.Before, in.Tag, true})
				return
			}
			c.fail("Loading history", err)
			return
		}
		if msgs == nil {
			msgs = []chat.Message{}
		}
		c.sendDirect(struct {
			Type     string         `json:"type"`
			Channel  int64          `json:"channel"`
			Parent   int            `json:"parent,omitempty"`
			Before   int            `json:"before,omitempty"`
			Messages []chat.Message `json:"messages"`
			More     bool           `json:"more"`
			Root     *chat.Message  `json:"root,omitempty"`
			Tag      string         `json:"tag,omitempty"`
		}{"history", in.Channel, in.Parent, in.Before, msgs, more, root, in.Tag})

	case "typing":
		var in struct {
			Channel int64 `json:"channel"`
			Parent  int   `json:"parent"`
		}
		if !decode(&in) || time.Since(c.lastTyping) < typingEvery {
			return
		}
		cha, err := ch.Channel(in.Channel, c.UserID)
		if err != nil {
			return
		}
		c.lastTyping = time.Now()
		c.hub.send(struct {
			Type    string `json:"type"`
			Channel int64  `json:"channel"`
			Parent  int    `json:"parent,omitempty"`
			User    string `json:"user"`
		}{"typing", in.Channel, in.Parent, c.Username}, audience(cha))

	case "presence":
		var in struct {
			Active bool `json:"active"`
		}
		if decode(&in) && time.Since(c.lastPresence) >= presenceEvery {
			c.lastPresence = time.Now()
			select {
			case c.hub.setActive <- activeChange{c, in.Active}:
			case <-c.hub.stop:
			}
		}

	case "markRead":
		var in struct {
			Channel int64 `json:"channel"`
			ID      int   `json:"id"`
		}
		if decode(&in) {
			if err := ch.MarkRead(c.UserID, in.Channel, in.ID); err != nil && !errors.Is(err, chat.ErrForbidden) {
				log.Printf("markRead: %v", err)
			}
		}

	case "markThreadRead":
		var in struct {
			Channel int64 `json:"channel"`
			ID      int   `json:"id"`
			ReplyID int   `json:"replyId"`
		}
		if decode(&in) {
			if err := ch.MarkThreadRead(c.UserID, in.Channel, in.ID, in.ReplyID); err != nil && !errors.Is(err, chat.ErrForbidden) {
				log.Printf("markThreadRead: %v", err)
			}
		}

	case "follow":
		var in struct {
			ID     int  `json:"id"`
			Follow bool `json:"follow"`
		}
		if !decode(&in) {
			return
		}
		root, cha, err := ch.Follow(c.UserID, in.ID, in.Follow)
		if err != nil {
			c.fail("Following", err)
			return
		}
		c.hub.send(event("chatThread", root), audience(cha))

	case "createChannel":
		if !c.hub.limiter.allow(c.UserID, "createChannel", 10.0/60.0, 5) {
			c.sendError("creating channels too quickly — try again later")
			return
		}
		var in struct {
			Name    string   `json:"name"`
			Private bool     `json:"private"`
			Topic   string   `json:"topic"`
			Members []string `json:"members"`
		}
		if !decode(&in) {
			return
		}
		kind := db.KindChannel
		if in.Private {
			kind = db.KindPrivate
		}
		cha, err := ch.CreateChannel(c.UserID, db.NewChannel{
			Name: in.Name, Kind: kind, Topic: in.Topic,
		}, in.Members)
		if err != nil {
			c.fail("Creating the channel", err)
			return
		}
		c.hub.send(channelEvent(cha), audience(cha))
		c.hub.KeysChanged(cha)
		c.sendDirect(openEvent(cha.ID))

	case "openDM":
		if !c.hub.limiter.allow(c.UserID, "membership", 30, 10) {
			c.sendError("too many changes too quickly — slow down")
			return
		}
		var in struct {
			Users []string `json:"users"`
		}
		if !decode(&in) {
			return
		}
		cha, created, err := ch.OpenDM(c.UserID, in.Users)
		if err != nil {
			c.fail("Opening the conversation", err)
			return
		}
		if created {
			c.hub.send(channelEvent(cha), audience(cha))
			c.hub.KeysChanged(cha)
		}
		c.sendDirect(openEvent(cha.ID))

	case "invite":
		if !c.hub.limiter.allow(c.UserID, "membership", 30, 10) {
			c.sendError("too many changes too quickly — slow down")
			return
		}
		var in struct {
			Channel int64    `json:"channel"`
			Users   []string `json:"users"`
		}
		if !decode(&in) {
			return
		}
		cha, err := ch.Invite(c.UserID, in.Channel, in.Users)
		if err != nil {
			c.fail("Inviting", err)
			return
		}
		c.hub.send(channelEvent(cha), audience(cha))
		c.hub.KeysChanged(cha)

	case "leave":
		if !c.hub.limiter.allow(c.UserID, "membership", 30, 10) {
			c.sendError("too many changes too quickly — slow down")
			return
		}
		var id int64
		if !decode(&id) {
			return
		}
		after, err := ch.Leave(c.UserID, id)
		if err != nil {
			c.fail("Leaving", err)
			return
		}
		c.hub.send(removedEvent(id), map[int64]bool{c.UserID: true})
		c.hub.EvictFromHuddle(after, c.UserID)
		if len(after.MemberIDs()) > 0 {
			// after.Rotate is set: the next member online makes a new key.
			c.hub.send(channelEvent(after), audience(after))
			c.hub.KeysChanged(after)
		}

	case "setTopic":
		if !c.hub.limiter.allow(c.UserID, "chanSettings", 20, 10) {
			c.sendError("too many changes too quickly — slow down")
			return
		}
		var in struct {
			Channel int64  `json:"channel"`
			Topic   string `json:"topic"`
		}
		if !decode(&in) {
			return
		}
		cha, err := ch.SetTopic(c.UserID, in.Channel, in.Topic)
		if err != nil {
			c.fail("Changing the topic", err)
			return
		}
		c.hub.send(channelEvent(cha), audience(cha))

	case "setRetention":
		if !c.hub.limiter.allow(c.UserID, "chanSettings", 20, 10) {
			c.sendError("too many changes too quickly — slow down")
			return
		}
		var in struct {
			Channel int64 `json:"channel"`
			Seconds int64 `json:"seconds"`
		}
		if !decode(&in) {
			return
		}
		cha, err := ch.SetRetention(c.UserID, in.Channel, in.Seconds)
		if err != nil {
			c.fail("Changing message retention", err)
			return
		}
		c.hub.send(channelEvent(cha), audience(cha))

	case "rotateKey":
		if !c.hub.limiter.allow(c.UserID, "keys", 240, 100) {
			c.sendError("too many changes too quickly — slow down")
			return
		}
		// A new key epoch: the first key of a channel, or a new one after a
		// member left. Only the first rotation from an epoch wins.
		var in struct {
			Channel int64           `json:"channel"`
			From    int             `json:"from"`
			Keys    []db.WrappedKey `json:"keys"`
		}
		if !decode(&in) {
			return
		}
		cha, err := ch.Rotate(c.UserID, in.Channel, in.From, in.Keys)
		if err != nil {
			c.failKeyed("Changing the conversation key", in.Channel, err)
			return
		}
		c.hub.send(channelEvent(cha), audience(cha))
		c.hub.KeysChanged(cha)

	case "shareKeys":
		if !c.hub.limiter.allow(c.UserID, "keys", 240, 100) {
			c.sendError("too many changes too quickly — slow down")
			return
		}
		// Channel keys this member wrapped for others who asked for them.
		var in struct {
			Channel int64           `json:"channel"`
			Keys    []db.WrappedKey `json:"keys"`
		}
		if !decode(&in) {
			return
		}
		cha, added, err := ch.ShareKeys(c.UserID, in.Channel, in.Keys)
		if err != nil {
			c.fail("Sharing keys", err)
			return
		}
		if len(added) > 0 {
			c.hub.KeysChanged(cha)
		}

	case "rejectKeyShare":
		if !c.hub.limiter.allow(c.UserID, "keys", 240, 100) {
			c.sendError("too many changes too quickly — slow down")
			return
		}
		// Recipient could not unwrap a poisoned/corrupt key share (HYT-05b).
		var in struct {
			Channel int64 `json:"channel"`
			Epoch   int   `json:"epoch"`
			Sender  int64 `json:"sender"`
		}
		if !decode(&in) {
			return
		}
		cha, rejected, err := ch.RejectKeyShare(c.UserID, in.Channel, in.Epoch, in.Sender)
		if err != nil {
			c.fail("Rejecting key share", err)
			return
		}
		if rejected {
			log.Printf("User %s rejected unwrappable key share from key %d in channel %d epoch %d",
				c.Username, in.Sender, in.Channel, in.Epoch)
			c.hub.KeysChanged(cha)
		}

	case "giphySearch":
		// Used in E2E channels: the client resolves the GIF URL first, then
		// encrypts the resulting markdown itself and sends a normal message.
		if !c.hub.limiter.allow(c.UserID, "giphy", 15, 5) {
			c.sendError("searching GIFs too quickly — slow down")
			return
		}
		var in struct {
			Query string `json:"query"`
		}
		if !decode(&in) {
			return
		}
		go func(q string) {
			items, err := c.giphyList(q)
			if err != nil {
				return
			}
			if c.hub.SignMedia != nil {
				for i := range items {
					items[i].ProxyURL = c.hub.SignMedia(c.UserID, items[i].Preview)
					items[i].FullProxyURL = c.hub.SignMedia(c.UserID, items[i].URL)
				}
			}
			c.sendDirect(struct {
				Type     string      `json:"type"`
				Query    string      `json:"query"`
				URL      string      `json:"url"`
				Markdown string      `json:"markdown"`
				Items    []GiphyItem `json:"items"`
			}{"giphyResult", q, items[0].URL, items[0].Markdown, items})
		}(in.Query)

	case "report":
		// D10.4: the reporter's browser sends the decrypted text it wants
		// admins to see, with a reason.
		if !c.hub.limiter.allow(c.UserID, "report", 10.0/60.0, 5) {
			c.sendError("too many reports — try again later")
			return
		}
		var in struct {
			ID      int    `json:"id"`
			Reason  string `json:"reason"`
			Content string `json:"content"`
		}
		if !decode(&in) {
			return
		}
		if !c.hub.limiter.markReported(c.UserID, in.ID) {
			c.sendError("you already reported this message")
			return
		}
		if _, err := ch.Report(c.UserID, c.Username, in.ID, in.Reason, in.Content); err != nil {
			c.fail("Reporting", err)
			return
		}
		c.sendDirect(struct {
			Type string `json:"type"`
			ID   int    `json:"id"`
		}{"reported", in.ID})
		c.hub.ReportsChanged()

	case "getMessage":
		// Fetches a single encrypted message for inline jump-mark reference
		// previews (Phase 1.1). Uniform "unavailable" hides whether a missing
		// or private message exists.
		if !c.hub.limiter.allow(c.UserID, "getMsg", 120, 40) {
			c.sendDirect(struct {
				Type        string `json:"type"`
				ID          int    `json:"id"`
				Unavailable bool   `json:"unavailable"`
			}{"message", 0, true})
			return
		}
		var in struct {
			ID  int    `json:"id"`
			Tag string `json:"tag"` // echoed, to match concurrent requests (SDK)
		}
		if !decode(&in) || in.ID <= 0 || len(in.Tag) > 32 {
			return
		}
		m, _, err := ch.GetMessage(c.UserID, in.ID)
		if err != nil {
			c.sendDirect(struct {
				Type        string `json:"type"`
				ID          int    `json:"id"`
				Unavailable bool   `json:"unavailable"`
				Tag         string `json:"tag,omitempty"`
			}{"message", in.ID, true, in.Tag})
			return
		}
		c.sendDirect(struct {
			Type    string       `json:"type"`
			ID      int          `json:"id"`
			Message chat.Message `json:"message"`
			Tag     string       `json:"tag,omitempty"`
		}{"message", in.ID, m, in.Tag})

	case "messageContext":
		// Fetches a window of messages around a permalink target (Phase 1.1).
		if !c.hub.limiter.allow(c.UserID, "ctx", 30, 10) {
			c.sendError("jumping too quickly — slow down")
			return
		}
		var in struct {
			ID   int `json:"id"`
			Half int `json:"half"`
		}
		if !decode(&in) || in.ID <= 0 {
			return
		}
		msgs, moreBefore, moreAfter, target, root, cha, err := ch.MessageContext(c.UserID, in.ID, in.Half)
		if err != nil {
			c.sendDirect(struct {
				Type        string `json:"type"`
				Target      int    `json:"target"`
				Unavailable bool   `json:"unavailable"`
			}{"messageContext", in.ID, true})
			return
		}
		if msgs == nil {
			msgs = []chat.Message{}
		}
		c.sendDirect(struct {
			Type       string         `json:"type"`
			Channel    int64          `json:"channel"`
			Parent     int            `json:"parent,omitempty"`
			Target     int            `json:"target"`
			Messages   []chat.Message `json:"messages"`
			MoreBefore bool           `json:"moreBefore"`
			MoreAfter  bool           `json:"moreAfter"`
			Root       *chat.Message  `json:"root,omitempty"`
		}{"messageContext", cha.ID, target.Parent, target.ID, msgs, moreBefore, moreAfter, root})

	case "historyAfter":
		var in struct {
			Channel int64 `json:"channel"`
			Parent  int   `json:"parent"`
			After   int   `json:"after"`
			Limit   int   `json:"limit"`
		}
		if !decode(&in) || in.After <= 0 {
			return
		}
		msgs, more, err := ch.HistoryAfter(c.UserID, in.Channel, in.Parent, in.After, in.Limit)
		if err != nil {
			c.fail("Loading history", err)
			return
		}
		if msgs == nil {
			msgs = []chat.Message{}
		}
		c.sendDirect(struct {
			Type     string         `json:"type"`
			Channel  int64          `json:"channel"`
			Parent   int            `json:"parent,omitempty"`
			After    int            `json:"after"`
			Messages []chat.Message `json:"messages"`
			More     bool           `json:"more"`
		}{"historyAfter", in.Channel, in.Parent, in.After, msgs, more})

	case "pinMessage":
		if !c.hub.limiter.allow(c.UserID, "pin", 30, 10) {
			c.sendError("pinning too quickly — slow down")
			return
		}
		var in struct {
			ID int `json:"id"`
		}
		if !decode(&in) || in.ID <= 0 {
			return
		}
		pin, count, cha, err := ch.PinMessage(c.UserID, in.ID)
		if err != nil {
			c.fail("Pinning", err)
			return
		}
		c.hub.send(struct {
			Type      string `json:"type"`
			Channel   int64  `json:"channel"`
			MessageID int    `json:"messageId"`
			Pinned    bool   `json:"pinned"`
			PinCount  int    `json:"pinCount"`
			PinnedBy  string `json:"pinnedBy,omitempty"`
			PinnedAt  int64  `json:"pinnedAt,omitempty"`
		}{"channelPin", cha.ID, pin.Message.ID, true, count, pin.PinnedBy, pin.PinnedAt}, audience(cha))

	case "unpinMessage":
		if !c.hub.limiter.allow(c.UserID, "pin", 30, 10) {
			c.sendError("unpinning too quickly — slow down")
			return
		}
		var in struct {
			ID int `json:"id"`
		}
		if !decode(&in) || in.ID <= 0 {
			return
		}
		count, cha, err := ch.UnpinMessage(c.UserID, in.ID)
		if err != nil {
			c.fail("Unpinning", err)
			return
		}
		c.hub.send(struct {
			Type      string `json:"type"`
			Channel   int64  `json:"channel"`
			MessageID int    `json:"messageId"`
			Pinned    bool   `json:"pinned"`
			PinCount  int    `json:"pinCount"`
		}{"channelPin", cha.ID, in.ID, false, count}, audience(cha))

	case "listPins":
		var in struct {
			Channel int64 `json:"channel"`
		}
		if !decode(&in) || in.Channel <= 0 {
			return
		}
		pins, err := ch.ListPins(c.UserID, in.Channel)
		if err != nil {
			c.fail("Loading pins", err)
			return
		}
		if pins == nil {
			pins = []db.Pin{}
		}
		c.sendDirect(struct {
			Type    string   `json:"type"`
			Channel int64    `json:"channel"`
			Pins    []db.Pin `json:"pins"`
		}{"pins", in.Channel, pins})

	case "addBookmark":
		if !c.hub.limiter.allow(c.UserID, "bookmark", 60, 20) {
			c.sendError("saving messages too quickly — slow down")
			return
		}
		var in struct {
			ID int `json:"id"`
		}
		if !decode(&in) || in.ID <= 0 {
			return
		}
		if _, err := ch.AddBookmark(c.UserID, in.ID); err != nil {
			c.fail("Saving", err)
			return
		}
		c.hub.SendUser(c.UserID, struct {
			Type  string `json:"type"`
			ID    int    `json:"id"`
			Saved bool   `json:"saved"`
		}{"bookmark", in.ID, true})

	case "removeBookmark":
		var in struct {
			ID int `json:"id"`
		}
		if !decode(&in) || in.ID <= 0 {
			return
		}
		if err := ch.RemoveBookmark(c.UserID, in.ID); err != nil {
			c.fail("Removing bookmark", err)
			return
		}
		c.hub.SendUser(c.UserID, struct {
			Type  string `json:"type"`
			ID    int    `json:"id"`
			Saved bool   `json:"saved"`
		}{"bookmark", in.ID, false})

	case "listBookmarks":
		bms, err := ch.ListBookmarks(c.UserID)
		if err != nil {
			c.fail("Loading saved messages", err)
			return
		}
		if bms == nil {
			bms = []db.Bookmark{}
		}
		c.sendDirect(struct {
			Type      string        `json:"type"`
			Bookmarks []db.Bookmark `json:"bookmarks"`
		}{"bookmarks", bms})

	case "listActivity":
		threads, err := ch.UnreadThreads(c.UserID, 50)
		if err != nil {
			c.fail("Loading activity", err)
			return
		}
		if threads == nil {
			threads = []chat.Message{}
		}
		c.sendDirect(struct {
			Type    string         `json:"type"`
			Threads []chat.Message `json:"threads"`
		}{"activity", threads})

	case "createPoll":
		if !c.hub.limiter.allow(c.UserID, "msg", 60, 20) {
			c.sendError("sending messages too quickly — slow down")
			return
		}
		var in struct {
			Channel   int64  `json:"channel"`
			Parent    int    `json:"parent"`
			Content   string `json:"content"`
			Multi     bool   `json:"multi"`
			Anonymous bool   `json:"anonymous"`
			ClosesAt  int64  `json:"closesAt"`
		}
		if !decode(&in) || in.Content == "" {
			return
		}
		m, root, cha, err := ch.CreatePoll(c.UserID, in.Channel, in.Parent, in.Content, in.Multi, in.Anonymous, in.ClosesAt)
		if err != nil {
			c.failKeyed("Creating poll", in.Channel, err)
			return
		}
		c.hub.posted(c.UserID, m, root, cha)

	case "votePoll":
		if !c.hub.limiter.allow(c.UserID, "react", 120, 30) {
			c.sendError("voting too quickly — slow down")
			return
		}
		var in struct {
			ID  int    `json:"id"`
			Tag string `json:"tag"`
		}
		if !decode(&in) || in.ID <= 0 {
			return
		}
		pubState, userState, cha, err := ch.VotePoll(c.UserID, in.ID, in.Tag)
		if err != nil {
			c.fail("Voting", err)
			return
		}
		c.hub.send(struct {
			Type    string        `json:"type"`
			Channel int64         `json:"channel"`
			ID      int           `json:"id"`
			Poll    *db.PollState `json:"poll"`
		}{"pollUpdate", cha.ID, in.ID, pubState}, audience(cha))
		c.hub.SendUser(c.UserID, struct {
			Type   string   `json:"type"`
			ID     int      `json:"id"`
			MyTags []string `json:"myTags"`
		}{"pollMyVotes", in.ID, userState.MyTags})

	case "closePoll":
		var in struct {
			ID int `json:"id"`
		}
		if !decode(&in) || in.ID <= 0 {
			return
		}
		pubState, cha, err := ch.ClosePoll(c.UserID, in.ID)
		if err != nil {
			c.fail("Closing poll", err)
			return
		}
		c.hub.send(struct {
			Type    string        `json:"type"`
			Channel int64         `json:"channel"`
			ID      int           `json:"id"`
			Poll    *db.PollState `json:"poll"`
		}{"pollUpdate", cha.ID, in.ID, pubState}, audience(cha))

	case "setStatus":
		if !c.hub.limiter.allow(c.UserID, "status", 30, 10) {
			c.sendError("updating status too quickly — slow down")
			return
		}
		var in struct {
			Emoji     string `json:"emoji"`
			Text      string `json:"text"`
			ExpiresAt int64  `json:"expiresAt"`
		}
		if !decode(&in) {
			return
		}
		st, err := ch.SetStatus(c.UserID, in.Emoji, in.Text, in.ExpiresAt)
		if err != nil {
			c.fail("Updating status", err)
			return
		}
		c.hub.send(struct {
			Type            string `json:"type"`
			User            string `json:"user"`
			StatusEmoji     string `json:"statusEmoji,omitempty"`
			StatusText      string `json:"statusText,omitempty"`
			StatusExpiresAt int64  `json:"statusExpiresAt,omitempty"`
		}{"userStatus", c.Username, st.Emoji, st.Text, st.ExpiresAt}, nil)

	case "getPrefs":
		p, err := ch.Prefs(c.UserID)
		if err != nil {
			c.fail("Loading preferences", err)
			return
		}
		c.sendDirect(prefsEvent{Type: "prefs", Data: p.Data, Version: p.Version})

	case "setPrefs":
		if !c.hub.limiter.allow(c.UserID, "prefs", 60, 20) {
			c.sendError("saving preferences too quickly — slow down")
			return
		}
		var in struct {
			Data    string `json:"data"`
			Version int64  `json:"version"`
			RID     string `json:"rid"`
		}
		if !decode(&in) {
			return
		}
		if len(in.RID) > 64 {
			in.RID = ""
		}
		p, err := ch.SetPrefs(c.UserID, in.Data, in.Version)
		if errors.Is(err, db.ErrPrefsConflict) {
			c.sendDirect(prefsEvent{Type: "prefsConflict", Data: p.Data, Version: p.Version, RID: in.RID})
			return
		}
		if err != nil {
			c.fail("Saving preferences", err)
			return
		}
		// Every tab of this user, this one included (it confirms by rid).
		c.hub.SendUser(c.UserID, prefsEvent{Type: "prefs", Data: p.Data, Version: p.Version, RID: in.RID})

	default:
		if c.handleScheduledPacket(packet, decode) {
			return
		}
		if c.handleGroupPacket(packet.Type, decode) {
			return
		}
		if c.handleBotPacket(packet.Type, decode) {
			return
		}
		if c.handleHuddlePacket(packet, decode) {
			return
		}
		log.Printf("Unknown websocket event type: %s", packet.Type)
	}
}

// audience is who receives a channel's events: its authorized members
// (for public channels loaded from DB, all human users plus invited bots).
func audience(ch chat.Channel) map[int64]bool {
	ids := ch.MemberIDs()
	if ch.Public() && len(ids) == 0 {
		return nil
	}
	to := make(map[int64]bool, len(ids))
	for _, id := range ids {
		to[id] = true
	}
	return to
}

func event(typ string, m chat.Message) any {
	return struct {
		Type string `json:"type"`
		chat.Message
	}{typ, m}
}

func channelEvent(ch chat.Channel) any {
	return struct {
		Type    string       `json:"type"`
		Channel chat.Channel `json:"channel"`
	}{"channel", ch}
}

func openEvent(id int64) any {
	return struct {
		Type string `json:"type"`
		ID   int64  `json:"id"`
	}{"openChannel", id}
}

// giphyList resolves a /giphy query into a set of matching GIFs for the picker.
func (c *Client) giphyList(query string) ([]GiphyItem, error) {
	if c.hub.giphyKey == "" {
		c.sendError("Giphy is not enabled on this server")
		return nil, errNoGif
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	items, err := fetchGiphyResults(ctx, c.hub.giphyKey, query, defaultGiphyNum)
	if err != nil {
		if !errors.Is(err, errNoGif) {
			log.Printf("Giphy lookup for %q failed: %v", query, err)
		}
		c.sendError("Giphy: " + err.Error())
		return nil, err
	}
	return items, nil
}

// sendError shows an error toast to this client only.
func (c *Client) sendError(message string) {
	c.sendDirect(struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	}{"chatError", message})
}

func (c *Client) sendDirect(v any) {
	data, err := json.Marshal(v)
	if err != nil {
		log.Printf("Unable to marshal direct message: %v", err)
		return
	}
	select {
	case c.hub.direct <- directMsg{client: c, data: data}:
	case <-c.hub.stop:
	}
}

func (c *Client) writePump() {
	for sendPacket := range c.send {
		err := c.conn.Write(context.Background(), websocket.MessageText, sendPacket)
		if err != nil {
			log.Printf("Failed to write to ws: %v", err)
			break
		}
	}
}

// hello is the first event on every connection: who you are, the
// conversations you can see (with unread counts), everyone's public keys and
// presence, the channel keys wrapped for you, and key requests you can fulfil.
func (c *Client) hello() ([]byte, error) {
	ch := c.hub.chat
	channels, err := ch.Channels(c.UserID)
	if err != nil {
		return nil, err
	}
	users, err := c.hub.users(c.Username)
	if err != nil {
		return nil, err
	}
	keys, err := ch.Keys(c.UserID, 0)
	if err != nil {
		return nil, err
	}
	requests, err := ch.KeyRequests(c.UserID)
	if err != nil {
		return nil, err
	}
	account, err := ch.Account(c.UserID)
	if err != nil {
		return nil, err
	}
	if channels == nil {
		channels = []chat.Channel{}
	}
	flags, err := ch.Flags(c.UserID)
	if err != nil {
		return nil, err
	}
	settings, err := ch.Settings()
	if err != nil {
		return nil, err
	}
	reports := 0
	if flags.Admin {
		if reports, err = ch.OpenReports(); err != nil {
			return nil, err
		}
	}
	bookmarks, err := ch.BookmarkedIDs(c.UserID)
	if err != nil {
		return nil, err
	}
	customEmoji, err := ch.ListCustomEmoji()
	if err != nil {
		return nil, err
	}
	groups, err := ch.Groups()
	if err != nil {
		return nil, err
	}
	botCommands, err := ch.BotCommands()
	if err != nil {
		return nil, err
	}
	return json.Marshal(struct {
		Type         string                     `json:"type"`
		Me           string                     `json:"me"`
		MeKey        int64                      `json:"meKey"`
		Recovery     bool                       `json:"hasRecovery"`
		LinkPreviews bool                       `json:"linkPreviews"`
		PageSize     int                        `json:"pageSize"`
		MaxGroup     int                        `json:"maxGroup"`
		Channels     []chat.Channel             `json:"channels"`
		Users        []userState                `json:"users"`
		Keys         []db.WrappedKey            `json:"keys"`
		Requests     []db.KeyRequest            `json:"requests"`
		Admin        bool                       `json:"admin"`
		Settings     policy                     `json:"settings"`
		Reports      int                        `json:"reports,omitempty"`
		Bookmarks    []int                      `json:"bookmarks,omitempty"`
		CustomEmoji  []db.CustomEmoji           `json:"customEmoji,omitempty"`
		Huddles      map[string][]HuddlePeer    `json:"huddles,omitempty"`
		Groups       []db.Group                 `json:"groups"`
		BotCommands  map[string][]db.BotCommand `json:"botCommands"`
	}{"hello", c.Username, account.KeyID, account.HasRecovery, account.LinkPreviews, 50, db.MaxGroup, channels, users, keys,
		requests, flags.Admin, policyOf(settings), reports, bookmarks, customEmoji, c.hub.huddles.snapshotForChannels(channels), groups, botCommands})
}

// ServeWS will handle the socket connections for an authenticated user.
func ServeWS(hub *Hub, w http.ResponseWriter, r *http.Request, userID int64, username string, sessionExp time.Time, sessionHash string) bool {
	// Default AcceptOptions enforce a same-origin check. Since the connection
	// is authenticated by cookie, allowing any origin would let other sites
	// open a socket as the logged-in user.
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		log.Printf("Failed to upgrade ws: %v", err)
		return false
	}
	conn.SetReadLimit(wsReadLimit)

	client := &Client{
		hub:         hub,
		conn:        conn,
		send:        make(chan []byte, 1024),
		UserID:      userID,
		Username:    username,
		active:      true,
		sessionExp:  sessionExp,
		sessionHash: sessionHash,
	}
	// hello goes into the buffer before the client is registered, so it is
	// always the first event the browser sees.
	hello, err := client.hello()
	if err != nil {
		log.Printf("Building hello for %s: %v", username, err)
		conn.Close(websocket.StatusInternalError, "internal error")
		return false
	}
	client.send <- hello
	select {
	case client.hub.register <- client:
	case <-client.hub.stop:
		conn.Close(websocket.StatusGoingAway, "server restarting")
		return false
	}

	go client.writePump()
	go client.readPump()

	return true
}

// policy is the part of the server settings every browser follows: who may
// create channels and whose @channel/@all/@here notify (Phase 10).
type policy struct {
	ChannelCreation string `json:"channelCreation"`
	Broadcast       string `json:"broadcast"`
	Pinning         string `json:"pinning"`
	CustomEmoji     string `json:"customEmoji"`
	DisposableRooms string `json:"disposableRooms"`
	Groups          string `json:"groups"`
}

func policyOf(s db.ServerSettings) policy {
	return policy{
		ChannelCreation: s.ChannelCreation,
		Broadcast:       s.Broadcast,
		Pinning:         s.Pinning,
		CustomEmoji:     s.CustomEmoji,
		DisposableRooms: s.DisposableRooms,
		Groups:          s.Groups,
	}
}

// PolicyEvent is the "settings" event sent when the policy changes.
func PolicyEvent(s db.ServerSettings) any {
	return struct {
		Type     string `json:"type"`
		Settings policy `json:"settings"`
	}{"settings", policyOf(s)}
}

// prefsEvent carries a user's sealed preferences (only ever to that user).
type prefsEvent struct {
	Type    string `json:"type"`
	Data    string `json:"data"`
	Version int64  `json:"version"`
	RID     string `json:"rid,omitempty"`
}
