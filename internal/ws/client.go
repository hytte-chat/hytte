package ws

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/coder/websocket"
	"hyttechat.com/hytte/internal/chat"
	"hyttechat.com/hytte/internal/db"
)

const wsReadLimit = 16 << 20 // 16 MiB

const maxReactionEmojiLen = 32

// typingEvery throttles typing events per client.
const typingEvery = 2 * time.Second

func validReactionEmoji(s string) bool {
	if s == "" || len(s) > maxReactionEmojiLen || !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		switch {
		case r < 0x80:
			if !(r >= '0' && r <= '9') && r != '#' && r != '*' {
				return false
			}
		case unicode.IsControl(r):
			return false
		}
	}
	return true
}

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
	// E2EDefault tells the browser to propose encryption for new channels.
	E2EDefault bool

	// active is false while the user is idle (owned by the hub loop).
	active     bool
	lastTyping time.Time // only touched by readPump
}

// close terminates the socket. readPump's Read then returns an error, which
// unregisters the client through the hub loop. Called by the hub to force a
// disconnect (e.g. after logout or a password change).
func (c *Client) close() {
	c.conn.Close(websocket.StatusPolicyViolation, "session ended")
}

func (c *Client) readPump() {
	defer func() {
		c.hub.unregister <- c
		c.conn.Close(websocket.StatusNormalClosure, "")
	}()

	for {
		_, data, err := c.conn.Read(context.Background())
		if err != nil {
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
	case errors.Is(err, chat.ErrForbidden), errors.Is(err, chat.ErrNeedsEncryption),
		errors.Is(err, chat.ErrNotPrivate), errors.Is(err, chat.ErrCantLeave),
		errors.Is(err, db.ErrInvalidChannelName), errors.Is(err, db.ErrChannelExists),
		errors.Is(err, db.ErrGroupSize), errors.Is(err, db.ErrBadE2E):
		msg = err.Error()
	case errors.Is(err, db.ErrNotFound):
		msg = what + ": not found"
	default:
		log.Printf("%s failed for %s: %v", what, c.Username, err)
		msg = what + " failed"
	}
	c.sendError(msg)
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
		var in struct {
			Channel int64  `json:"channel"`
			Parent  int    `json:"parent"`
			Content string `json:"content"`
		}
		if !decode(&in) || in.Content == "" {
			return
		}
		if query, ok := parseGiphyCommand(in.Content); ok {
			gif, err := c.giphy(query)
			if err != nil {
				return
			}
			in.Content = giphyMarkdown(query, gif)
		}
		m, root, cha, err := ch.Post(c.UserID, in.Channel, in.Parent, in.Content)
		if err != nil {
			c.fail("Sending", err)
			return
		}
		c.hub.send(event("chatMessage", m), audience(cha))
		if root != nil {
			c.hub.send(event("chatThread", *root), audience(cha))
		}

	case "editMessage":
		var in struct {
			ID      int    `json:"id"`
			Content string `json:"content"`
		}
		if !decode(&in) {
			return
		}
		m, cha, err := ch.Edit(c.UserID, in.ID, in.Content)
		if err != nil {
			c.fail("Editing", err)
			return
		}
		c.hub.send(event("chatEdit", m), audience(cha))

	case "react":
		var in struct {
			ID    int    `json:"id"`
			Emoji string `json:"emoji"`
		}
		if !decode(&in) {
			return
		}
		if !validReactionEmoji(in.Emoji) {
			log.Printf("Ignoring reaction with invalid emoji (len %d)", len(in.Emoji))
			return
		}
		m, cha, err := ch.React(c.UserID, in.ID, in.Emoji)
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
		c.hub.send(struct {
			Type    string `json:"type"`
			ID      int    `json:"id"`
			Channel int64  `json:"channel"`
			Parent  int    `json:"parent,omitempty"`
		}{"chatDelete", m.ID, m.Channel, m.Parent}, audience(cha))
		if root != nil {
			c.hub.send(event("chatThread", *root), audience(cha))
		}

	case "history":
		var in struct {
			Channel int64 `json:"channel"`
			Parent  int   `json:"parent"`
			Before  int   `json:"before"`
			Limit   int   `json:"limit"`
		}
		if !decode(&in) {
			return
		}
		msgs, more, root, err := ch.History(c.UserID, in.Channel, in.Parent, in.Before, in.Limit)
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
			Before   int            `json:"before,omitempty"`
			Messages []chat.Message `json:"messages"`
			More     bool           `json:"more"`
			Root     *chat.Message  `json:"root,omitempty"`
		}{"history", in.Channel, in.Parent, in.Before, msgs, more, root})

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
		if decode(&in) {
			c.hub.setActive <- activeChange{c, in.Active}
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
		var in struct {
			Name    string   `json:"name"`
			Private bool     `json:"private"`
			Topic   string   `json:"topic"`
			E2E     bool     `json:"e2e"`
			Salt    string   `json:"salt"`
			Check   string   `json:"check"`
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
			Name: in.Name, Kind: kind, Topic: in.Topic, E2E: in.E2E, Salt: in.Salt, Check: in.Check,
		}, in.Members)
		if err != nil {
			c.fail("Creating the channel", err)
			return
		}
		c.hub.send(channelEvent(cha), audience(cha))
		c.sendDirect(openEvent(cha.ID))

	case "openDM":
		var in struct {
			Users []string `json:"users"`
			E2E   bool     `json:"e2e"`
			Salt  string   `json:"salt"`
			Check string   `json:"check"`
		}
		if !decode(&in) {
			return
		}
		cha, created, err := ch.OpenDM(c.UserID, in.Users, in.E2E, in.Salt, in.Check)
		if err != nil {
			c.fail("Opening the conversation", err)
			return
		}
		if created {
			c.hub.send(channelEvent(cha), audience(cha))
		}
		c.sendDirect(openEvent(cha.ID))

	case "invite":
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

	case "leave":
		var id int64
		if !decode(&id) {
			return
		}
		after, err := ch.Leave(c.UserID, id)
		if err != nil {
			c.fail("Leaving", err)
			return
		}
		c.hub.send(struct {
			Type string `json:"type"`
			ID   int64  `json:"id"`
		}{"channelRemoved", id}, map[int64]bool{c.UserID: true})
		if len(after.MemberIDs()) > 0 {
			c.hub.send(channelEvent(after), audience(after))
		}

	case "setTopic":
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

	case "setChannelCheck":
		var in struct {
			Channel int64  `json:"channel"`
			Check   string `json:"check"`
		}
		if !decode(&in) {
			return
		}
		cha, err := ch.SetCheck(c.UserID, in.Channel, in.Check)
		if err != nil {
			if !errors.Is(err, db.ErrNotFound) { // someone else was first: harmless
				c.fail("Saving the channel key check", err)
			}
			return
		}
		c.hub.send(channelEvent(cha), audience(cha))

	case "giphySearch":
		// Used in E2E channels: the client resolves the GIF URL first, then
		// encrypts the resulting markdown itself and sends a normal message.
		var in struct {
			Query string `json:"query"`
		}
		if !decode(&in) {
			return
		}
		gif, err := c.giphy(in.Query)
		if err != nil {
			return
		}
		c.sendDirect(struct {
			Type     string `json:"type"`
			Query    string `json:"query"`
			URL      string `json:"url"`
			Markdown string `json:"markdown"`
		}{"giphyResult", in.Query, gif, giphyMarkdown(in.Query, gif)})

	default:
		log.Printf("Unknown websocket event type: %s", packet.Type)
	}
}

