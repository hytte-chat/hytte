// Package chat holds hytte's conversation rules on top of the SQLite layer:
// who may read and write which channel, thread and DM, and what the server
// accepts as a message. Every message is end-to-end encrypted in the
// browser; the server checks only the envelope (current key epoch, the
// sender's own identity). The websocket hub calls it for every client action.
package chat

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"

	"hyttechat.com/hytte/internal/db"
)

// Message and Channel are the wire formats.
type (
	Message = db.Message
	Channel = db.Channel
)

var (
	// ErrForbidden hides whether a channel exists from non-members.
	ErrForbidden = errors.New("you don't have access to this conversation")
	// ErrNotEncrypted rejects anything that isn't an envelope for the
	// channel's current key from the sender's own identity, so a stale or
	// buggy client can never store plaintext.
	ErrNotEncrypted = errors.New("messages must be end-to-end encrypted with the conversation's current key")
	// ErrKeyChanged: the channel key rotated; the client re-encrypts and retries.
	ErrKeyChanged  = errors.New("the conversation key changed: try again")
	ErrNotPrivate  = errors.New("only private channels have invitations")
	ErrCantLeave   = errors.New("you can't leave this conversation")
	ErrBadReaction = errors.New("invalid reaction")
	// ErrAdminsOnly: a server setting reserves this to admins (Phase 10).
	ErrAdminsOnly = errors.New("only admins can do that on this server")
	// ErrTooLarge caps encrypted message envelopes (HYT-08a).
	ErrTooLarge = errors.New("message exceeds maximum size (256 KiB)")
	// ErrTooMany: a request names more users or keys than any real one
	// needs (L-6). Checked before touching the database.
	ErrTooMany = errors.New("too many users or keys in one request")
	// ErrBotVote: bot accounts can't vote in polls.
	ErrBotVote = errors.New("bots can't vote in polls")
)

const maxEnvelopeBytes = 256 << 10

// EnvelopePrefix marks a message envelope (see static/js/e2e.js).
const EnvelopePrefix = "E2:"

// Envelope is the part of a message the server can see.
type Envelope struct {
	V     int    `json:"v"`
	Epoch int    `json:"e"`
	Key   int64  `json:"k"`           // sender identity key ID
	UUID  string `json:"u,omitempty"` // client-generated message UUID (v3, HYT-19)
	Seq   int    `json:"q,omitempty"` // monotonic edit counter (v3, HYT-19)
	IV    string `json:"iv"`
	CT    string `json:"ct"`
	Sig   string `json:"sig"`
}

// ParseEnvelope decodes content; ok is false for anything else.
func ParseEnvelope(content string) (Envelope, bool) {
	if !strings.HasPrefix(content, EnvelopePrefix) {
		return Envelope{}, false
	}
	raw, err := base64.StdEncoding.DecodeString(content[len(EnvelopePrefix):])
	if err != nil {
		return Envelope{}, false
	}
	var e Envelope
	if json.Unmarshal(raw, &e) != nil || (e.V != 2 && e.V != 3) || e.Epoch < 1 || e.Key < 1 ||
		e.IV == "" || e.CT == "" || e.Sig == "" {
		return Envelope{}, false
	}
	if e.V == 3 && (e.UUID == "" || len(e.UUID) > 64 || e.Seq < 0) {
		return Envelope{}, false
	}
	return e, true
}

// Chat applies the rules; storage is in db.
type Chat struct {
	db *db.DB
}

// New returns a Chat backed by database.
func New(database *db.DB) *Chat {
	return &Chat{db: database}
}

// Channel returns channel id if userID may use it.
func (c *Chat) Channel(id, userID int64) (Channel, error) {
	ch, err := c.db.GetChannel(id)
	if errors.Is(err, db.ErrNotFound) || (err == nil && !ch.HasMember(userID)) {
		return Channel{}, ErrForbidden
	}
	return ch, err
}

// ChannelByID returns channel id without checking a specific user's membership
// (for internal hub broadcasts such as huddle disconnect cleanup).
func (c *Chat) ChannelByID(id int64) (Channel, error) { return c.db.GetChannel(id) }

// Channels lists the conversations userID can see, with unread counts.
func (c *Chat) Channels(userID int64) ([]Channel, error) { return c.db.ChannelsFor(userID) }

