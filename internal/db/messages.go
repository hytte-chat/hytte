package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// TimeFormat is the display format stored for each message.
const TimeFormat = "Mon Jan _2 15:04:05 2006"

// Message is a chat message in its websocket/JSON wire format.
type Message struct {
	ID      int    `json:"id"`
	Author  string `json:"author"`
	Content string `json:"content"`
	Time    string `json:"time"`
	Edited  bool   `json:"edited"`
	// Reactions maps an emoji to the usernames who reacted with it.
	Reactions map[string][]string `json:"reactions,omitempty"`
}

const messageSelect = `
	SELECT m.id, u.username, m.content, m.time, m.edited
	FROM messages m JOIN users u ON u.id = m.user_id`

// AddMessage stores a new message by userID and returns it.
func (d *DB) AddMessage(userID int64, content string) (Message, error) {
	res, err := d.sql.Exec(
		`INSERT INTO messages (user_id, content, time) VALUES (?, ?, ?)`,
		userID, content, time.Now().Format(TimeFormat),
	)
	if err != nil {
		return Message{}, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return Message{}, err
	}
	return d.GetMessage(int(id))
}

// GetMessage returns a single message including its reactions.
func (d *DB) GetMessage(id int) (Message, error) {
	var m Message
	err := d.sql.QueryRow(messageSelect+` WHERE m.id = ?`, id).
		Scan(&m.ID, &m.Author, &m.Content, &m.Time, &m.Edited)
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

// DeleteMessage removes a message owned by userID (reactions cascade).
func (d *DB) DeleteMessage(id int, userID int64) error {
	res, err := d.sql.Exec(`DELETE FROM messages WHERE id = ? AND user_id = ?`, id, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ToggleReaction adds userID's emoji reaction to a message, or removes it if
// already present, and returns the updated message.
func (d *DB) ToggleReaction(id int, emoji string, userID int64) (Message, error) {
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
		`DELETE FROM reactions WHERE message_id = ? AND emoji = ? AND user_id = ?`,
		id, emoji, userID,
	)
	if err != nil {
		return Message{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		if _, err := tx.Exec(
			`INSERT INTO reactions (message_id, emoji, user_id) VALUES (?, ?, ?)`,
			id, emoji, userID,
		); err != nil {
			return Message{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return Message{}, err
	}
	return d.GetMessage(id)
}

// ClearMessages deletes every message. AUTOINCREMENT guarantees IDs are never
// reused afterwards.
func (d *DB) ClearMessages() error {
	_, err := d.sql.Exec(`DELETE FROM messages`)
	return err
}

// GetMessages returns all messages, oldest first, with reactions.
func (d *DB) GetMessages() ([]Message, error) {
	rows, err := d.sql.Query(messageSelect + ` ORDER BY m.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Message
	for rows.Next() {
		var m Message
		if err := rows.Scan(&m.ID, &m.Author, &m.Content, &m.Time, &m.Edited); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()

	reactions, err := d.reactions("")
	if err != nil {
		return nil, err
	}
	for i := range out {
		out[i].Reactions = reactions[out[i].ID]
	}
	return out, nil
}

// DownloadMessages returns the whole log as indented JSON for export.
func (d *DB) DownloadMessages() ([]byte, error) {
	msgs, err := d.GetMessages()
	if err != nil {
		return nil, err
	}
	if msgs == nil {
		msgs = []Message{}
	}
	return json.MarshalIndent(msgs, "", "    ")
}

// reactions loads reactions grouped by message ID, in the order they were added.
func (d *DB) reactions(where string, args ...any) (map[int]map[string][]string, error) {
	rows, err := d.sql.Query(`
		SELECT r.message_id, r.emoji, u.username
		FROM reactions r JOIN users u ON u.id = r.user_id `+where+`
		ORDER BY r.rowid`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := map[int]map[string][]string{}
	for rows.Next() {
		var id int
		var emoji, user string
		if err := rows.Scan(&id, &emoji, &user); err != nil {
			return nil, err
		}
		if out[id] == nil {
			out[id] = map[string][]string{}
		}
		out[id][emoji] = append(out[id][emoji], user)
	}
	return out, rows.Err()
}
