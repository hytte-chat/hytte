package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"hyttechat.com/hytte/pkg/e2e"
)

type sendResult struct {
	msg   *Message
	sched *Scheduled
	err   error
}

// open decrypts a wire message, mirroring openMessage in app.js: the
// signature only counts if the signing key belongs to the named author, and
// an envelope UUID replayed under another message ID (or an older seq) is
// marked unverified.
func (c *Client) open(w wireMessage) *Message {
	m := &Message{
		ID: w.ID, Channel: w.Channel, Parent: w.Parent, Author: w.Author,
		Time: time.UnixMilli(w.TS), Edited: w.Edited, Replies: w.Replies, Pinned: w.Pinned,
		Content: w.Content, PollState: w.Poll,
	}
	env, err := e2e.ParseEnvelope(w.Content)
	if err != nil {
		m.Err = err
		return m
	}
	m.Epoch = env.E
	key := c.keyFor(w.Channel, env.E)
	if key == nil {
		m.Err = ErrNoKey
		return m
	}
	c.mu.Lock()
	owner, ok := c.st.keyOwner[env.K]
	c.mu.Unlock()
	signPub := ""
	if ok && owner.trusted && owner.name == w.Author {
		signPub = owner.sign
	}
	dm, err := e2e.DecryptMessage(e2e.DecryptParams{Content: w.Content, Key: key, Channel: w.Channel, Parent: w.Parent, SignPub: signPub})
	if err != nil {
		m.Err = err
		return m
	}
	m.Text, m.Attachments, m.Poll = dm.Payload.Text, dm.Payload.Attachments, dm.Payload.Poll
	m.UUID, m.Seq, m.Verified = dm.UUID, dm.Seq, dm.Verified
	if dm.UUID != "" {
		c.mu.Lock()
		if !c.checkSeenLocked(dm.UUID, w.ID, dm.Seq) {
			m.Verified = false
		}
		c.mu.Unlock()
	}
	m.Quote, m.Forward = cleanQuote(dm.Payload.Quote), cleanForward(dm.Payload.Forward)
	// Buttons only from verified bot messages within the limits.
	if ui := dm.Payload.UI; ui != nil && m.Verified && ui.Valid() {
		c.mu.Lock()
		u := c.st.users[w.Author]
		c.mu.Unlock()
		if u != nil && u.Bot {
			m.UI = ui
		}
	}
	for tag, r := range w.Reactions {
		m.Reactions = append(m.Reactions, Reaction{Tag: tag, Users: r.Users, Emoji: c.reactionEmoji(w.Channel, env.E, w.ID, r.Enc, tag)})
	}
	return m
}

// reactionEmoji decrypts a reaction with the message's epoch key (or any
// other epoch held, after an edit under a newer key) and checks its tag.
func (c *Client) reactionEmoji(chID int64, epoch, msgID int, enc, tag string) string {
	epochs := []int{epoch}
	c.mu.Lock()
	for e := range c.st.wrapped[chID] {
		if e != epoch {
			epochs = append(epochs, e)
		}
	}
	c.mu.Unlock()
	for _, e := range epochs {
		k := c.keyFor(chID, e)
		if k == nil {
			continue
		}
		emoji, err := e2e.DecryptReaction(k, msgID, enc)
		if err != nil || emoji == "" || utf8.RuneCountInString(emoji) > 36 || strings.ContainsFunc(emoji, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
			continue
		}
		if t, err := e2e.ReactionTag(k, msgID, emoji); err == nil && t == tag {
			return emoji
		}
	}
	return ""
}

// ── Sending ──────────────────────────────────────────────────────────────────

// Send posts a text message (Markdown) to a conversation.
func (c *Client) Send(ctx context.Context, channel int64, text string) (*Message, error) {
	return c.SendPayload(ctx, channel, 0, e2e.MessagePayload{Text: text})
}

