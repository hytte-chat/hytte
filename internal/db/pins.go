package db

import (
	"database/sql"
	"errors"
	"time"
)

// Pin is a pinned message in a channel, along with who pinned it and when.
type Pin struct {
	Message  Message `json:"message"`
	PinnedBy string  `json:"pinnedBy,omitempty"`
	PinnedAt int64   `json:"pinnedAt"` // unix ms
}

// Bookmark is a message saved personally by a user.
type Bookmark struct {
	Message   Message `json:"message"`
	CreatedAt int64   `json:"createdAt"` // unix ms
}

// PinMessage pins messageID in channelID on behalf of userID (idempotent) and
// returns the pin record along with the channel's updated pin count.
func (d *DB) PinMessage(channelID int64, messageID int, userID int64) (Pin, int, error) {
	now := time.Now().UnixMilli()
	if _, err := d.sql.Exec(`
		INSERT OR IGNORE INTO channel_pins (channel_id, message_id, pinned_by, pinned_at)
		VALUES (?, ?, ?, ?)`, channelID, messageID, userID, now); err != nil {
		return Pin{}, 0, err
	}
	var pinnedBy sql.NullString
	var pinnedAt int64
	err := d.sql.QueryRow(`
		SELECT u.username, cp.pinned_at
		FROM channel_pins cp
		LEFT JOIN users u ON u.id = cp.pinned_by
		WHERE cp.channel_id = ? AND cp.message_id = ?`, channelID, messageID).Scan(&pinnedBy, &pinnedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Pin{}, 0, ErrNotFound
	}
	if err != nil {
		return Pin{}, 0, err
	}
	m, err := d.GetMessage(messageID)
	if err != nil {
		return Pin{}, 0, err
	}
	count, err := d.PinCount(channelID)
	if err != nil {
		return Pin{}, 0, err
	}
	return Pin{Message: m, PinnedBy: pinnedBy.String, PinnedAt: pinnedAt}, count, nil
}

// UnpinMessage removes a pin from channelID and returns the updated pin count.
func (d *DB) UnpinMessage(channelID int64, messageID int) (int, error) {
	if _, err := d.sql.Exec(`DELETE FROM channel_pins WHERE channel_id = ? AND message_id = ?`, channelID, messageID); err != nil {
		return 0, err
	}
	return d.PinCount(channelID)
}

// PinCount returns how many messages are currently pinned in channelID.
func (d *DB) PinCount(channelID int64) (int, error) {
	var n int
	err := d.sql.QueryRow(`SELECT COUNT(*) FROM channel_pins WHERE channel_id = ?`, channelID).Scan(&n)
	return n, err
}

