package client

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"hyttechat.com/hytte/pkg/e2e"
)

// Bot slash commands and interactive messages (1.3).
//
// A person's client seals a command, or a click on a bot message's
// button, to the bot's identity key and signs it with their own; the
// server relays it without storing it. The bot (this package) accepts it
// only if the signature verifies against its pinned key for that person,
// the note was meant for this conversation and message, it is at most two
// minutes old, and its nonce hasn't been seen. So a bot can trust
// CommandCtx.Invoker for actions such as /deploy.
//
// Command, Interaction and Ephemeral handlers run on their own goroutine:
// they may call Respond and other methods that wait for the server.

// BotCommand is a slash command a bot offers.
type BotCommand struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Usage       string `json:"usage,omitempty"`
}

// MaxNoteAge is how old a command or click may be when it arrives.
const MaxNoteAge = 2 * time.Minute

var (
	ErrUntrustedKey = errors.New("this account's identity key isn't trusted on this device: compare safety numbers and approve it first")
	ErrNotBotUI     = errors.New("only verified messages from bots have buttons")
)

// commandBody is what a person's client seals for a bot (JS: app.js runBotCommand).
type commandBody struct {
	Cmd     string `json:"cmd"`
	Args    string `json:"args"`
	Channel int64  `json:"channel"`
	Parent  int    `json:"parent"`
	TS      int64  `json:"ts"` // unix ms
	Nonce   string `json:"nonce"`
}

// interactionBody is a sealed click (JS: app.js botInteract).
type interactionBody struct {
	Msg     int    `json:"msg"`
	Action  string `json:"action"`
	Value   string `json:"value,omitempty"`
	Channel int64  `json:"channel"`
	TS      int64  `json:"ts"`
	Nonce   string `json:"nonce"`
}

// ephemeralBody is a sealed reply only its recipient sees.
type ephemeralBody struct {
	Text    string `json:"t"`
	Channel int64  `json:"channel"`
	Parent  int    `json:"parent"`
	TS      int64  `json:"ts"`
}

type relayEvent struct {
	From    string `json:"from"`
	Channel int64  `json:"channel"`
	Parent  int    `json:"parent"`
	Message int    `json:"message"`
	Sealed  string `json:"sealed"`
}

func newNonce() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// ── Bot side ─────────────────────────────────────────────────────────────────

// RegisterCommands replaces this bot's slash commands (at most 50; names
// are 1–32 of a–z, 0–9, - and _). People see them in the composer of
// conversations the bot is in.
func (c *Client) RegisterCommands(ctx context.Context, cmds []BotCommand) ([]BotCommand, error) {
	if cmds == nil {
		cmds = []BotCommand{}
	}
	var out struct {
		Commands []BotCommand `json:"commands"`
	}
	if _, err := c.putJSON(ctx, "/bot/commands", map[string]any{"commands": cmds}, &out); err != nil {
		return nil, err
	}
	return out.Commands, nil
}

// CommandCtx is a verified slash command sent to this bot.
type CommandCtx struct {
	Command string // without the slash
	Args    string // the rest of the line
	Invoker string // the person who ran it, verified by signature
	Channel int64
	Parent  int // thread root, 0 in the channel
	Time    time.Time
	c       *Client
}

// Respond answers the command: publicly in its channel or thread, or
// ephemerally (only the invoker sees it, nothing is stored, it is gone
// after they reload).
func (x *CommandCtx) Respond(ctx context.Context, text string, ephemeral bool) error {
	if ephemeral {
		return x.c.SendEphemeral(ctx, x.Invoker, x.Channel, x.Parent, text)
	}
	_, err := x.c.Reply(ctx, x.Channel, x.Parent, text)
	return err
}

// Reply posts a public payload (text with buttons, for example) in the
// command's channel or thread.
func (x *CommandCtx) Reply(ctx context.Context, p e2e.MessagePayload) (*Message, error) {
	return x.c.SendPayload(ctx, x.Channel, x.Parent, p)
}

