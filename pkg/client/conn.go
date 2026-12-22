package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"strings"
	"time"

	"github.com/coder/websocket"
)

// ErrNotFound is returned for unknown users, channels or messages.
var ErrNotFound = errors.New("not found")

// Handlers are callbacks for server events. They run one at a time on the
// client's read goroutine, so they must not block for long. Every field is
// optional.
type Handlers struct {
	// Ready fires after every (re)connect, once the initial state arrived.
	Ready func()
	// Message fires for each new message (decrypted when possible).
	Message func(*Message)
	// Edit fires when a message was edited.
	Edit func(*Message)
	// Reaction fires when a message's reactions changed.
	Reaction func(*Message)
	// Delete fires when a message was deleted.
	Delete func(channel int64, id int)
	// Thread fires when a thread root's summary changed (reply count etc.).
	Thread func(*Message)
	// Channel fires when a conversation was created or changed.
	Channel func(Channel)
	// ChannelRemoved fires when this account lost access to a conversation.
	ChannelRemoved func(id int64)
	// User fires when an account changed (profile, keys, flags).
	User func(User)
	// Presence fires when a user's presence changed.
	Presence func(user, status string)
	// Typing fires when someone is typing.
	Typing func(channel int64, parent int, user string)
	// PollUpdate fires when votes on a poll changed.
	PollUpdate func(channel int64, id int, state *PollState)
	// ServerError fires for chatError events (rule violations, rate limits).
	ServerError func(msg string)
	// Disconnected fires when the socket dropped; Run reconnects on its own.
	Disconnected func(err error)
	// Command fires for a verified slash command sent to this bot (1.3).
	// It runs on its own goroutine.
	Command func(*CommandCtx)
	// Interaction fires for a verified click on one of this bot's buttons.
	// It runs on its own goroutine.
	Interaction func(*InteractionCtx)
	// Ephemeral fires for a bot's reply only this account sees (not
	// stored). It runs on its own goroutine.
	Ephemeral func(*Ephemeral)
	// GroupsChanged fires after a user group was created, changed or
	// removed (read them with Groups).
	GroupsChanged func()
	// BotCommandsChanged fires after a bot changed its slash commands
	// (read them with BotCommands).
	BotCommandsChanged func()
	// Prefs fires with the sidebar layout whenever it is loaded or another
	// device changes it (1.3). It runs on its own goroutine.
	Prefs func(*SidebarPrefs)
	// Raw fires for every event, before the specific handler.
	Raw func(typ string, data json.RawMessage)
}

// Handle sets the event callbacks (replacing earlier ones).
func (c *Client) Handle(h Handlers) {
	c.mu.Lock()
	c.handlers = h
	c.mu.Unlock()
}

type wsConn struct {
	ws *websocket.Conn
}

// Run connects and keeps the WebSocket open until ctx ends, reconnecting with
// backoff. It returns ctx.Err(), or an authentication error that reconnecting
// can't fix (revoked token, expired session).
func (c *Client) Run(ctx context.Context) error {
	if c.Identity() == nil {
		return ErrNoIdentity
	}
	defer c.FlushSeen()
	backoff := time.Second
	for {
		start := time.Now()
		err := c.runOnce(ctx)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var ae *APIError
		if errors.As(err, &ae) && (ae.Status == http.StatusUnauthorized || ae.Status == http.StatusForbidden) {
			return err
		}
		c.mu.Lock()
		h := c.handlers.Disconnected
		c.mu.Unlock()
		if h != nil {
			h(err)
		}
		c.logf("hytte: connection lost: %v", err)
		if time.Since(start) > time.Minute {
			backoff = time.Second
		}
		wait := backoff + time.Duration(rand.Int64N(int64(backoff/2)+1))
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(wait):
		}
		if backoff < 30*time.Second {
			backoff *= 2
		}
	}
}

