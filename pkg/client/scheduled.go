package client

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"hyttechat.com/hytte/pkg/e2e"
)

var errNotMine = errors.New("not signed by this account's identity")

// Scheduled is a message waiting to be posted by the server.
type Scheduled struct {
	ID      int64
	Channel int64
	Parent  int
	SendAt  time.Time
	// Status is "pending", "reencrypt" (the conversation key changed; this
	// client re-encrypts it automatically while connected) or "failed".
	Status string
	Error  string
	// Text is the message's text, when this device can open it.
	Text string
}

type wireScheduled struct {
	ID      int64  `json:"id"`
	Channel int64  `json:"channel"`
	Parent  int    `json:"parent"`
	Content string `json:"content"`
	SendAt  int64  `json:"sendAt"`
	Status  string `json:"status"`
	Error   string `json:"error"`
}

func (w wireScheduled) public() *Scheduled {
	return &Scheduled{ID: w.ID, Channel: w.Channel, Parent: w.Parent, SendAt: time.UnixMilli(w.SendAt), Status: w.Status, Error: w.Error}
}

// Schedule encrypts text now and has the server post it to channel (parent
// > 0: as a reply in that thread) at at. The server checks again at that
// time that this account can still post there.
func (c *Client) Schedule(ctx context.Context, channel int64, parent int, text string, at time.Time) (*Scheduled, error) {
	return c.SchedulePayload(ctx, channel, parent, e2e.MessagePayload{Text: text}, at)
}

// SchedulePayload is Schedule for a full payload.
func (c *Client) SchedulePayload(ctx context.Context, channel int64, parent int, p e2e.MessagePayload, at time.Time) (*Scheduled, error) {
	content, err := c.seal(ctx, channel, parent, p)
	if err != nil {
		return nil, err
	}
	res := make(chan sendResult, 1)
	c.mu.Lock()
	c.sends[content] = res
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.sends, content)
		c.mu.Unlock()
	}()
	if err := c.send(ctx, "scheduleMessage", map[string]any{
		"channel": channel, "parent": parent, "content": content, "sendAt": at.UnixMilli(),
	}); err != nil {
		return nil, err
	}
	select {
	case r := <-res:
		return r.sched, r.err
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(20 * time.Second):
		return nil, ErrTimeout
	}
}

// CancelScheduled deletes one of this account's scheduled messages.
func (c *Client) CancelScheduled(ctx context.Context, id int64) error {
	return c.send(ctx, "cancelScheduled", map[string]any{"id": id})
}

// seal encrypts p for channel's current epoch.
func (c *Client) seal(ctx context.Context, channel int64, parent int, p e2e.MessagePayload) (string, error) {
	if p.Attachments == nil {
		p.Attachments = []e2e.Attachment{}
	}
	ident := c.Identity()
	if ident == nil {
		return "", ErrNoIdentity
	}
	key, epoch, err := c.readyKey(ctx, channel)
	if err != nil {
		return "", err
	}
	return e2e.EncryptMessage(e2e.EncryptParams{
		Key: key, SignKey: ident.Sign, Channel: channel, Epoch: epoch, Parent: parent,
		SenderKey: ident.KeyID, Payload: p,
	})
}

func (c *Client) onScheduled(typ string, data []byte) {
	if typ != "scheduledItem" {
		return
	}
	var ev struct {
		Item wireScheduled `json:"item"`
	}
	if json.Unmarshal(data, &ev) != nil {
		return
	}
	c.mu.Lock()
	if res, ok := c.sends[ev.Item.Content]; ok {
		res <- sendResult{sched: ev.Item.public()}
		delete(c.sends, ev.Item.Content)
	}
	c.mu.Unlock()
	if ev.Item.Status == "reencrypt" {
		go c.reencryptScheduled(ev.Item)
	}
}

// ListScheduled returns this account's scheduled messages, soonest first,
// with their text where this device can decrypt them.
func (c *Client) ListScheduled(ctx context.Context) ([]*Scheduled, error) {
	data, err := c.await(ctx, "scheduledList", func() error {
		return c.send(ctx, "listScheduled", map[string]any{})
	})
	if err != nil {
		return nil, err
	}
	var ev struct {
		Items []wireScheduled `json:"items"`
	}
	if err := json.Unmarshal(data, &ev); err != nil {
		return nil, err
	}
	out := make([]*Scheduled, 0, len(ev.Items))
	for _, w := range ev.Items {
		s := w.public()
		if p, err := c.openScheduled(w); err == nil {
			s.Text = p.Text
			if s.Text == "" && len(p.Attachments) > 0 {
				s.Text = "📎 " + p.Attachments[0].Name
			}
		}
		out = append(out, s)
	}
	return out, nil
}

// openScheduled decrypts a scheduled message this identity signed.
func (c *Client) openScheduled(w wireScheduled) (*e2e.MessagePayload, error) {
	env, err := e2e.ParseEnvelope(w.Content)
	if err != nil {
		return nil, err
	}
	// Only ever trust (or re-sign) what this identity signed: otherwise a
	// server could hand us another member's message as ours.
	ident := c.Identity()
	if ident == nil {
		return nil, ErrNoIdentity
	}
	if env.K != ident.KeyID {
		return nil, errNotMine
	}
	key := c.keyFor(w.Channel, env.E)
	if key == nil {
		return nil, ErrNoKey
	}
	dm, err := e2e.DecryptMessage(e2e.DecryptParams{Content: w.Content, Key: key, Channel: w.Channel, Parent: w.Parent, SignPub: ident.PubSign})
	if err != nil {
		return nil, err
	}
	if !dm.Verified {
		return nil, errNotMine
	}
	return &dm.Payload, nil
}

// reencryptScheduled opens a scheduled message the server couldn't post
// because the conversation key changed, and encrypts it again for the
// current key. If it was due, the server posts it right away.
func (c *Client) reencryptScheduled(w wireScheduled) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	err := func() error {
		p, err := c.openScheduled(w)
		if err != nil {
			return err
		}
		content, err := c.seal(ctx, w.Channel, w.Parent, *p)
		if err != nil {
			return err
		}
		return c.send(ctx, "editScheduled", map[string]any{"id": w.ID, "content": content})
	}()
	if err != nil && !errors.Is(err, context.Canceled) {
		c.logf("hytte: re-encrypting scheduled message %d: %v", w.ID, err)
	}
}
