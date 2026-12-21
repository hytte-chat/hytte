package db

import (
	"errors"
	"time"
)

var (
	// ErrStaleEpoch: another member rotated the key first, or the client
	// worked from an old state. It reloads and tries again.
	ErrStaleEpoch = errors.New("the channel key changed meanwhile")
	ErrBadKeys    = errors.New("invalid channel keys")
)

// wrappedLen is a wrapped channel key: 12-byte IV + 32-byte key + 16-byte tag.
const wrappedLen = 12 + 32 + 16

// WrappedKey is one channel key epoch wrapped for one recipient identity.
type WrappedKey struct {
	Channel   int64  `json:"channel"`
	Epoch     int    `json:"epoch"`
	Recipient int64  `json:"recipient"` // identity key ID
	Sender    int64  `json:"sender"`    // identity key ID
	Wrapped   string `json:"wrapped"`
	// Commit is the epoch's key commitment (M-5): sent with a rotation,
	// returned with every key of an epoch that has one.
	Commit string `json:"commit,omitempty"`
}

// KeyRequest asks the members of a channel to share its keys with an identity.
type KeyRequest struct {
	Channel int64 `json:"channel"`
	Key     int64 `json:"key"`
}

func validWrapped(s string) bool {
	return len(s) <= 128 && decodeLen(s, wrappedLen)
}

// memberKeys maps the current identity key of every active member of a channel
// (public: every active human user plus explicitly added bots) to the user ID.
func (d *DB) memberKeys(ch Channel) (map[int64]int64, error) {
	q := `SELECT u.identity_key_id, u.id FROM users u
	      WHERE u.identity_key_id IS NOT NULL AND u.disabled = 0 AND u.deleted = 0
	        AND (u.is_bot = 0 OR EXISTS (SELECT 1 FROM channel_members m WHERE m.channel_id = ? AND m.user_id = u.id))`
	args := []any{ch.ID}
	if !ch.Public() {
		q = `SELECT u.identity_key_id, u.id FROM users u JOIN channel_members m ON m.user_id = u.id
		     WHERE m.channel_id = ? AND u.identity_key_id IS NOT NULL AND u.disabled = 0 AND u.deleted = 0`
		args = []any{ch.ID}
	}
	rows, err := d.sql.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]int64{}
	for rows.Next() {
		var k, u int64
		if err := rows.Scan(&k, &u); err != nil {
			return nil, err
		}
		out[k] = u
	}
	return out, rows.Err()
}

// rotationRequired lists the member keys a rotation from epoch `from` must
// cover: holders of that epoch, or at epoch 0 every human member.
func (d *DB) rotationRequired(ch Channel, from int, members map[int64]int64) (map[int64]bool, error) {
	req := map[int64]bool{}
	if from == 0 {
		for k, uid := range members {
			bot, err := d.IsBot(uid)
			if err != nil {
				return nil, err
			}
			if !bot {
				req[k] = true
			}
		}
		return req, nil
	}
	rows, err := d.sql.Query(`SELECT recipient_key_id FROM channel_keys WHERE channel_id = ? AND epoch = ?`, ch.ID, from)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var k int64
		if err := rows.Scan(&k); err != nil {
			return nil, err
		}
		if _, ok := members[k]; ok {
			req[k] = true
		}
	}
	return req, rows.Err()
}

