package chat

import (
	"errors"
	"testing"

	"hyttechat.com/hytte/internal/db"
)

// L-6: oversized name / key arrays are refused before any database work.
func TestRequestSizeCaps(t *testing.T) {
	d, ch := openChatTest(t)
	alice := mkTestUser(t, d, "alice", 1)
	names := make([]string, maxNamesPerRequest+1)
	for i := range names {
		names[i] = "u"
	}
	if _, err := ch.CreateChannel(alice.ID, db.NewChannel{Name: "x", Kind: db.KindPrivate}, names); !errors.Is(err, ErrTooMany) {
		t.Errorf("CreateChannel: %v", err)
	}
	if _, err := ch.Invite(alice.ID, 1, names); !errors.Is(err, ErrTooMany) {
		t.Errorf("Invite: %v", err)
	}
	if _, _, err := ch.OpenDM(alice.ID, names); !errors.Is(err, db.ErrGroupSize) {
		t.Errorf("OpenDM: %v", err)
	}
	keys := make([]db.WrappedKey, maxKeysPerRequest+1)
	if _, err := ch.Rotate(alice.ID, 1, 0, keys); !errors.Is(err, ErrTooMany) {
		t.Errorf("Rotate: %v", err)
	}
	if _, _, err := ch.ShareKeys(alice.ID, 1, keys); !errors.Is(err, ErrTooMany) {
		t.Errorf("ShareKeys: %v", err)
	}
}

// Bots can't vote in polls; people can.
func TestBotsCannotVote(t *testing.T) {
	d, ch := openChatTest(t)
	alice := mkTestUser(t, d, "alice", 1)
	c, err := d.CreateChannel(db.NewChannel{Name: "polls", Kind: db.KindChannel}, alice.ID)
	if err != nil {
		t.Fatal(err)
	}
	bot, _, _, err := d.CreateBot("pollbot", "", "", 0, []int64{c.ID})
	if err != nil {
		t.Fatal(err)
	}
	m, err := d.AddMessage(c.ID, 0, alice.ID, "E2:poll")
	if err != nil {
		t.Fatal(err)
	}
	if err := d.CreatePoll(m.ID, c.ID, false, false, 0); err != nil {
		t.Fatal(err)
	}
	tag := "AAAAAAAAAAAAAAAAAAAAAA=="
	if _, _, _, err := ch.VotePoll(bot.ID, m.ID, tag); !errors.Is(err, ErrBotVote) {
		t.Fatalf("bot vote: %v", err)
	}
	if _, _, _, err := ch.VotePoll(alice.ID, m.ID, tag); err != nil {
		t.Fatalf("human vote: %v", err)
	}
}
