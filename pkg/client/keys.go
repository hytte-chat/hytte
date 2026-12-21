package client

import (
	"context"
	"fmt"
	"math/rand/v2"
	"slices"
	"time"

	"hyttechat.com/hytte/pkg/e2e"
)

func keyID(ch int64, epoch int) string { return fmt.Sprintf("%d:%d", ch, epoch) }

// keyFor returns the channel key of one epoch, unwrapping it on first use.
// An unwrappable share is rejected once so the server drops the poisoned row
// and asks honest members to re-share (HYT-05b).
func (c *Client) keyFor(chID int64, epoch int) *e2e.ChannelKey {
	c.mu.Lock()
	id := keyID(chID, epoch)
	if k, ok := c.st.keys[id]; ok {
		c.mu.Unlock()
		return k
	}
	row, ok := c.st.wrapped[chID][epoch]
	sender, sok := c.st.keyOwner[row.Sender]
	// H-3: only unwrap shares from a pinned, approved key, and the current
	// epoch only from a current member (or ourselves).
	if sok && (!sender.trusted || (sender.name != c.st.me && c.st.changed[sender.name])) {
		sok = false
	}
	if ch := c.st.channels[chID]; sok && ch != nil && epoch == ch.Epoch && sender.name != c.st.me && !c.st.isMember(ch, sender.name) {
		sok = false
	}
	ident := c.cfg.Identity
	c.mu.Unlock()
	if !ok || !sok || ident == nil {
		return nil
	}
	raw, err := e2e.UnwrapChannelKey(ident.DH, sender.dh, row.Wrapped, e2e.WrapContext{
		Channel: chID, Epoch: epoch, Sender: row.Sender, Recipient: row.Recipient,
	})
	// M-5: a share must match the epoch's published key commitment.
	if err == nil && row.Commit != "" {
		if want, cerr := e2e.ChannelKeyCommit(raw, chID, epoch); cerr != nil || want != row.Commit {
			err = fmt.Errorf("key share does not match the epoch's commitment")
		}
	}
	var key *e2e.ChannelKey
	if err == nil {
		key, err = e2e.DeriveChannelKey(raw)
	}
	if err != nil {
		rk := fmt.Sprintf("%s:%d", id, row.Sender)
		c.mu.Lock()
		first := !c.st.rejected[rk]
		c.st.rejected[rk] = true
		if cur, ok := c.st.wrapped[chID][epoch]; ok && cur == row {
			delete(c.st.wrapped[chID], epoch)
		}
		c.mu.Unlock()
		if first {
			c.logf("hytte: rejecting unwrappable key share for channel %d epoch %d from key %d", chID, epoch, row.Sender)
			go c.sendAsync("rejectKeyShare", map[string]any{"channel": chID, "epoch": epoch, "sender": row.Sender})
		}
		return nil
	}
	c.mu.Lock()
	c.st.keys[id] = key
	c.mu.Unlock()
	return key
}

type recipient struct {
	name string
	id   int64
	dh   string
}

// recipientsLocked is every member's current identity, skipping members whose
// key changed without approval (memberRecipients in app.js).
func (c *Client) recipientsLocked(ch *Channel) []recipient {
	var out []recipient
	for _, n := range c.st.memberNames(ch) {
		if n != c.st.me && c.st.changed[n] {
			continue
		}
		u := c.st.users[n]
		if u == nil {
			continue
		}
		if k := u.CurrentKey(); k != nil {
			// H-1: a bot waiting for a member's approval in a private
			// conversation gets no new epochs from this client.
			if u.Bot && ch.Kind != KindChannel && n != c.st.me &&
				slices.Contains(c.st.requests, keyRequest{Channel: ch.ID, Key: k.ID}) {
				continue
			}
			out = append(out, recipient{name: n, id: k.ID, dh: k.DH})
		}
	}
	return out
}

// rotate starts the channel's next key epoch: a fresh key wrapped for every
// member. The server accepts only the first rotation from an epoch, so
// members racing to rotate are harmless.
func (c *Client) rotate(chID int64) error {
	c.mu.Lock()
	ch, ok := c.st.channels[chID]
	ident := c.cfg.Identity
	if !ok || ident == nil || ident.KeyID == 0 {
		c.mu.Unlock()
		return ErrNotFound
	}
	if t, busy := c.st.rotating[chID]; busy && time.Since(t) < 3*time.Second {
		c.mu.Unlock()
		return nil
	}
	c.st.rotating[chID] = time.Now()
	from, epoch := ch.Epoch, ch.Epoch+1
	recips := c.recipientsLocked(ch)
	c.mu.Unlock()

	raw, err := e2e.NewChannelKey()
	if err != nil {
		return err
	}
	commit, err := e2e.ChannelKeyCommit(raw, chID, epoch)
	if err != nil {
		return err
	}
	keys := make([]map[string]any, 0, len(recips))
	for _, r := range recips {
		w, err := e2e.WrapChannelKey(ident.DH, r.dh, raw, e2e.WrapContext{Channel: chID, Epoch: epoch, Sender: ident.KeyID, Recipient: r.id})
		if err != nil {
			c.logf("hytte: wrapping key for %s: %v", r.name, err)
			continue
		}
		keys = append(keys, map[string]any{"epoch": epoch, "recipient": r.id, "wrapped": w, "commit": commit})
	}
	return c.send(context.Background(), "rotateKey", map[string]any{"channel": chID, "from": from, "keys": keys})
}