// Users lists every user with their public identity keys.
func (c *Chat) Users() ([]db.UserInfo, error) { return c.db.Users() }

// User returns one user with their public identity keys.
func (c *Chat) User(id int64) (db.UserInfo, error) { return c.db.User(id) }

// Keys lists the channel keys wrapped for userID (channelID 0: all).
func (c *Chat) Keys(userID, channelID int64) ([]db.WrappedKey, error) {
	return c.db.KeysFor(userID, channelID)
}

// Account returns userID's key state (current identity, recovery saved).
func (c *Chat) Account(userID int64) (db.AccountKeys, error) { return c.db.Keys(userID) }

// KeyRequests lists the key requests userID's browser may fulfil.
func (c *Chat) KeyRequests(userID int64) ([]db.KeyRequest, error) { return c.db.KeyRequestsFor(userID) }

// message returns message id and its channel if userID may use them.
func (c *Chat) message(id int, userID int64) (Message, Channel, error) {
	m, err := c.db.GetMessage(id)
	if errors.Is(err, db.ErrNotFound) {
		return Message{}, Channel{}, ErrForbidden
	}
	if err != nil {
		return Message{}, Channel{}, err
	}
	ch, err := c.Channel(m.Channel, userID)
	return m, ch, err
}

// checkContent accepts only an envelope for the channel's current epoch,
// signed by userID's current identity.
func (c *Chat) checkContent(userID int64, ch Channel, content string) error {
	if len(content) > maxEnvelopeBytes {
		return ErrTooLarge
	}
	e, ok := ParseEnvelope(content)
	// Legacy v2 envelopes (no UUID/seq replay protection) are still read,
	// but nothing new may be written with them.
	if !ok || e.V != 3 {
		return ErrNotEncrypted
	}
	kid, err := c.db.CurrentKeyID(userID)
	if err != nil {
		return err
	}
	if kid == 0 || e.Key != kid {
		return ErrNotEncrypted
	}
	if ch.Epoch == 0 || ch.Rotate || e.Epoch != ch.Epoch {
		return ErrKeyChanged
	}
	return nil
}

// Post stores a message (parent > 0: a thread reply) and returns it with its
// channel. For a reply it also returns the updated thread root.
func (c *Chat) Post(userID, channelID int64, parent int, content string) (m Message, root *Message, ch Channel, err error) {
	if ch, err = c.Channel(channelID, userID); err != nil {
		return
	}
	if err = c.checkContent(userID, ch, content); err != nil {
		return
	}
	// Mentions are inside the ciphertext: a mentioned user's own browser
	// sends "follow" after decrypting.
	if m, err = c.db.AddMessage(channelID, parent, userID, content); err != nil {
		if errors.Is(err, db.ErrNotFound) {
			err = ErrForbidden
		}
		return
	}
	if err = c.db.MarkRead(userID, channelID, m.ID); err != nil {
		return
	}
	if parent > 0 {
		r, err2 := c.Root(parent)
		if err2 != nil {
			err = err2
			return
		}
		root = &r
		m.Followers = r.Followers
	}
	return m, root, ch, nil
}

// Root returns a thread root with its summary and followers.
func (c *Chat) Root(id int) (Message, error) {
	r, err := c.db.GetMessage(id)
	if err != nil {
		return Message{}, err
	}
	r.Followers, err = c.db.FollowerNames(id)
	return r, err
}

// Edit changes userID's own message.
func (c *Chat) Edit(userID int64, id int, content string) (Message, Channel, error) {
	_, ch, err := c.message(id, userID)
	if err != nil {
		return Message{}, Channel{}, err
	}
	if err := c.checkContent(userID, ch, content); err != nil {
		return Message{}, Channel{}, err
	}
	m, err := c.db.EditMessage(id, userID, content)
	return m, ch, err
}

// Delete removes userID's own message; a thread root takes its replies with
// it. For a reply, root is the updated thread root.
func (c *Chat) Delete(userID int64, id int) (m Message, root *Message, ch Channel, err error) {
	if _, ch, err = c.message(id, userID); err != nil {
		return
	}
	if m, err = c.db.DeleteMessage(id, userID); err != nil {
		return
	}
	if m.Parent > 0 {
		r, err2 := c.Root(m.Parent)
		if err2 == nil {
			root = &r
		}
	}
	return m, root, ch, nil
}