func (c *Client) runOnce(ctx context.Context) error {
	wsURL := "ws" + strings.TrimPrefix(c.url("/ws"), "http")
	hdr := http.Header{}
	probe, _ := http.NewRequest(http.MethodGet, c.url("/ws"), nil)
	c.authorize(probe, false)
	for k, v := range probe.Header {
		hdr[k] = v
	}
	conn, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{HTTPClient: noTimeout(c.http), HTTPHeader: hdr})
	if err != nil {
		if resp != nil && resp.StatusCode >= 400 {
			return &APIError{Status: resp.StatusCode, Message: fmt.Sprintf("connecting: HTTP %d", resp.StatusCode)}
		}
		return err
	}
	conn.SetReadLimit(8 << 20)
	defer conn.CloseNow()

	c.mu.Lock()
	c.conn = &wsConn{ws: conn}
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.conn = nil
		c.ready = make(chan struct{})
		c.failWaitersLocked(ErrNotConnected)
		c.mu.Unlock()
	}()

	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return err
		}
		var head struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(data, &head) != nil || head.Type == "" {
			continue
		}
		c.dispatch(head.Type, data)
	}
}

// noTimeout copies hc without its overall timeout, which would otherwise
// cut long-lived WebSockets.
func noTimeout(hc *http.Client) *http.Client {
	cp := *hc
	cp.Timeout = 0
	return &cp
}

// WaitReady blocks until the client is connected and has its initial state.
func (c *Client) WaitReady(ctx context.Context) error {
	c.mu.Lock()
	ch := c.ready
	c.mu.Unlock()
	select {
	case <-ch:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// send writes one {type, content} packet.
func (c *Client) send(ctx context.Context, typ string, content any) error {
	c.mu.Lock()
	conn := c.conn
	c.mu.Unlock()
	if conn == nil {
		return ErrNotConnected
	}
	data, err := json.Marshal(struct {
		Type    string `json:"type"`
		Content any    `json:"content"`
	}{typ, content})
	if err != nil {
		return err
	}
	wctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return conn.ws.Write(wctx, websocket.MessageText, data)
}

// sendAsync is send for background key work.
func (c *Client) sendAsync(typ string, content any) {
	if err := c.send(context.Background(), typ, content); err != nil {
		c.logf("hytte: sending %s: %v", typ, err)
	}
}

// ── Request/response correlation ─────────────────────────────────────────────

func (c *Client) nextTag() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.seq++
	return fmt.Sprintf("go%d", c.seq)
}

// await registers a waiter for key, runs send, and waits for the answer.
func (c *Client) await(ctx context.Context, key string, send func() error) (json.RawMessage, error) {
	ch := make(chan json.RawMessage, 1)
	c.mu.Lock()
	c.waiters[key] = ch
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.waiters, key)
		c.mu.Unlock()
	}()
	if err := send(); err != nil {
		return nil, err
	}
	tctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	select {
	case data, ok := <-ch:
		if !ok || data == nil {
			return nil, ErrNotConnected
		}
		return data, nil
	case <-tctx.Done():
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, ErrTimeout
	}
}

func (c *Client) resolveLocked(key string, data json.RawMessage) bool {
	ch, ok := c.waiters[key]
	if !ok {
		return false
	}
	delete(c.waiters, key)
	ch <- data
	return true
}

func (c *Client) failWaitersLocked(err error) {
	for k, ch := range c.waiters {
		close(ch)
		delete(c.waiters, k)
	}
	for k, ch := range c.sends {
		ch <- sendResult{err: err}
		delete(c.sends, k)
	}
}

// ── Dispatch ─────────────────────────────────────────────────────────────────