// Reply posts text into the thread of root message parent.
func (c *Client) Reply(ctx context.Context, channel int64, parent int, text string) (*Message, error) {
	return c.SendPayload(ctx, channel, parent, e2e.MessagePayload{Text: text})
}

// SendPayload encrypts, signs and posts a full payload (text, attachments)
// and waits for the server to confirm it.
func (c *Client) SendPayload(ctx context.Context, channel int64, parent int, p e2e.MessagePayload) (*Message, error) {
	return c.post(ctx, "newMessage", channel, parent, p, nil)
}

// post encrypts p for channel's current epoch and sends it as packet typ
// (newMessage or createPoll) with extra fields, then waits for the echo.
func (c *Client) post(ctx context.Context, typ string, channel int64, parent int, p e2e.MessagePayload, extra map[string]any) (*Message, error) {
	if p.Attachments == nil {
		p.Attachments = []e2e.Attachment{}
	}
	ident := c.Identity()
	if ident == nil {
		return nil, ErrNoIdentity
	}
	key, epoch, err := c.readyKey(ctx, channel)
	if err != nil {
		return nil, err
	}
	content, err := e2e.EncryptMessage(e2e.EncryptParams{
		Key: key, SignKey: ident.Sign, Channel: channel, Epoch: epoch, Parent: parent,
		SenderKey: ident.KeyID, Payload: p,
	})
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
	pkt := map[string]any{"channel": channel, "parent": parent, "content": content}
	for k, v := range extra {
		pkt[k] = v
	}
	if err := c.send(ctx, typ, pkt); err != nil {
		return nil, err
	}
	select {
	case r := <-res:
		return r.msg, r.err
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(20 * time.Second):
		return nil, ErrTimeout
	}
}

// Edit replaces the text of one of this account's messages, keeping its
// attachments, poll and buttons (and envelope UUID, with the next sequence
// number).
func (c *Client) Edit(ctx context.Context, m *Message, text string) error {
	if m == nil || m.Err != nil {
		return errors.New("can only edit a decrypted message")
	}
	return c.EditPayload(ctx, m, e2e.MessagePayload{Text: text, Attachments: m.Attachments, Poll: m.Poll, UI: m.UI, Quote: m.Quote})
}

// EditPayload replaces one of this account's messages with p (a bot
// updating its buttons, for example).
func (c *Client) EditPayload(ctx context.Context, m *Message, p e2e.MessagePayload) error {
	if m == nil || m.Err != nil {
		return errors.New("can only edit a decrypted message")
	}
	ident := c.Identity()
	if ident == nil {
		return ErrNoIdentity
	}
	key, epoch, err := c.readyKey(ctx, m.Channel)
	if err != nil {
		return err
	}
	if p.Attachments == nil {
		p.Attachments = []e2e.Attachment{}
	}
	content, err := e2e.EncryptMessage(e2e.EncryptParams{
		Key: key, SignKey: ident.Sign, Channel: m.Channel, Epoch: epoch, Parent: m.Parent,
		SenderKey: ident.KeyID, Payload: p, UUID: m.UUID, Seq: m.Seq + 1,
	})
	if err != nil {
		return err
	}
	return c.send(ctx, "editMessage", map[string]any{"id": m.ID, "content": content})
}

// React toggles emoji on a message.
func (c *Client) React(ctx context.Context, m *Message, emoji string) error {
	key := c.keyFor(m.Channel, m.Epoch)
	if key == nil {
		return ErrNoKey
	}
	tag, err := e2e.ReactionTag(key, m.ID, emoji)
	if err != nil {
		return err
	}
	enc, err := e2e.EncryptReaction(key, m.ID, emoji)
	if err != nil {
		return err
	}
	return c.send(ctx, "react", map[string]any{"id": m.ID, "tag": tag, "enc": enc})
}

// Delete removes a message (own messages, or any as an admin).
func (c *Client) Delete(ctx context.Context, id int) error {
	return c.send(ctx, "delMessage", id)
}

