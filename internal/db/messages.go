package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// MaxPage caps one history request.
const MaxPage = 100

// Message is a chat message in its websocket/JSON wire format.
type Message struct {
	ID      int    `json:"id"`
	Channel int64  `json:"channel"`
	Parent  int    `json:"parent,omitempty"` // thread root, 0 for a root message
	Author  string `json:"author"`
	// Content is the "E2:" envelope; only members' browsers can open it.
	Content string `json:"content"`
	TS      int64  `json:"ts"` // unix milliseconds
	Edited  bool   `json:"edited"`
	// Reactions maps a reaction tag (a keyed hash of the emoji) to the
	// encrypted emoji and who reacted with it.
	Reactions map[string]*Reaction `json:"reactions,omitempty"`
	// Thread summary, roots only.
	Replies   int   `json:"replies,omitempty"`
	LastReply int64 `json:"lastReply,omitempty"` // unix ms
	// Followers of the thread (roots that have replies, and replies). Lets
	// each client decide locally whether a reply concerns it.
	Followers     []string   `json:"followers,omitempty"`
	UnreadReplies int        `json:"unreadReplies,omitempty"`
	Pinned        bool       `json:"pinned,omitempty"`
	Poll          *PollState `json:"poll,omitempty"`

	authorID int64
}

// Reaction is one emoji on a message. Enc is the emoji encrypted by the
// first reactor; equal emoji share the tag.
type Reaction struct {
	Enc   string   `json:"enc"`
	Users []string `json:"users"`
}

// AuthorID is the author's user ID (not sent to clients).
func (m Message) AuthorID() int64 { return m.authorID }

const messageSelect = `
	SELECT m.id, m.channel_id, COALESCE(m.parent_id, 0), m.user_id, u.username,
	       m.content, m.created_at, m.edited,
	       (SELECT COUNT(*) FROM messages r WHERE r.parent_id = m.id),
	       COALESCE((SELECT MAX(r.created_at) FROM messages r WHERE r.parent_id = m.id), 0),
	       EXISTS(SELECT 1 FROM channel_pins cp WHERE cp.message_id = m.id)
	FROM messages m JOIN users u ON u.id = m.user_id`

func scanMessage(sc interface{ Scan(...any) error }) (Message, error) {
	var m Message
	err := sc.Scan(&m.ID, &m.Channel, &m.Parent, &m.authorID, &m.Author,
		&m.Content, &m.TS, &m.Edited, &m.Replies, &m.LastReply, &m.Pinned)
	return m, err
}

// AddMessage stores a new message by userID in channelID. parentID > 0 makes
// it a thread reply; the parent must be a root message of the same channel.
func (d *DB) AddMessage(channelID int64, parentID int, userID int64, content string) (Message, error) {
	id, err := insertMessage(d.sql, channelID, parentID, userID, content, time.Now())
	if err != nil {
		return Message{}, err
	}
	if parentID > 0 {
		// Replying follows the thread (again, even after an unfollow) and
		// marks it read up to this reply for the replier.
		if err := d.SetFollow(parentID, userID, true); err != nil {
			return Message{}, err
		}
		if err := d.MarkThreadRead(userID, parentID, int(id)); err != nil {
			return Message{}, err
		}
	}
	return d.GetMessage(int(id))
}

// execer is what insertMessage needs: *sql.DB or *sql.Tx.
type execer interface {
	Exec(query string, args ...any) (sql.Result, error)
	QueryRow(query string, args ...any) *sql.Row
}

// insertMessage adds a message row (parentID must be a root in the same
// channel: ErrNotFound otherwise) and returns its id.
func insertMessage(q execer, channelID int64, parentID int, userID int64, content string, now time.Time) (int64, error) {
	var parent any
	if parentID > 0 {
		var ch int64
		var grand sql.NullInt64
		err := q.QueryRow(`SELECT channel_id, parent_id FROM messages WHERE id = ?`, parentID).Scan(&ch, &grand)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && (ch != channelID || grand.Valid)) {
			return 0, ErrNotFound
		}
		if err != nil {
			return 0, err
		}
		parent = parentID
	}
	res, err := q.Exec(
		`INSERT INTO messages (channel_id, parent_id, user_id, content, created_at) VALUES (?, ?, ?, ?, ?)`,
		channelID, parent, userID, content, now.UnixMilli(),
	)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// GetMessage returns a single message including its reactions.
