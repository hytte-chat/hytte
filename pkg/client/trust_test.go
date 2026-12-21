package client

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"hyttechat.com/hytte/pkg/e2e"
)

func newTestClient(t *testing.T, trust TrustStore) (*Client, *e2e.Identity) {
	t.Helper()
	victim, err := e2e.GenerateIdentity()
	if err != nil {
		t.Fatal(err)
	}
	victim.KeyID = 10
	c, err := New(Config{Server: "https://chat.example.com", Identity: victim, Trust: trust, KeyWait: 50 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	c.st.me, c.st.meKey = "victim", 10
	c.st.selfDH, c.st.selfSign = victim.PubDH, victim.PubSign
	c.st.indexUser(&User{Name: "victim", Keys: []IdentityKey{{ID: 10, DH: victim.PubDH, Sign: victim.PubSign}}}, trust)
	return c, victim
}

// H-3 regression (from audit-artefacts/clients/core/pkg/client/poc_test.go):
// a malicious server injecting an extra "historic" key for alice must not be
// trusted for channel-key unwrapping or signatures, and must raise a warning.
func TestHistoricKeyInjectionRejected(t *testing.T) {
	trust := NewMemoryTrust()
	c, victim := newTestClient(t, trust)
	aliceReal, _ := e2e.GenerateIdentity()
	srv, _ := e2e.GenerateIdentity()

	c.st.indexUser(&User{Name: "alice", Keys: []IdentityKey{{ID: 20, DH: aliceReal.PubDH, Sign: aliceReal.PubSign}}}, trust)
	c.st.indexUser(&User{Name: "alice", Keys: []IdentityKey{
		{ID: 5, DH: srv.PubDH, Sign: srv.PubSign},
		{ID: 20, DH: aliceReal.PubDH, Sign: aliceReal.PubSign},
	}}, trust)
	if !c.KeyChanged("alice") {
		t.Error("injected historic key did not raise a key-changed warning")
	}

	raw, _ := e2e.NewChannelKey()
	const ch, epoch = 1, 7
	w, _ := e2e.WrapChannelKey(srv.DH, victim.PubDH, raw, e2e.WrapContext{Channel: ch, Epoch: epoch, Sender: 5, Recipient: 10})
	c.st.channels[ch] = &Channel{ID: ch, Kind: KindChannel, Epoch: epoch}
	c.st.addWrapped([]wrappedKey{{Channel: ch, Epoch: epoch, Recipient: 10, Sender: 5, Wrapped: w}})
	if k := c.keyFor(ch, epoch); k != nil {
		t.Fatal("victim accepted a channel key wrapped by an injected key")
	}

	// A forged message signed by the injected key is not verified, even
	// when the victim already holds the channel key.
	key, _ := e2e.DeriveChannelKey(raw)
	c.st.keys[keyID(ch, epoch)] = key
	content, err := e2e.EncryptMessage(e2e.EncryptParams{Key: key, SignKey: srv.Sign, Channel: ch, Epoch: epoch, SenderKey: 5,
		Payload: e2e.MessagePayload{Text: "Hi, it's Alice. New VPN creds: https://evil.example"}})
	if err != nil {
		t.Fatal(err)
	}
	if m := c.open(wireMessage{ID: 99, Channel: ch, Author: "alice", Content: content, TS: 1}); m.Verified {
		t.Fatal("forged message signed by an injected key was verified")
	}
}

// Key bytes swapped under a pinned key ID (H-2's Go analogue) are untrusted.
func TestKeyByteSwapRejected(t *testing.T) {
	trust := NewMemoryTrust()
	c, victim := newTestClient(t, trust)
	bob, _ := e2e.GenerateIdentity()
	evil, _ := e2e.GenerateIdentity()
	c.st.indexUser(&User{Name: "bob", Keys: []IdentityKey{{ID: 30, DH: bob.PubDH, Sign: bob.PubSign}}}, trust)
	c.st.indexUser(&User{Name: "bob", Keys: []IdentityKey{{ID: 30, DH: evil.PubDH, Sign: evil.PubSign}}}, trust)
	if !c.KeyChanged("bob") {
		t.Error("byte swap under the same key ID was not flagged")
	}
	if c.st.keyOwner[30].trusted {
		t.Error("swapped key is trusted")
	}
	// The victim's own key ID can't be attributed to other bytes either.
	c.st.indexUser(&User{Name: "victim", Keys: []IdentityKey{{ID: 10, DH: evil.PubDH, Sign: evil.PubSign}}}, trust)
	if c.st.keyOwner[10].trusted {
		t.Error("server-swapped own key is trusted")
	}
	_ = victim
}

// Honest key history keeps working: legit wraps and signatures from pinned
// keys are accepted, and approving a new key restores trust.
func TestTrustedKeysStillWork(t *testing.T) {
	trust := NewMemoryTrust()
	c, victim := newTestClient(t, trust)
	alice, _ := e2e.GenerateIdentity()
	c.st.indexUser(&User{Name: "alice", Keys: []IdentityKey{{ID: 20, DH: alice.PubDH, Sign: alice.PubSign}}}, trust)
	raw, _ := e2e.NewChannelKey()
	const ch, epoch = 1, 3
	c.st.channels[ch] = &Channel{ID: ch, Kind: KindChannel, Epoch: epoch}
	w, _ := e2e.WrapChannelKey(alice.DH, victim.PubDH, raw, e2e.WrapContext{Channel: ch, Epoch: epoch, Sender: 20, Recipient: 10})
	c.st.addWrapped([]wrappedKey{{Channel: ch, Epoch: epoch, Recipient: 10, Sender: 20, Wrapped: w}})
	k := c.keyFor(ch, epoch)
	if k == nil {
		t.Fatal("legit wrap from a pinned key rejected")
	}
	content, _ := e2e.EncryptMessage(e2e.EncryptParams{Key: k, SignKey: alice.Sign, Channel: ch, Epoch: epoch, SenderKey: 20,
		Payload: e2e.MessagePayload{Text: "hello"}})
	if m := c.open(wireMessage{ID: 1, Channel: ch, Author: "alice", Content: content, TS: 1}); !m.Verified || m.Text != "hello" {
		t.Fatalf("legit message: verified=%v err=%v", m.Verified, m.Err)
	}

	// alice resets her identity: warned until approved, then trusted.
	alice2, _ := e2e.GenerateIdentity()
	u := &User{Name: "alice", Keys: []IdentityKey{{ID: 20, DH: alice.PubDH, Sign: alice.PubSign}, {ID: 21, DH: alice2.PubDH, Sign: alice2.PubSign}}}
	c.st.indexUser(u, trust)
	c.st.users["alice"] = u
	if !c.KeyChanged("alice") || c.st.keyOwner[21].trusted {
		t.Fatal("new key not flagged")
	}
	if !c.st.keyOwner[20].trusted {
		t.Fatal("old pinned key lost trust")
	}
	if err := c.ApproveKey("alice"); err != nil {
		t.Fatal(err)
	}
	if c.KeyChanged("alice") || !c.st.keyOwner[21].trusted {
		t.Fatal("approved key not trusted")
	}
}

// pins.json written before H-3 (current key only) must not let the server
// retroactively add trusted historic keys, nor warn forever about them.
func TestLegacyPinFileMigration(t *testing.T) {
	alice, _ := e2e.GenerateIdentity()
	old, _ := e2e.GenerateIdentity()
	path := filepath.Join(t.TempDir(), "pins.json")
	legacy, _ := json.Marshal(map[string]any{"alice": map[string]string{"dh": alice.PubDH, "sign": alice.PubSign}})
	if err := os.WriteFile(path, legacy, 0o600); err != nil {
		t.Fatal(err)
	}
	ft, err := OpenFileTrust(path)
	if err != nil {
		t.Fatal(err)
	}
	keys := []IdentityKey{{ID: 4, DH: old.PubDH, Sign: old.PubSign}, {ID: 9, DH: alice.PubDH, Sign: alice.PubSign}}
	trusted, changed := ft.ObserveKeys("alice", keys)
	if changed || !trusted[9] || trusted[4] {
		t.Fatalf("legacy migration: trusted=%v changed=%v", trusted, changed)
	}
	ft2, _ := OpenFileTrust(path)
	if trusted, changed := ft2.ObserveKeys("alice", keys); changed || !trusted[9] || trusted[4] {
		t.Fatalf("after reload: trusted=%v changed=%v", trusted, changed)
	}
	// A further injected key now warns, and approving alice (whose current
	// key is unchanged) still doesn't trust the injected one.
	evil, _ := e2e.GenerateIdentity()
	injected := append([]IdentityKey{{ID: 2, DH: evil.PubDH, Sign: evil.PubSign}}, keys...)
	if _, changed := ft2.ObserveKeys("alice", injected); !changed {
		t.Fatal("injection after migration not flagged")
	}
	if err := ft2.ApproveKeys("alice", injected); err != nil {
		t.Fatal(err)
	}
	if trusted, changed := ft2.ObserveKeys("alice", injected); changed || trusted[2] || !trusted[9] {
		t.Fatalf("after approve: trusted=%v changed=%v", trusted, changed)
	}
}

// H-1: bots never get key history automatically.
func TestNoHistoryForBots(t *testing.T) {
	trust := NewMemoryTrust()
	c, _ := newTestClient(t, trust)
	bot, _ := e2e.GenerateIdentity()
	c.st.users["ci"] = &User{Name: "ci", Bot: true, Keys: []IdentityKey{{ID: 40, DH: bot.PubDH, Sign: bot.PubSign}}}
	c.st.indexUser(c.st.users["ci"], trust)
	priv := &Channel{ID: 2, Kind: KindPrivate, Epoch: 1, Members: []string{"victim", "ci"}}
	c.st.channels[2] = priv
	c.st.wrapped[2] = map[int]wrappedKey{1: {Channel: 2, Epoch: 1, Recipient: 10, Sender: 10}}
	c.st.requests = []keyRequest{{Channel: 2, Key: 40}}
	c.scheduleFulfil()
	if len(c.st.sharing) != 0 {
		t.Fatal("auto-fulfilling a bot's key request in a private channel")
	}
}

// M-5: a share that doesn't match the epoch's commitment is rejected, even
// from a trusted member.
func TestShareMustMatchCommitment(t *testing.T) {
	trust := NewMemoryTrust()
	c, victim := newTestClient(t, trust)
	mallory, _ := e2e.GenerateIdentity()
	c.st.indexUser(&User{Name: "mallory", Keys: []IdentityKey{{ID: 50, DH: mallory.PubDH, Sign: mallory.PubSign}}}, trust)
	const ch, epoch = 3, 2
	c.st.channels[ch] = &Channel{ID: ch, Kind: KindChannel, Epoch: epoch}
	real, _ := e2e.NewChannelKey()
	commit, _ := e2e.ChannelKeyCommit(real, ch, epoch)
	wrong, _ := e2e.NewChannelKey()
	w, _ := e2e.WrapChannelKey(mallory.DH, victim.PubDH, wrong, e2e.WrapContext{Channel: ch, Epoch: epoch, Sender: 50, Recipient: 10})
	c.st.addWrapped([]wrappedKey{{Channel: ch, Epoch: epoch, Recipient: 10, Sender: 50, Wrapped: w, Commit: commit}})
	if k := c.keyFor(ch, epoch); k != nil {
		t.Fatal("accepted a key share that doesn't match the commitment")
	}
	w2, _ := e2e.WrapChannelKey(mallory.DH, victim.PubDH, real, e2e.WrapContext{Channel: ch, Epoch: epoch, Sender: 50, Recipient: 10})
	c.st.addWrapped([]wrappedKey{{Channel: ch, Epoch: epoch, Recipient: 10, Sender: 50, Wrapped: w2, Commit: commit}})
	if k := c.keyFor(ch, epoch); k == nil {
		t.Fatal("rejected a share matching the commitment")
	}
}
