package chat

import (
	"errors"
	"time"

	"hyttechat.com/hytte/internal/db"
)

// Scheduled send (1.3). The browser encrypts the message when it is
// scheduled; the server keeps the envelope and posts it at its time, after
// running the same checks as Post again. When the conversation key or the
// sender's identity changed meanwhile, the envelope waits ("reencrypt")
// until one of the sender's browsers encrypts it again.

// Schedule stores content to be posted by userID in channelID (parent > 0:
// as a thread reply) at sendAt (unix ms).
func (c *Chat) Schedule(userID, channelID int64, parent int, content string, sendAt int64) (db.ScheduledMessage, error) {
	if err := db.CheckSendAt(sendAt, time.Now()); err != nil {
		return db.ScheduledMessage{}, err
	}
	ch, err := c.Channel(channelID, userID)
	if err != nil {
		return db.ScheduledMessage{}, err
	}
	if err := c.checkContent(userID, ch, content); err != nil {
		return db.ScheduledMessage{}, err
	}
	if err := c.checkRoot(channelID, parent); err != nil {
		return db.ScheduledMessage{}, err
	}
	return c.db.AddScheduled(userID, channelID, parent, content, sendAt)
}

// checkRoot accepts parent 0 or a root message of channelID.
func (c *Chat) checkRoot(channelID int64, parent int) error {
	if parent <= 0 {
		return nil
	}
	r, err := c.db.GetMessage(parent)
	if errors.Is(err, db.ErrNotFound) || (err == nil && (r.Channel != channelID || r.Parent != 0)) {
		return ErrForbidden
	}
	return err
}

// ListScheduled returns userID's scheduled messages.
func (c *Chat) ListScheduled(userID int64) ([]db.ScheduledMessage, error) {
	return c.db.ListScheduled(userID)
}

// CancelScheduled deletes one of userID's scheduled messages.
func (c *Chat) CancelScheduled(userID, id int64) error { return c.db.CancelScheduled(userID, id) }

// EditScheduled replaces the content (if not "") and/or send time (if not
// 0) of one of userID's scheduled messages; new content must be encrypted
// for the conversation's current key. It is pending again afterwards.
func (c *Chat) EditScheduled(userID, id int64, content string, sendAt int64) (db.ScheduledMessage, error) {
	if content == "" && sendAt == 0 {
		return db.ScheduledMessage{}, db.ErrBadSendAt
	}
	cur, err := c.db.GetScheduled(userID, id)
	if err != nil {
		return db.ScheduledMessage{}, err
	}
	if sendAt != 0 {
		if err := db.CheckSendAt(sendAt, time.Now()); err != nil {
			return db.ScheduledMessage{}, err
		}
	}
	ch, err := c.Channel(cur.Channel, userID)
	if err != nil {
		return db.ScheduledMessage{}, err
	}
	if content != "" {
		if err := c.checkContent(userID, ch, content); err != nil {
			return db.ScheduledMessage{}, err
		}
	}
	return c.db.UpdateScheduled(userID, id, content, sendAt)
}

// Delivered is a scheduled message that was posted.
type Delivered struct {
	ScheduledID int64
	AuthorID    int64
	Message     Message
	Root        *Message
	Channel     Channel
}

// Reasons a scheduled message failed, shown to its sender.
const (
	failedNotMember = "You're no longer in this conversation"
	failedNoThread  = "The thread it replies to was deleted"
)

// SendDue posts the scheduled messages due at now. It returns what was
// posted and the scheduled messages whose state changed (failed or waiting
// for re-encryption), for the hub to announce.
func (c *Chat) SendDue(now time.Time) (sent []Delivered, changed []db.ScheduledMessage, err error) {
	due, err := c.db.DueScheduled(now, 100)
	if err != nil {
		return nil, nil, err
	}
	mark := func(s db.ScheduledMessage, status, reason string) error {
		u, err := c.db.SetScheduledStatus(s.ID, status, reason)
		if errors.Is(err, db.ErrNotFound) {
			return nil
		}
		if err == nil {
			changed = append(changed, u)
		}
		return err
	}
	for _, s := range due {
		ch, err := c.Channel(s.Channel, s.UserID)
		if errors.Is(err, ErrForbidden) {
			if err := mark(s, db.ScheduledFailed, failedNotMember); err != nil {
				return sent, changed, err
			}
			continue
		}
		if err != nil {
			return sent, changed, err
		}
		if err := c.checkContent(s.UserID, ch, s.Content); err != nil {
			// The conversation key rotated or the sender's identity changed:
			// the sender's browser re-encrypts it.
			if errors.Is(err, ErrKeyChanged) || errors.Is(err, ErrNotEncrypted) {
				if err := mark(s, db.ScheduledReencrypt, ""); err != nil {
					return sent, changed, err
				}
				continue
			}
			return sent, changed, err
		}
		m, ok, err := c.db.DeliverScheduled(s)
		if errors.Is(err, db.ErrNotFound) {
			if err := mark(s, db.ScheduledFailed, failedNoThread); err != nil {
				return sent, changed, err
			}
			continue
		}
		if err != nil {
			return sent, changed, err
		}
		if !ok {
			continue // cancelled or edited meanwhile
		}
		if err := c.db.MarkRead(s.UserID, s.Channel, m.ID); err != nil {
			return sent, changed, err
		}
		d := Delivered{ScheduledID: s.ID, AuthorID: s.UserID, Message: m, Channel: ch}
		if s.Parent > 0 {
			r, err := c.Root(s.Parent)
			if err != nil {
				return sent, changed, err
			}
			d.Root = &r
			d.Message.Followers = r.Followers
		}
		sent = append(sent, d)
	}
	return sent, changed, nil
}
