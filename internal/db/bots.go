package db

import (
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// BotTokenPrefix identifies scoped bearer tokens used by bot clients (Phase 5.2).
const BotTokenPrefix = "hytte_bot_"

var (
	ErrBotAccount   = errors.New("this action is not permitted for bot accounts")
	ErrNotBot       = errors.New("account is not a bot")
	ErrBadBotToken  = errors.New("invalid or revoked bot token")
	ErrBotKeysExist = errors.New("bot already has registered E2E identity keys")
	// ErrNotChannelMember: an admin tried to add a bot to a private channel
	// they aren't a member of (H-1: admins can't read private channels).
	ErrNotChannelMember = errors.New("only members of a private channel can add a bot to it")
)

// BotTokenInfo summarizes one scoped bearer token belonging to a bot account.
type BotTokenInfo struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	CreatedBy  string `json:"createdBy,omitempty"`
	CreatedAt  int64  `json:"createdAt"`
	LastUsedAt int64  `json:"lastUsedAt,omitempty"`
	RevokedAt  int64  `json:"revokedAt,omitempty"`
}

// BotChannelRef summarizes one conversation a bot has explicit membership in.
type BotChannelRef struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"`
}

// BotInfo summarizes a bot account, its E2E public identity, assigned channels,
// and scoped tokens for Admin -> Bots and `GET /bot/me`.
type BotInfo struct {
	ID        int64           `json:"id"`
	Username  string          `json:"username"`
	FullName  string          `json:"fullName,omitempty"`
	Disabled  bool            `json:"disabled"`
	KeyID     int64           `json:"keyId,omitempty"`
	PubDH     string          `json:"pubDH,omitempty"`
	PubSign   string          `json:"pubSign,omitempty"`
	CreatedAt int64           `json:"createdAt"`
	Channels  []BotChannelRef `json:"channels"`
	Tokens    []BotTokenInfo  `json:"tokens"`
}

// IsBot reports whether userID is an active bot account.
func (d *DB) IsBot(userID int64) (bool, error) {
	var b bool
	err := d.sql.QueryRow(`SELECT is_bot != 0 FROM users WHERE id = ? AND deleted = 0`, userID).Scan(&b)
	if errors.Is(err, sql.ErrNoRows) {
		return false, ErrNotFound
	}
	return b, err
}