func (c *Client) dispatch(typ string, data []byte) {
	c.mu.Lock()
	h := c.handlers
	c.mu.Unlock()
	if h.Raw != nil {
		h.Raw(typ, data)
	}

	switch typ {
	case "hello":
		var ev helloEvent
		if json.Unmarshal(data, &ev) != nil {
			return
		}
		c.onHello(ev)
		if h.Ready != nil {
			h.Ready()
		}

	case "channel":
		var ev struct {
			Channel Channel `json:"channel"`
		}
		if json.Unmarshal(data, &ev) != nil {
			return
		}
		ch := ev.Channel
		c.mu.Lock()
		c.st.channels[ch.ID] = &ch
		c.mu.Unlock()
		c.autoKeys(ch.ID)
		c.scheduleFulfil()
		if h.Channel != nil {
			h.Channel(ch)
		}

	case "channelRemoved":
		var ev struct {
			ID int64 `json:"id"`
		}
		if json.Unmarshal(data, &ev) != nil {
			return
		}
		c.mu.Lock()
		delete(c.st.channels, ev.ID)
		c.mu.Unlock()
		if h.ChannelRemoved != nil {
			h.ChannelRemoved(ev.ID)
		}

	case "openChannel":
		var ev struct {
			ID int64 `json:"id"`
		}
		if json.Unmarshal(data, &ev) == nil {
			c.mu.Lock()
			c.resolveLocked("openChannel", data)
			c.mu.Unlock()
		}

	case "channelKeys":
		var ev struct {
			Keys []wrappedKey `json:"keys"`
		}
		if json.Unmarshal(data, &ev) != nil {
			return
		}
		c.mu.Lock()
		c.st.addWrapped(ev.Keys)
		c.mu.Unlock()
		c.scheduleFulfil()

	case "keyRequests":
		var ev struct {
			Requests []keyRequest `json:"requests"`
		}
		if json.Unmarshal(data, &ev) != nil {
			return
		}
		c.mu.Lock()
		c.st.requests = ev.Requests
		c.mu.Unlock()
		c.scheduleFulfil()

	case "user":
		var ev struct {
			User User `json:"user"`
		}
		if json.Unmarshal(data, &ev) != nil {
			return
		}
		u := ev.User
		c.mu.Lock()
		c.st.indexUser(&u, c.trust)
		c.mu.Unlock()
		c.scheduleFulfil()
		if h.User != nil {
			h.User(u)
		}

	case "presence":
		var ev struct {
			User   string `json:"user"`
			Status string `json:"status"`
		}
		if json.Unmarshal(data, &ev) != nil {
			return
		}
		c.mu.Lock()
		if u, ok := c.st.users[ev.User]; ok {
			u.Status = ev.Status
		}
		c.mu.Unlock()
		if h.Presence != nil {
			h.Presence(ev.User, ev.Status)
		}

	case "typing":
		var ev struct {
			Channel int64  `json:"channel"`
			Parent  int    `json:"parent"`
			User    string `json:"user"`
		}
		if json.Unmarshal(data, &ev) == nil && h.Typing != nil {
			h.Typing(ev.Channel, ev.Parent, ev.User)
		}

	case "chatMessage", "chatEdit", "chatReaction", "chatThread":
		var w wireMessage
		if json.Unmarshal(data, &w) != nil {
			return
		}
		m := c.open(w)
		if typ == "chatMessage" {
			c.mu.Lock()
			if ch, ok := c.st.channels[w.Channel]; ok && w.ID > ch.LastID {
				ch.LastID = w.ID
			}
			if res, ok := c.sends[w.Content]; ok && w.Author == c.st.me {
				delete(c.sends, w.Content)
				res <- sendResult{msg: m}
			}
			c.mu.Unlock()
		}
		var cb func(*Message)
		switch typ {
		case "chatMessage":
			cb = h.Message
		case "chatEdit":
			cb = h.Edit
		case "chatReaction":
			cb = h.Reaction
		case "chatThread":
			cb = h.Thread
		}
		if (typ == "chatMessage" || typ == "chatEdit") && m.Err == nil && !m.Verified {
			c.logf("hytte: message %d in channel %d claims to be from @%s but its signature doesn't verify", m.ID, m.Channel, m.Author)
			if c.cfg.RequireVerified {
				cb = nil
			}
		}
		if cb != nil {
			cb(m)
		}

	case "chatDelete":
		var ev struct {
			ID      int   `json:"id"`
			Channel int64 `json:"channel"`
		}
		if json.Unmarshal(data, &ev) == nil && h.Delete != nil {
			h.Delete(ev.Channel, ev.ID)
		}

	case "pollUpdate":
		var ev struct {
			Channel int64      `json:"channel"`
			ID      int        `json:"id"`
			Poll    *PollState `json:"poll"`
		}
		if json.Unmarshal(data, &ev) == nil && h.PollUpdate != nil {
			h.PollUpdate(ev.Channel, ev.ID, ev.Poll)
		}

	case "history", "historyAfter", "message", "messageContext", "pins", "bookmarks", "scheduledList":
		var ev struct {
			Tag string `json:"tag"`
		}
		_ = json.Unmarshal(data, &ev)
		c.mu.Lock()
		if ev.Tag != "" {
			c.resolveLocked(typ+":"+ev.Tag, data)
		} else {
			c.resolveLocked(typ, data)
		}
		c.mu.Unlock()

	case "prefs", "prefsConflict":
		c.onPrefsEvent(typ, data)
		if typ == "prefs" && h.Prefs != nil {
			var ev struct {
				Data string `json:"data"`
			}
			if json.Unmarshal(data, &ev) == nil {
				go h.Prefs(c.openPrefs(ev.Data))
			}
		}

	case "group", "groupRemoved":
		c.onGroupEvent(typ, data)
		if h.GroupsChanged != nil {
			h.GroupsChanged()
		}

	case "botCommands":
		c.onBotCommands(data)
		if h.BotCommandsChanged != nil {
			h.BotCommandsChanged()
		}
	case "botCommand":
		c.onBotCommand(h, data)
	case "botInteraction":
		c.onBotInteraction(h, data)
	case "botEphemeral":
		c.onBotEphemeral(h, data)

	case "scheduledItem", "scheduledRemoved":
		c.onScheduled(typ, data)

	case "chatError":
		var ev struct {
			Message string `json:"message"`
		}
		if json.Unmarshal(data, &ev) != nil {
			return
		}
		// Errors aren't correlated with requests: fail pending sends so
		// callers see the reason instead of a timeout.
		c.mu.Lock()
		for k, res := range c.sends {
			res <- sendResult{err: errors.New(ev.Message)}
			delete(c.sends, k)
		}
		c.mu.Unlock()
		if h.ServerError != nil {
			h.ServerError(ev.Message)
		}
	}
}