// InteractionCtx is a verified click on a button (or a choice in a select)
// of one of this bot's messages.
type InteractionCtx struct {
	Message int    // the bot's message
	Action  string // the button's or select's ID
	Value   string // the chosen option (select)
	Invoker string // verified by signature
	Channel int64
	Parent  int
	Time    time.Time
	c       *Client
}

// Respond answers the click publicly (in the message's thread or channel)
// or ephemerally.
func (x *InteractionCtx) Respond(ctx context.Context, text string, ephemeral bool) error {
	if ephemeral {
		return x.c.SendEphemeral(ctx, x.Invoker, x.Channel, x.Parent, text)
	}
	_, err := x.c.Reply(ctx, x.Channel, x.Parent, text)
	return err
}

// Update replaces the clicked message's text and buttons (nil ui removes
// them), e.g. "✅ Approved by @alice".
func (x *InteractionCtx) Update(ctx context.Context, text string, ui *e2e.UI) error {
	m, err := x.c.GetMessage(ctx, x.Message)
	if err != nil {
		return err
	}
	if m.Err != nil {
		return m.Err
	}
	p := e2e.MessagePayload{Text: text, Attachments: m.Attachments, UI: ui}
	return x.c.EditPayload(ctx, m, p)
}

// SendEphemeral sends to a member of channel a text only they see, from
// this bot. It isn't stored: someone offline never gets it.
func (c *Client) SendEphemeral(ctx context.Context, to string, channel int64, parent int, text string) error {
	body, err := json.Marshal(ephemeralBody{Text: text, Channel: channel, Parent: parent, TS: time.Now().UnixMilli()})
	if err != nil {
		return err
	}
	sealed, err := c.sealFor(to, e2e.SealBotEphemeral, string(body))
	if err != nil {
		return err
	}
	return c.send(ctx, "botEphemeral", map[string]any{"to": to, "channel": channel, "parent": parent, "sealed": sealed})
}

// sealFor seals body to name's current identity key, which must be
// trusted on this device.
func (c *Client) sealFor(name, context, body string) (string, error) {
	ident := c.Identity()
	if ident == nil {
		return "", ErrNoIdentity
	}
	c.mu.Lock()
	u, ok := c.st.users[name]
	var k *IdentityKey
	var owner keyOwner
	if ok {
		k = u.CurrentKey()
	}
	if k != nil {
		owner = c.st.keyOwner[k.ID]
	}
	c.mu.Unlock()
	if k == nil {
		return "", fmt.Errorf("%s has no identity key", name)
	}
	if !owner.trusted || owner.name != name {
		return "", ErrUntrustedKey
	}
	return e2e.SealTo(ident, k.DH, k.ID, context, body)
}

// openNote opens a sealed note relayed from ev.From and checks that it
// was signed with from's current, trusted identity key.
func (c *Client) openNote(context string, ev relayEvent) (string, error) {
	ident := c.Identity()
	if ident == nil {
		return "", ErrNoIdentity
	}
	n, err := e2e.OpenSealed(ident.DH, ident.KeyID, context, ev.Sealed)
	if err != nil {
		return "", err
	}
	c.mu.Lock()
	owner, ok := c.st.keyOwner[n.SenderKey]
	u := c.st.users[ev.From]
	c.mu.Unlock()
	if !ok || owner.name != ev.From || u == nil || u.CurrentKey() == nil || u.CurrentKey().ID != n.SenderKey {
		return "", fmt.Errorf("sealed by key %d, which isn't @%s's current key", n.SenderKey, ev.From)
	}
	if !owner.trusted {
		return "", fmt.Errorf("@%s: %w", ev.From, ErrUntrustedKey)
	}
	if !n.Verify(owner.sign) {
		return "", e2e.ErrSealedUnsigned
	}
	return n.Body, nil
}