// React toggles userID's reaction on a message. tag is a keyed hash of the
// emoji (equal emoji, equal tag), enc the emoji encrypted with the channel key.
func (c *Chat) React(userID int64, id int, tag, enc string) (Message, Channel, error) {
	if !validB64(tag, 16, 16) || !validB64(enc, 12+16+1, 12+16+64) {
		return Message{}, Channel{}, ErrBadReaction
	}
	_, ch, err := c.message(id, userID)
	if err != nil {
		return Message{}, Channel{}, err
	}
	m, err := c.db.ToggleReaction(id, tag, enc, userID)
	return m, ch, err
}

func validB64(s string, min, max int) bool {
	if len(s) > base64.StdEncoding.EncodedLen(max) {
		return false
	}
	b, err := base64.StdEncoding.DecodeString(s)
	return err == nil && len(b) >= min && len(b) <= max
}

// History returns a page of a channel (parent 0) or a thread. For a thread,
// root is its root message (with followers), so the client can show it on
// top of the replies and whether username follows it.
func (c *Chat) History(userID int64, channelID int64, parent, before, limit int) (msgs []Message, more bool, root *Message, err error) {
	return c.history(userID, channelID, parent, before, limit, false)
}

// IndexHistory is History for the browser's search index (Phase 11): it
// reads in the background, so nothing is marked as read.
func (c *Chat) IndexHistory(userID int64, channelID int64, parent, before, limit int) (msgs []Message, more bool, root *Message, err error) {
	return c.history(userID, channelID, parent, before, limit, true)
}

func (c *Chat) history(userID int64, channelID int64, parent, before, limit int, quiet bool) (msgs []Message, more bool, root *Message, err error) {
	ch, err := c.Channel(channelID, userID)
	if err != nil {
		return
	}
	if parent > 0 {
		r, err2 := c.Root(parent)
		if err2 != nil || r.Channel != channelID || r.Parent != 0 {
			err = ErrForbidden
			return
		}
		root = &r
	}
	msgs, more, err = c.db.History(channelID, parent, before, limit)
	if err != nil {
		return
	}
	if parent > 0 && before == 0 && len(msgs) > 0 && !quiet {
		_ = c.db.MarkThreadRead(userID, parent, msgs[len(msgs)-1].ID)
	}
	if parent == 0 && len(msgs) > 0 {
		err = c.db.FillThreadUnread(userID, ch.Kind, msgs)
	}
	if err == nil {
		err = c.db.FillPolls(userID, msgs)
	}
	if err == nil && root != nil {
		if p, err2 := c.db.GetPoll(root.ID, userID); err2 == nil {
			root.Poll = p
		}
	}
	return
}

// Follow sets whether userID follows thread root id; returns the root.
func (c *Chat) Follow(userID int64, id int, on bool) (Message, Channel, error) {
	m, ch, err := c.message(id, userID)
	if err != nil {
		return Message{}, Channel{}, err
	}
	if m.Parent != 0 {
		return Message{}, Channel{}, ErrForbidden
	}
	if err := c.db.SetFollow(id, userID, on); err != nil {
		return Message{}, Channel{}, err
	}
	r, err := c.Root(id)
	return r, ch, err
}

// CreateChannel creates a public or private channel; memberNames are the
// initial members of a private channel besides the creator. It starts
// without a key: the creator's browser makes epoch 1 right away (the key
// wrapping is bound to the channel ID, which exists only now).
// Request size caps (L-6).
const (
	maxNamesPerRequest = 200
	maxKeysPerRequest  = 2000
)

func (c *Chat) CreateChannel(userID int64, nc db.NewChannel, memberNames []string) (Channel, error) {
	if len(memberNames) > maxNamesPerRequest {
		return Channel{}, ErrTooMany
	}
	if err := c.adminsOnly(userID, func(s db.ServerSettings) bool { return s.ChannelCreation == "admins" }); err != nil {
		return Channel{}, err
	}
	if nc.Kind == db.KindPrivate {
		ids, err := c.db.UserIDs(memberNames)
		if err != nil {
			return Channel{}, err
		}
		nc.Members = ids
	}
	return c.db.CreateChannel(nc, userID)
}