// Rotate starts epoch from+1 of channelID with keys wrapped by senderKey
// (a member's current identity) for all active members. It is accepted only
// when the channel has no key yet (epoch 0), has a pending rotation, or has
// an open key request (HYT-05a). Concurrent rotations lose with ErrStaleEpoch.
func (d *DB) Rotate(ch Channel, senderKey int64, from int, keys []WrappedKey) (int, error) {
	if ch.Epoch != from {
		return 0, ErrStaleEpoch
	}
	if from > 0 && !ch.Rotate {
		var pending int
		if err := d.sql.QueryRow(`SELECT EXISTS(SELECT 1 FROM key_requests WHERE channel_id = ?)`, ch.ID).Scan(&pending); err != nil {
			return 0, err
		}
		if pending == 0 {
			return 0, ErrBadKeys
		}
	}
	members, err := d.memberKeys(ch)
	if err != nil {
		return 0, err
	}
	if _, ok := members[senderKey]; !ok || len(keys) == 0 {
		return 0, ErrBadKeys
	}
	covered := make(map[int64]bool, len(members))
	commit := keys[0].Commit
	for _, k := range keys {
		if _, ok := members[k.Recipient]; !ok || !validWrapped(k.Wrapped) || k.Commit != commit {
			return 0, ErrBadKeys
		}
		covered[k.Recipient] = true
	}
	if commit != "" && !decodeLen(commit, 32) {
		return 0, ErrBadKeys
	}
	// Every member who can read the current epoch must get the next one.
	// Members whose current identity doesn't hold epoch `from` (a reset or
	// changed key awaiting approval, or a bot awaiting a member's approval;
	// L-9/H-1) may be left out: SyncKeyRequests keeps a key request open
	// for them, so clients don't deadlock refusing to wrap for them.
	required, err := d.rotationRequired(ch, from, members)
	if err != nil {
		return 0, err
	}
	required[senderKey] = true
	for k := range required {
		if !covered[k] {
			return 0, ErrBadKeys
		}
	}
	tx, err := d.sql.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`UPDATE channels SET key_epoch = key_epoch + 1, rotate_pending = 0 WHERE id = ? AND key_epoch = ?`, ch.ID, from)
	if err != nil {
		return 0, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return 0, ErrStaleEpoch
	}
	now := time.Now().Unix()
	for _, k := range keys {
		if _, err := tx.Exec(`INSERT OR IGNORE INTO channel_keys (channel_id, epoch, recipient_key_id, sender_key_id, wrapped, created_at)
			VALUES (?, ?, ?, ?, ?, ?)`, ch.ID, from+1, k.Recipient, senderKey, k.Wrapped, now); err != nil {
			return 0, err
		}
	}
	if commit != "" {
		if _, err := tx.Exec(`INSERT OR REPLACE INTO channel_epochs (channel_id, epoch, key_commit) VALUES (?, ?, ?)`,
			ch.ID, from+1, commit); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return from + 1, d.SyncKeyRequests(ch.ID)
}

// ShareKeys stores channel keys a member (senderKey) wrapped for another
// member's current identity, e.g. to fulfil a key request. Keys a recipient
// already has are left alone. It returns the keys that were new.
func (d *DB) ShareKeys(ch Channel, senderKey int64, keys []WrappedKey) ([]WrappedKey, error) {
	members, err := d.memberKeys(ch)
	if err != nil {
		return nil, err
	}
	if _, ok := members[senderKey]; !ok {
		return nil, ErrBadKeys
	}
	var added []WrappedKey
	now := time.Now().Unix()
	for _, k := range keys {
		if _, ok := members[k.Recipient]; !ok || k.Epoch < 1 || k.Epoch > ch.Epoch || !validWrapped(k.Wrapped) {
			return nil, ErrBadKeys
		}
		// M-5: only a member who holds an epoch can share it.
		var holds int
		if err := d.sql.QueryRow(`SELECT EXISTS(SELECT 1 FROM channel_keys WHERE channel_id = ? AND epoch = ? AND recipient_key_id = ?)`,
			ch.ID, k.Epoch, senderKey).Scan(&holds); err != nil {
			return nil, err
		}
		if holds == 0 {
			return nil, ErrBadKeys
		}
		var rejected int
		if err := d.sql.QueryRow(`SELECT EXISTS(SELECT 1 FROM rejected_key_shares
			WHERE channel_id = ? AND epoch = ? AND recipient_key_id = ? AND sender_key_id = ?)`,
			ch.ID, k.Epoch, k.Recipient, senderKey).Scan(&rejected); err != nil {
			return nil, err
		}
		if rejected != 0 {
			continue
		}
		res, err := d.sql.Exec(`INSERT OR IGNORE INTO channel_keys (channel_id, epoch, recipient_key_id, sender_key_id, wrapped, created_at)
			VALUES (?, ?, ?, ?, ?, ?)`, ch.ID, k.Epoch, k.Recipient, senderKey, k.Wrapped, now)
		if err != nil {
			return nil, err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			k.Channel, k.Sender = ch.ID, senderKey
			added = append(added, k)
		}
	}
	return added, d.SyncKeyRequests(ch.ID)
}

// RejectKeyShare deletes an unwrappable channel_keys row for recipientKey,
// blocks senderKey from re-submitting that share, and re-opens the key request
// so an honest member can replace it (HYT-05b).
func (d *DB) RejectKeyShare(ch Channel, recipientKey int64, epoch int, senderKey int64) (bool, error) {
	members, err := d.memberKeys(ch)
	if err != nil {
		return false, err
	}
	if _, ok := members[recipientKey]; !ok || epoch < 1 || epoch > ch.Epoch || senderKey <= 0 {
		return false, ErrBadKeys
	}
	tx, err := d.sql.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`DELETE FROM channel_keys WHERE channel_id = ? AND epoch = ? AND recipient_key_id = ? AND sender_key_id = ?`,
		ch.ID, epoch, recipientKey, senderKey)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return false, nil
	}
	if _, err := tx.Exec(`INSERT OR IGNORE INTO rejected_key_shares (channel_id, epoch, recipient_key_id, sender_key_id)
		VALUES (?, ?, ?, ?)`, ch.ID, epoch, recipientKey, senderKey); err != nil {
		return false, err
	}
	if _, err := tx.Exec(`INSERT OR IGNORE INTO key_requests (channel_id, key_id, created_at) VALUES (?, ?, ?)`,
		ch.ID, recipientKey, time.Now().Unix()); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

