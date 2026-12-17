package db

import (
	"database/sql"
	"errors"
	"strings"
	"time"
)

var (
	ErrPollClosed = errors.New("this poll is closed")
	ErrNotPoll    = errors.New("that message is not a poll")
)

// PollOptionVotes holds the server-side tally for one HMAC option tag.
// Users is omitted when the poll is anonymous.
type PollOptionVotes struct {
	Count int      `json:"count"`
	Users []string `json:"users,omitempty"`
}

// PollState is the server-managed state of an encrypted poll.
// Questions and option labels stay inside the E2: message envelope.
type PollState struct {
	Multi       bool                        `json:"multi,omitempty"`
	Anonymous   bool                        `json:"anonymous,omitempty"`
	ClosesAt    int64                       `json:"closesAt,omitempty"` // unix ms, 0 = never
	ClosedAt    int64                       `json:"closedAt,omitempty"` // unix ms, 0 = open
	TotalVoters int                         `json:"totalVoters"`
	Votes       map[string]*PollOptionVotes `json:"votes"`
	// MyTags lists the tags the viewing user voted for (set on per-user reads
	// so anonymous polls still show the viewer's own selections without ever
	// exposing anyone else's identity).
	MyTags []string `json:"myTags,omitempty"`
}

// IsClosed reports whether the poll can no longer accept votes at nowMs.
func (p PollState) IsClosed(nowMs int64) bool {
	return p.ClosedAt > 0 || (p.ClosesAt > 0 && nowMs >= p.ClosesAt)
}

// CreatePoll registers server-side poll metadata for an already-created message.
func (d *DB) CreatePoll(messageID int, channelID int64, multi, anonymous bool, closesAt int64) error {
	if closesAt < 0 {
		closesAt = 0
	}
	_, err := d.sql.Exec(`
		INSERT INTO polls (message_id, channel_id, multi, anonymous, closes_at, closed_at)
		VALUES (?, ?, ?, ?, ?, 0)`,
		messageID, channelID, multi, anonymous, closesAt)
	return err
}

// TogglePollVote toggles userID's vote for option tag on a poll.
// For single-choice polls, voting for a new tag replaces any previous choice.
// Returns the updated PollState (with MyTags filled for userID).
func (d *DB) TogglePollVote(messageID int, tag string, userID int64) (*PollState, error) {
	tx, err := d.sql.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	var multi, anonymous bool
	var closesAt, closedAt int64
	err = tx.QueryRow(`SELECT multi, anonymous, closes_at, closed_at FROM polls WHERE message_id = ?`, messageID).
		Scan(&multi, &anonymous, &closesAt, &closedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotPoll
	}
	if err != nil {
		return nil, err
	}
	nowMs := time.Now().UnixMilli()
	if closedAt > 0 || (closesAt > 0 && nowMs >= closesAt) {
		return nil, ErrPollClosed
	}

	res, err := tx.Exec(`DELETE FROM poll_votes WHERE message_id = ? AND tag = ? AND user_id = ?`, messageID, tag, userID)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		if !multi {
			if _, err := tx.Exec(`DELETE FROM poll_votes WHERE message_id = ? AND user_id = ?`, messageID, userID); err != nil {
				return nil, err
			}
		}
		if _, err := tx.Exec(`INSERT INTO poll_votes (message_id, tag, user_id, voted_at) VALUES (?, ?, ?, ?)`,
			messageID, tag, userID, nowMs); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return d.GetPoll(messageID, userID)
}

// ClosePoll marks a poll closed immediately and returns its updated state.
func (d *DB) ClosePoll(messageID int, viewerID int64) (*PollState, error) {
	nowMs := time.Now().UnixMilli()
	res, err := d.sql.Exec(`UPDATE polls SET closed_at = CASE WHEN closed_at = 0 THEN ? ELSE closed_at END WHERE message_id = ?`,
		nowMs, messageID)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, ErrNotPoll
	}
	return d.GetPoll(messageID, viewerID)
}