// OpenDM finds or creates the DM/group between userID and the named users.
// Like a new channel, a new conversation gets its first key from the
// creator's browser.
func (c *Chat) OpenDM(userID int64, names []string) (Channel, bool, error) {
	if len(names) >= db.MaxGroup {
		return Channel{}, false, db.ErrGroupSize
	}
	ids, err := c.db.UserIDs(names)
	if err != nil {
		return Channel{}, false, err
	}
	return c.db.OpenDM(append(ids, userID))
}

// Rotate starts a new key epoch (from+1) in a channel userID is a member of:
// the first key of a channel, or a new one after someone left.
func (c *Chat) Rotate(userID, channelID int64, from int, keys []db.WrappedKey) (Channel, error) {
	if len(keys) > maxKeysPerRequest {
		return Channel{}, ErrTooMany
	}
	ch, err := c.Channel(channelID, userID)
	if err != nil {
		return Channel{}, err
	}
	kid, err := c.db.CurrentKeyID(userID)
	if err != nil {
		return Channel{}, err
	}
	if _, err := c.db.Rotate(ch, kid, from, keys); err != nil {
		if errors.Is(err, db.ErrStaleEpoch) {
			err = ErrKeyChanged
		}
		return Channel{}, err
	}
	return c.db.GetChannel(channelID)
}

// ShareKeys stores channel keys userID wrapped for other members (fulfilling
// key requests) and returns the ones that were new, for their recipients.
func (c *Chat) ShareKeys(userID, channelID int64, keys []db.WrappedKey) (Channel, []db.WrappedKey, error) {
	if len(keys) > maxKeysPerRequest {
		return Channel{}, nil, ErrTooMany
	}
	ch, err := c.Channel(channelID, userID)
	if err != nil {
		return Channel{}, nil, err
	}
	kid, err := c.db.CurrentKeyID(userID)
	if err != nil {
		return Channel{}, nil, err
	}
	added, err := c.db.ShareKeys(ch, kid, keys)
	return ch, added, err
}

// RejectKeyShare drops an unwrappable key share for userID's current identity
// and re-opens the key request so an honest member can fulfil it (HYT-05b).
func (c *Chat) RejectKeyShare(userID, channelID int64, epoch int, senderKey int64) (Channel, bool, error) {
	ch, err := c.Channel(channelID, userID)
	if err != nil {
		return Channel{}, false, err
	}
	kid, err := c.db.CurrentKeyID(userID)
	if err != nil {
		return Channel{}, false, err
	}
	ok, err := c.db.RejectKeyShare(ch, kid, epoch, senderKey)
	return ch, ok, err
}

// Invite adds users to a private channel userID is a member of. It returns
// the updated channel and the IDs that were added.
func (c *Chat) Invite(userID, channelID int64, names []string) (Channel, error) {
	if len(names) > maxNamesPerRequest {
		return Channel{}, ErrTooMany
	}
	ch, err := c.Channel(channelID, userID)
	if err != nil {
		return Channel{}, err
	}
	if ch.Kind != db.KindPrivate {
		return Channel{}, ErrNotPrivate
	}
	ids, err := c.db.UserIDs(names)
	if err != nil {
		return Channel{}, err
	}
	if err := c.db.AddMembers(channelID, ids); err != nil {
		return Channel{}, err
	}
	return c.db.GetChannel(channelID)
}

// Leave takes userID out of a private channel or group DM and returns the
// channel as it is afterwards, for the remaining members.
func (c *Chat) Leave(userID, channelID int64) (Channel, error) {
	ch, err := c.Channel(channelID, userID)
	if err != nil {
		return Channel{}, err
	}
	if ch.Kind != db.KindPrivate && ch.Kind != db.KindGroup {
		return Channel{}, ErrCantLeave
	}
	if err := c.db.RemoveMember(channelID, userID); err != nil {
		return Channel{}, err
	}
	return c.db.GetChannel(channelID)
}

// SetTopic changes the topic of a channel userID can use.
func (c *Chat) SetTopic(userID, channelID int64, topic string) (Channel, error) {
	ch, err := c.Channel(channelID, userID)
	if err != nil {
		return Channel{}, err
	}
	if ch.Kind == db.KindDM || ch.Kind == db.KindGroup {
		return Channel{}, ErrForbidden
	}
	if err := c.db.SetTopic(channelID, topic); err != nil {
		return Channel{}, err
	}
	return c.db.GetChannel(channelID)
}

