package db

import (
	"database/sql"
	"errors"
	"time"
)

// Scheduled message limits (1.3).
const (
	// MaxScheduledPerUser caps a user's waiting (not yet sent) messages.
	MaxScheduledPerUser = 100
	// MaxScheduledBytes caps the ciphertext a user can keep waiting.
	MaxScheduledBytes = 8 << 20
	// MaxScheduleAhead is how far ahead a message can be scheduled.
	MaxScheduleAhead = 366 * 24 * time.Hour
)

// Scheduled message states.
const (
	ScheduledPending   = "pending"
	ScheduledReencrypt = "reencrypt"
	ScheduledFailed    = "failed"
)

var (
	// ErrTooManyScheduled: the user has too many messages waiting.
	ErrTooManyScheduled = errors.New("you have too many scheduled messages: send or cancel some first")
	// ErrBadSendAt: the send time is in the past or too far ahead.
	ErrBadSendAt = errors.New("pick a send time in the future, at most a year from now")
)

// ScheduledMessage is a message waiting to be posted at SendAt (unix ms).
type ScheduledMessage struct {
	ID        int64  `json:"id"`
	Channel   int64  `json:"channel"`
	Parent    int    `json:"parent,omitempty"`
	Content   string `json:"content"`
	SendAt    int64  `json:"sendAt"`
	CreatedAt int64  `json:"createdAt"`
	Status    string `json:"status"`
	Error     string `json:"error,omitempty"`

	UserID int64 `json:"-"`
}

const scheduledCols = `id, user_id, channel_id, parent_id, content, send_at, created_at, status, error`

func scanScheduled(row interface{ Scan(...any) error }) (ScheduledMessage, error) {
	var s ScheduledMessage
	err := row.Scan(&s.ID, &s.UserID, &s.Channel, &s.Parent, &s.Content, &s.SendAt, &s.CreatedAt, &s.Status, &s.Error)
	return s, err
}

// CheckSendAt reports whether sendAt (unix ms) is an acceptable send time
// at now: not in the past (a minute of clock skew allowed), at most
// MaxScheduleAhead ahead.
func CheckSendAt(sendAt int64, now time.Time) error {
	if sendAt < now.Add(-time.Minute).UnixMilli() || sendAt > now.Add(MaxScheduleAhead).UnixMilli() {
		return ErrBadSendAt
	}
	return nil
}

// AddScheduled stores a message to post later. The caller checks the
// content and the user's access to the channel.
func (d *DB) AddScheduled(userID, channelID int64, parent int, content string, sendAt int64) (ScheduledMessage, error) {
	tx, err := d.sql.Begin()
	if err != nil {
		return ScheduledMessage{}, err
	}
	defer tx.Rollback()
	var n, size int64
	if err := tx.QueryRow(`SELECT COUNT(*), COALESCE(SUM(LENGTH(content)), 0) FROM scheduled_messages
		WHERE user_id = ? AND status != 'failed'`, userID).Scan(&n, &size); err != nil {
		return ScheduledMessage{}, err
	}
	if n >= MaxScheduledPerUser || size+int64(len(content)) > MaxScheduledBytes {
		return ScheduledMessage{}, ErrTooManyScheduled
	}
	now := time.Now().UnixMilli()
	res, err := tx.Exec(`INSERT INTO scheduled_messages (user_id, channel_id, parent_id, content, send_at, created_at)
		VALUES (?, ?, ?, ?, ?, ?)`, userID, channelID, parent, content, sendAt, now)
	if err != nil {
		return ScheduledMessage{}, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return ScheduledMessage{}, err
	}
	if err := tx.Commit(); err != nil {
		return ScheduledMessage{}, err
	}
	return ScheduledMessage{ID: id, UserID: userID, Channel: channelID, Parent: parent, Content: content,
		SendAt: sendAt, CreatedAt: now, Status: ScheduledPending}, nil
}

// GetScheduled returns userID's scheduled message id (ErrNotFound if it
// isn't theirs).
func (d *DB) GetScheduled(userID, id int64) (ScheduledMessage, error) {
	s, err := scanScheduled(d.sql.QueryRow(`SELECT `+scheduledCols+` FROM scheduled_messages WHERE id = ? AND user_id = ?`, id, userID))
	if errors.Is(err, sql.ErrNoRows) {
		return ScheduledMessage{}, ErrNotFound
	}
	return s, err
}

// ListScheduled returns userID's scheduled messages, soonest first.
func (d *DB) ListScheduled(userID int64) ([]ScheduledMessage, error) {
	return d.queryScheduled(`SELECT `+scheduledCols+` FROM scheduled_messages WHERE user_id = ? ORDER BY send_at, id`, userID)
}