func (d *DB) GetMessage(id int) (Message, error) {
	m, err := scanMessage(d.sql.QueryRow(messageSelect+` WHERE m.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Message{}, ErrNotFound
	}
	if err != nil {
		return Message{}, err
	}
	reactions, err := d.reactions(`WHERE r.message_id = ?`, id)
	if err != nil {
		return Message{}, err
	}
	m.Reactions = reactions[m.ID]
	return m, nil
}

// EditMessage replaces the content of a message owned by userID.
func (d *DB) EditMessage(id int, userID int64, content string) (Message, error) {
	res, err := d.sql.Exec(
		`UPDATE messages SET content = ?, edited = 1 WHERE id = ? AND user_id = ?`,
		content, id, userID,
	)
	if err != nil {
		return Message{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Message{}, ErrNotFound
	}
	return d.GetMessage(id)
}

// DeleteMessage removes a message owned by userID. Deleting a thread root
// deletes its replies too (ON DELETE CASCADE); reactions and follows cascade.
// It returns the deleted message as it was.
func (d *DB) DeleteMessage(id int, userID int64) (Message, error) {
	m, err := d.GetMessage(id)
	if err != nil {
		return Message{}, err
	}
	if m.authorID != userID {
		return Message{}, ErrNotFound
	}
	if _, err := d.sql.Exec(`DELETE FROM messages WHERE id = ? AND user_id = ?`, id, userID); err != nil {
		return Message{}, err
	}
	return m, nil
}

// ToggleReaction adds userID's reaction (tag, encrypted emoji) to a message,
// or removes it if they already reacted with that tag, and returns the
// updated message.
func (d *DB) ToggleReaction(id int, tag, enc string, userID int64) (Message, error) {
	tx, err := d.sql.Begin()
	if err != nil {
		return Message{}, err
	}
	defer tx.Rollback()

	var exists bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM messages WHERE id = ?)`, id).Scan(&exists); err != nil {
		return Message{}, err
	}
	if !exists {
		return Message{}, ErrNotFound
	}
	res, err := tx.Exec(
		`DELETE FROM reactions WHERE message_id = ? AND tag = ? AND user_id = ?`,
		id, tag, userID,
	)
	if err != nil {
		return Message{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		if _, err := tx.Exec(
			`INSERT INTO reactions (message_id, tag, enc, user_id) VALUES (?, ?, ?, ?)`,
			id, tag, enc, userID,
		); err != nil {
			return Message{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return Message{}, err
	}
	return d.GetMessage(id)
}

// History returns up to limit messages of a channel (parent 0: root messages)
// or of one thread (parent > 0: its replies), older than before (0: newest),
// oldest first. more reports whether older messages exist.
func (d *DB) History(channelID int64, parent, before, limit int) (msgs []Message, more bool, err error) {
	if limit <= 0 || limit > MaxPage {
		limit = MaxPage
	}
	where := ` WHERE m.channel_id = ? AND m.parent_id IS NULL`
	args := []any{channelID}
	if parent > 0 {
		where = ` WHERE m.channel_id = ? AND m.parent_id = ?`
		args = append(args, parent)
	}
	if before > 0 {
		where += ` AND m.id < ?`
		args = append(args, before)
	}
	args = append(args, limit+1)
	rows, err := d.sql.Query(messageSelect+where+` ORDER BY m.id DESC LIMIT ?`, args...)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			return nil, false, err
		}
		msgs = append(msgs, m)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	rows.Close()
	if len(msgs) > limit {
		msgs, more = msgs[:limit], true
	}
	// Oldest first.
	for i, j := 0, len(msgs)-1; i < j; i, j = i+1, j-1 {
		msgs[i], msgs[j] = msgs[j], msgs[i]
	}
	if err := d.attach(msgs); err != nil {
		return nil, false, err
	}
	return msgs, more, nil
}

// HistoryAfter returns up to limit messages of a channel (parent 0) or a
// thread (parent > 0) strictly newer than after, oldest first. more reports
// whether even newer messages exist.
func (d *DB) HistoryAfter(channelID int64, parent, after, limit int) (msgs []Message, more bool, err error) {
	if limit <= 0 || limit > MaxPage {
		limit = MaxPage
	}
	where := ` WHERE m.channel_id = ? AND m.parent_id IS NULL AND m.id > ?`
	args := []any{channelID, after}
	if parent > 0 {
		where = ` WHERE m.channel_id = ? AND m.parent_id = ? AND m.id > ?`
		args = []any{channelID, parent, after}
	}
	args = append(args, limit+1)
	rows, err := d.sql.Query(messageSelect+where+` ORDER BY m.id ASC LIMIT ?`, args...)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			return nil, false, err
		}
		msgs = append(msgs, m)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	rows.Close()
	if len(msgs) > limit {
		msgs, more = msgs[:limit], true
	}
	if err := d.attach(msgs); err != nil {
		return nil, false, err
	}
	return msgs, more, nil
}

// MessageContext returns a window of messages around targetID (up to half
// before, targetID itself, and up to half after) within channelID and parent,
// oldest first, along with whether older/newer messages exist outside the window.
func (d *DB) MessageContext(channelID int64, parent, targetID, half int) (msgs []Message, moreBefore, moreAfter bool, err error) {
	if half <= 0 {
		half = 25
	}
	if half > MaxPage/2 {
		half = MaxPage / 2
	}
	before, mb, err := d.History(channelID, parent, targetID, half)
	if err != nil {
		return nil, false, false, err
	}
	target, err := d.GetMessage(targetID)
	if err != nil {
		return nil, false, false, err
	}
	if target.Channel != channelID || target.Parent != parent {
		return nil, false, false, ErrNotFound
	}
	if target.Replies > 0 {
		if target.Followers, err = d.FollowerNames(target.ID); err != nil {
			return nil, false, false, err
		}
	}
	after, ma, err := d.HistoryAfter(channelID, parent, targetID, half)
	if err != nil {
		return nil, false, false, err
	}
	out := make([]Message, 0, len(before)+1+len(after))
	out = append(out, before...)
	out = append(out, target)
	out = append(out, after...)
	return out, mb, ma, nil
}

// attach fills in reactions and, for roots with replies, thread followers.
func (d *DB) attach(msgs []Message) error {
	if len(msgs) == 0 {
		return nil
	}
	ids := make([]string, len(msgs))
	args := make([]any, len(msgs))
	for i, m := range msgs {
		ids[i] = "?"
		args[i] = m.ID
	}
	reactions, err := d.reactions(`WHERE r.message_id IN (`+strings.Join(ids, ",")+`)`, args...)
	if err != nil {
		return err
	}
	for i := range msgs {
		msgs[i].Reactions = reactions[msgs[i].ID]
		if msgs[i].Replies > 0 {
			if msgs[i].Followers, err = d.FollowerNames(msgs[i].ID); err != nil {
				return err
			}
		}
	}
	return nil
}

// ChannelMessages returns every message of a channel (roots and replies),
// oldest first, for export.
func (d *DB) ChannelMessages(channelID int64) ([]Message, error) {
	rows, err := d.sql.Query(messageSelect+` WHERE m.channel_id = ? ORDER BY m.id`, channelID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Message
	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	reactions, err := d.reactions(`JOIN messages m ON m.id = r.message_id WHERE m.channel_id = ?`, channelID)
	if err != nil {
		return nil, err
	}
	for i := range out {
		out[i].Reactions = reactions[out[i].ID]
	}
	return out, nil
}

// DownloadMessages returns a channel's log as indented JSON for export.
func (d *DB) DownloadMessages(channelID int64) ([]byte, error) {
	msgs, err := d.ChannelMessages(channelID)
	if err != nil {
		return nil, err
	}
	if msgs == nil {
		msgs = []Message{}
	}
	return json.MarshalIndent(msgs, "", "    ")
}

// reactions loads reactions grouped by message ID, in the order they were added.
func (d *DB) reactions(where string, args ...any) (map[int]map[string]*Reaction, error) {
	rows, err := d.sql.Query(`
		SELECT r.message_id, r.tag, r.enc, u.username
		FROM reactions r JOIN users u ON u.id = r.user_id `+where+`
		ORDER BY r.rowid`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := map[int]map[string]*Reaction{}
	for rows.Next() {
		var id int
		var tag, enc, user string
		if err := rows.Scan(&id, &tag, &enc, &user); err != nil {
			return nil, err
		}
		if out[id] == nil {
			out[id] = map[string]*Reaction{}
		}
		r := out[id][tag]
		if r == nil {
			r = &Reaction{Enc: enc}
			out[id][tag] = r
		}
		r.Users = append(r.Users, user)
	}
	return out, rows.Err()
}

// SetFollow records that userID follows (or unfollows) thread root id.
func (d *DB) SetFollow(id int, userID int64, on bool) error {
	_, err := d.sql.Exec(`
		INSERT INTO thread_follows (message_id, user_id, following) VALUES (?, ?, ?)
		ON CONFLICT (message_id, user_id) DO UPDATE SET following = excluded.following`,
		id, userID, on)
	return err
}

// MarkThreadRead moves userID's read position in thread rootID forward to msgID.
func (d *DB) MarkThreadRead(userID int64, rootID, msgID int) error {
	if msgID <= 0 {
		return nil
	}
	_, err := d.sql.Exec(`
		INSERT INTO thread_reads (user_id, message_id, last_read) VALUES (?, ?, ?)
		ON CONFLICT (user_id, message_id) DO UPDATE SET last_read = MAX(last_read, excluded.last_read)`,
		userID, rootID, msgID)
	return err
}

// FillThreadUnread populates UnreadReplies on root messages in msgs that userID
// follows (or all threads in a DM/group).
func (d *DB) FillThreadUnread(userID int64, kind string, msgs []Message) error {
	var rootIDs []string
	var args []any
	args = append(args, userID, userID)
	dm := kind == KindDM || kind == KindGroup
	for _, m := range msgs {
		if m.Parent == 0 && m.Replies > 0 {
			rootIDs = append(rootIDs, "?")
			args = append(args, m.ID)
		}
	}
	if len(rootIDs) == 0 {
		return nil
	}
	query := `
		SELECT r.parent_id, COUNT(*)
		FROM messages r
		JOIN messages p ON p.id = r.parent_id
		LEFT JOIN thread_reads tr ON tr.message_id = r.parent_id AND tr.user_id = ?
		WHERE r.user_id != ?
		  AND r.parent_id IN (` + strings.Join(rootIDs, ",") + `)
		  AND r.id > COALESCE(tr.last_read, 0)`
	if !dm {
		query += `
		  AND (
			EXISTS (SELECT 1 FROM thread_follows f WHERE f.message_id = p.id AND f.user_id = ? AND f.following = 1)
			OR (p.user_id = ? AND NOT EXISTS (SELECT 1 FROM thread_follows f WHERE f.message_id = p.id AND f.user_id = ? AND f.following = 0))
		  )`
		args = append(args, userID, userID, userID)
	}
	query += ` GROUP BY r.parent_id`

	rows, err := d.sql.Query(query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	counts := map[int]int{}
	for rows.Next() {
		var id, n int
		if err := rows.Scan(&id, &n); err != nil {
			return err
		}
		counts[id] = n
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for i := range msgs {
		if n := counts[msgs[i].ID]; n > 0 {
			msgs[i].UnreadReplies = n
		}
	}
	return nil
}

// FollowerNames lists who follows thread root id: its author unless they
// unfollowed, plus everyone with an explicit follow.
func (d *DB) FollowerNames(id int) ([]string, error) {
	rows, err := d.sql.Query(`
		SELECT u.username FROM users u WHERE u.id IN (
			SELECT m.user_id FROM messages m WHERE m.id = ?
			  AND NOT EXISTS (SELECT 1 FROM thread_follows f
			                  WHERE f.message_id = m.id AND f.user_id = m.user_id AND f.following = 0)
			UNION
			SELECT f.user_id FROM thread_follows f WHERE f.message_id = ? AND f.following = 1
		) ORDER BY u.username`, id, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}