// CreateBot creates a new bot user (never admin/owner), assigns it to the
// requested public/private channels, and issues an initial scoped bearer token.
// When createdBy > 0 (an admin over HTTP), private channels require createdBy
// to be a member; createdBy == 0 is the server owner's CLI.
func (d *DB) CreateBot(username, fullName, tokenName string, createdBy int64, channelIDs []int64) (User, string, BotTokenInfo, error) {
	username = strings.TrimSpace(username)
	if !ValidUsername(username) {
		return User{}, "", BotTokenInfo{}, ErrInvalidUsername
	}
	fullName = truncate(strings.TrimSpace(fullName), 80)
	tokenName = truncate(strings.TrimSpace(tokenName), 64)
	if tokenName == "" {
		tokenName = "default"
	}

	hexPart, err := randomHex(32)
	if err != nil {
		return User{}, "", BotTokenInfo{}, err
	}
	rawToken := BotTokenPrefix + hexPart
	tokHash := hashToken(rawToken)
	now := time.Now().Unix()

	tx, err := d.sql.Begin()
	if err != nil {
		return User{}, "", BotTokenInfo{}, err
	}
	defer tx.Rollback()

	res, err := tx.Exec(`INSERT INTO users (username, full_name, is_bot, created_at) VALUES (?, ?, 1, ?)`,
		username, fullName, now)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			return User{}, "", BotTokenInfo{}, ErrUserExists
		}
		return User{}, "", BotTokenInfo{}, fmt.Errorf("creating bot user: %w", err)
	}
	botID, err := res.LastInsertId()
	if err != nil {
		return User{}, "", BotTokenInfo{}, err
	}

	for _, cid := range uniqueIDs(channelIDs) {
		if cid <= 0 {
			continue
		}
		var kind string
		err := tx.QueryRow(`SELECT kind FROM channels WHERE id = ? AND archived = 0 AND kind IN ('channel', 'private')`, cid).Scan(&kind)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return User{}, "", BotTokenInfo{}, err
		}
		if kind == KindPrivate && createdBy > 0 {
			var member int
			if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM channel_members WHERE channel_id = ? AND user_id = ?)`, cid, createdBy).Scan(&member); err != nil {
				return User{}, "", BotTokenInfo{}, err
			}
			if member == 0 {
				return User{}, "", BotTokenInfo{}, ErrNotChannelMember
			}
		}
		if _, err := tx.Exec(`INSERT OR IGNORE INTO channel_members (channel_id, user_id) VALUES (?, ?)`, cid, botID); err != nil {
			return User{}, "", BotTokenInfo{}, err
		}
		if _, err := tx.Exec(`
			INSERT OR IGNORE INTO channel_reads (user_id, channel_id, last_read)
			VALUES (?, ?, COALESCE((SELECT MAX(m.id) FROM messages m WHERE m.channel_id = ?), 0))`,
			botID, cid, cid); err != nil {
			return User{}, "", BotTokenInfo{}, err
		}
	}

	var creator any
	if createdBy > 0 {
		creator = createdBy
	}
	tres, err := tx.Exec(`
		INSERT INTO bot_tokens (user_id, name, token_hash, created_by, created_at)
		VALUES (?, ?, ?, ?, ?)`,
		botID, tokenName, tokHash, creator, now)
	if err != nil {
		return User{}, "", BotTokenInfo{}, err
	}
	tokID, err := tres.LastInsertId()
	if err != nil {
		return User{}, "", BotTokenInfo{}, err
	}

	if err := tx.Commit(); err != nil {
		return User{}, "", BotTokenInfo{}, err
	}
	if err := d.SyncAllKeyRequests(); err != nil {
		return User{ID: botID, Username: username}, rawToken, BotTokenInfo{}, err
	}
	return User{ID: botID, Username: username}, rawToken, BotTokenInfo{
		ID:        tokID,
		Name:      tokenName,
		CreatedAt: now,
	}, nil
}

// CreateBotToken issues an additional named bearer token for an existing bot.
func (d *DB) CreateBotToken(botUserID int64, name string, createdBy int64) (string, BotTokenInfo, error) {
	isBot, err := d.IsBot(botUserID)
	if err != nil {
		return "", BotTokenInfo{}, err
	}
	if !isBot {
		return "", BotTokenInfo{}, ErrNotBot
	}
	name = truncate(strings.TrimSpace(name), 64)
	if name == "" {
		name = "token"
	}
	hexPart, err := randomHex(32)
	if err != nil {
		return "", BotTokenInfo{}, err
	}
	rawToken := BotTokenPrefix + hexPart
	now := time.Now().Unix()
	var creator any
	if createdBy > 0 {
		creator = createdBy
	}
	res, err := d.sql.Exec(`
		INSERT INTO bot_tokens (user_id, name, token_hash, created_by, created_at)
		VALUES (?, ?, ?, ?, ?)`,
		botUserID, name, hashToken(rawToken), creator, now)
	if err != nil {
		return "", BotTokenInfo{}, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return "", BotTokenInfo{}, err
	}
	return rawToken, BotTokenInfo{ID: id, Name: name, CreatedAt: now}, nil
}

// RevokeBotToken marks a bot token revoked and returns its token_hash (so open
// WebSockets authenticated with that token can be disconnected immediately).
func (d *DB) RevokeBotToken(tokenID int64) (tokenHash string, botUsername string, err error) {
	err = d.sql.QueryRow(`
		SELECT bt.token_hash, u.username
		FROM bot_tokens bt JOIN users u ON u.id = bt.user_id
		WHERE bt.id = ? AND bt.revoked_at = 0`, tokenID).Scan(&tokenHash, &botUsername)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", ErrNotFound
	}
	if err != nil {
		return "", "", err
	}
	if _, err := d.sql.Exec(`UPDATE bot_tokens SET revoked_at = ? WHERE id = ?`, time.Now().Unix(), tokenID); err != nil {
		return "", "", err
	}
	return tokenHash, botUsername, nil
}

// ValidateBotToken authenticates a "hytte_bot_<64hex>" bearer token.
func (d *DB) ValidateBotToken(rawToken string) (Session, error) {
	rawToken = strings.TrimSpace(rawToken)
	if !strings.HasPrefix(rawToken, BotTokenPrefix) || len(rawToken) != len(BotTokenPrefix)+64 {
		return Session{}, ErrBadBotToken
	}
	var s Session
	err := d.sql.QueryRow(`
		SELECT u.id, u.username
		FROM bot_tokens bt JOIN users u ON u.id = bt.user_id
		WHERE bt.token_hash = ? AND bt.revoked_at = 0 AND u.is_bot = 1 AND u.disabled = 0 AND u.deleted = 0`,
		hashToken(rawToken)).Scan(&s.ID, &s.Username)
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, ErrBadBotToken
	}
	if err != nil {
		return Session{}, err
	}
	s.IsBot = true
	return s, nil
}

// TouchBotToken updates last_used_at at most once every 5 minutes.
func (d *DB) TouchBotToken(rawToken string) {
	if rawToken == "" {
		return
	}
	now := time.Now().Unix()
	_, _ = d.sql.Exec(`
		UPDATE bot_tokens SET last_used_at = ?
		WHERE token_hash = ? AND revoked_at = 0 AND last_used_at < ?`,
		now, hashToken(rawToken), now-sessionTouchInterval)
}

// RegisterBotKeys registers (or rotates when replace is true) the bot's public
// X25519 and Ed25519 identity keys. Re-submitting identical keys is idempotent.
func (d *DB) RegisterBotKeys(botUserID int64, pubDH, pubSign string, replace bool) (keyID int64, changed bool, err error) {
	if !decodeLen(pubDH, 32) || !decodeLen(pubSign, 32) {
		return 0, false, ErrBadAccount
	}
	tx, err := d.sql.Begin()
	if err != nil {
		return 0, false, err
	}
	defer tx.Rollback()

	var isBot, disabled, deleted bool
	var curKid sql.NullInt64
	if err := tx.QueryRow(`SELECT is_bot != 0, disabled != 0, deleted != 0, identity_key_id FROM users WHERE id = ?`, botUserID).
		Scan(&isBot, &disabled, &deleted, &curKid); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, false, ErrNotFound
		}
		return 0, false, err
	}
	if !isBot {
		return 0, false, ErrNotBot
	}
	if disabled || deleted {
		return 0, false, ErrDisabled
	}

	if curKid.Valid && curKid.Int64 > 0 {
		var curDH, curSign string
		if err := tx.QueryRow(`SELECT dh, sign FROM identity_keys WHERE id = ?`, curKid.Int64).Scan(&curDH, &curSign); err == nil {
			if curDH == pubDH && curSign == pubSign {
				return curKid.Int64, false, nil
			}
		}
		if !replace {
			return 0, false, ErrBotKeysExist
		}
	}

	if err := rotateForNewIdentity(tx, botUserID); err != nil {
		return 0, false, err
	}
	res, err := tx.Exec(`INSERT INTO identity_keys (user_id, dh, sign, created_at) VALUES (?, ?, ?, ?)`,
		botUserID, pubDH, pubSign, time.Now().Unix())
	if err != nil {
		return 0, false, err
	}
	newKid, err := res.LastInsertId()
	if err != nil {
		return 0, false, err
	}
	if _, err := tx.Exec(`UPDATE users SET identity_key_id = ? WHERE id = ?`, newKid, botUserID); err != nil {
		return 0, false, err
	}
	if err := tx.Commit(); err != nil {
		return 0, false, err
	}
	if err := d.SyncAllKeyRequests(); err != nil {
		return newKid, true, err
	}
	return newKid, true, nil
}

// BotDetails returns a single bot's metadata and current public identity keys.
func (d *DB) BotDetails(botUserID int64) (BotInfo, error) {
	var b BotInfo
	var kid sql.NullInt64
	var dh, sign sql.NullString
	err := d.sql.QueryRow(`
		SELECT u.id, u.username, u.full_name, u.disabled != 0, u.created_at,
		       k.id, k.dh, k.sign
		FROM users u
		LEFT JOIN identity_keys k ON k.id = u.identity_key_id
		WHERE u.id = ? AND u.is_bot = 1 AND u.deleted = 0`, botUserID).
		Scan(&b.ID, &b.Username, &b.FullName, &b.Disabled, &b.CreatedAt, &kid, &dh, &sign)
	if errors.Is(err, sql.ErrNoRows) {
		return BotInfo{}, ErrNotFound
	}
	if err != nil {
		return BotInfo{}, err
	}
	if kid.Valid {
		b.KeyID, b.PubDH, b.PubSign = kid.Int64, dh.String, sign.String
	}
	b.Channels = []BotChannelRef{}
	b.Tokens = []BotTokenInfo{}
	return b, nil
}

// SetBotChannels updates a bot's explicit channel memberships (for public and
// private channels), opening key requests on newly added channels and marking
// removed channels for key epoch rotation.
//
// H-1: when actorID > 0 (an admin over HTTP), the bot can only be added to
// private channels actorID is a member of, and its memberships in private
// channels actorID can't see are left untouched. actorID == 0 is the CLI.
func (d *DB) SetBotChannels(botUserID int64, channelIDs []int64, actorID int64) (added []int64, removed []int64, err error) {
	isBot, err := d.IsBot(botUserID)
	if err != nil {
		return nil, nil, err
	}
	if !isBot {
		return nil, nil, ErrNotBot
	}

	var validWant []int64
	for _, cid := range uniqueIDs(channelIDs) {
		if cid <= 0 {
			continue
		}
		var ok int
		if err := d.sql.QueryRow(`SELECT EXISTS(SELECT 1 FROM channels WHERE id = ? AND archived = 0 AND kind IN ('channel', 'private'))`, cid).Scan(&ok); err != nil {
			return nil, nil, err
		}
		if ok != 0 {
			validWant = append(validWant, cid)
		}
	}

	rows, err := d.sql.Query(`
		SELECT c.id FROM channel_members m JOIN channels c ON c.id = m.channel_id
		WHERE m.user_id = ? AND c.archived = 0 AND c.kind IN ('channel', 'private')`, botUserID)
	if err != nil {
		return nil, nil, err
	}
	var current []int64
	for rows.Next() {
		var cid int64
		if err := rows.Scan(&cid); err != nil {
			rows.Close()
			return nil, nil, err
		}
		current = append(current, cid)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}

	// visible reports whether actorID may manage the bot's membership of cid.
	visible := func(cid int64) (bool, error) {
		if actorID <= 0 {
			return true, nil
		}
		var ok int
		err := d.sql.QueryRow(`
			SELECT EXISTS(SELECT 1 FROM channels c WHERE c.id = ? AND (c.kind = 'channel'
			  OR EXISTS(SELECT 1 FROM channel_members m WHERE m.channel_id = c.id AND m.user_id = ?)))`,
			cid, actorID).Scan(&ok)
		return ok != 0, err
	}
	for _, cid := range validWant {
		if !slices.Contains(current, cid) {
			ok, err := visible(cid)
			if err != nil {
				return nil, nil, err
			}
			if !ok {
				return nil, nil, ErrNotChannelMember
			}
			added = append(added, cid)
		}
	}
	for _, cid := range current {
		if !slices.Contains(validWant, cid) {
			ok, err := visible(cid)
			if err != nil {
				return nil, nil, err
			}
			if ok {
				removed = append(removed, cid)
			}
		}
	}

	for _, cid := range added {
		if err := d.AddMembers(cid, []int64{botUserID}); err != nil {
			return nil, nil, err
		}
	}
	for _, cid := range removed {
		if err := d.RemoveMember(cid, botUserID); err != nil {
			return nil, nil, err
		}
	}
	return added, removed, nil
}

// ResolveChannelNames maps public/private channel names (with optional leading '#')
// to their IDs (used by `hytte --create-bot <name> --bot-channels a,b`).
func (d *DB) ResolveChannelNames(names []string) ([]int64, error) {
	var out []int64
	for _, raw := range names {
		name := strings.TrimPrefix(strings.TrimSpace(raw), "#")
		if name == "" {
			continue
		}
		var id int64
		err := d.sql.QueryRow(`SELECT id FROM channels WHERE name = ? COLLATE NOCASE AND archived = 0 AND kind IN ('channel', 'private')`, name).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("channel %q not found", name)
		}
		if err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return uniqueIDs(out), nil
}

// ListBots returns all active/disabled bots with their channel memberships and tokens.
func (d *DB) ListBots() ([]BotInfo, error) {
	rows, err := d.sql.Query(`
		SELECT u.id, u.username, u.full_name, u.disabled != 0, u.created_at,
		       k.id, k.dh, k.sign
		FROM users u
		LEFT JOIN identity_keys k ON k.id = u.identity_key_id
		WHERE u.is_bot = 1 AND u.deleted = 0
		ORDER BY u.username COLLATE NOCASE`)
	if err != nil {
		return nil, err
	}
	var out []BotInfo
	byID := map[int64]int{}
	for rows.Next() {
		var b BotInfo
		var kid sql.NullInt64
		var dh, sign sql.NullString
		if err := rows.Scan(&b.ID, &b.Username, &b.FullName, &b.Disabled, &b.CreatedAt, &kid, &dh, &sign); err != nil {
			rows.Close()
			return nil, err
		}
		if kid.Valid {
			b.KeyID, b.PubDH, b.PubSign = kid.Int64, dh.String, sign.String
		}
		b.Channels = []BotChannelRef{}
		b.Tokens = []BotTokenInfo{}
		byID[b.ID] = len(out)
		out = append(out, b)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return []BotInfo{}, nil
	}

	crows, err := d.sql.Query(`
		SELECT m.user_id, c.id, c.name, c.kind
		FROM channel_members m
		JOIN channels c ON c.id = m.channel_id
		JOIN users u ON u.id = m.user_id
		WHERE u.is_bot = 1 AND u.deleted = 0 AND c.archived = 0
		ORDER BY c.kind != 'channel', c.name, c.id`)
	if err != nil {
		return nil, err
	}
	for crows.Next() {
		var uid int64
		var ref BotChannelRef
		if err := crows.Scan(&uid, &ref.ID, &ref.Name, &ref.Kind); err != nil {
			crows.Close()
			return nil, err
		}
		if idx, ok := byID[uid]; ok {
			out[idx].Channels = append(out[idx].Channels, ref)
		}
	}
	crows.Close()
	if err := crows.Err(); err != nil {
		return nil, err
	}

	trows, err := d.sql.Query(`
		SELECT bt.id, bt.user_id, bt.name, COALESCE(cb.username, ''), bt.created_at, bt.last_used_at, bt.revoked_at
		FROM bot_tokens bt
		JOIN users u ON u.id = bt.user_id
		LEFT JOIN users cb ON cb.id = bt.created_by
		WHERE u.is_bot = 1 AND u.deleted = 0
		ORDER BY bt.revoked_at != 0, bt.created_at DESC, bt.id DESC`)
	if err != nil {
		return nil, err
	}
	for trows.Next() {
		var uid int64
		var ti BotTokenInfo
		if err := trows.Scan(&ti.ID, &uid, &ti.Name, &ti.CreatedBy, &ti.CreatedAt, &ti.LastUsedAt, &ti.RevokedAt); err != nil {
			trows.Close()
			return nil, err
		}
		if idx, ok := byID[uid]; ok {
			out[idx].Tokens = append(out[idx].Tokens, ti)
		}
	}
	trows.Close()
	return out, trows.Err()
}