func (c *Client) onHello(ev helloEvent) {
	c.mu.Lock()
	id := c.cfg.Identity
	if id != nil && ev.MeKey > 0 && id.KeyID == 0 {
		id.KeyID = ev.MeKey
	}
	st := newState()
	// Keep unwrapped keys and seen UUIDs across reconnects.
	st.keys, st.seen, st.seenClock, st.rejected = c.st.keys, c.st.seen, c.st.seenClock, c.st.rejected
	st.me, st.meKey, st.pageSize = ev.Me, ev.MeKey, ev.PageSize
	if id != nil {
		st.selfDH, st.selfSign = id.PubDH, id.PubSign
	}
	if id != nil && ev.MeKey != id.KeyID {
		c.logf("hytte: server identity key %d differs from the local key %d; messages can't be decrypted until keys match", ev.MeKey, id.KeyID)
	}
	for i := range ev.Channels {
		ch := ev.Channels[i]
		st.channels[ch.ID] = &ch
	}
	for i := range ev.Users {
		u := ev.Users[i]
		st.indexUser(&u, c.trust)
	}
	st.addWrapped(ev.Keys)
	st.requests = ev.Requests
	for _, g := range ev.Groups {
		st.groups[g.ID] = g
	}
	for bot, cmds := range ev.BotCommands {
		st.botCommands[bot] = cmds
	}
	c.st = st
	ready := c.ready
	c.mu.Unlock()

	select {
	case <-ready:
	default:
		close(ready)
	}
	for _, ch := range ev.Channels {
		c.autoKeys(ch.ID)
	}
	c.scheduleFulfil()
}

// Connected reports whether the WebSocket is open and the initial state arrived.
func (c *Client) Connected() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.conn == nil {
		return false
	}
	select {
	case <-c.ready:
		return true
	default:
		return false
	}
}
