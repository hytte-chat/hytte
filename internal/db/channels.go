package db

import (
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Channel kinds.
const (
	KindChannel = "channel" // public: every user can read and post
	KindPrivate = "private" // invite-only
	KindDM      = "dm"      // two people
	KindGroup   = "group"   // group DM, 3..MaxGroup people
)

// GeneralID is the default channel every user sees; it can't be deleted.
const GeneralID int64 = 1

// MaxGroup is the largest group DM; bigger groups use a private channel.
const MaxGroup = 9

var (
	ErrInvalidChannelName = errors.New("channel names are 1-32 characters: a-z, 0-9, '-' or '_'")
	ErrChannelExists      = errors.New("a channel with that name already exists")
	ErrGroupSize          = fmt.Errorf("a group conversation has 2 to %d people", MaxGroup)
)

var channelNameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

// ValidChannelName reports whether name is an acceptable channel name.
func ValidChannelName(name string) bool { return channelNameRE.MatchString(name) }

// Channel is a conversation in its wire format.
type Channel struct {
	ID    int64  `json:"id"`
	Name  string `json:"name,omitempty"`
	Kind  string `json:"kind"`
	Topic string `json:"topic,omitempty"`
	// Epoch is the current channel key epoch; messages must use it. 0: no
	// key yet. Rotate: a member left, the next sender makes a new epoch.
	Epoch  int  `json:"epoch"`
	Rotate bool `json:"rotate,omitempty"`
	// Members (usernames) for private channels, DMs and groups.
	Members []string `json:"members,omitempty"`
	// Bots (usernames) explicitly added to a public channel (Phase 5.2).
	Bots []string `json:"bots,omitempty"`
	// Per-user state, filled by ChannelsFor.
	Unread           int   `json:"unread,omitempty"`
	ThreadUnread     int   `json:"threadUnread,omitempty"`
	UnreadThread     int   `json:"unreadThread,omitempty"`
	LastID           int   `json:"lastId,omitempty"`
	PinCount         int   `json:"pinCount,omitempty"`
	RetentionSeconds int64 `json:"retentionSeconds,omitempty"`
	CreatedBy        int64 `json:"-"`

	memberIDs     []int64
	membersLoaded bool
}

// Public reports whether every human user can read the channel.
func (c Channel) Public() bool { return c.Kind == KindChannel }

// MemberIDs lists the member user IDs (for public channels loaded from DB:
// all active human users plus explicitly invited bots).
func (c Channel) MemberIDs() []int64 { return c.memberIDs }

// HasMember reports whether userID may read and post in the channel.
// Bots only have membership in channels (public or private) they were
// explicitly added to via channel_members (Phase 5.2).
func (c Channel) HasMember(userID int64) bool {
	if c.Public() && c.membersLoaded {
		return slices.Contains(c.memberIDs, userID)
	}
	return c.Public() || slices.Contains(c.memberIDs, userID)
}

const channelSelect = `SELECT id, name, kind, topic, key_epoch, rotate_pending,
	(SELECT COUNT(*) FROM channel_pins cp WHERE cp.channel_id = channels.id),
	retention_seconds, COALESCE(created_by, 0)
	FROM channels`

func scanChannel(sc interface{ Scan(...any) error }) (Channel, error) {
	var c Channel
	err := sc.Scan(&c.ID, &c.Name, &c.Kind, &c.Topic, &c.Epoch, &c.Rotate, &c.PinCount, &c.RetentionSeconds, &c.CreatedBy)
	return c, err
}

// GetChannel returns a channel with its members.
func (d *DB) GetChannel(id int64) (Channel, error) {
	c, err := scanChannel(d.sql.QueryRow(channelSelect+` WHERE id = ? AND archived = 0`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Channel{}, ErrNotFound
	}
	if err != nil {
		return Channel{}, err
	}
	if err := d.loadMembers(&c); err != nil {
		return Channel{}, err
	}
	return c, nil
}

func (d *DB) loadMembers(c *Channel) error {
	c.Members, c.Bots, c.memberIDs, c.membersLoaded = nil, nil, nil, true
	if c.Public() {
		hrows, err := d.sql.Query(`SELECT id FROM users WHERE is_bot = 0 AND deleted = 0 AND disabled = 0 ORDER BY id`)
		if err != nil {
			return err
		}
		for hrows.Next() {
			var id int64
			if err := hrows.Scan(&id); err != nil {
				hrows.Close()
				return err
			}
			c.memberIDs = append(c.memberIDs, id)
		}
		hrows.Close()
		if err := hrows.Err(); err != nil {
			return err
		}

		brows, err := d.sql.Query(`
			SELECT u.id, u.username
			FROM channel_members m JOIN users u ON u.id = m.user_id
			WHERE m.channel_id = ? AND u.is_bot = 1 AND u.deleted = 0 AND u.disabled = 0
			ORDER BY u.username`, c.ID)
		if err != nil {
			return err
		}
		defer brows.Close()
		for brows.Next() {
			var id int64
			var name string
			if err := brows.Scan(&id, &name); err != nil {
				return err
			}
			c.memberIDs = append(c.memberIDs, id)
			c.Bots = append(c.Bots, name)
		}
		return brows.Err()
	}
	rows, err := d.sql.Query(`
		SELECT u.id, u.username FROM channel_members m JOIN users u ON u.id = m.user_id
		WHERE m.channel_id = ? ORDER BY u.username`, c.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			return err
		}
		c.memberIDs = append(c.memberIDs, id)
		c.Members = append(c.Members, name)
	}
	return rows.Err()
}

// ChannelsFor lists the channels userID can see (public ones for human users,
// and explicit channel_members conversations for everyone including bots)
// with unread counts: root messages by others after their last read position.
func (d *DB) ChannelsFor(userID int64) ([]Channel, error) {
	rows, err := d.sql.Query(channelSelect+`
		WHERE archived = 0 AND (
		   (kind = 'channel' AND EXISTS (SELECT 1 FROM users u WHERE u.id = ? AND u.is_bot = 0))
		   OR id IN (SELECT channel_id FROM channel_members WHERE user_id = ?)
		)
		ORDER BY kind != 'channel', name, id`, userID, userID)
	if err != nil {
		return nil, err
	}
	var out []Channel
	for rows.Next() {
		c, err := scanChannel(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	type stat struct{ unread, last int }
	stats := map[int64]stat{}
	srows, err := d.sql.Query(`
		SELECT m.channel_id,
		       SUM(m.parent_id IS NULL AND m.user_id != ? AND m.id > COALESCE(r.last_read, 0)),
		       MAX(CASE WHEN m.parent_id IS NULL THEN m.id ELSE 0 END)
		FROM messages m
		LEFT JOIN channel_reads r ON r.channel_id = m.channel_id AND r.user_id = ?
		GROUP BY m.channel_id`, userID, userID)
	if err != nil {
		return nil, err
	}
	for srows.Next() {
		var id int64
		var s stat
		if err := srows.Scan(&id, &s.unread, &s.last); err != nil {
			srows.Close()
			return nil, err
		}
		stats[id] = s
	}
	srows.Close()
	if err := srows.Err(); err != nil {
		return nil, err
	}

	type tstat struct {
		count  int
		latest int
	}
	tstats := map[int64]tstat{}
	trows, err := d.sql.Query(`
		SELECT m.channel_id, COUNT(*), MAX(m.parent_id)
		FROM messages m
		JOIN channels c ON c.id = m.channel_id
		JOIN messages p ON p.id = m.parent_id
		LEFT JOIN thread_reads tr ON tr.message_id = m.parent_id AND tr.user_id = ?
		WHERE m.parent_id IS NOT NULL
		  AND m.user_id != ?
		  AND m.id > COALESCE(tr.last_read, 0)
		  AND (
			c.kind IN ('dm', 'group')
			OR EXISTS (SELECT 1 FROM thread_follows f WHERE f.message_id = p.id AND f.user_id = ? AND f.following = 1)
			OR (p.user_id = ? AND NOT EXISTS (SELECT 1 FROM thread_follows f WHERE f.message_id = p.id AND f.user_id = ? AND f.following = 0))
		  )
		GROUP BY m.channel_id`, userID, userID, userID, userID, userID)
	if err != nil {
		return nil, err
	}
	for trows.Next() {
		var id int64
		var ts tstat
		if err := trows.Scan(&id, &ts.count, &ts.latest); err != nil {
			trows.Close()
			return nil, err
		}
		tstats[id] = ts
	}
	trows.Close()
	if err := trows.Err(); err != nil {
		return nil, err
	}

	for i := range out {
		if err := d.loadMembers(&out[i]); err != nil {
			return nil, err
		}
		s := stats[out[i].ID]
		ts := tstats[out[i].ID]
		out[i].Unread, out[i].LastID = s.unread, s.last
		out[i].ThreadUnread, out[i].UnreadThread = ts.count, ts.latest
	}
	return out, nil
}

// NewChannel describes a channel to create.
type NewChannel struct {
	Name    string
	Kind    string // KindChannel or KindPrivate
	Topic   string
	Members []int64 // private: initial members besides the creator
}

// CreateChannel creates a public or private channel by creator.
func (d *DB) CreateChannel(nc NewChannel, creator int64) (Channel, error) {
	nc.Name = strings.TrimSpace(nc.Name)
	if !ValidChannelName(nc.Name) {
		return Channel{}, ErrInvalidChannelName
	}
	if nc.Kind != KindChannel && nc.Kind != KindPrivate {
		return Channel{}, fmt.Errorf("invalid channel kind %q", nc.Kind)
	}
	tx, err := d.sql.Begin()
	if err != nil {
		return Channel{}, err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`
		INSERT INTO channels (name, kind, topic, created_by, created_at)
		VALUES (?, ?, ?, ?, ?)`,
		nc.Name, nc.Kind, truncate(cleanInlineText(nc.Topic), 250), creator, time.Now().Unix())
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			return Channel{}, ErrChannelExists
		}
		return Channel{}, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return Channel{}, err
	}
	if nc.Kind == KindPrivate {
		for _, uid := range uniqueIDs(append([]int64{creator}, nc.Members...)) {
			if _, err := tx.Exec(`INSERT INTO channel_members (channel_id, user_id) VALUES (?, ?)`, id, uid); err != nil {
				return Channel{}, err
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return Channel{}, err
	}
	return d.GetChannel(id)
}

// OpenDM returns the DM (2 people) or group DM (3..MaxGroup) between users,
// creating it (without a key yet) if it doesn't exist. created reports
// whether it was new.
func (d *DB) OpenDM(users []int64) (c Channel, created bool, err error) {
	users = uniqueIDs(users)
	if len(users) < 2 || len(users) > MaxGroup {
		return Channel{}, false, ErrGroupSize
	}
	slices.Sort(users)
	parts := make([]string, len(users))
	for i, u := range users {
		parts[i] = strconv.FormatInt(u, 10)
	}
	key := strings.Join(parts, ":")

	var id int64
	err = d.sql.QueryRow(`SELECT id FROM channels WHERE dm_key = ?`, key).Scan(&id)
	if err == nil {
		c, err = d.GetChannel(id)
		return c, false, err
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return Channel{}, false, err
	}
	kind := KindDM
	if len(users) > 2 {
		kind = KindGroup
	}
	tx, err := d.sql.Begin()
	if err != nil {
		return Channel{}, false, err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`
		INSERT INTO channels (kind, dm_key, created_by, created_at)
		VALUES (?, ?, ?, ?)`, kind, key, users[0], time.Now().Unix())
	if err != nil {
		return Channel{}, false, err
	}
	if id, err = res.LastInsertId(); err != nil {
		return Channel{}, false, err
	}
	for _, uid := range users {
		if _, err := tx.Exec(`INSERT INTO channel_members (channel_id, user_id) VALUES (?, ?)`, id, uid); err != nil {
			return Channel{}, false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return Channel{}, false, err
	}
	c, err = d.GetChannel(id)
	return c, true, err
}

// AddMembers adds users to a private channel; members' browsers then
// share the channel keys with them.
func (d *DB) AddMembers(channelID int64, users []int64) error {
	for _, uid := range uniqueIDs(users) {
		if _, err := d.sql.Exec(
			`INSERT OR IGNORE INTO channel_members (channel_id, user_id) VALUES (?, ?)`, channelID, uid,
		); err != nil {
			return err
		}
	}
	return d.SyncKeyRequests(channelID)
}

// RemoveMember takes userID out of a private channel or group and marks the
// channel key for rotation, so the leaver can't read what comes next.
func (d *DB) RemoveMember(channelID, userID int64) error {
	if _, err := d.sql.Exec(`DELETE FROM channel_members WHERE channel_id = ? AND user_id = ?`, channelID, userID); err != nil {
		return err
	}
	if _, err := d.sql.Exec(`UPDATE channels SET rotate_pending = 1 WHERE id = ? AND key_epoch > 0`, channelID); err != nil {
		return err
	}
	return d.SyncKeyRequests(channelID)
}

// SetTopic changes a channel's topic.
func (d *DB) SetTopic(channelID int64, topic string) error {
	_, err := d.sql.Exec(`UPDATE channels SET topic = ? WHERE id = ?`, truncate(cleanInlineText(topic), 250), channelID)
	return err
}

// MarkRead moves userID's read position in a channel forward to msgID.
func (d *DB) MarkRead(userID, channelID int64, msgID int) error {
	_, err := d.sql.Exec(`
		INSERT INTO channel_reads (user_id, channel_id, last_read) VALUES (?, ?, ?)
		ON CONFLICT (user_id, channel_id) DO UPDATE SET last_read = MAX(last_read, excluded.last_read)`,
		userID, channelID, msgID)
	return err
}

func uniqueIDs(ids []int64) []int64 {
	out := slices.Clone(ids)
	slices.Sort(out)
	return slices.Compact(out)
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}
