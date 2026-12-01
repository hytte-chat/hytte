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
	"github.com/patrickhener/hytte/internal/chat"
)

const wsReadLimit = 16 << 20 // 16 MiB

const maxReactionEmojiLen = 32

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

func (c *Client) dispatchReadPump(packet Packet) {
	switch packet.Type {
	case "newMessage":
		var in struct {
			Content string `json:"content"`
		}
		if err := json.Unmarshal(packet.Content, &in); err != nil {
			log.Printf("Error reading json packet: %v", err)
			return
		}
		if in.Content == "" {
			return
		}
		if query, ok := parseGiphyCommand(in.Content); ok {
			gif, err := c.giphy(query)
			if err != nil {
				return
			}
			in.Content = giphyMarkdown(query, gif)
		}
		msg, err := c.hub.chat.AddEntry(c.UserID, in.Content)
		if err != nil {
			log.Printf("Error creating chat message: %v", err)
			return
		}
		c.broadcastChatMessage(msg)

	case "editMessage":
		var in struct {
			ID      int    `json:"id"`
			Content string `json:"content"`
		}
		if err := json.Unmarshal(packet.Content, &in); err != nil {
			log.Printf("Error reading json packet: %v", err)
			return
		}
		msg, err := c.hub.chat.EditEntry(in.ID, c.UserID, in.Content)
		if err != nil {
			log.Printf("Error editing chat message with id %d: %v", in.ID, err)
			c.sendError("You can only edit your own messages")
			return
		}
		c.broadcastChatFull("chatEdit", msg)

	case "react":
		var in struct {
			ID    int    `json:"id"`
			Emoji string `json:"emoji"`
		}
		if err := json.Unmarshal(packet.Content, &in); err != nil {
			log.Printf("Error reading json packet: %v", err)
			return
		}
		if !validReactionEmoji(in.Emoji) {
			log.Printf("Ignoring reaction with invalid emoji (len %d)", len(in.Emoji))
			return
		}
		msg, err := c.hub.chat.React(in.ID, in.Emoji, c.UserID)
		if err != nil {
			log.Printf("Error reacting to chat message with id %d: %v", in.ID, err)
			return
		}
		c.broadcastChatFull("chatReaction", msg)

	case "delMessage":
		var id int
		if err := json.Unmarshal(packet.Content, &id); err != nil {
			log.Printf("Error reading json packet: %v", err)
			return
		}
		if err := c.hub.chat.DeleteEntry(id, c.UserID); err != nil {
			log.Printf("Error deleting chat message with id %d: %v", id, err)
			c.sendError("You can only delete your own messages")
			return
		}
		c.broadcastChatDelete(id)

	case "giphySearch":
		// Used in E2E mode: the client resolves the GIF URL first, then
		// encrypts the resulting markdown itself and sends a normal message.
		var in struct {
			Query string `json:"query"`
		}
		if err := json.Unmarshal(packet.Content, &in); err != nil {
			log.Printf("Error reading json packet: %v", err)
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

	case "clearChat":
		if err := c.hub.chat.Clear(); err != nil {
			log.Printf("Error clearing chat: %v", err)
			return
		}
		c.broadcastChatClear()

	default:
		log.Printf("Unknown websocket event type: %s", packet.Type)
	}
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

// ServeWS will handle the socket connections for an authenticated user.
func ServeWS(hub *Hub, w http.ResponseWriter, r *http.Request, userID int64, username string) bool {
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
		hub:      hub,
		conn:     conn,
		send:     make(chan []byte, 1024),
		UserID:   userID,
		Username: username,
	}
	client.hub.register <- client

	go client.writePump()
	go client.readPump()

	return true
}

func (c *Client) broadcastChatMessage(m chat.Message) {
	c.broadcastChatFull("chatMessage", m)
}

func (c *Client) broadcastChatFull(typ string, m chat.Message) {
	evt := struct {
		Type string `json:"type"`
		chat.Message
	}{Type: typ, Message: m}
	data, err := json.Marshal(evt)
	if err != nil {
		log.Printf("Unable to marshal %s: %v", typ, err)
		return
	}
	c.hub.Broadcast <- data
}

func (c *Client) broadcastChatDelete(id int) {
	evt := struct {
		Type string `json:"type"`
		ID   int    `json:"id"`
	}{Type: "chatDelete", ID: id}
	data, err := json.Marshal(evt)
	if err != nil {
		log.Printf("Unable to marshal chatDelete: %v", err)
		return
	}
	c.hub.Broadcast <- data
}

func (c *Client) broadcastChatClear() {
	data, err := json.Marshal(struct {
		Type string `json:"type"`
	}{Type: "chatClear"})
	if err != nil {
		log.Printf("Unable to marshal chatClear: %v", err)
		return
	}
	c.hub.Broadcast <- data
}
