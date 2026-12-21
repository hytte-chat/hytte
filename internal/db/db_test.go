package db

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func openTest(t *testing.T) *DB {
	t.Helper()
	d, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

// account makes a valid Account; seed varies the keys and the auth key.
func account(seed byte) Account {
	fill := func(n int, b byte) string { return base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{b}, n)) }
	return Account{
		Salt: fill(16, seed), KDF: DefaultKDF, Auth: fill(32, seed+1), Bundle: "bundle",
		PubDH: fill(32, seed+2), PubSign: fill(32, seed+3),
	}
}

var userSeed byte

// mkUser creates a set-up user with fresh keys.
func mkUser(t *testing.T, d *DB, name string) User {
	t.Helper()
	userSeed += 10
	u, err := d.CreateUser(name, account(userSeed))
	if err != nil {
		t.Fatal(err)
	}
	return u
}

// wrapped is a syntactically valid wrapped channel key.
func wrapped(b byte) string {
	return base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{b}, wrappedLen))
}

func TestUsers(t *testing.T) {
	d := openTest(t)
	acc := account(1)
	u, err := d.CreateUser("Alice", acc)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.CreateUser("alice", account(50)); !errors.Is(err, ErrUserExists) {
		t.Errorf("case-insensitive duplicate: got %v", err)
	}
	if _, err := d.CreateUser("bad name", account(60)); !errors.Is(err, ErrInvalidUsername) {
		t.Errorf("invalid username: got %v", err)
	}
	bad := account(70)
	bad.KDF.M = 1024 // too cheap
	if _, err := d.CreateUser("bob", bad); !errors.Is(err, ErrBadAccount) {
		t.Errorf("weak KDF: got %v", err)
	}
	bad = account(70)
	bad.PubDH = "short"
	if _, err := d.CreateUser("bob", bad); !errors.Is(err, ErrBadAccount) {
		t.Errorf("bad public key: got %v", err)
	}

	// Prelogin: the real salt for a user, a stable fake one otherwise.
	if salt, kdf, err := d.Prelogin("ALICE"); err != nil || salt != acc.Salt || kdf != DefaultKDF {
		t.Errorf("prelogin = %q %+v %v", salt, kdf, err)
	}
	f1, _, _ := d.Prelogin("ghost")
	f2, _, _ := d.Prelogin("Ghost")
	f3, _, _ := d.Prelogin("phantom")
	if f1 == "" || f1 != f2 || f1 == f3 || len(f1) != len(acc.Salt) {
		t.Errorf("fake salts %q %q %q", f1, f2, f3)
	}

	if got, err := d.AuthenticateUser("ALICE", acc.Auth); err != nil || got.Username != "Alice" {
		t.Errorf("auth = %+v, %v", got, err)
	}
	if _, err := d.AuthenticateUser("alice", account(9).Auth); !errors.Is(err, ErrBadCredentials) {
		t.Errorf("wrong auth: got %v", err)
	}
	if _, err := d.AuthenticateUser("ghost", acc.Auth); !errors.Is(err, ErrBadCredentials) {
		t.Errorf("unknown user: got %v", err)
	}

	keys, err := d.Keys(u.ID)
	if err != nil || keys.Bundle != "bundle" || keys.KeyID == 0 || keys.HasRecovery {
		t.Fatalf("keys = %+v, %v", keys, err)
	}
	if err := d.SetRecovery(u.ID, "rec"); err != nil {
		t.Fatal(err)
	}

	// A password change keeps the identity: different public keys are refused.
	next := account(1)
	next.Salt, next.Auth, next.Bundle = account(20).Salt, account(20).Auth, "bundle2"
	if err := d.ChangePassword(u.ID, account(9).Auth, next); !errors.Is(err, ErrBadCredentials) {
		t.Errorf("change with wrong old: got %v", err)
	}
	other := next
	other.PubDH = account(30).PubDH
	if err := d.ChangePassword(u.ID, acc.Auth, other); !errors.Is(err, ErrBadAccount) {
		t.Errorf("change with new keys: got %v", err)
	}
	if err := d.ChangePassword(u.ID, acc.Auth, next); err != nil {
		t.Fatal(err)
	}
	if _, err := d.AuthenticateUser("alice", next.Auth); err != nil {
		t.Errorf("auth with new password: %v", err)
	}
	k2, _ := d.Keys(u.ID)
	if k2.KeyID != keys.KeyID || k2.Bundle != "bundle2" || !k2.HasRecovery {
		t.Errorf("after change = %+v", k2)
	}

	infos, _ := d.Users()
	if len(infos) != 1 || infos[0].Name != "Alice" || infos[0].CurrentKey() != keys.KeyID || infos[0].Keys[0].DH != acc.PubDH {
		t.Errorf("users = %+v", infos)
	}
}

