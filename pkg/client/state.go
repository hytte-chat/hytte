package client

import (
	"encoding/json"
	"slices"
	"sort"
	"time"

	"hyttechat.com/hytte/pkg/e2e"
)

// Channel kinds.
const (
	KindChannel = "channel" // public: every human user, plus explicitly added bots
	KindPrivate = "private"
	KindDM      = "dm"
	KindGroup   = "group"
)

// Channel is a conversation as the server describes it.
type Channel struct {
	ID               int64    `json:"id"`
	Name             string   `json:"name,omitempty"`
	Kind             string   `json:"kind"`
	Topic            string   `json:"topic,omitempty"`
	Epoch            int      `json:"epoch"`
	Rotate           bool     `json:"rotate,omitempty"`
	Members          []string `json:"members,omitempty"`
	Bots             []string `json:"bots,omitempty"`
	Unread           int      `json:"unread,omitempty"`
	ThreadUnread     int      `json:"threadUnread,omitempty"`
	LastID           int      `json:"lastId,omitempty"`
	PinCount         int      `json:"pinCount,omitempty"`
	RetentionSeconds int64    `json:"retentionSeconds,omitempty"`
}

// Public reports whether the channel is a public channel.
func (ch Channel) Public() bool { return ch.Kind == KindChannel }

// IdentityKey is one public identity of a user (the last one is current).
type IdentityKey struct {
	ID   int64  `json:"id"`
	DH   string `json:"dh"`
	Sign string `json:"sign"`
}

// User is another account as every client sees it.
type User struct {
	Name            string        `json:"name"`
	FullName        string        `json:"fullName,omitempty"`
	Nickname        string        `json:"nickname,omitempty"`
	Avatar          string        `json:"avatar,omitempty"`
	StatusEmoji     string        `json:"statusEmoji,omitempty"`
	StatusText      string        `json:"statusText,omitempty"`
	StatusExpiresAt int64         `json:"statusExpiresAt,omitempty"`
	Status          string        `json:"status"` // presence: online, away, offline
	Keys            []IdentityKey `json:"keys"`
	Admin           bool          `json:"admin,omitempty"`
	Bot             bool          `json:"bot,omitempty"`
	Deleted         bool          `json:"deleted,omitempty"`
}

// DisplayName is the nickname, full name or username.
func (u User) DisplayName() string {
	switch {
	case u.Nickname != "":
		return u.Nickname
	case u.FullName != "":
		return u.FullName
	}
	return u.Name
}

// CurrentKey is the user's current identity key (nil: not set up).
func (u User) CurrentKey() *IdentityKey {
	if len(u.Keys) == 0 {
		return nil
	}
	k := u.Keys[len(u.Keys)-1]
	return &k
}

type wrappedKey struct {
	Channel   int64  `json:"channel"`
	Epoch     int    `json:"epoch"`
	Recipient int64  `json:"recipient"`
	Sender    int64  `json:"sender"`
	Wrapped   string `json:"wrapped"`
	Commit    string `json:"commit,omitempty"`
}

type keyRequest struct {
	Channel int64 `json:"channel"`
	Key     int64 `json:"key"`
}

type wireReaction struct {
	Enc   string   `json:"enc"`
	Users []string `json:"users"`
}

// PollState is the server's view of a poll's votes, keyed by option tag
// (see PollTag); the server never learns the labels.
type PollState struct {
	Multi       bool                       `json:"multi,omitempty"`
	Anonymous   bool                       `json:"anonymous,omitempty"`
	ClosesAt    int64                      `json:"closesAt,omitempty"` // unix ms, 0 = never
	ClosedAt    int64                      `json:"closedAt,omitempty"` // unix ms, 0 = open
	TotalVoters int                        `json:"totalVoters"`
	Votes       map[string]*PollOptionVote `json:"votes"`
	MyTags      []string                   `json:"myTags,omitempty"`
}

// PollOptionVote is the tally of one poll option tag.
type PollOptionVote struct {
	Count int      `json:"count"`
	Users []string `json:"users,omitempty"`
}

type wireMessage struct {
	ID        int                      `json:"id"`
	Channel   int64                    `json:"channel"`
	Parent    int                      `json:"parent,omitempty"`
	Author    string                   `json:"author"`
	Content   string                   `json:"content"`
	TS        int64                    `json:"ts"`
	Edited    bool                     `json:"edited"`
	Reactions map[string]*wireReaction `json:"reactions,omitempty"`
	Replies   int                      `json:"replies,omitempty"`
	LastReply int64                    `json:"lastReply,omitempty"`
	Followers []string                 `json:"followers,omitempty"`
	Pinned    bool                     `json:"pinned,omitempty"`
	Poll      *PollState               `json:"poll,omitempty"`
}