// Typing tells the conversation this account is typing.
func (c *Client) Typing(ctx context.Context, channel int64, parent int) error {
	return c.send(ctx, "typing", map[string]any{"channel": channel, "parent": parent})
}

// MarkRead marks a conversation read up to message id.
func (c *Client) MarkRead(ctx context.Context, channel int64, id int) error {
	return c.send(ctx, "markRead", map[string]any{"channel": channel, "id": id})
}

// OpenDM opens (or creates) the direct conversation with users and returns it.
func (c *Client) OpenDM(ctx context.Context, users ...string) (Channel, error) {
	data, err := c.await(ctx, "openChannel", func() error {
		return c.send(ctx, "openDM", map[string]any{"users": users})
	})
	if err != nil {
		return Channel{}, err
	}
	var ev struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(data, &ev); err != nil {
		return Channel{}, err
	}
	// The channel event precedes openChannel for new DMs.
	ch, ok := c.Channel(ev.ID)
	if !ok {
		return Channel{ID: ev.ID, Kind: KindDM}, nil
	}
	return ch, nil
}

// ── Reading ──────────────────────────────────────────────────────────────────

// History loads up to limit messages before message ID before (0: newest)
// of a conversation (parent 0) or a thread (parent = root ID), oldest first.
// more reports whether older messages exist.
func (c *Client) History(ctx context.Context, channel int64, parent, before, limit int) (msgs []*Message, more bool, err error) {
	tag := c.nextTag()
	data, err := c.await(ctx, "history:"+tag, func() error {
		return c.send(ctx, "history", map[string]any{"channel": channel, "parent": parent, "before": before, "limit": limit, "tag": tag})
	})
	if err != nil {
		return nil, false, err
	}
	var ev struct {
		Messages []wireMessage `json:"messages"`
		More     bool          `json:"more"`
		Failed   bool          `json:"failed"`
	}
	if err := json.Unmarshal(data, &ev); err != nil {
		return nil, false, err
	}
	for _, w := range ev.Messages {
		msgs = append(msgs, c.open(w))
	}
	return msgs, ev.More, nil
}

// ── Polls ────────────────────────────────────────────────────────────────────

// SendPoll posts an encrypted poll. Option IDs are assigned as in the
// browser ("o1", "o2", ...).
func (c *Client) SendPoll(ctx context.Context, channel int64, question string, options []string, multi, anonymous bool, closesAt time.Time) (*Message, error) {
	p := &e2e.PollPayload{Question: strings.TrimSpace(question), Multi: multi, Anonymous: anonymous}
	if !closesAt.IsZero() {
		p.ClosesAt = closesAt.UnixMilli()
	}
	for _, o := range options {
		if o = strings.TrimSpace(o); o != "" {
			p.Options = append(p.Options, e2e.PollOption{ID: "o" + strconv.Itoa(len(p.Options)+1), Label: o})
		}
	}
	if p.Question == "" || len(p.Options) < 2 {
		return nil, errors.New("a poll needs a question and at least two options")
	}
	// Same fallback text as summarizePoll in polls.js (search, notifications).
	return c.post(ctx, "createPoll", channel, 0, e2e.MessagePayload{Text: "📊 Poll: " + p.Question, Poll: p},
		map[string]any{"multi": multi, "anonymous": anonymous, "closesAt": p.ClosesAt})
}

// Vote toggles this account's vote for optionID on poll message m.
func (c *Client) Vote(ctx context.Context, m *Message, optionID string) error {
	key := c.keyFor(m.Channel, m.Epoch)
	if key == nil {
		return ErrNoKey
	}
	tag, err := e2e.PollTag(key, m.ID, optionID)
	if err != nil {
		return err
	}
	return c.send(ctx, "votePoll", map[string]any{"id": m.ID, "tag": tag})
}