func TestSetupLinks(t *testing.T) {
	d := openTest(t)
	u, token, err := d.CreatePendingUser("carol")
	if err != nil {
		t.Fatal(err)
	}
	// Not set up yet: no login, a fake prelogin salt, no keys.
	if _, err := d.AuthenticateUser("carol", account(1).Auth); !errors.Is(err, ErrBadCredentials) {
		t.Errorf("pending login: %v", err)
	}
	if info, err := d.SetupInfo(token); err != nil || info.Username != "carol" || info.HasKeys || info.Recovery != "" {
		t.Fatalf("info = %+v, %v", info, err)
	}
	if _, err := d.SetupInfo("bogus"); !errors.Is(err, ErrBadSetupToken) {
		t.Errorf("bogus token: %v", err)
	}
	// Create a user with a real Ed25519 signing key so we can test SetupPoP (HYT-07).
	pubSign, privSign, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	acc := account(100)
	acc.PubSign = base64.StdEncoding.EncodeToString(pubSign)
	if _, err := d.CompleteSetup(token, acc); err != nil {
		t.Fatal(err)
	}
	if _, err := d.CompleteSetup(token, acc); !errors.Is(err, ErrBadSetupToken) {
		t.Errorf("token reused: %v", err)
	}
	first, _ := d.Keys(u.ID)
	d.SetRecovery(u.ID, "rec")
	sess, _ := d.CreateSession(u.ID)

	// HYT-07: reusing the same public keys without Ed25519 proof of possession is rejected.
	token, _ = d.NewSetupToken(u.ID)
	if info, _ := d.SetupInfo(token); !info.HasKeys || info.Recovery != "rec" {
		t.Errorf("reset info = %+v", info)
	}
	same := acc
	same.Auth = account(110).Auth
	if _, err := d.CompleteSetup(token, same); !errors.Is(err, ErrBadAccount) {
		t.Fatalf("same-key setup without PoP = %v, want ErrBadAccount", err)
	}
	// With valid Ed25519 PoP: identity stays, but existing sessions are always revoked (HYT-07).
	same.SetupPoP = base64.StdEncoding.EncodeToString(ed25519.Sign(privSign, []byte("hytte/setup-pop/v1|"+token)))
	if _, err := d.CompleteSetup(token, same); err != nil {
		t.Fatal(err)
	}
	if k, _ := d.Keys(u.ID); k.KeyID != first.KeyID || !k.HasRecovery {
		t.Errorf("restored keys = %+v", k)
	}
	if _, err := d.ValidateSession(sess); !errors.Is(err, ErrNotFound) {
		t.Errorf("session survived recovery setup: %v", err)
	}
	sess2, _ := d.CreateSession(u.ID)

	// Reset with new keys: a new identity, recovery and sessions gone.
	token, _ = d.NewSetupToken(u.ID)
	if _, err := d.CompleteSetup(token, account(120)); err != nil {
		t.Fatal(err)
	}
	k, _ := d.Keys(u.ID)
	if k.KeyID == first.KeyID || k.HasRecovery {
		t.Errorf("new identity = %+v", k)
	}
	if _, err := d.ValidateSession(sess2); !errors.Is(err, ErrNotFound) {
		t.Errorf("session survived a new identity: %v", err)
	}
	info, _ := d.User(u.ID)
	if len(info.Keys) != 2 || info.CurrentKey() != k.KeyID {
		t.Errorf("identity history = %+v", info.Keys)
	}
}

