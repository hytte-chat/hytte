package db

import (
	"crypto/rand"
	"database/sql"
	"encoding/base64"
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

// e2eCheckPrefix marks ciphertext; the check value must look like a message.
const e2eCheckPrefix = "ENC:"

var (
	ErrInvalidChannelName = errors.New("channel names are 1-32 characters: a-z, 0-9, '-' or '_'")
	ErrChannelExists      = errors.New("a channel with that name already exists")
	ErrGroupSize          = fmt.Errorf("a group conversation has 2 to %d people", MaxGroup)
	ErrBadE2E             = errors.New("an encrypted channel needs a salt and a check value")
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
	E2E   bool   `json:"e2e"`
	// Salt is the base64 PBKDF2 salt; empty means the legacy fixed salt.
	Salt string `json:"salt,omitempty"`
	// Check is a known string encrypted with the channel key, so a browser
	// can reject a wrong passphrase. Empty until the first unlock sets it.
	Check string `json:"check,omitempty"`
	// Members (usernames) for private channels, DMs and groups.
	Members []string `json:"members,omitempty"`
	// Per-user state, filled by ChannelsFor.
	Unread       int `json:"unread,omitempty"`
	ThreadUnread int `json:"threadUnread,omitempty"`
	UnreadThread int `json:"unreadThread,omitempty"`
	LastID       int `json:"lastId,omitempty"`

	memberIDs []int64
}

// Public reports whether every user can read the channel.
func (c Channel) Public() bool { return c.Kind == KindChannel }

// MemberIDs lists the member user IDs (nil for public channels).
func (c Channel) MemberIDs() []int64 { return c.memberIDs }

// HasMember reports whether userID may read and post in the channel.
func (c Channel) HasMember(userID int64) bool {
	return c.Public() || slices.Contains(c.memberIDs, userID)
}

const channelSelect = `SELECT id, name, kind, topic, e2e, e2e_salt, e2e_check FROM channels`

func scanChannel(sc interface{ Scan(...any) error }) (Channel, error) {
	var c Channel
	err := sc.Scan(&c.ID, &c.Name, &c.Kind, &c.Topic, &c.E2E, &c.Salt, &c.Check)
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
	if c.Public() {
		return nil
	}
	rows, err := d.sql.Query(`
		SELECT u.id, u.username FROM channel_members m JOIN users u ON u.id = m.user_id
		WHERE m.channel_id = ? ORDER BY u.username`, c.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	c.Members, c.memberIDs = nil, nil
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

// ChannelsFor lists the channels userID can see (public ones and those they
// are a member of) with unread counts: root messages by others after their
// last read position.
func (d *DB) ChannelsFor(userID int64) ([]Channel, error) {
	rows, err := d.sql.Query(channelSelect+`
		WHERE archived = 0 AND (kind = 'channel'
		   OR id IN (SELECT channel_id FROM channel_members WHERE user_id = ?))
		ORDER BY kind != 'channel', name, id`, userID)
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
	E2E     bool
	Salt    string
	Check   string
	Members []int64 // private: initial members besides the creator
}

func validE2E(e2e bool, salt, check string) error {
	if !e2e {
		return nil
	}
	if b, err := base64.StdEncoding.DecodeString(salt); err != nil || len(b) < 16 || len(b) > 64 {
		return ErrBadE2E
	}
	if !strings.HasPrefix(check, e2eCheckPrefix) || len(check) > 512 {
		return ErrBadE2E
	}
	return nil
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
	if err := validE2E(nc.E2E, nc.Salt, nc.Check); err != nil {
		return Channel{}, err
	}
	if !nc.E2E {
		nc.Salt, nc.Check = "", ""
	}
	tx, err := d.sql.Begin()
	if err != nil {
		return Channel{}, err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`
		INSERT INTO channels (name, kind, topic, e2e, e2e_salt, e2e_check, created_by, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		nc.Name, nc.Kind, truncate(nc.Topic, 250), nc.E2E, nc.Salt, nc.Check, creator, time.Now().Unix())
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
// creating it with the given encryption settings if it doesn't exist yet.
// created reports whether it was new.
func (d *DB) OpenDM(users []int64, e2e bool, salt, check string) (c Channel, created bool, err error) {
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
	if err := validE2E(e2e, salt, check); err != nil {
		return Channel{}, false, err
	}
	if !e2e {
		salt, check = "", ""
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
		INSERT INTO channels (kind, dm_key, e2e, e2e_salt, e2e_check, created_by, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`, kind, key, e2e, salt, check, users[0], time.Now().Unix())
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

// AddMembers adds users to a private channel.
func (d *DB) AddMembers(channelID int64, users []int64) error {
	for _, uid := range uniqueIDs(users) {
		if _, err := d.sql.Exec(
			`INSERT OR IGNORE INTO channel_members (channel_id, user_id) VALUES (?, ?)`, channelID, uid,
		); err != nil {
			return err
		}
	}
	return nil
}

// RemoveMember takes userID out of a private channel.
func (d *DB) RemoveMember(channelID, userID int64) error {
	_, err := d.sql.Exec(`DELETE FROM channel_members WHERE channel_id = ? AND user_id = ?`, channelID, userID)
	return err
}

// SetTopic changes a channel's topic.
func (d *DB) SetTopic(channelID int64, topic string) error {
	_, err := d.sql.Exec(`UPDATE channels SET topic = ? WHERE id = ?`, truncate(strings.TrimSpace(topic), 250), channelID)
	return err
}

// SetCheck stores the E2E check value of an encrypted channel that has none
// yet (legacy #general, or #general switched to E2E while empty). Once set
// it can't be replaced, so nobody can silently "re-key" a channel.
func (d *DB) SetCheck(channelID int64, check string) error {
	if !strings.HasPrefix(check, e2eCheckPrefix) || len(check) > 512 {
		return ErrBadE2E
	}
	res, err := d.sql.Exec(
		`UPDATE channels SET e2e_check = ? WHERE id = ? AND e2e = 1 AND e2e_check = ''`, check, channelID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// EnsureGeneral makes #general match the server's E2E default while it has
// no messages yet, so a fresh `hytte --e2e` (or --tunnel) starts encrypted.
// A channel with history is never switched.
func (d *DB) EnsureGeneral(e2e bool) error {
	var count int
	var cur bool
	if err := d.sql.QueryRow(`SELECT e2e FROM channels WHERE id = ?`, GeneralID).Scan(&cur); err != nil {
		return err
	}
	if err := d.sql.QueryRow(`SELECT COUNT(*) FROM messages WHERE channel_id = ?`, GeneralID).Scan(&count); err != nil {
		return err
	}
	if count > 0 || cur == e2e {
		return nil
	}
	salt := ""
	if e2e {
		b := make([]byte, 16)
		if _, err := rand.Read(b); err != nil {
			return err
		}
		salt = base64.StdEncoding.EncodeToString(b)
	}
	_, err := d.sql.Exec(`UPDATE channels SET e2e = ?, e2e_salt = ?, e2e_check = '' WHERE id = ?`, e2e, salt, GeneralID)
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
