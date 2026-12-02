// Package chat holds hytte's conversation rules on top of the SQLite layer:
// who may read and write which channel, thread and DM, and what an encrypted
// channel accepts. The websocket hub calls it for every client action.
package chat

import (
	"errors"
	"regexp"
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
	// ErrNeedsEncryption rejects plaintext posted into an E2E channel, so a
	// stale or buggy client can't leak a message.
	ErrNeedsEncryption = errors.New("this conversation is end-to-end encrypted: unlock it before posting")
	ErrNotPrivate      = errors.New("only private channels have invitations")
	ErrCantLeave       = errors.New("you can't leave this conversation")
)

// encPrefix marks ciphertext (see static/js/e2e.js).
const encPrefix = "ENC:"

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

// Channels lists the conversations userID can see, with unread counts.
func (c *Chat) Channels(userID int64) ([]Channel, error) { return c.db.ChannelsFor(userID) }

// Usernames lists every user.
func (c *Chat) Usernames() ([]string, error) { return c.db.Usernames() }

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

func checkContent(ch Channel, content string) error {
	if ch.E2E && !strings.HasPrefix(content, encPrefix) {
		return ErrNeedsEncryption
	}
	return nil
}

// Post stores a message (parent > 0: a thread reply) and returns it with its
// channel. For a reply it also returns the updated thread root.
func (c *Chat) Post(userID, channelID int64, parent int, content string) (m Message, root *Message, ch Channel, err error) {
	if ch, err = c.Channel(channelID, userID); err != nil {
		return
	}
	if err = checkContent(ch, content); err != nil {
		return
	}
	if m, err = c.db.AddMessage(channelID, parent, userID, content); err != nil {
		if errors.Is(err, db.ErrNotFound) {
			err = ErrForbidden
		}
		return
	}
	threadID := m.ID
	if parent > 0 {
		threadID = parent
	}
	// Plaintext mentions follow the thread on the server. In E2E channels
	// the mentioned user's device sends "follow" after decrypting.
	if !ch.E2E {
		if HasBroadcastAll(content) {
			_ = c.db.FollowChannel(threadID, channelID, userID)
		} else if names := Mentions(content); len(names) > 0 {
			for _, n := range names {
				if ids, err := c.db.UserIDs([]string{n}); err == nil && ch.HasMember(ids[0]) {
					c.db.SetFollow(threadID, ids[0], true)
				}
			}
		}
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
	if err := checkContent(ch, content); err != nil {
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

// React toggles userID's emoji on a message.
func (c *Chat) React(userID int64, id int, emoji string) (Message, Channel, error) {
	_, ch, err := c.message(id, userID)
	if err != nil {
		return Message{}, Channel{}, err
	}
	m, err := c.db.ToggleReaction(id, emoji, userID)
	return m, ch, err
}

// History returns a page of a channel (parent 0) or a thread. For a thread,
// root is its root message (with followers), so the client can show it on
// top of the replies and whether username follows it.
func (c *Chat) History(userID int64, channelID int64, parent, before, limit int) (msgs []Message, more bool, root *Message, err error) {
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
	if parent > 0 && before == 0 && len(msgs) > 0 {
		_ = c.db.MarkThreadRead(userID, parent, msgs[len(msgs)-1].ID)
	}
	if parent == 0 && len(msgs) > 0 {
		err = c.db.FillThreadUnread(userID, ch.Kind, msgs)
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
// initial members of a private channel besides the creator.
func (c *Chat) CreateChannel(userID int64, nc db.NewChannel, memberNames []string) (Channel, error) {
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
func (c *Chat) OpenDM(userID int64, names []string, e2e bool, salt, check string) (Channel, bool, error) {
	ids, err := c.db.UserIDs(names)
	if err != nil {
		return Channel{}, false, err
	}
	return c.db.OpenDM(append(ids, userID), e2e, salt, check)
}

// Invite adds users to a private channel userID is a member of. It returns
// the updated channel and the IDs that were added.
func (c *Chat) Invite(userID, channelID int64, names []string) (Channel, error) {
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

// SetCheck stores the first E2E check value of a channel.
func (c *Chat) SetCheck(userID, channelID int64, check string) (Channel, error) {
	if _, err := c.Channel(channelID, userID); err != nil {
		return Channel{}, err
	}
	if err := c.db.SetCheck(channelID, check); err != nil {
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

var mentionRE = regexp.MustCompile(`(?:^|[^\w@])@([A-Za-z0-9_-]{1,32})\b`)

// HasBroadcastAll reports whether content mentions @channel or @all.
func HasBroadcastAll(content string) bool {
	for _, m := range mentionRE.FindAllStringSubmatch(content, -1) {
		n := strings.ToLower(m[1])
		if n == "channel" || n == "all" {
			return true
		}
	}
	return false
}

// Mentions returns the distinct usernames @-mentioned in a plaintext message
// (not the broadcast mentions @channel, @all, @here).
func Mentions(content string) []string {
	seen := map[string]bool{}
	var out []string
	for _, m := range mentionRE.FindAllStringSubmatch(content, -1) {
		n := strings.ToLower(m[1])
		if n == "channel" || n == "all" || n == "here" || seen[n] {
			continue
		}
		seen[n] = true
		out = append(out, m[1])
	}
	return out
}