func TestChannelKeys(t *testing.T) {
	d := openTest(t)
	a := mkUser(t, d, "alice")
	b := mkUser(t, d, "bob")
	c := mkUser(t, d, "carol")
	ka, _ := d.CurrentKeyID(a.ID)
	kb, _ := d.CurrentKeyID(b.ID)
	kc, _ := d.CurrentKeyID(c.ID)

	ch, err := d.CreateChannel(NewChannel{Name: "sec", Kind: KindPrivate, Members: []int64{b.ID}}, a.ID)
	if err != nil || ch.Epoch != 0 {
		t.Fatalf("channel = %+v, %v", ch, err)
	}
	// No key yet: no requests either.
	if r, _ := d.KeyRequestsFor(a.ID); len(r) != 0 {
		t.Errorf("requests before first key = %v", r)
	}

	// Rotation rules: sender and recipients must be members, the sender
	// wraps for itself, wrapped keys have the right size.
	bad := [][]WrappedKey{
		{{Recipient: kb, Wrapped: wrapped(1)}},                                       // no self-wrap
		{{Recipient: ka, Wrapped: wrapped(1)}, {Recipient: kc, Wrapped: wrapped(1)}}, // carol isn't a member
		{{Recipient: ka, Wrapped: "AAAA"}},                                           // wrong size
	}
	for i, keys := range bad {
		if _, err := d.Rotate(ch, ka, 0, keys); !errors.Is(err, ErrBadKeys) {
			t.Errorf("bad rotation %d: %v", i, err)
		}
	}
	if _, err := d.Rotate(ch, kc, 0, []WrappedKey{{Recipient: kc, Wrapped: wrapped(1)}}); !errors.Is(err, ErrBadKeys) {
		t.Errorf("rotation by non-member: %v", err)
	}

	// HYT-05a: partial rotation (missing bob) is rejected.
	if _, err := d.Rotate(ch, ka, 0, []WrappedKey{{Recipient: ka, Wrapped: wrapped(1)}}); !errors.Is(err, ErrBadKeys) {
		t.Fatalf("partial rotation = %v, want ErrBadKeys", err)
	}

	// Alice makes epoch 1 for all members (alice + bob).
	if e, err := d.Rotate(ch, ka, 0, []WrappedKey{
		{Recipient: ka, Wrapped: wrapped(1)},
		{Recipient: kb, Wrapped: wrapped(2)},
	}); err != nil || e != 1 {
		t.Fatalf("rotate = %d, %v", e, err)
	}
	// A racing rotation from the same epoch loses with ErrStaleEpoch.
	ch, _ = d.GetChannel(ch.ID)
	if _, err := d.Rotate(ch, kb, 0, []WrappedKey{{Recipient: ka, Wrapped: wrapped(2)}, {Recipient: kb, Wrapped: wrapped(2)}}); !errors.Is(err, ErrStaleEpoch) {
		t.Errorf("stale rotation: %v", err)
	}
	// HYT-05a: unsolicited rotation when rotate_pending=0 and no key requests is rejected.
	if _, err := d.Rotate(ch, kb, 1, []WrappedKey{{Recipient: ka, Wrapped: wrapped(2)}, {Recipient: kb, Wrapped: wrapped(2)}}); !errors.Is(err, ErrBadKeys) {
		t.Errorf("unsolicited rotation: %v, want ErrBadKeys", err)
	}

	// Invite carol -> carol lacks epoch 1 and gets a key request.
	if err := d.AddMembers(ch.ID, []int64{c.ID}); err != nil {
		t.Fatal(err)
	}
	ch, _ = d.GetChannel(ch.ID)
	if r, _ := d.KeyRequestsFor(a.ID); len(r) != 1 || r[0].Key != kc || r[0].Channel != ch.ID {
		t.Errorf("alice sees requests %v", r)
	}
	if r, _ := d.KeyRequestsFor(c.ID); len(r) != 0 {
		t.Errorf("carol sees her own request: %v", r)
	}

	// HYT-05b: bob poisons carol's key share; carol rejects it, bob is blocked, alice replaces it.
	if added, err := d.ShareKeys(ch, kb, []WrappedKey{{Epoch: 1, Recipient: kc, Wrapped: wrapped(9)}}); err != nil || len(added) != 1 {
		t.Fatalf("poison share = %v, %v", added, err)
	}
	if ok, err := d.RejectKeyShare(ch, kc, 1, kb); err != nil || !ok {
		t.Fatalf("RejectKeyShare = %v, %v", ok, err)
	}
	if added, err := d.ShareKeys(ch, kb, []WrappedKey{{Epoch: 1, Recipient: kc, Wrapped: wrapped(9)}}); err != nil || len(added) != 0 {
		t.Fatalf("rejected sender re-shared = %v, %v", added, err)
	}
	added, err := d.ShareKeys(ch, ka, []WrappedKey{{Epoch: 1, Recipient: kc, Wrapped: wrapped(3)}})
	if err != nil || len(added) != 1 || added[0].Sender != ka {
		t.Fatalf("honest share after reject = %v, %v", added, err)
	}
	if added, _ := d.ShareKeys(ch, ka, []WrappedKey{{Epoch: 1, Recipient: kc, Wrapped: wrapped(4)}}); len(added) != 0 {
		t.Errorf("duplicate share added %v", added)
	}
	if _, err := d.ShareKeys(ch, ka, []WrappedKey{{Epoch: 2, Recipient: kc, Wrapped: wrapped(4)}}); !errors.Is(err, ErrBadKeys) {
		t.Errorf("share of a future epoch: %v", err)
	}
	if r, _ := d.KeyRequestsFor(a.ID); len(r) != 0 {
		t.Errorf("request survived sharing: %v", r)
	}
	if k, _ := d.KeysFor(b.ID, ch.ID); len(k) != 1 || k[0].Wrapped != wrapped(2) {
		t.Errorf("bob's keys = %v", k)
	}
	if k, _ := d.KeysFor(c.ID, ch.ID); len(k) != 1 || k[0].Wrapped != wrapped(3) {
		t.Errorf("carol's keys = %v", k)
	}

	// Leaving marks the channel for rotation; the next key excludes bob.
	d.RemoveMember(ch.ID, b.ID)
	ch, _ = d.GetChannel(ch.ID)
	if !ch.Rotate {
		t.Fatal("no rotation pending after leave")
	}
	if _, err := d.Rotate(ch, ka, 1, []WrappedKey{{Recipient: ka, Wrapped: wrapped(5)}, {Recipient: kb, Wrapped: wrapped(5)}}); !errors.Is(err, ErrBadKeys) {
		t.Errorf("rotation including a former member: %v", err)
	}
	if _, err := d.Rotate(ch, ka, 1, []WrappedKey{{Recipient: ka, Wrapped: wrapped(5)}, {Recipient: kc, Wrapped: wrapped(5)}}); err != nil {
		t.Fatal(err)
	}
	ch, _ = d.GetChannel(ch.ID)
	if ch.Rotate || ch.Epoch != 2 {
		t.Errorf("after rotation = %+v", ch)
	}
	if k, _ := d.KeysFor(b.ID, ch.ID); len(k) != 0 {
		t.Errorf("former member still gets keys: %v", k)
	}

	// A new identity (account reset) is asked for in every channel.
	token, _ := d.NewSetupToken(c.ID)
	d.CompleteSetup(token, account(200))
	kc2, _ := d.CurrentKeyID(c.ID)
	// (#general has no key yet, so nothing is requested there.)
	if r, _ := d.KeyRequestsFor(a.ID); len(r) != 1 || r[0].Key != kc2 || r[0].Channel != ch.ID {
		t.Errorf("requests after reset = %v, want sec's for %d", r, kc2)
	}
}