// audience is who receives a channel's events: everyone for a public
// channel, otherwise its members.
func audience(ch chat.Channel) map[int64]bool {
	if ch.Public() {
		return nil
	}
	to := make(map[int64]bool, len(ch.MemberIDs()))
	for _, id := range ch.MemberIDs() {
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

// giphy resolves a /giphy query, reporting failures to the sender only.
func (c *Client) giphy(query string) (string, error) {
	if c.hub.giphyKey == "" {
		c.sendError("Giphy is not enabled on this server")
		return "", errNoGif
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	gif, err := fetchGiphy(ctx, c.hub.giphyKey, query)
	if err != nil {
		if !errors.Is(err, errNoGif) {
			log.Printf("Giphy lookup for %q failed: %v", query, err)
		}
		c.sendError("Giphy: " + err.Error())
		return "", err
	}
	return gif, nil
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
	c.hub.direct <- directMsg{client: c, data: data}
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
// conversations you can see (with unread counts) and who is online.
func (c *Client) hello() ([]byte, error) {
	channels, err := c.hub.chat.Channels(c.UserID)
	if err != nil {
		return nil, err
	}
	names, err := c.hub.chat.Usernames()
	if err != nil {
		return nil, err
	}
	presence := c.hub.Presence()
	presence[c.Username] = StatusActive // registered right after this
	type user struct {
		Name   string `json:"name"`
		Status string `json:"status"`
	}
	users := make([]user, len(names))
	for i, n := range names {
		st := presence[n]
		if st == "" {
			st = StatusOffline
		}
		users[i] = user{n, st}
	}
	if channels == nil {
		channels = []chat.Channel{}
	}
	return json.Marshal(struct {
		Type       string         `json:"type"`
		Me         string         `json:"me"`
		E2EDefault bool           `json:"e2eDefault"`
		PageSize   int            `json:"pageSize"`
		MaxGroup   int            `json:"maxGroup"`
		Channels   []chat.Channel `json:"channels"`
		Users      []user         `json:"users"`
	}{"hello", c.Username, c.E2EDefault, 50, db.MaxGroup, channels, users})
}

// ServeWS will handle the socket connections for an authenticated user.
func ServeWS(hub *Hub, w http.ResponseWriter, r *http.Request, userID int64, username string, e2eDefault bool) bool {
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
		hub:        hub,
		conn:       conn,
		send:       make(chan []byte, 1024),
		UserID:     userID,
		Username:   username,
		E2EDefault: e2eDefault,
		active:     true,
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
	client.hub.register <- client

	go client.writePump()
	go client.readPump()

	return true
}