// ListPins returns all pinned messages in channelID, most recently pinned first.
func (d *DB) ListPins(channelID int64) ([]Pin, error) {
	rows, err := d.sql.Query(`
		SELECT m.id, m.channel_id, COALESCE(m.parent_id, 0), m.user_id, u.username,
		       m.content, m.created_at, m.edited,
		       (SELECT COUNT(*) FROM messages r WHERE r.parent_id = m.id),
		       COALESCE((SELECT MAX(r.created_at) FROM messages r WHERE r.parent_id = m.id), 0),
		       1,
		       COALESCE(pu.username, ''), cp.pinned_at
		FROM channel_pins cp
		JOIN messages m ON m.id = cp.message_id
		JOIN users u ON u.id = m.user_id
		LEFT JOIN users pu ON pu.id = cp.pinned_by
		WHERE cp.channel_id = ?
		ORDER BY cp.pinned_at DESC, cp.message_id DESC`, channelID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var msgs []Message
	type meta struct {
		by string
		at int64
	}
	var metas []meta
	for rows.Next() {
		var m Message
		var mt meta
		if err := rows.Scan(
			&m.ID, &m.Channel, &m.Parent, &m.authorID, &m.Author,
			&m.Content, &m.TS, &m.Edited, &m.Replies, &m.LastReply, &m.Pinned,
			&mt.by, &mt.at,
		); err != nil {
			return nil, err
		}
		msgs = append(msgs, m)
		metas = append(metas, mt)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	if err := d.attach(msgs); err != nil {
		return nil, err
	}
	out := make([]Pin, len(msgs))
	for i := range msgs {
		out[i] = Pin{Message: msgs[i], PinnedBy: metas[i].by, PinnedAt: metas[i].at}
	}
	return out, nil
}

// AddBookmark saves messageID for userID (idempotent).
func (d *DB) AddBookmark(userID int64, messageID int) (Bookmark, error) {
	now := time.Now().UnixMilli()
	if _, err := d.sql.Exec(`
		INSERT OR IGNORE INTO bookmarks (user_id, message_id, created_at)
		VALUES (?, ?, ?)`, userID, messageID, now); err != nil {
		return Bookmark{}, err
	}
	var createdAt int64
	if err := d.sql.QueryRow(`SELECT created_at FROM bookmarks WHERE user_id = ? AND message_id = ?`, userID, messageID).Scan(&createdAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Bookmark{}, ErrNotFound
		}
		return Bookmark{}, err
	}
	m, err := d.GetMessage(messageID)
	if err != nil {
		return Bookmark{}, err
	}
	return Bookmark{Message: m, CreatedAt: createdAt}, nil
}

// RemoveBookmark removes userID's bookmark for messageID.
func (d *DB) RemoveBookmark(userID int64, messageID int) error {
	_, err := d.sql.Exec(`DELETE FROM bookmarks WHERE user_id = ? AND message_id = ?`, userID, messageID)
	return err
}

// BookmarkedIDs returns the IDs of all messages bookmarked by userID in
// conversations they currently have access to.
func (d *DB) BookmarkedIDs(userID int64) ([]int, error) {
	rows, err := d.sql.Query(`
		SELECT b.message_id
		FROM bookmarks b
		JOIN messages m ON m.id = b.message_id
		JOIN channels c ON c.id = m.channel_id
		WHERE b.user_id = ?
		  AND c.archived = 0
		  AND (c.kind = 'channel' OR EXISTS (
		      SELECT 1 FROM channel_members cm WHERE cm.channel_id = c.id AND cm.user_id = ?
		  ))
		ORDER BY b.created_at DESC, b.message_id DESC`, userID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int
	for rows.Next() {
		var id int
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// ListBookmarks returns all bookmarked messages for userID across conversations
// they currently have access to, most recently saved first.
func (d *DB) ListBookmarks(userID int64) ([]Bookmark, error) {
	rows, err := d.sql.Query(`
		SELECT m.id, m.channel_id, COALESCE(m.parent_id, 0), m.user_id, u.username,
		       m.content, m.created_at, m.edited,
		       (SELECT COUNT(*) FROM messages r WHERE r.parent_id = m.id),
		       COALESCE((SELECT MAX(r.created_at) FROM messages r WHERE r.parent_id = m.id), 0),
		       EXISTS(SELECT 1 FROM channel_pins cp WHERE cp.message_id = m.id),
		       b.created_at
		FROM bookmarks b
		JOIN messages m ON m.id = b.message_id
		JOIN channels c ON c.id = m.channel_id
		JOIN users u ON u.id = m.user_id
		WHERE b.user_id = ?
		  AND c.archived = 0
		  AND (c.kind = 'channel' OR EXISTS (
		      SELECT 1 FROM channel_members cm WHERE cm.channel_id = c.id AND cm.user_id = ?
		  ))
		ORDER BY b.created_at DESC, b.message_id DESC`, userID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var msgs []Message
	var savedAt []int64
	for rows.Next() {
		var m Message
		var at int64
		if err := rows.Scan(
			&m.ID, &m.Channel, &m.Parent, &m.authorID, &m.Author,
			&m.Content, &m.TS, &m.Edited, &m.Replies, &m.LastReply, &m.Pinned,
			&at,
		); err != nil {
			return nil, err
		}
		msgs = append(msgs, m)
		savedAt = append(savedAt, at)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	if err := d.attach(msgs); err != nil {
		return nil, err
	}
	out := make([]Bookmark, len(msgs))
	for i := range msgs {
		out[i] = Bookmark{Message: msgs[i], CreatedAt: savedAt[i]}
	}
	return out, nil
}

// UnreadThreads returns thread root messages with unread replies for userID
// across all accessible non-archived conversations, newest reply first.
func (d *DB) UnreadThreads(userID int64, limit int) ([]Message, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	rows, err := d.sql.Query(`
		SELECT p.id, p.channel_id, 0, p.user_id, u.username,
		       p.content, p.created_at, p.edited,
		       (SELECT COUNT(*) FROM messages r2 WHERE r2.parent_id = p.id),
		       MAX(r.created_at),
		       EXISTS(SELECT 1 FROM channel_pins cp WHERE cp.message_id = p.id),
		       COUNT(r.id)
		FROM messages r
		JOIN messages p ON p.id = r.parent_id
		JOIN channels c ON c.id = p.channel_id
		JOIN users u ON u.id = p.user_id
		LEFT JOIN thread_reads tr ON tr.message_id = p.id AND tr.user_id = ?
		WHERE c.archived = 0
		  AND (c.kind = 'channel' OR EXISTS (
		      SELECT 1 FROM channel_members cm WHERE cm.channel_id = c.id AND cm.user_id = ?
		  ))
		  AND r.user_id != ?
		  AND r.id > COALESCE(tr.last_read, 0)
		  AND (
			c.kind IN ('dm', 'group')
			OR EXISTS (SELECT 1 FROM thread_follows f WHERE f.message_id = p.id AND f.user_id = ? AND f.following = 1)
			OR (p.user_id = ? AND NOT EXISTS (SELECT 1 FROM thread_follows f WHERE f.message_id = p.id AND f.user_id = ? AND f.following = 0))
		  )
		GROUP BY p.id
		ORDER BY MAX(r.created_at) DESC
		LIMIT ?`, userID, userID, userID, userID, userID, userID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var msgs []Message
	for rows.Next() {
		var m Message
		if err := rows.Scan(
			&m.ID, &m.Channel, &m.Parent, &m.authorID, &m.Author,
			&m.Content, &m.TS, &m.Edited, &m.Replies, &m.LastReply, &m.Pinned,
			&m.UnreadReplies,
		); err != nil {
			return nil, err
		}
		msgs = append(msgs, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	if err := d.attach(msgs); err != nil {
		return nil, err
	}
	return msgs, nil
}