// fresh checks a note's time and nonce (replay guard, per sender).
func (c *Client) fresh(from string, ts int64, nonce string) error {
	now := time.Now()
	if d := now.Sub(time.UnixMilli(ts)); d > MaxNoteAge || d < -MaxNoteAge {
		return fmt.Errorf("stale (sent %s ago)", d.Round(time.Second))
	}
	if nonce == "" || len(nonce) > 64 {
		return errors.New("missing nonce")
	}
	key := from + "\x00" + nonce
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.nonces == nil {
		c.nonces = map[string]time.Time{}
	}
	for k, t := range c.nonces {
		if now.Sub(t) > 2*MaxNoteAge {
			delete(c.nonces, k)
		}
	}
	if _, seen := c.nonces[key]; seen {
		return errors.New("replayed")
	}
	c.nonces[key] = now
	return nil
}

func (c *Client) onBotCommand(h Handlers, data []byte) {
	var ev relayEvent
	if json.Unmarshal(data, &ev) != nil || h.Command == nil {
		return
	}
	body, err := c.openNote(e2e.SealBotCommand, ev)
	var b commandBody
	if err == nil && json.Unmarshal([]byte(body), &b) != nil {
		err = errors.New("unreadable")
	}
	if err == nil && (b.Channel != ev.Channel || b.Parent != ev.Parent) {
		err = errors.New("sent for another conversation")
	}
	if err == nil {
		err = c.fresh(ev.From, b.TS, b.Nonce)
	}
	if err != nil {
		c.logf("hytte: ignoring a command from @%s: %v", ev.From, err)
		return
	}
	go h.Command(&CommandCtx{
		Command: strings.ToLower(b.Cmd), Args: strings.TrimSpace(b.Args), Invoker: ev.From,
		Channel: ev.Channel, Parent: ev.Parent, Time: time.UnixMilli(b.TS), c: c,
	})
}

func (c *Client) onBotInteraction(h Handlers, data []byte) {
	var ev relayEvent
	if json.Unmarshal(data, &ev) != nil || h.Interaction == nil {
		return
	}
	body, err := c.openNote(e2e.SealBotInteraction, ev)
	var b interactionBody
	if err == nil && json.Unmarshal([]byte(body), &b) != nil {
		err = errors.New("unreadable")
	}
	if err == nil && (b.Msg != ev.Message || b.Channel != ev.Channel) {
		err = errors.New("sent for another message")
	}
	if err == nil {
		err = c.fresh(ev.From, b.TS, b.Nonce)
	}
	if err != nil {
		c.logf("hytte: ignoring a click from @%s: %v", ev.From, err)
		return
	}
	go h.Interaction(&InteractionCtx{
		Message: ev.Message, Action: b.Action, Value: b.Value, Invoker: ev.From,
		Channel: ev.Channel, Parent: ev.Parent, Time: time.UnixMilli(b.TS), c: c,
	})
}

// ── Person side (TUI) ────────────────────────────────────────────────────────

// Ephemeral is a reply from a bot that only this account sees.
type Ephemeral struct {
	From    string
	Channel int64
	Parent  int
	Text    string
	Time    time.Time
}

func (c *Client) onBotEphemeral(h Handlers, data []byte) {
	var ev relayEvent
	if json.Unmarshal(data, &ev) != nil || h.Ephemeral == nil {
		return
	}
	body, err := c.openNote(e2e.SealBotEphemeral, ev)
	var b ephemeralBody
	if err == nil && json.Unmarshal([]byte(body), &b) != nil {
		err = errors.New("unreadable")
	}
	if err == nil && (b.Channel != ev.Channel || b.Parent != ev.Parent) {
		err = errors.New("sent for another conversation")
	}
	if err == nil {
		if d := time.Since(time.UnixMilli(b.TS)); d > MaxNoteAge || d < -MaxNoteAge {
			err = errors.New("stale")
		}
	}
	if err != nil {
		c.logf("hytte: ignoring an ephemeral reply from @%s: %v", ev.From, err)
		return
	}
	go h.Ephemeral(&Ephemeral{From: ev.From, Channel: ev.Channel, Parent: ev.Parent, Text: b.Text, Time: time.UnixMilli(b.TS)})
}