// Reaction is one decrypted emoji on a message.
type Reaction struct {
	Emoji string   // "" if it couldn't be decrypted or its tag didn't match
	Tag   string   // keyed hash grouping equal emoji
	Users []string // who reacted
}

// Message is a decrypted chat message.
type Message struct {
	ID       int
	Channel  int64
	Parent   int // thread root ID, 0 for a root message
	Author   string
	Time     time.Time
	Edited   bool
	Replies  int
	Pinned   bool
	Content  string // the raw "E2:" envelope
	Epoch    int
	UUID     string
	Seq      int
	Verified bool // signed by the author's identity key

	Text        string
	Attachments []e2e.Attachment
	Poll        *e2e.PollPayload
	PollState   *PollState
	// UI is a bot message's buttons and select (1.3): set only for
	// verified messages from bot accounts.
	UI *e2e.UI
	// Quote is set for a quote-reply, Forward for a forwarded message (1.3).
	Quote     *e2e.Quote
	Forward   *e2e.Forward
	Reactions []Reaction
	// Err is set when the message can't be read: ErrNoKey or a decryption error.
	Err error
}

type helloEvent struct {
	Me       string       `json:"me"`
	MeKey    int64        `json:"meKey"`
	PageSize int          `json:"pageSize"`
	Channels []Channel    `json:"channels"`
	Users    []User       `json:"users"`
	Keys     []wrappedKey `json:"keys"`
	Requests []keyRequest `json:"requests"`
	Admin    bool         `json:"admin"`
	Groups   []Group      `json:"groups"`
	// BotCommands: each bot's slash commands (1.3).
	BotCommands map[string][]BotCommand `json:"botCommands"`
}

// state is the client's view of the server, guarded by Client.mu.
type state struct {
	me    string
	meKey int64
	// selfDH/selfSign are this client's own identity public keys, so the
	// server can't attribute other key bytes to our own key ID.
	selfDH, selfSign string
	pageSize         int
	channels         map[int64]*Channel
	users            map[string]*User
	keyOwner         map[int64]keyOwner // identity key ID -> owner
	changed          map[string]bool    // users whose key changed (unapproved)
	wrapped          map[int64]map[int]wrappedKey
	keys             map[string]*e2e.ChannelKey // "chan:epoch" -> unwrapped
	rejected         map[string]bool
	requests         []keyRequest
	seen             map[string]seenUUID // envelope UUID -> first message ID / last seq
	seenClock        int64               // insertion counter for evicting the oldest
	rotating         map[int64]time.Time
	sharing          map[string]time.Time
	groups           map[int64]Group
	botCommands      map[string][]BotCommand
}

type keyOwner struct {
	name string
	dh   string
	sign string
	// trusted: the key's bytes are pinned and approved (H-3). Only trusted
	// keys count for signatures, channel-key unwrapping and sharing.
	trusted bool
}

type seenUUID struct {
	id  int
	seq int
	at  int64
}

func newState() *state {
	return &state{
		channels: map[int64]*Channel{},
		users:    map[string]*User{},
		keyOwner: map[int64]keyOwner{},
		changed:  map[string]bool{},
		wrapped:  map[int64]map[int]wrappedKey{},
		keys:     map[string]*e2e.ChannelKey{},
		rejected: map[string]bool{},
		seen:     map[string]seenUUID{},
		rotating: map[int64]time.Time{},
		sharing:  map[string]time.Time{},
		groups:   map[int64]Group{},

		botCommands: map[string][]BotCommand{},
	}
}

// ── Snapshot accessors ───────────────────────────────────────────────────────