// DueScheduled returns up to limit pending messages whose time has come.
func (d *DB) DueScheduled(now time.Time, limit int) ([]ScheduledMessage, error) {
	return d.queryScheduled(`SELECT `+scheduledCols+` FROM scheduled_messages
		WHERE status = 'pending' AND send_at <= ? ORDER BY send_at, id LIMIT ?`, now.UnixMilli(), limit)
}

func (d *DB) queryScheduled(q string, args ...any) ([]ScheduledMessage, error) {
	rows, err := d.sql.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ScheduledMessage{}
	for rows.Next() {
		s, err := scanScheduled(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// CancelScheduled deletes userID's scheduled message id.
func (d *DB) CancelScheduled(userID, id int64) error {
	res, err := d.sql.Exec(`DELETE FROM scheduled_messages WHERE id = ? AND user_id = ?`, id, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// UpdateScheduled changes the send time and/or (content != "") the
// ciphertext of userID's scheduled message id, and makes it pending again.
func (d *DB) UpdateScheduled(userID, id int64, content string, sendAt int64) (ScheduledMessage, error) {
	tx, err := d.sql.Begin()
	if err != nil {
		return ScheduledMessage{}, err
	}
	defer tx.Rollback()
	cur, err := scanScheduled(tx.QueryRow(`SELECT `+scheduledCols+` FROM scheduled_messages WHERE id = ? AND user_id = ?`, id, userID))
	if errors.Is(err, sql.ErrNoRows) {
		return ScheduledMessage{}, ErrNotFound
	}
	if err != nil {
		return ScheduledMessage{}, err
	}
	if content != "" && len(content) > len(cur.Content) {
		var size int64
		if err := tx.QueryRow(`SELECT COALESCE(SUM(LENGTH(content)), 0) FROM scheduled_messages
			WHERE user_id = ? AND status != 'failed' AND id != ?`, userID, id).Scan(&size); err != nil {
			return ScheduledMessage{}, err
		}
		if size+int64(len(content)) > MaxScheduledBytes {
			return ScheduledMessage{}, ErrTooManyScheduled
		}
	}
	if content != "" {
		cur.Content = content
	}
	if sendAt != 0 {
		cur.SendAt = sendAt
	}
	cur.Status, cur.Error = ScheduledPending, ""
	if _, err := tx.Exec(`UPDATE scheduled_messages SET content = ?, send_at = ?, status = 'pending', error = '' WHERE id = ?`,
		cur.Content, cur.SendAt, id); err != nil {
		return ScheduledMessage{}, err
	}
	return cur, tx.Commit()
}

// SetScheduledStatus marks scheduled message id as status, with a reason.
func (d *DB) SetScheduledStatus(id int64, status, reason string) (ScheduledMessage, error) {
	if _, err := d.sql.Exec(`UPDATE scheduled_messages SET status = ?, error = ? WHERE id = ?`, status, reason, id); err != nil {
		return ScheduledMessage{}, err
	}
	s, err := scanScheduled(d.sql.QueryRow(`SELECT `+scheduledCols+` FROM scheduled_messages WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return ScheduledMessage{}, ErrNotFound
	}
	return s, err
}

// DeliverScheduled turns scheduled message s into a real message, posted
// now. Removing the scheduled row and adding the message happen in one
// transaction, so it is posted exactly once even if the server stops
// midway. ok is false (and nothing changes) when s was meanwhile cancelled,
// edited or rescheduled. ErrNotFound: its thread root is gone.
func (d *DB) DeliverScheduled(s ScheduledMessage) (m Message, ok bool, err error) {
	tx, err := d.sql.Begin()
	if err != nil {
		return Message{}, false, err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`DELETE FROM scheduled_messages WHERE id = ? AND status = 'pending' AND content = ? AND send_at = ?`,
		s.ID, s.Content, s.SendAt)
	if err != nil {
		return Message{}, false, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Message{}, false, nil
	}
	id, err := insertMessage(tx, s.Channel, s.Parent, s.UserID, s.Content, time.Now())
	if err != nil {
		return Message{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return Message{}, false, err
	}
	if s.Parent > 0 {
		if err := d.SetFollow(s.Parent, s.UserID, true); err != nil {
			return Message{}, true, err
		}
		if err := d.MarkThreadRead(s.UserID, s.Parent, int(id)); err != nil {
			return Message{}, true, err
		}
	}
	m, err = d.GetMessage(int(id))
	return m, true, err
}
