package ws

import (
	"bytes"
	"encoding/base64"
	"testing"

	"hyttechat.com/hytte/internal/chat"
	"hyttechat.com/hytte/internal/db"
)

// TestMultiDevicePollAndReactionDedup proves that a single account connected
// simultaneously from two devices/browsers cannot double-vote on polls (single
// or multi-choice) or double-react on messages, and that vote state stays
// synchronized across both sockets.
func TestMultiDevicePollAndReactionDedup(t *testing.T) {
	database := openDB(t)
	a := mkUser(t, database, "alice")
	ka := keyID(t, database, a.ID)

	h := NewHub(chat.New(database), "")
	go h.Run()
	defer h.Close()

	dev1 := listener(t, h, a.ID, "alice")
	dev2 := listener(t, h, a.ID, "alice")
	events(dev1)
	events(dev2)

	send(dev1, "rotateKey", map[string]any{
		"channel": db.GeneralID,
		"from":    0,
		"keys":    []any{wrappedKey(1, ka)},
	})
	events(dev1)
	events(dev2)

	tagA := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1}, 16))
	tagB := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{2}, 16))
	tagX := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{3}, 16))
	tagY := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{4}, 16))
	rTag := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{5}, 16))
	rEnc := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{6}, 32))

	// 1. Single-choice poll: device 1 votes option A, device 2 votes option A
	// (toggles off), then device 1 votes A and device 2 votes B (replaces A).
	send(dev1, "createPoll", map[string]any{
		"channel":   db.GeneralID,
		"content":   envelope(1, ka),
		"multi":     false,
		"anonymous": false,
	})
	d1Evs := events(dev1)
	events(dev2)
	if len(d1Evs["chatMessage"]) != 1 {
		t.Fatalf("expected poll message, got %v", d1Evs)
	}
	singleID := int(d1Evs["chatMessage"][0]["id"].(float64))

	send(dev1, "votePoll", map[string]any{"id": singleID, "tag": tagA})
	events(dev1)
	events(dev2)

	// Device 2 voting the exact same tag toggles it OFF (never double-counts).
	send(dev2, "votePoll", map[string]any{"id": singleID, "tag": tagA})
	d1Evs = events(dev1)
	d2Evs := events(dev2)
	if len(d1Evs["pollMyVotes"]) == 0 || len(d2Evs["pollMyVotes"]) == 0 {
		t.Fatalf("expected pollMyVotes synced to both devices: d1=%v d2=%v", d1Evs, d2Evs)
	}
	st, err := database.GetPoll(singleID, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if st.TotalVoters != 0 || len(st.Votes) != 0 {
		t.Fatalf("expected 0 votes after same-tag toggle from device 2, got %+v", st)
	}

	// Device 1 votes A, then device 2 votes B -> replaces A, still 1 voter & 1 vote total.
	send(dev1, "votePoll", map[string]any{"id": singleID, "tag": tagA})
	events(dev1)
	events(dev2)
	send(dev2, "votePoll", map[string]any{"id": singleID, "tag": tagB})
	events(dev1)
	events(dev2)
	st, err = database.GetPoll(singleID, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if st.TotalVoters != 1 || st.Votes[tagA] != nil || st.Votes[tagB] == nil || st.Votes[tagB].Count != 1 {
		t.Fatalf("single-choice poll must hold exactly 1 vote for alice, got %+v", st)
	}

	// 2. Multi-choice poll: device 1 votes X, device 2 votes Y -> TotalVoters stays 1;
	// device 2 clicking X again removes X instead of making count=2.
	send(dev1, "createPoll", map[string]any{
		"channel":   db.GeneralID,
		"content":   envelope(1, ka),
		"multi":     true,
		"anonymous": false,
	})
	d1Evs = events(dev1)
	events(dev2)
	multiID := int(d1Evs["chatMessage"][0]["id"].(float64))

	send(dev1, "votePoll", map[string]any{"id": multiID, "tag": tagX})
	events(dev1)
	events(dev2)
	send(dev2, "votePoll", map[string]any{"id": multiID, "tag": tagY})
	events(dev1)
	events(dev2)
	st, err = database.GetPoll(multiID, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if st.TotalVoters != 1 || st.Votes[tagX].Count != 1 || st.Votes[tagY].Count != 1 {
		t.Fatalf("multi-choice poll should have 1 unique voter with 1 vote per option, got %+v", st)
	}

	// 3. Reactions: device 1 reacts, device 2 reacts with same tag -> toggles off (never count=2).
	send(dev1, "react", map[string]any{"id": singleID, "tag": rTag, "enc": rEnc})
	events(dev1)
	events(dev2)
	send(dev2, "react", map[string]any{"id": singleID, "tag": rTag, "enc": rEnc})
	events(dev1)
	events(dev2)
	msg, err := database.GetMessage(singleID)
	if err != nil {
		t.Fatal(err)
	}
	if len(msg.Reactions) != 0 {
		t.Fatalf("same-user reaction from second device must toggle off, got %+v", msg.Reactions)
	}
}