func TestSessions(t *testing.T) {
	d := openTest(t)
	u := mkUser(t, d, "alice")
	t1, _ := d.CreateSession(u.ID)
	t2, _ := d.CreateSession(u.ID)
	s, err := d.ValidateSession(t1)
	if err != nil || s.ID != u.ID || s.Username != "alice" || len(s.CSRFToken) != 64 {
		t.Fatalf("validate = %+v, %v", s, err)
	}
	if _, err := d.ValidateSession("bogus"); !errors.Is(err, ErrNotFound) {
		t.Errorf("bogus token: %v", err)
	}
	if err := d.DeleteOtherSessions(u.ID, t1); err != nil {
		t.Fatal(err)
	}
	if _, err := d.ValidateSession(t2); !errors.Is(err, ErrNotFound) {
		t.Errorf("other session survived: %v", err)
	}
	d.DeleteSession(t1)
	if _, err := d.ValidateSession(t1); !errors.Is(err, ErrNotFound) {
		t.Errorf("deleted session still valid: %v", err)
	}
}

func TestMessages(t *testing.T) {
	d := openTest(t)
	a := mkUser(t, d, "alice")
	b := mkUser(t, d, "bob")

	m, err := d.AddMessage(GeneralID, 0, a.ID, "hi")
	if err != nil || m.Author != "alice" || m.Content != "hi" || m.Channel != GeneralID || m.TS == 0 {
		t.Fatalf("add = %+v, %v", m, err)
	}
	if _, err := d.EditMessage(m.ID, b.ID, "hijack"); !errors.Is(err, ErrNotFound) {
		t.Errorf("edit by non-owner: %v", err)
	}
	if _, err := d.DeleteMessage(m.ID, b.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("delete by non-owner: %v", err)
	}
	if m, _ = d.EditMessage(m.ID, a.ID, "hello"); !m.Edited || m.Content != "hello" {
		t.Errorf("edit = %+v", m)
	}

	d.ToggleReaction(m.ID, "tag1", "enc-a", a.ID)
	m, _ = d.ToggleReaction(m.ID, "tag1", "enc-b", b.ID)
	if got := m.Reactions["tag1"]; got == nil || len(got.Users) != 2 || got.Users[0] != "alice" || got.Users[1] != "bob" || got.Enc == "" {
		t.Errorf("reactions = %+v", m.Reactions)
	}
	m, _ = d.ToggleReaction(m.ID, "tag1", "", a.ID)
	if got := m.Reactions["tag1"]; got == nil || len(got.Users) != 1 || got.Users[0] != "bob" {
		t.Errorf("after toggle off = %+v", m.Reactions)
	}
	if _, err := d.ToggleReaction(999, "tag1", "enc", a.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("react to missing message: %v", err)
	}

	m2, _ := d.AddMessage(GeneralID, 0, b.ID, "second")
	all, more, _ := d.History(GeneralID, 0, 0, 50)
	if more || len(all) != 2 || all[0].Reactions["tag1"].Users[0] != "bob" || all[1].Author != "bob" {
		t.Errorf("history = %+v (more %v)", all, more)
	}
	if _, err := d.DeleteMessage(m2.ID, b.ID); err != nil {
		t.Fatal(err)
	}
	m3, _ := d.AddMessage(GeneralID, 0, a.ID, "after delete")
	if m3.ID <= m2.ID {
		t.Errorf("ID reused after delete: %d <= %d", m3.ID, m2.ID)
	}
}