// Channels lists the conversations this account can see, public channels
// first, then by name.
func (c *Client) Channels() []Channel {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]Channel, 0, len(c.st.channels))
	for _, ch := range c.st.channels {
		out = append(out, *ch)
	}
	sort.Slice(out, func(i, j int) bool {
		if (out[i].Kind == KindChannel) != (out[j].Kind == KindChannel) {
			return out[i].Kind == KindChannel
		}
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// Channel returns a conversation by ID.
func (c *Client) Channel(id int64) (Channel, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	ch, ok := c.st.channels[id]
	if !ok {
		return Channel{}, false
	}
	return *ch, true
}

// ChannelByName finds a public or private channel by name (with or without "#").
func (c *Client) ChannelByName(name string) (Channel, bool) {
	if len(name) > 0 && name[0] == '#' {
		name = name[1:]
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, ch := range c.st.channels {
		if (ch.Kind == KindChannel || ch.Kind == KindPrivate) && ch.Name == name {
			return *ch, true
		}
	}
	return Channel{}, false
}

// Users lists every known account (not deleted), sorted by username.
func (c *Client) Users() []User {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]User, 0, len(c.st.users))
	for _, u := range c.st.users {
		out = append(out, *u)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// User returns one account by username.
func (c *Client) User(name string) (User, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	u, ok := c.st.users[name]
	if !ok {
		return User{}, false
	}
	return *u, true
}

// KeyChanged reports whether name's identity key changed since it was
// pinned and hasn't been approved (see ApproveKey).
func (c *Client) KeyChanged(name string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.st.changed[name]
}

// ApproveKey trusts name's current identity key after a change (ideally
// after comparing safety numbers out of band).
func (c *Client) ApproveKey(name string) error {
	c.mu.Lock()
	u, ok := c.st.users[name]
	var k *IdentityKey
	if ok {
		k = u.CurrentKey()
	}
	c.mu.Unlock()
	if k == nil {
		return ErrNotFound
	}
	var err error
	if kt, ok := c.trust.(KeyHistoryTrust); ok {
		err = kt.ApproveKeys(name, u.Keys)
	} else {
		err = c.trust.Approve(name, k.DH, k.Sign)
	}
	if err != nil {
		return err
	}
	c.mu.Lock()
	delete(c.st.changed, name)
	if cur := c.st.users[name]; cur != nil {
		c.st.indexUser(cur, c.trust)
	}
	c.mu.Unlock()
	c.scheduleFulfil()
	return nil
}

// SafetyNumber is the 60-digit number to compare with name out of band.
func (c *Client) SafetyNumber(name string) (string, error) {
	c.mu.Lock()
	me := c.st.users[c.st.me]
	them := c.st.users[name]
	c.mu.Unlock()
	if me == nil || them == nil || me.CurrentKey() == nil || them.CurrentKey() == nil {
		return "", ErrNotFound
	}
	mk, tk := me.CurrentKey(), them.CurrentKey()
	return e2e.SafetyNumber(
		e2e.PeerIdentity{Name: me.Name, DH: mk.DH, Sign: mk.Sign},
		e2e.PeerIdentity{Name: them.Name, DH: tk.DH, Sign: tk.Sign},
	)
}

// ── State updates (called with c.mu held) ───────────────────────────────────

func (s *state) indexUser(u *User, trust TrustStore) {
	if u.Deleted {
		delete(s.users, u.Name)
	} else {
		s.users[u.Name] = u
	}
	// H-3: every key (not just the current one) is checked against pinned
	// key bytes; injected or swapped "historic" keys are untrusted and
	// raise the key-changed warning.
	var trusted map[int64]bool
	changed := false
	if len(u.Keys) > 0 && !u.Deleted {
		if kt, ok := trust.(KeyHistoryTrust); ok {
			trusted, changed = kt.ObserveKeys(u.Name, u.Keys)
		} else {
			k := u.CurrentKey()
			changed = trust.Observe(u.Name, k.DH, k.Sign)
			trusted = map[int64]bool{k.ID: !changed}
		}
	}
	for _, k := range u.Keys {
		ok := trusted[k.ID]
		if u.Name == s.me && s.selfDH != "" && k.ID == s.meKey {
			// Our own current key must be exactly our identity.
			ok = k.DH == s.selfDH && k.Sign == s.selfSign
		}
		s.keyOwner[k.ID] = keyOwner{name: u.Name, dh: k.DH, sign: k.Sign, trusted: ok}
	}
	if u.Name != s.me && !u.Deleted && u.CurrentKey() != nil {
		if changed {
			s.changed[u.Name] = true
		} else {
			delete(s.changed, u.Name)
		}
	}
}

func (s *state) addWrapped(rows []wrappedKey) []int64 {
	var changed []int64
	for _, r := range rows {
		if r.Recipient != s.meKey || s.meKey == 0 {
			continue
		}
		m := s.wrapped[r.Channel]
		if m == nil {
			m = map[int]wrappedKey{}
			s.wrapped[r.Channel] = m
		}
		if old, ok := m[r.Epoch]; ok && old.Wrapped == r.Wrapped {
			continue
		}
		m[r.Epoch] = r
		delete(s.keys, keyID(r.Channel, r.Epoch))
		if !slices.Contains(changed, r.Channel) {
			changed = append(changed, r.Channel)
		}
	}
	return changed
}

// memberNames lists who belongs to ch, mirroring channelMemberNames in app.js.
func (s *state) memberNames(ch *Channel) []string {
	if ch.Kind != KindChannel {
		return slices.Clone(ch.Members)
	}
	var out []string
	for n, u := range s.users {
		if !u.Bot || slices.Contains(ch.Bots, n) {
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out
}

func (s *state) isMember(ch *Channel, name string) bool {
	if ch.Kind == KindChannel {
		u, ok := s.users[name]
		if !ok {
			return false
		}
		return !u.Bot || slices.Contains(ch.Bots, name)
	}
	return slices.Contains(ch.Members, name)
}

func rawJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}