// MarkRead records how far userID has read a channel.
func (c *Chat) MarkRead(userID, channelID int64, id int) error {
	if _, err := c.Channel(channelID, userID); err != nil {
		return err
	}
	return c.db.MarkRead(userID, channelID, id)
}

// MarkThreadRead records how far userID has read a thread.
func (c *Chat) MarkThreadRead(userID, channelID int64, rootID, replyID int) error {
	if _, err := c.Channel(channelID, userID); err != nil {
		return err
	}
	return c.db.MarkThreadRead(userID, rootID, replyID)
}

// Download returns a channel's log as JSON plus a file name for it.
func (c *Chat) Download(userID, channelID int64) ([]byte, string, error) {
	ch, err := c.Channel(channelID, userID)
	if err != nil {
		return nil, "", err
	}
	data, err := c.db.DownloadMessages(channelID)
	name := ch.Name
	if name == "" {
		name = "dm"
	}
	return data, name, err
}

// adminsOnly fails with ErrAdminsOnly if restricted(settings) and userID
// isn't an admin.
func (c *Chat) adminsOnly(userID int64, restricted func(db.ServerSettings) bool) error {
	s, err := c.db.Settings()
	if err != nil {
		return err
	}
	if !restricted(s) {
		return nil
	}
	admin, err := c.db.IsAdmin(userID)
	if err != nil {
		return err
	}
	if !admin {
		return ErrAdminsOnly
	}
	return nil
}

// Flags returns userID's role and account state.
func (c *Chat) Flags(userID int64) (db.UserFlags, error) { return c.db.Flags(userID) }

// Settings returns the server settings.
func (c *Chat) Settings() (db.ServerSettings, error) { return c.db.Settings() }

// AdminIDs lists the active admins.
func (c *Chat) AdminIDs() ([]int64, error) { return c.db.AdminIDs() }

// OpenReports counts unresolved reports.
func (c *Chat) OpenReports() (int, error) { return c.db.OpenReportCount() }

// AnyChannel returns a channel whoever asks (admin actions, events).
func (c *Chat) AnyChannel(id int64) (Channel, error) { return c.db.GetChannel(id) }

// Report files userID's report of message id (D10.4). content is the text
// their browser decrypted; it's what admins get to see.
func (c *Chat) Report(userID int64, reporter string, id int, reason, content string) (db.Report, error) {
	m, ch, err := c.message(id, userID)
	if err != nil {
		return db.Report{}, err
	}
	return c.db.AddReport(reporter, m, ch, reason, content)
}

// RemoveMessage deletes any message (an admin acting on a report) and
// returns it with its channel and, for a reply, the updated thread root.
func (c *Chat) RemoveMessage(id int) (m Message, root *Message, ch Channel, err error) {
	if m, err = c.db.RemoveMessage(id); err != nil {
		return
	}
	if ch, err = c.db.GetChannel(m.Channel); errors.Is(err, db.ErrNotFound) {
		// An archived channel: nobody has it open.
		err = nil
	}
	if err != nil {
		return
	}
	if m.Parent > 0 {
		if r, err2 := c.Root(m.Parent); err2 == nil {
			root = &r
		}
	}
	return m, root, ch, nil
}

// GetMessage returns a single message and its channel if userID has access.
// Non-existent and unauthorized messages both return ErrForbidden so callers
// can't probe private channels or deleted IDs.
func (c *Chat) GetMessage(userID int64, id int) (Message, Channel, error) {
	m, ch, err := c.message(id, userID)
	if err != nil {
		return Message{}, Channel{}, err
	}
	if p, err2 := c.db.GetPoll(m.ID, userID); err2 == nil {
		m.Poll = p
	}
	return m, ch, nil
}

