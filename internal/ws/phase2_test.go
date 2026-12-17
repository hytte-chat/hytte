package ws

import (
	"bytes"
	"encoding/base64"
	"testing"

	"hyttechat.com/hytte/internal/chat"
	"hyttechat.com/hytte/internal/db"
)

func TestPhase2PollsAndUserStatus(t *testing.T) {
	database := openDB(t)
	a := mkUser(t, database, "alice") // admin
	b := mkUser(t, database, "bob")
	ka, kb := keyID(t, database, a.ID), keyID(t, database, b.ID)

	h := NewHub(chat.New(database), "")
	go h.Run()
	alice := listener(t, h, a.ID, "alice")
	bob := listener(t, h, b.ID, "bob")
	events(alice)
	events(bob)

	send(alice, "rotateKey", map[string]any{"channel": db.GeneralID, "from": 0, "keys": []any{wrappedKey(1, ka), wrappedKey(1, kb)}})
	events(alice)
	events(bob)

	// Alice creates an anonymous poll.
	send(alice, "createPoll", map[string]any{
		"channel":   db.GeneralID,
		"content":   envelope(1, ka),
		"multi":     false,
		"anonymous": true,
	})
	evsA := events(alice)
	evsB := events(bob)
	if len(evsA["chatMessage"]) != 1 || len(evsB["chatMessage"]) != 1 {
		t.Fatalf("poll broadcast missing: alice=%v bob=%v", evsA, evsB)
	}
	pollID := int(evsA["chatMessage"][0]["id"].(float64))

	// Bob votes: everyone gets pollUpdate (without voter names/myTags), only Bob gets pollMyVotes.
	tag := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 16))
	send(bob, "votePoll", map[string]any{"id": pollID, "tag": tag})
	evsA = events(alice)
	evsB = events(bob)
	if len(evsA["pollUpdate"]) != 1 || len(evsA["pollMyVotes"]) != 0 {
		t.Fatalf("alice should get pollUpdate only: %v", evsA)
	}
	if len(evsB["pollUpdate"]) != 1 || len(evsB["pollMyVotes"]) != 1 {
		t.Fatalf("bob should get pollUpdate + pollMyVotes: %v", evsB)
	}
	votesMap := evsA["pollUpdate"][0]["poll"].(map[string]any)["votes"].(map[string]any)
	optVotes := votesMap[tag].(map[string]any)
	if optVotes["users"] != nil {
		t.Fatalf("anonymous pollUpdate leaked users: %v", optVotes)
	}

	// Bob (non-author, non-admin) cannot close Alice's poll; Alice can.
	send(bob, "closePoll", map[string]any{"id": pollID})
	if got := events(bob); len(got["chatError"]) != 1 {
		t.Fatalf("bob closePoll should fail: %v", got)
	}
	send(alice, "closePoll", map[string]any{"id": pollID})
	if got := events(bob); len(got["pollUpdate"]) != 1 {
		t.Fatalf("alice closePoll broadcast missing: %v", got)
	}
	events(alice)

	// Custom user status broadcast.
	send(bob, "setStatus", map[string]any{"emoji": "☕", "text": "Coffee break", "expiresAt": 0})
	gotA := events(alice)
	if len(gotA["userStatus"]) != 1 || gotA["userStatus"][0]["user"] != "bob" || gotA["userStatus"][0]["statusEmoji"] != "☕" {
		t.Fatalf("userStatus broadcast: %v", gotA)
	}
}