// GetPoll returns the PollState for messageID. If viewerID > 0, MyTags is
// populated for viewerID; if viewerID == 0, MyTags is omitted (safe for
// channel-wide broadcasts).
func (d *DB) GetPoll(messageID int, viewerID int64) (*PollState, error) {
	var p PollState
	err := d.sql.QueryRow(`SELECT multi, anonymous, closes_at, closed_at FROM polls WHERE message_id = ?`, messageID).
		Scan(&p.Multi, &p.Anonymous, &p.ClosesAt, &p.ClosedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotPoll
	}
	if err != nil {
		return nil, err
	}
	p.Votes = map[string]*PollOptionVotes{}
	rows, err := d.sql.Query(`
		SELECT v.tag, v.user_id, u.username
		FROM poll_votes v JOIN users u ON u.id = v.user_id
		WHERE v.message_id = ?
		ORDER BY v.voted_at, v.rowid`, messageID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	voters := map[int64]bool{}
	for rows.Next() {
		var tag, name string
		var uid int64
		if err := rows.Scan(&tag, &uid, &name); err != nil {
			return nil, err
		}
		voters[uid] = true
		entry := p.Votes[tag]
		if entry == nil {
			entry = &PollOptionVotes{}
			p.Votes[tag] = entry
		}
		entry.Count++
		if !p.Anonymous {
			entry.Users = append(entry.Users, name)
		}
		if viewerID > 0 && uid == viewerID {
			p.MyTags = append(p.MyTags, tag)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	p.TotalVoters = len(voters)
	return &p, nil
}

// FillPolls attaches PollState to any messages in msgs that have a poll.
func (d *DB) FillPolls(viewerID int64, msgs []Message) error {
	if len(msgs) == 0 {
		return nil
	}
	ids := make([]string, len(msgs))
	args := make([]any, len(msgs))
	for i, m := range msgs {
		ids[i] = "?"
		args[i] = m.ID
	}
	inClause := strings.Join(ids, ",")

	rows, err := d.sql.Query(`SELECT message_id, multi, anonymous, closes_at, closed_at FROM polls WHERE message_id IN (`+inClause+`)`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	polls := map[int]*PollState{}
	var pollIDs []string
	var pollArgs []any
	for rows.Next() {
		var mid int
		p := &PollState{Votes: map[string]*PollOptionVotes{}}
		if err := rows.Scan(&mid, &p.Multi, &p.Anonymous, &p.ClosesAt, &p.ClosedAt); err != nil {
			return err
		}
		polls[mid] = p
		pollIDs = append(pollIDs, "?")
		pollArgs = append(pollArgs, mid)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rows.Close()
	if len(polls) == 0 {
		return nil
	}

	vrows, err := d.sql.Query(`
		SELECT v.message_id, v.tag, v.user_id, u.username
		FROM poll_votes v JOIN users u ON u.id = v.user_id
		WHERE v.message_id IN (`+strings.Join(pollIDs, ",")+`)
		ORDER BY v.voted_at, v.rowid`, pollArgs...)
	if err != nil {
		return err
	}
	defer vrows.Close()
	voters := map[int]map[int64]bool{}
	for vrows.Next() {
		var mid int
		var tag, name string
		var uid int64
		if err := vrows.Scan(&mid, &tag, &uid, &name); err != nil {
			return err
		}
		p := polls[mid]
		if p == nil {
			continue
		}
		if voters[mid] == nil {
			voters[mid] = map[int64]bool{}
		}
		voters[mid][uid] = true
		entry := p.Votes[tag]
		if entry == nil {
			entry = &PollOptionVotes{}
			p.Votes[tag] = entry
		}
		entry.Count++
		if !p.Anonymous {
			entry.Users = append(entry.Users, name)
		}
		if viewerID > 0 && uid == viewerID {
			p.MyTags = append(p.MyTags, tag)
		}
	}
	if err := vrows.Err(); err != nil {
		return err
	}
	for mid, p := range polls {
		p.TotalVoters = len(voters[mid])
	}
	for i := range msgs {
		if p := polls[msgs[i].ID]; p != nil {
			msgs[i].Poll = p
		}
	}
	return nil
}