func TestHistoryPaging(t *testing.T) {
	d := openTest(t)
	a := mkUser(t, d, "alice")
	var ids []int
	for i := 0; i < 7; i++ {
		m, err := d.AddMessage(GeneralID, 0, a.ID, "m")
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, m.ID)
	}
	page, more, _ := d.History(GeneralID, 0, 0, 3)
	if !more || len(page) != 3 || page[0].ID != ids[4] || page[2].ID != ids[6] {
		t.Fatalf("newest page = %v more=%v", page, more)
	}
	page, more, _ = d.History(GeneralID, 0, page[0].ID, 3)
	if !more || len(page) != 3 || page[0].ID != ids[1] {
		t.Fatalf("second page = %v more=%v", page, more)
	}
	page, more, _ = d.History(GeneralID, 0, page[0].ID, 3)
	if more || len(page) != 1 || page[0].ID != ids[0] {
		t.Fatalf("last page = %v more=%v", page, more)
	}
}

func TestThreads(t *testing.T) {
	d := openTest(t)
	a := mkUser(t, d, "alice")
	b := mkUser(t, d, "bob")
	other, _ := d.CreateChannel(NewChannel{Name: "other", Kind: KindChannel}, a.ID)

	root, _ := d.AddMessage(GeneralID, 0, a.ID, "root")
	r1, err := d.AddMessage(GeneralID, root.ID, b.ID, "reply")
	if err != nil || r1.Parent != root.ID {
		t.Fatalf("reply = %+v, %v", r1, err)
	}
	if _, err := d.AddMessage(GeneralID, r1.ID, a.ID, "nested"); !errors.Is(err, ErrNotFound) {
		t.Errorf("reply to a reply: %v", err)
	}
	if _, err := d.AddMessage(other.ID, root.ID, a.ID, "cross"); !errors.Is(err, ErrNotFound) {
		t.Errorf("reply across channels: %v", err)
	}

	// Replies stay out of the channel stream; the root carries the summary.
	roots, _, _ := d.History(GeneralID, 0, 0, 50)
	if len(roots) != 1 || roots[0].Replies != 1 || roots[0].LastReply == 0 {
		t.Fatalf("roots = %+v", roots)
	}
	if f := roots[0].Followers; len(f) != 2 || f[0] != "alice" || f[1] != "bob" {
		t.Errorf("followers = %v", f)
	}
	replies, _, _ := d.History(GeneralID, root.ID, 0, 50)
	if len(replies) != 1 || replies[0].ID != r1.ID {
		t.Fatalf("replies = %+v", replies)
	}

	// Unfollow sticks until the next reply.
	d.SetFollow(root.ID, a.ID, false)
	if f, _ := d.FollowerNames(root.ID); len(f) != 1 || f[0] != "bob" {
		t.Errorf("after alice unfollowed = %v", f)
	}
	d.AddMessage(GeneralID, root.ID, a.ID, "back")
	if f, _ := d.FollowerNames(root.ID); len(f) != 2 {
		t.Errorf("after alice replied = %v", f)
	}

	// Deleting the root deletes the whole thread (D1.8).
	d.ToggleReaction(r1.ID, "tag", "enc", a.ID)
	if _, err := d.DeleteMessage(root.ID, a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := d.GetMessage(r1.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("reply survived root deletion: %v", err)
	}
}

func TestChannels(t *testing.T) {
	d := openTest(t)
	a := mkUser(t, d, "alice")
	b := mkUser(t, d, "bob")
	c := mkUser(t, d, "carol")

	if _, err := d.CreateChannel(NewChannel{Name: "Bad Name", Kind: KindChannel}, a.ID); !errors.Is(err, ErrInvalidChannelName) {
		t.Errorf("bad name: %v", err)
	}
	if _, err := d.CreateChannel(NewChannel{Name: "general", Kind: KindChannel}, a.ID); !errors.Is(err, ErrChannelExists) {
		t.Errorf("duplicate: %v", err)
	}
	sec, err := d.CreateChannel(NewChannel{Name: "secret", Kind: KindPrivate, Members: []int64{b.ID}}, a.ID)
	if err != nil || len(sec.Members) != 2 || sec.Epoch != 0 {
		t.Fatalf("private = %+v, %v", sec, err)
	}
	if !sec.HasMember(b.ID) || sec.HasMember(c.ID) {
		t.Errorf("membership: %v", sec.Members)
	}

	// carol doesn't see the private channel; bob does.
	names := func(u int64) []string {
		cs, err := d.ChannelsFor(u)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, c := range cs {
			out = append(out, c.Name)
		}
		return out
	}
	if got := names(c.ID); len(got) != 1 || got[0] != "general" {
		t.Errorf("carol sees %v", got)
	}
	if got := names(b.ID); len(got) != 2 {
		t.Errorf("bob sees %v", got)
	}

	// DMs are found again rather than duplicated, regardless of order.
	dm, created, err := d.OpenDM([]int64{a.ID, b.ID})
	if err != nil || !created || dm.Kind != KindDM {
		t.Fatalf("dm = %+v %v %v", dm, created, err)
	}
	again, created, _ := d.OpenDM([]int64{b.ID, a.ID})
	if created || again.ID != dm.ID {
		t.Errorf("dm reopened = %+v created=%v", again, created)
	}
	grp, _, err := d.OpenDM([]int64{a.ID, b.ID, c.ID})
	if err != nil || grp.Kind != KindGroup || len(grp.Members) != 3 {
		t.Errorf("group = %+v %v", grp, err)
	}
	if _, _, err := d.OpenDM([]int64{a.ID}); !errors.Is(err, ErrGroupSize) {
		t.Errorf("dm with yourself only: %v", err)
	}

	// Unread: roots by others after the read position.
	d.AddMessage(GeneralID, 0, a.ID, "one")
	m2, _ := d.AddMessage(GeneralID, 0, a.ID, "two")
	d.AddMessage(GeneralID, m2.ID, a.ID, "a reply does not count")
	unread := func(u int64) int {
		cs, _ := d.ChannelsFor(u)
		return cs[0].Unread
	}
	if n := unread(b.ID); n != 2 {
		t.Errorf("bob unread = %d, want 2", n)
	}
	if n := unread(a.ID); n != 0 {
		t.Errorf("own messages unread = %d", n)
	}
	d.MarkRead(b.ID, GeneralID, m2.ID)
	d.MarkRead(b.ID, GeneralID, 1) // never moves backwards
	if n := unread(b.ID); n != 0 {
		t.Errorf("bob unread after read = %d", n)
	}
	// A user created now starts with everything read.
	e := mkUser(t, d, "erin")
	if n := unread(e.ID); n != 0 {
		t.Errorf("new user unread = %d", n)
	}
}

// A database from before E2E v2 (passwords, plaintext or passphrase
// messages) is set aside, with its uploads left to the caller, and a fresh
// one is created (D4.9).
func TestOldDatabaseIsSetAside(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	raw, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`CREATE TABLE users (id INTEGER PRIMARY KEY, username TEXT, password_hash TEXT)`,
		`INSERT INTO users (username, password_hash) VALUES ('alice', 'x')`,
		`PRAGMA user_version = 3`,
	} {
		if _, err := raw.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	raw.Close()

	d, replaced, err := OpenReport(path)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if !replaced {
		t.Fatal("old database not reported as replaced")
	}
	if _, err := os.Stat(path + LegacySuffix); err != nil {
		t.Errorf("backup missing: %v", err)
	}
	if us, _ := d.Users(); len(us) != 0 {
		t.Errorf("fresh database has users %v", us)
	}
	if g, err := d.GetChannel(GeneralID); err != nil || g.Name != "general" {
		t.Errorf("general = %+v, %v", g, err)
	}

	// Opening the new one again keeps it.
	d.Close()
	d2, replaced, err := OpenReport(path)
	if err != nil || replaced {
		t.Fatalf("reopen: replaced=%v %v", replaced, err)
	}
	d2.Close()
}

func TestThreadReads(t *testing.T) {
	d := openTest(t)
	a := mkUser(t, d, "alice")
	b := mkUser(t, d, "bob")
	c := mkUser(t, d, "carol")

	root, _ := d.AddMessage(GeneralID, 0, a.ID, "topic")
	// Carol isn't following yet, so she doesn't get unread thread counts.
	r1, _ := d.AddMessage(GeneralID, root.ID, b.ID, "first reply")

	csA, _ := d.ChannelsFor(a.ID)
	csC, _ := d.ChannelsFor(c.ID)
	if csA[0].ThreadUnread != 1 || csA[0].UnreadThread != root.ID {
		t.Errorf("alice ThreadUnread = %d (root=%d), want 1 (%d)", csA[0].ThreadUnread, csA[0].UnreadThread, root.ID)
	}
	if csC[0].ThreadUnread != 0 {
		t.Errorf("carol ThreadUnread = %d, want 0", csC[0].ThreadUnread)
	}

	msgs, _, _ := d.History(GeneralID, 0, 0, 50)
	if err := d.FillThreadUnread(a.ID, KindChannel, msgs); err != nil {
		t.Fatal(err)
	}
	if msgs[0].UnreadReplies != 1 {
		t.Errorf("alice UnreadReplies = %d, want 1", msgs[0].UnreadReplies)
	}

	// Reading the thread clears unread replies for alice.
	if err := d.MarkThreadRead(a.ID, root.ID, r1.ID); err != nil {
		t.Fatal(err)
	}
	csA, _ = d.ChannelsFor(a.ID)
	if csA[0].ThreadUnread != 0 {
		t.Errorf("alice ThreadUnread after read = %d, want 0", csA[0].ThreadUnread)
	}

	// Mentioned (her browser sees it after decrypting), carol follows again.
	d.SetFollow(root.ID, c.ID, false)
	r2, _ := d.AddMessage(GeneralID, root.ID, b.ID, "ping @channel")
	if err := d.SetFollow(root.ID, c.ID, true); err != nil {
		t.Fatal(err)
	}
	csC, _ = d.ChannelsFor(c.ID)
	if csC[0].ThreadUnread != 2 || r2.ID == 0 {
		t.Errorf("carol ThreadUnread after re-follow = %d, want 2", csC[0].ThreadUnread)
	}
}

func TestPreviewCache(t *testing.T) {
	d := openTest(t)
	if _, _, _, found, err := d.GetPreview("missing"); err != nil || found {
		t.Fatalf("missing = %v, %v", found, err)
	}
	if err := d.PutPreview("k1", []byte(`{"title":"hi"}`), true); err != nil {
		t.Fatal(err)
	}
	data, ok, at, found, err := d.GetPreview("k1")
	if err != nil || !found || !ok || string(data) != `{"title":"hi"}` || at.IsZero() {
		t.Fatalf("got %q ok=%v at=%v found=%v err=%v", data, ok, at, found, err)
	}
	if err := d.PutPreview("k1", nil, false); err != nil {
		t.Fatal(err)
	}
	if _, ok, _, found, err := d.GetPreview("k1"); err != nil || !found || ok {
		t.Fatalf("updated = ok=%v found=%v err=%v", ok, found, err)
	}
	s1, err := d.Secret("media-proxy")
	if err != nil || len(s1) != 32 {
		t.Fatalf("secret = %d bytes, %v", len(s1), err)
	}
	if s2, _ := d.Secret("media-proxy"); !bytes.Equal(s1, s2) {
		t.Error("secret changed across calls")
	}
}

func TestProfile(t *testing.T) {
	d := openTest(t)
	a := mkUser(t, d, "alice")
	b := mkUser(t, d, "bob")

	// Default: link previews on, empty profile fields.
	keys, err := d.Keys(a.ID)
	if err != nil || !keys.LinkPreviews {
		t.Fatalf("default LinkPreviews = %+v, %v", keys, err)
	}

	if err := d.UpdateProfile(a.ID, Profile{FullName: "  Ada   Lovelace \n", Nickname: "Ada", LinkPreviews: false}); err != nil {
		t.Fatal(err)
	}
	// D6.2: nicknames do not need to be unique.
	if err := d.UpdateProfile(b.ID, Profile{Nickname: "Ada", LinkPreviews: true}); err != nil {
		t.Fatalf("duplicate nickname rejected: %v", err)
	}
	if err := d.UpdateProfile(a.ID, Profile{FullName: strings.Repeat("x", MaxFullName+1)}); !errors.Is(err, ErrBadProfile) {
		t.Errorf("overlong full name = %v", err)
	}
	if err := d.UpdateProfile(a.ID, Profile{Nickname: strings.Repeat("x", MaxNickname+1)}); !errors.Is(err, ErrBadProfile) {
		t.Errorf("overlong nickname = %v", err)
	}

	old, err := d.SetAvatar(a.ID, "a1.jpg")
	if err != nil || old != "" {
		t.Fatalf("first SetAvatar = %q, %v", old, err)
	}
	old, err = d.SetAvatar(a.ID, "a2.png")
	if err != nil || old != "a1.jpg" {
		t.Fatalf("second SetAvatar = %q, %v", old, err)
	}

	p, av, err := d.GetProfile(a.ID)
	if err != nil || p.FullName != "Ada Lovelace" || p.Nickname != "Ada" || p.LinkPreviews || av != "a2.png" {
		t.Fatalf("GetProfile = %+v av=%q err=%v", p, av, err)
	}
	u, err := d.User(a.ID)
	if err != nil || u.FullName != "Ada Lovelace" || u.Nickname != "Ada" || u.Avatar != "a2.png" {
		t.Fatalf("User = %+v, %v", u, err)
	}
}

func TestTopicSanitizesControlChars(t *testing.T) {
	d := openTest(t)
	a := mkUser(t, d, "alice")

	// SetTopic strips ESC, BEL, C1, bidi overrides, and collapses newlines.
	raw := "Standup 10:00\x1b]52;c;Y3VybCBldmlsLmV4YW1wbGV8c2gK\x07\u202e\nnext"
	if err := d.SetTopic(GeneralID, raw); err != nil {
		t.Fatalf("SetTopic: %v", err)
	}
	ch, err := d.GetChannel(GeneralID)
	if err != nil {
		t.Fatalf("GetChannel: %v", err)
	}
	for _, bad := range []string{"\x1b", "\x07", "\n", "\u202e"} {
		if strings.Contains(ch.Topic, bad) {
			t.Fatalf("SetTopic retained forbidden char %q in %q", bad, ch.Topic)
		}
	}

	// CreateChannel sanitizes initial topic too.
	ch2, err := d.CreateChannel(NewChannel{
		Name:  "ops",
		Kind:  KindChannel,
		Topic: "Ops\x1b[2J\x9b31m\x00chat",
	}, a.ID)
	if err != nil {
		t.Fatalf("CreateChannel: %v", err)
	}
	for _, bad := range []string{"\x1b", "\x9b", "\x00"} {
		if strings.Contains(ch2.Topic, bad) {
			t.Fatalf("CreateChannel retained forbidden char %q in %q", bad, ch2.Topic)
		}
	}
}