// autoKeys gives a conversation without a key (or waiting for a new one
// after someone left) a key, after a random delay so not every online member
// does it at once.
func (c *Client) autoKeys(chID int64) {
	c.mu.Lock()
	ch, ok := c.st.channels[chID]
	need := ok && (ch.Epoch == 0 || ch.Rotate)
	c.mu.Unlock()
	if !need {
		return
	}
	delay := 300*time.Millisecond + time.Duration(rand.Int64N(int64(2500*time.Millisecond)))
	time.AfterFunc(delay, func() {
		c.mu.Lock()
		ch, ok := c.st.channels[chID]
		need := ok && (ch.Epoch == 0 || ch.Rotate)
		c.mu.Unlock()
		if need {
			if err := c.rotate(chID); err != nil {
				c.logf("hytte: rotating key of channel %d: %v", chID, err)
			}
		}
	})
}

// readyKey resolves the key to send with: the channel's current epoch,
// creating it first if needed. Waits up to Config.KeyWait for the key.
func (c *Client) readyKey(ctx context.Context, chID int64) (*e2e.ChannelKey, int, error) {
	c.mu.Lock()
	ch, ok := c.st.channels[chID]
	need := ok && (ch.Epoch == 0 || ch.Rotate)
	c.mu.Unlock()
	if !ok {
		return nil, 0, ErrNotMember
	}
	if need {
		if err := c.rotate(chID); err != nil {
			return nil, 0, err
		}
	}
	deadline := time.Now().Add(c.cfg.KeyWait)
	for {
		c.mu.Lock()
		ch, ok := c.st.channels[chID]
		var epoch int
		have := false
		if ok {
			epoch = ch.Epoch
			_, have = c.st.wrapped[chID][epoch]
			have = have && epoch > 0 && !ch.Rotate
		}
		c.mu.Unlock()
		if !ok {
			return nil, 0, ErrNotMember
		}
		if have {
			if k := c.keyFor(chID, epoch); k != nil {
				return k, epoch, nil
			}
			return nil, 0, fmt.Errorf("this conversation's key can't be opened with this identity")
		}
		if time.Now().After(deadline) {
			return nil, 0, ErrNoKey
		}
		select {
		case <-ctx.Done():
			return nil, 0, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// scheduleFulfil shares the keys of our conversations with members who asked
// for them: every epoch this identity holds, wrapped for their identity.
// Never shares with a user whose key changed without approval.
func (c *Client) scheduleFulfil() {
	if c.cfg.NoFulfil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cfg.Identity == nil || c.cfg.Identity.KeyID == 0 {
		return
	}
	for _, r := range c.st.requests {
		id := fmt.Sprintf("%d:%d", r.Channel, r.Key)
		if t, busy := c.st.sharing[id]; busy && time.Since(t) < 15*time.Second {
			continue
		}
		ch := c.st.channels[r.Channel]
		owner, ok := c.st.keyOwner[r.Key]
		if ch == nil || !ok || !owner.trusted || len(c.st.wrapped[r.Channel]) == 0 {
			continue
		}
		u := c.st.users[owner.name]
		if u == nil || u.CurrentKey() == nil || u.CurrentKey().ID != r.Key {
			continue
		}
		if !c.st.isMember(ch, owner.name) || (owner.name != c.st.me && c.st.changed[owner.name]) {
			continue
		}
		// H-1: a bot in a private conversation only gets a key after a
		// member explicitly approves it (in the web app), never automatically.
		if u.Bot && ch.Kind != KindChannel {
			continue
		}
		c.st.sharing[id] = time.Now()
		req := r
		delay := 200*time.Millisecond + time.Duration(rand.Int64N(int64(1500*time.Millisecond)))
		time.AfterFunc(delay, func() { c.shareHistoryFor(req.Channel, req.Key, owner) })
	}
}

func (c *Client) shareHistoryFor(chID, recipientKey int64, owner keyOwner) {
	c.mu.Lock()
	still := slices.ContainsFunc(c.st.requests, func(x keyRequest) bool { return x.Channel == chID && x.Key == recipientKey })
	changed := owner.name != c.st.me && c.st.changed[owner.name]
	var epochs []int
	for e := range c.st.wrapped[chID] {
		epochs = append(epochs, e)
	}
	// H-1: bots never get history automatically, only the current epoch.
	if u := c.st.users[owner.name]; u != nil && u.Bot {
		epochs = nil
		if ch := c.st.channels[chID]; ch != nil {
			if _, ok := c.st.wrapped[chID][ch.Epoch]; ok {
				epochs = []int{ch.Epoch}
			}
		}
	}
	ident := c.cfg.Identity
	c.mu.Unlock()
	if !still || changed || ident == nil {
		return
	}
	slices.Sort(epochs)
	var keys []map[string]any
	for _, e := range epochs {
		k := c.keyFor(chID, e)
		if k == nil {
			continue
		}
		w, err := e2e.WrapChannelKey(ident.DH, owner.dh, k.Raw, e2e.WrapContext{Channel: chID, Epoch: e, Sender: ident.KeyID, Recipient: recipientKey})
		if err != nil {
			continue
		}
		keys = append(keys, map[string]any{"epoch": e, "recipient": recipientKey, "wrapped": w})
	}
	if len(keys) > 0 {
		c.sendAsync("shareKeys", map[string]any{"channel": chID, "keys": keys})
	}
}