// MessageContext returns a window of messages around id (up to half before and
// half after), along with the target message, its channel, and (if id is a
// reply) its thread root.
func (c *Chat) MessageContext(userID int64, id, half int) (msgs []Message, moreBefore, moreAfter bool, target Message, root *Message, ch Channel, err error) {
	target, ch, err = c.message(id, userID)
	if err != nil {
		return
	}
	if target.Parent > 0 {
		r, err2 := c.Root(target.Parent)
		if err2 != nil || r.Channel != ch.ID || r.Parent != 0 {
			err = ErrForbidden
			return
		}
		root = &r
	}
	msgs, moreBefore, moreAfter, err = c.db.MessageContext(ch.ID, target.Parent, target.ID, half)
	if err != nil {
		return
	}
	if target.Parent == 0 && len(msgs) > 0 {
		err = c.db.FillThreadUnread(userID, ch.Kind, msgs)
	}
	if err == nil {
		err = c.db.FillPolls(userID, msgs)
	}
	if err == nil && root != nil {
		if p, err2 := c.db.GetPoll(root.ID, userID); err2 == nil {
			root.Poll = p
		}
	}
	return
}

// HistoryAfter returns up to limit messages strictly newer than after in a
// channel (parent 0) or thread (parent > 0).
func (c *Chat) HistoryAfter(userID int64, channelID int64, parent, after, limit int) (msgs []Message, more bool, err error) {
	ch, err := c.Channel(channelID, userID)
	if err != nil {
		return nil, false, err
	}
	if parent > 0 {
		r, err2 := c.Root(parent)
		if err2 != nil || r.Channel != channelID || r.Parent != 0 {
			return nil, false, ErrForbidden
		}
	}
	msgs, more, err = c.db.HistoryAfter(channelID, parent, after, limit)
	if err != nil {
		return nil, false, err
	}
	if parent == 0 && len(msgs) > 0 {
		err = c.db.FillThreadUnread(userID, ch.Kind, msgs)
	}
	if err == nil {
		err = c.db.FillPolls(userID, msgs)
	}
	return msgs, more, err
}

// PinMessage pins message id in its channel. In public channels, respects the
// server's pinning policy; in private channels and DMs, any member may pin.
func (c *Chat) PinMessage(userID int64, id int) (db.Pin, int, Channel, error) {
	m, ch, err := c.message(id, userID)
	if err != nil {
		return db.Pin{}, 0, Channel{}, err
	}
	if ch.Public() {
		if err := c.adminsOnly(userID, func(s db.ServerSettings) bool { return s.Pinning == "admins" }); err != nil {
			return db.Pin{}, 0, Channel{}, err
		}
	}
	pin, count, err := c.db.PinMessage(ch.ID, m.ID, userID)
	return pin, count, ch, err
}

// UnpinMessage removes a pin from message id.
func (c *Chat) UnpinMessage(userID int64, id int) (int, Channel, error) {
	m, ch, err := c.message(id, userID)
	if err != nil {
		return 0, Channel{}, err
	}
	if ch.Public() {
		if err := c.adminsOnly(userID, func(s db.ServerSettings) bool { return s.Pinning == "admins" }); err != nil {
			return 0, Channel{}, err
		}
	}
	count, err := c.db.UnpinMessage(ch.ID, m.ID)
	return count, ch, err
}

// PinCount returns the current number of pinned messages in channelID.
func (c *Chat) PinCount(channelID int64) (int, error) { return c.db.PinCount(channelID) }

// ListPins returns all pinned messages in channelID if userID has access.
func (c *Chat) ListPins(userID, channelID int64) ([]db.Pin, error) {
	if _, err := c.Channel(channelID, userID); err != nil {
		return nil, err
	}
	return c.db.ListPins(channelID)
}

// AddBookmark saves message id personally for userID.
func (c *Chat) AddBookmark(userID int64, id int) (db.Bookmark, error) {
	if _, _, err := c.message(id, userID); err != nil {
		return db.Bookmark{}, err
	}
	return c.db.AddBookmark(userID, id)
}

// RemoveBookmark removes userID's personal bookmark for message id.
func (c *Chat) RemoveBookmark(userID int64, id int) error {
	return c.db.RemoveBookmark(userID, id)
}

// ListBookmarks lists userID's saved messages across accessible channels.
func (c *Chat) ListBookmarks(userID int64) ([]db.Bookmark, error) {
	return c.db.ListBookmarks(userID)
}

// BookmarkedIDs lists the IDs of messages saved by userID.
func (c *Chat) BookmarkedIDs(userID int64) ([]int, error) {
	return c.db.BookmarkedIDs(userID)
}

// UnreadThreads lists followed thread roots with unread replies for userID.
func (c *Chat) UnreadThreads(userID int64, limit int) ([]Message, error) {
	return c.db.UnreadThreads(userID, limit)
}