// PollTally maps each option of a decrypted poll to its vote count.
func (c *Client) PollTally(m *Message, st *PollState) map[string]int {
	out := map[string]int{}
	if m.Poll == nil || st == nil {
		return out
	}
	key := c.keyFor(m.Channel, m.Epoch)
	if key == nil {
		return out
	}
	for _, o := range m.Poll.Options {
		tag, err := e2e.PollTag(key, m.ID, o.ID)
		if err != nil {
			continue
		}
		if v := st.Votes[tag]; v != nil {
			out[o.ID] = v.Count
		}
	}
	return out
}

// ── Files ────────────────────────────────────────────────────────────────────

var uploadURLRE = regexp.MustCompile(`^/uploads/[0-9a-f]{32}$`)

// Upload encrypts data with a fresh key, uploads only the ciphertext, and
// returns the attachment to include in a message payload.
func (c *Client) Upload(ctx context.Context, channel int64, name string, data []byte) (e2e.Attachment, error) {
	keyB64, ct, err := e2e.EncryptFile(data)
	if err != nil {
		return e2e.Attachment{}, err
	}
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile("file", "blob")
	if err != nil {
		return e2e.Attachment{}, err
	}
	if _, err := fw.Write(ct); err != nil {
		return e2e.Attachment{}, err
	}
	if err := mw.Close(); err != nil {
		return e2e.Attachment{}, err
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url("/chat/upload"), &body)
	if err != nil {
		return e2e.Attachment{}, err
	}
	r.Header.Set("Content-Type", mw.FormDataContentType())
	if channel > 0 {
		r.Header.Set("X-Channel-ID", strconv.FormatInt(channel, 10))
	}
	c.authorize(r, true)
	resp, err := c.do(r)
	if err != nil {
		return e2e.Attachment{}, err
	}
	defer resp.Body.Close()
	var out struct {
		URL string `json:"url"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return e2e.Attachment{}, err
	}
	mt := mime.TypeByExtension(strings.ToLower(filepath.Ext(name)))
	if mt == "" {
		mt = http.DetectContentType(data)
	}
	if i := strings.IndexByte(mt, ';'); i > 0 { // like a browser File.type: no parameters
		mt = mt[:i]
	}
	if len(name) > 200 {
		name = name[:200]
	}
	return e2e.Attachment{URL: out.URL, Key: keyB64, Name: name, Type: mt, Size: int64(len(data))}, nil
}

// SendFile uploads data and posts it with an optional caption.
func (c *Client) SendFile(ctx context.Context, channel int64, name string, data []byte, caption string) (*Message, error) {
	att, err := c.Upload(ctx, channel, name, data)
	if err != nil {
		return nil, err
	}
	return c.SendPayload(ctx, channel, 0, e2e.MessagePayload{Text: caption, Attachments: []e2e.Attachment{att}})
}

// Download fetches and decrypts an attachment.
func (c *Client) Download(ctx context.Context, a e2e.Attachment) ([]byte, error) {
	return c.DownloadLimit(ctx, a, 1<<30)
}

// ErrDownloadTooLarge: the server sent more than DownloadLimit allows.
var ErrDownloadTooLarge = errors.New("attachment is larger than allowed")

// DownloadLimit is Download reading at most max bytes of ciphertext: use it
// when the plaintext size is known (a preview), so a server can't make the
// client buffer far more than the message declared.
func (c *Client) DownloadLimit(ctx context.Context, a e2e.Attachment, max int64) ([]byte, error) {
	if !uploadURLRE.MatchString(a.URL) {
		return nil, fmt.Errorf("not a hytte upload URL: %q", a.URL)
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url(a.URL), nil)
	if err != nil {
		return nil, err
	}
	c.authorize(r, false)
	resp, err := c.do(r)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	ct, err := io.ReadAll(io.LimitReader(resp.Body, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(ct)) > max {
		return nil, ErrDownloadTooLarge
	}
	return e2e.DecryptFile(a.Key, ct)
}