// BotCommands lists the slash commands of each bot, by bot username.
// Offer only those of bots in the current conversation (BotsIn).
func (c *Client) BotCommands() map[string][]BotCommand {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make(map[string][]BotCommand, len(c.st.botCommands))
	for bot, cmds := range c.st.botCommands {
		out[bot] = append([]BotCommand(nil), cmds...)
	}
	return out
}

// BotsIn lists the bots in channel that have its current key (a bot waiting
// for approval in a private conversation can't be reached yet).
func (c *Client) BotsIn(channel int64) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	ch, ok := c.st.channels[channel]
	if !ok {
		return nil
	}
	var out []string
	for _, n := range c.st.memberNames(ch) {
		u := c.st.users[n]
		if u == nil || !u.Bot || u.CurrentKey() == nil {
			continue
		}
		pending := false
		for _, r := range c.st.requests {
			if r.Channel == channel && r.Key == u.CurrentKey().ID {
				pending = true
			}
		}
		if !pending {
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out
}

// RunCommand sends "/cmd args" to bot in channel (thread parent, or 0).
// The bot answers with a message or an ephemeral reply (Handlers.Ephemeral).
func (c *Client) RunCommand(ctx context.Context, bot string, channel int64, parent int, cmd, args string) error {
	body, err := json.Marshal(commandBody{
		Cmd: strings.TrimPrefix(cmd, "/"), Args: args, Channel: channel, Parent: parent,
		TS: time.Now().UnixMilli(), Nonce: newNonce(),
	})
	if err != nil {
		return err
	}
	sealed, err := c.sealFor(bot, e2e.SealBotCommand, string(body))
	if err != nil {
		return err
	}
	return c.send(ctx, "botCommand", map[string]any{"bot": bot, "channel": channel, "parent": parent, "sealed": sealed})
}

// Interact clicks button (or picks value of select) action on a verified
// bot message m.
func (c *Client) Interact(ctx context.Context, m *Message, action, value string) error {
	if m == nil || m.UI == nil || !m.Verified {
		return ErrNotBotUI
	}
	body, err := json.Marshal(interactionBody{
		Msg: m.ID, Action: action, Value: value, Channel: m.Channel,
		TS: time.Now().UnixMilli(), Nonce: newNonce(),
	})
	if err != nil {
		return err
	}
	sealed, err := c.sealFor(m.Author, e2e.SealBotInteraction, string(body))
	if err != nil {
		return err
	}
	return c.send(ctx, "botInteraction", map[string]any{"message": m.ID, "sealed": sealed})
}

func (c *Client) onBotCommands(data []byte) {
	var ev struct {
		Bot      string       `json:"bot"`
		Commands []BotCommand `json:"commands"`
	}
	if json.Unmarshal(data, &ev) != nil || ev.Bot == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(ev.Commands) == 0 {
		delete(c.st.botCommands, ev.Bot)
	} else {
		c.st.botCommands[ev.Bot] = ev.Commands
	}
}

// GetMessage fetches and decrypts one message by ID.
func (c *Client) GetMessage(ctx context.Context, id int) (*Message, error) {
	tag := c.nextTag()
	data, err := c.await(ctx, "message:"+tag, func() error {
		return c.send(ctx, "getMessage", map[string]any{"id": id, "tag": tag})
	})
	if err != nil {
		return nil, err
	}
	var ev struct {
		Message     *wireMessage `json:"message"`
		Unavailable bool         `json:"unavailable"`
	}
	if err := json.Unmarshal(data, &ev); err != nil {
		return nil, err
	}
	if ev.Unavailable || ev.Message == nil {
		return nil, fmt.Errorf("message %d: not found", id)
	}
	return c.open(*ev.Message), nil
}