// CreatePoll posts an encrypted poll message and records its server-side vote rules.
func (c *Chat) CreatePoll(userID, channelID int64, parent int, content string, multi, anonymous bool, closesAt int64) (Message, *Message, Channel, error) {
	m, root, ch, err := c.Post(userID, channelID, parent, content)
	if err != nil {
		return Message{}, nil, Channel{}, err
	}
	if err := c.db.CreatePoll(m.ID, ch.ID, multi, anonymous, closesAt); err != nil {
		return Message{}, nil, Channel{}, err
	}
	p, err := c.db.GetPoll(m.ID, 0)
	if err != nil {
		return Message{}, nil, Channel{}, err
	}
	m.Poll = p
	return m, root, ch, nil
}

// VotePoll toggles userID's vote for an HMAC option tag on a poll. Returns both
// a broadcast-safe PollState (no per-user MyTags) and userID's own PollState.
func (c *Chat) VotePoll(userID int64, messageID int, tag string) (pubState, userState *db.PollState, ch Channel, err error) {
	if !validB64(tag, 16, 16) {
		return nil, nil, Channel{}, ErrBadReaction
	}
	// Polls are for people: a bot (often scripted, and one person may run
	// several) must not add votes.
	if isBot, err := c.db.IsBot(userID); err != nil || isBot {
		if err == nil {
			err = ErrBotVote
		}
		return nil, nil, Channel{}, err
	}
	_, ch, err = c.message(messageID, userID)
	if err != nil {
		return nil, nil, Channel{}, err
	}
	userState, err = c.db.TogglePollVote(messageID, tag, userID)
	if err != nil {
		return nil, nil, Channel{}, err
	}
	pubState, err = c.db.GetPoll(messageID, 0)
	return pubState, userState, ch, err
}

// ClosePoll closes a poll early; only the poll's author or a server admin may close it.
func (c *Chat) ClosePoll(userID int64, messageID int) (*db.PollState, Channel, error) {
	m, ch, err := c.message(messageID, userID)
	if err != nil {
		return nil, Channel{}, err
	}
	if m.AuthorID() != userID {
		admin, err := c.db.IsAdmin(userID)
		if err != nil {
			return nil, Channel{}, err
		}
		if !admin {
			return nil, Channel{}, ErrForbidden
		}
	}
	pub, err := c.db.ClosePoll(messageID, 0)
	return pub, ch, err
}

// SetStatus sets or clears userID's custom status message.
func (c *Chat) SetStatus(userID int64, emoji, text string, expiresAt int64) (db.UserStatus, error) {
	return c.db.SetUserStatus(userID, emoji, text, expiresAt)
}

// ListCustomEmoji lists all custom server emoji.
func (c *Chat) ListCustomEmoji() ([]db.CustomEmoji, error) {
	return c.db.ListCustomEmoji()
}

// Prefs returns userID's sealed client preferences.
func (c *Chat) Prefs(userID int64) (db.Prefs, error) { return c.db.GetPrefs(userID) }

// SetPrefs stores userID's sealed client preferences if base is current
// (db.ErrPrefsConflict with the stored ones otherwise).
func (c *Chat) SetPrefs(userID int64, data string, base int64) (db.Prefs, error) {
	return c.db.SetPrefs(userID, data, base)
}

// SetRetention configures disappearing-message retention for channelID (0 = off).
// Public channels require admin; private channels require creator or admin;
// DMs/groups allow any member.
func (c *Chat) SetRetention(userID, channelID, seconds int64) (Channel, error) {
	ch, err := c.Channel(channelID, userID)
	if err != nil {
		return Channel{}, err
	}
	if ch.Public() {
		admin, err := c.db.IsAdmin(userID)
		if err != nil {
			return Channel{}, err
		}
		if !admin {
			return Channel{}, ErrAdminsOnly
		}
	} else if ch.Kind == db.KindPrivate && ch.CreatedBy != 0 && ch.CreatedBy != userID {
		admin, err := c.db.IsAdmin(userID)
		if err != nil {
			return Channel{}, err
		}
		if !admin {
			return Channel{}, ErrForbidden
		}
	}
	if err := c.db.SetChannelRetention(channelID, seconds); err != nil {
		return Channel{}, err
	}
	return c.db.GetChannel(channelID)
}