// KeysFor lists every channel key wrapped for userID's current identity in
// channels they can still see (channelID 0: all channels).
func (d *DB) KeysFor(userID, channelID int64) ([]WrappedKey, error) {
	q := `
		SELECT k.channel_id, k.epoch, k.recipient_key_id, k.sender_key_id, k.wrapped, COALESCE(e.key_commit, '')
		FROM channel_keys k
		LEFT JOIN channel_epochs e ON e.channel_id = k.channel_id AND e.epoch = k.epoch
		JOIN users u ON u.identity_key_id = k.recipient_key_id
		JOIN channels c ON c.id = k.channel_id
		WHERE u.id = ? AND c.archived = 0
		  AND ((c.kind = 'channel' AND u.is_bot = 0) OR c.id IN (SELECT channel_id FROM channel_members WHERE user_id = u.id))`
	args := []any{userID}
	if channelID != 0 {
		q += ` AND k.channel_id = ?`
		args = append(args, channelID)
	}
	rows, err := d.sql.Query(q+` ORDER BY k.channel_id, k.epoch`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []WrappedKey{}
	for rows.Next() {
		var k WrappedKey
		if err := rows.Scan(&k.Channel, &k.Epoch, &k.Recipient, &k.Sender, &k.Wrapped, &k.Commit); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// SyncKeyRequests makes the key requests of a channel match its state: every
// member identity lacking the current epoch has one, nobody else. A channel
// without a key yet has none (whoever makes the first key wraps it for all).
func (d *DB) SyncKeyRequests(channelID int64) error {
	ch, err := d.GetChannel(channelID)
	if errors.Is(err, ErrNotFound) {
		_, err = d.sql.Exec(`DELETE FROM key_requests WHERE channel_id = ?`, channelID)
		return err
	}
	if err != nil {
		return err
	}
	if ch.Epoch == 0 {
		_, err := d.sql.Exec(`DELETE FROM key_requests WHERE channel_id = ?`, channelID)
		return err
	}
	members, err := d.memberKeys(ch)
	if err != nil {
		return err
	}
	rows, err := d.sql.Query(`SELECT recipient_key_id FROM channel_keys WHERE channel_id = ? AND epoch = ?`, ch.ID, ch.Epoch)
	if err != nil {
		return err
	}
	has := map[int64]bool{}
	for rows.Next() {
		var k int64
		if err := rows.Scan(&k); err != nil {
			rows.Close()
			return err
		}
		has[k] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM key_requests WHERE channel_id = ?`, ch.ID); err != nil {
		return err
	}
	now := time.Now().Unix()
	for k := range members {
		if has[k] {
			continue
		}
		if _, err := tx.Exec(`INSERT INTO key_requests (channel_id, key_id, created_at) VALUES (?, ?, ?)`, ch.ID, k, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// SyncAllKeyRequests runs SyncKeyRequests for every channel (after a user
// got a new identity).
func (d *DB) SyncAllKeyRequests() error {
	rows, err := d.sql.Query(`SELECT id FROM channels WHERE archived = 0`)
	if err != nil {
		return err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range ids {
		if err := d.SyncKeyRequests(id); err != nil {
			return err
		}
	}
	return nil
}

// KeyRequestsFor lists open key requests in channels userID can see, which
// their browser may fulfil (other people's requests only).
func (d *DB) KeyRequestsFor(userID int64) ([]KeyRequest, error) {
	rows, err := d.sql.Query(`
		SELECT r.channel_id, r.key_id
		FROM key_requests r
		JOIN channels c ON c.id = r.channel_id
		JOIN identity_keys k ON k.id = r.key_id
		JOIN users me ON me.id = ?
		WHERE c.archived = 0 AND k.user_id != me.id
		  AND ((c.kind = 'channel' AND me.is_bot = 0) OR c.id IN (SELECT channel_id FROM channel_members WHERE user_id = me.id))
		ORDER BY r.channel_id, r.key_id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []KeyRequest{}
	for rows.Next() {
		var r KeyRequest
		if err := rows.Scan(&r.Channel, &r.Key); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
