package db

import (
	"bytes"
	"encoding/base64"
	"errors"
	"slices"
	"testing"
)

func botKey(b byte) string { return base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{b}, 32)) }

func TestBotAccountsAndTokens(t *testing.T) {
	d := openTest(t)
	alice := mkUser(t, d, "alice")

	bot, tok, info, err := d.CreateBot("deploybot", "Deploy Bot", "ci", alice.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if info.Name != "ci" || len(tok) != len(BotTokenPrefix)+64 {
		t.Fatalf("token %q info %+v", tok, info)
	}
	if _, _, _, err := d.CreateBot("DeployBot", "", "", alice.ID, nil); !errors.Is(err, ErrUserExists) {
		t.Errorf("duplicate bot name: %v", err)
	}

	s, err := d.ValidateBotToken(tok)
	if err != nil || !s.IsBot || s.ID != bot.ID {
		t.Fatalf("ValidateBotToken = %+v, %v", s, err)
	}
	if _, err := d.ValidateBotToken(BotTokenPrefix + "00"); !errors.Is(err, ErrBadBotToken) {
		t.Errorf("short token: %v", err)
	}

	// Bots can never hold admin/owner roles or get a password setup link.
	if err := d.SetAdmin(bot.ID, true); !errors.Is(err, ErrBotAccount) {
		t.Errorf("SetAdmin(bot) = %v", err)
	}
	if err := d.SetOwner(bot.ID); !errors.Is(err, ErrBotAccount) {
		t.Errorf("SetOwner(bot) = %v", err)
	}
	if _, err := d.NewSetupToken(bot.ID); !errors.Is(err, ErrBotAccount) {
		t.Errorf("NewSetupToken(bot) = %v", err)
	}
	if a, _ := d.IsAdmin(bot.ID); a {
		t.Error("bot reported as admin")
	}

	// Until it has registered keys, the bot is "not set up".
	if _, err := d.Keys(bot.ID); !errors.Is(err, ErrNotSetUp) {
		t.Errorf("AccountKeys before init = %v", err)
	}

	// Key registration: first call sets, identical call is idempotent,
	// different keys conflict unless replace is set.
	kid, changed, err := d.RegisterBotKeys(bot.ID, botKey(1), botKey(2), false)
	if err != nil || !changed || kid <= 0 {
		t.Fatalf("RegisterBotKeys = %d %v %v", kid, changed, err)
	}
	if again, changed, err := d.RegisterBotKeys(bot.ID, botKey(1), botKey(2), false); err != nil || changed || again != kid {
		t.Errorf("idempotent register = %d %v %v", again, changed, err)
	}
	if _, _, err := d.RegisterBotKeys(bot.ID, botKey(3), botKey(4), false); !errors.Is(err, ErrBotKeysExist) {
		t.Errorf("rotate without replace = %v", err)
	}
	kid2, changed, err := d.RegisterBotKeys(bot.ID, botKey(3), botKey(4), true)
	if err != nil || !changed || kid2 == kid {
		t.Errorf("rotate with replace = %d %v %v", kid2, changed, err)
	}
	if _, _, err := d.RegisterBotKeys(alice.ID, botKey(5), botKey(6), true); !errors.Is(err, ErrNotBot) {
		t.Errorf("RegisterBotKeys(human) = %v", err)
	}

	// A second token works independently; revoking one leaves the other.
	tok2, info2, err := d.CreateBotToken(bot.ID, "bridge", alice.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := d.CreateBotToken(alice.ID, "x", alice.ID); !errors.Is(err, ErrNotBot) {
		t.Errorf("CreateBotToken(human) = %v", err)
	}
	if _, name, err := d.RevokeBotToken(info.ID); err != nil || name != "deploybot" {
		t.Fatalf("RevokeBotToken = %q %v", name, err)
	}
	if _, err := d.ValidateBotToken(tok); !errors.Is(err, ErrBadBotToken) {
		t.Errorf("revoked token still valid: %v", err)
	}
	if _, err := d.ValidateBotToken(tok2); err != nil {
		t.Errorf("second token: %v", err)
	}
	if _, _, err := d.RevokeBotToken(info.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("double revoke = %v", err)
	}

	// Disabling the bot locks out every token.
	if err := d.SetDisabled(bot.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := d.ValidateBotToken(tok2); !errors.Is(err, ErrBadBotToken) {
		t.Errorf("disabled bot token still valid: %v", err)
	}
	_ = info2

	// The first *human* account stays the owner even if a bot came first.
	d2 := openTest(t)
	if _, _, _, err := d2.CreateBot("earlybot", "", "", 0, nil); err != nil {
		t.Fatal(err)
	}
	h := mkUser(t, d2, "firsthuman")
	if a, _ := d2.IsAdmin(h.ID); !a {
		t.Error("first human after a bot is not admin")
	}
}

func TestBotChannelIsolation(t *testing.T) {
	d := openTest(t)
	alice := mkUser(t, d, "alice")
	general, err := d.GetChannel(1)
	if err != nil {
		t.Fatal(err)
	}
	deploys, err := d.CreateChannel(NewChannel{Name: "deploys", Kind: KindChannel}, alice.ID)
	if err != nil {
		t.Fatal(err)
	}
	secret, err := d.CreateChannel(NewChannel{Name: "secret", Kind: KindPrivate}, alice.ID)
	if err != nil {
		t.Fatal(err)
	}

	bot, _, _, err := d.CreateBot("ci", "", "", alice.ID, []int64{deploys.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := d.RegisterBotKeys(bot.ID, botKey(7), botKey(8), false); err != nil {
		t.Fatal(err)
	}

	// The bot sees only the channel it was added to — not #general.
	chans, err := d.ChannelsFor(bot.ID)
	if err != nil {
		t.Fatal(err)
	}
	var ids []int64
	for _, c := range chans {
		ids = append(ids, c.ID)
	}
	if !slices.Equal(ids, []int64{deploys.ID}) {
		t.Errorf("bot channels = %v, want [%d]", ids, deploys.ID)
	}
	// Humans still see every public channel.
	if hc, _ := d.ChannelsFor(alice.ID); len(hc) < 3 {
		t.Errorf("alice sees %d channels", len(hc))
	}

	reload := func(id int64) Channel {
		c, err := d.GetChannel(id)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	general, deploys, secret = reload(general.ID), reload(deploys.ID), reload(secret.ID)
	if general.HasMember(bot.ID) || secret.HasMember(bot.ID) {
		t.Error("bot is a member of a channel it was not added to")
	}
	if !deploys.HasMember(bot.ID) || !deploys.HasMember(alice.ID) {
		t.Error("deploys membership wrong")
	}
	if !slices.Contains(deploys.Bots, "ci") {
		t.Errorf("deploys.Bots = %v", deploys.Bots)
	}

	// Wrapped keys are only ever requested for the bot's channels.
	gk, err := d.memberKeys(general)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := gk[mustKeyID(t, d, bot.ID)]; ok {
		t.Error("#general member keys include the bot")
	}
	dk, _ := d.memberKeys(deploys)
	if _, ok := dk[mustKeyID(t, d, bot.ID)]; !ok {
		t.Error("#deploys member keys lack the bot")
	}

	// H-1: an admin who isn't a member of the private channel can't add
	// the bot to it, by creation or reassignment.
	// (explicit seed: mkUser's shared counter would shift other tests' keys)
	mallory, err := d.CreateUser("mallory", account(123))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := d.CreateBot("spy", "", "", mallory.ID, []int64{secret.ID}); !errors.Is(err, ErrNotChannelMember) {
		t.Fatalf("CreateBot by non-member into private channel: err = %v", err)
	}
	if _, _, err := d.SetBotChannels(bot.ID, []int64{deploys.ID, secret.ID}, mallory.ID); !errors.Is(err, ErrNotChannelMember) {
		t.Fatalf("SetBotChannels by non-member into private channel: err = %v", err)
	}
	if reload(secret.ID).HasMember(bot.ID) {
		t.Fatal("bot was added to the private channel by a non-member")
	}

	// Reassign: drop #deploys, add the private channel.
	added, removed, err := d.SetBotChannels(bot.ID, []int64{secret.ID}, alice.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(added, []int64{secret.ID}) || !slices.Equal(removed, []int64{deploys.ID}) {
		t.Errorf("SetBotChannels added=%v removed=%v", added, removed)
	}
	if reload(deploys.ID).HasMember(bot.ID) || !reload(secret.ID).HasMember(bot.ID) {
		t.Error("membership not updated")
	}

	// A non-member admin editing the bot's public channels leaves its
	// private memberships alone.
	added, removed, err = d.SetBotChannels(bot.ID, []int64{deploys.ID}, mallory.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(added, []int64{deploys.ID}) || len(removed) != 0 || !reload(secret.ID).HasMember(bot.ID) {
		t.Errorf("non-member edit: added=%v removed=%v secret member=%v", added, removed, reload(secret.ID).HasMember(bot.ID))
	}
}

func mustKeyID(t *testing.T, d *DB, userID int64) int64 {
	t.Helper()
	kid, err := d.CurrentKeyID(userID)
	if err != nil {
		t.Fatal(err)
	}
	return kid
}

// L-9: a new identity (account reset or bot key replacement) marks the
// user's keyed channels for rotation, and the next rotation may leave out
// members that don't hold the current epoch (no deadlock), but never ones
// that do.
func TestIdentityResetRotates(t *testing.T) {
	d := openTest(t)
	a, err := d.CreateUser("lalice", account(131))
	if err != nil {
		t.Fatal(err)
	}
	b, err := d.CreateUser("lbob", account(141))
	if err != nil {
		t.Fatal(err)
	}
	ch, err := d.CreateChannel(NewChannel{Name: "lsec", Kind: KindPrivate, Members: []int64{b.ID}}, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	ka, kb := mustKeyID(t, d, a.ID), mustKeyID(t, d, b.ID)
	if _, err := d.Rotate(ch, ka, 0, []WrappedKey{{Recipient: ka, Wrapped: wrapped(1)}, {Recipient: kb, Wrapped: wrapped(1)}}); err != nil {
		t.Fatal(err)
	}
	token, _ := d.NewSetupToken(b.ID)
	if _, err := d.CompleteSetup(token, account(151)); err != nil {
		t.Fatal(err)
	}
	ch, _ = d.GetChannel(ch.ID)
	if !ch.Rotate {
		t.Fatal("identity reset did not mark the channel for rotation")
	}
	if k, _ := d.KeysFor(b.ID, ch.ID); len(k) != 0 {
		t.Fatalf("reset user still has old-identity keys: %v", k)
	}
	// alice rotates without bob's new (unapproved) key: allowed.
	if _, err := d.Rotate(ch, ka, 1, []WrappedKey{{Recipient: ka, Wrapped: wrapped(2)}}); err != nil {
		t.Fatalf("rotation omitting the reset member: %v", err)
	}
	// A rotation that omits a member holding the current epoch is refused.
	c, err := d.CreateUser("lcarol", account(161))
	if err != nil {
		t.Fatal(err)
	}
	if err := d.AddMembers(ch.ID, []int64{c.ID}); err != nil {
		t.Fatal(err)
	}
	kc := mustKeyID(t, d, c.ID)
	ch, _ = d.GetChannel(ch.ID)
	if _, err := d.ShareKeys(ch, ka, []WrappedKey{{Epoch: 2, Recipient: kc, Wrapped: wrapped(3)}}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Rotate(ch, ka, 2, []WrappedKey{{Recipient: ka, Wrapped: wrapped(4)}}); !errors.Is(err, ErrBadKeys) {
		t.Fatalf("rotation omitting a key holder: err = %v", err)
	}
}

// M-5: a rotation's key commitment is stored and returned with the epoch's
// keys, and only members holding an epoch can share it.
func TestKeyCommitAndShareHolder(t *testing.T) {
	d := openTest(t)
	a, _ := d.CreateUser("calice", account(171))
	b, _ := d.CreateUser("cbob", account(181))
	ch, err := d.CreateChannel(NewChannel{Name: "csec", Kind: KindPrivate, Members: []int64{b.ID}}, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	ka, kb := mustKeyID(t, d, a.ID), mustKeyID(t, d, b.ID)
	commit := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{9}, 32))
	if _, err := d.Rotate(ch, ka, 0, []WrappedKey{{Recipient: ka, Wrapped: wrapped(1), Commit: commit}, {Recipient: kb, Wrapped: wrapped(1), Commit: "x"}}); !errors.Is(err, ErrBadKeys) {
		t.Fatalf("mixed commitments accepted: %v", err)
	}
	if _, err := d.Rotate(ch, ka, 0, []WrappedKey{{Recipient: ka, Wrapped: wrapped(1), Commit: commit}, {Recipient: kb, Wrapped: wrapped(1), Commit: commit}}); err != nil {
		t.Fatal(err)
	}
	if k, _ := d.KeysFor(a.ID, ch.ID); len(k) != 1 || k[0].Commit != commit {
		t.Fatalf("KeysFor = %+v", k)
	}
	c, _ := d.CreateUser("ccarol", account(191))
	if err := d.AddMembers(ch.ID, []int64{c.ID}); err != nil {
		t.Fatal(err)
	}
	kc := mustKeyID(t, d, c.ID)
	ch, _ = d.GetChannel(ch.ID)
	// carol doesn't hold epoch 1 yet, so she can't "share" it with anyone
	// (e.g. answer another newcomer first with a key of her choosing).
	if _, err := d.ShareKeys(ch, kc, []WrappedKey{{Epoch: 1, Recipient: kb, Wrapped: wrapped(7)}}); !errors.Is(err, ErrBadKeys) {
		t.Fatalf("share by a non-holder: %v", err)
	}
	if _, err := d.ShareKeys(ch, ka, []WrappedKey{{Epoch: 1, Recipient: kc, Wrapped: wrapped(2)}}); err != nil {
		t.Fatal(err)
	}
	if k, _ := d.KeysFor(c.ID, ch.ID); len(k) != 1 || k[0].Commit != commit {
		t.Fatalf("shared key lost its commitment: %+v", k)
	}
}
