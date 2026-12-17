package ws

import (
	"testing"

	"hyttechat.com/hytte/internal/chat"
	"hyttechat.com/hytte/internal/db"
)

func TestPhase1PermalinksPinsBookmarksAndActivity(t *testing.T) {
	database := openDB(t)
	a := mkUser(t, database, "alice")
	b := mkUser(t, database, "bob")
	e := mkUser(t, database, "eve")
	ka, kb := keyID(t, database, a.ID), keyID(t, database, b.ID)
	ke := keyID(t, database, e.ID)

	h := NewHub(chat.New(database), "")
	go h.Run()
	alice := listener(t, h, a.ID, "alice")
	bob := listener(t, h, b.ID, "bob")
	eve := listener(t, h, e.ID, "eve")
	events(alice)
	events(bob)
	events(eve)

	// Set up key for #general and create a private channel for alice + bob only.
	send(alice, "rotateKey", map[string]any{"channel": db.GeneralID, "from": 0, "keys": []any{wrappedKey(1, ka), wrappedKey(1, kb), wrappedKey(1, ke)}})
	send(alice, "createChannel", map[string]any{"name": "secret", "private": true, "members": []string{"bob"}})
	evs := events(alice)
	var privID int64
	for _, ch := range evs["channel"] {
		c := ch["channel"].(map[string]any)
		if c["name"] == "secret" {
			privID = int64(c["id"].(float64))
		}
	}
	if privID == 0 {
		t.Fatalf("private channel not created: %v", evs)
	}
	send(alice, "rotateKey", map[string]any{"channel": privID, "from": 0, "keys": []any{wrappedKey(1, ka), wrappedKey(1, kb)}})
	events(alice)
	events(bob)
	events(eve)

	// Alice posts in #secret and #general.
	send(alice, "newMessage", map[string]any{"channel": privID, "content": envelope(1, ka)})
	privEvs := events(alice)
	privMsgID := int(privEvs["chatMessage"][0]["id"].(float64))
	events(bob)

	send(alice, "newMessage", map[string]any{"channel": db.GeneralID, "content": envelope(1, ka)})
	genEvs := events(alice)
	genMsgID := int(genEvs["chatMessage"][0]["id"].(float64))
	events(bob)
	events(eve)

	// Bob replies in thread on genMsgID so Alice has an unread followed thread.
	send(bob, "newMessage", map[string]any{"channel": db.GeneralID, "parent": genMsgID, "content": envelope(1, kb)})
	events(alice)
	events(bob)
	events(eve)

	// 1. getMessage: bob (member) gets privMsgID; eve (non-member) gets uniform unavailable.
	send(bob, "getMessage", map[string]any{"id": privMsgID})
	if got := events(bob); len(got["message"]) != 1 || got["message"][0]["unavailable"] != nil {
		t.Fatalf("bob getMessage: %v", got)
	}
	send(eve, "getMessage", map[string]any{"id": privMsgID})
	if got := events(eve); len(got["message"]) != 1 || got["message"][0]["unavailable"] != true {
		t.Fatalf("eve getMessage should be unavailable: %v", got)
	}

	// 2. messageContext: bob gets privMsgID window; eve gets unavailable.
	send(bob, "messageContext", map[string]any{"id": privMsgID, "half": 5})
	if got := events(bob); len(got["messageContext"]) != 1 || int(got["messageContext"][0]["target"].(float64)) != privMsgID {
		t.Fatalf("bob messageContext: %v", got)
	}
	send(eve, "messageContext", map[string]any{"id": privMsgID, "half": 5})
	if got := events(eve); len(got["messageContext"]) != 1 || got["messageContext"][0]["unavailable"] != true {
		t.Fatalf("eve messageContext should be unavailable: %v", got)
	}

	// 3. Pinning: alice pins privMsgID -> bob receives channelPin, eve does not.
	send(alice, "pinMessage", map[string]any{"id": privMsgID})
	if got := events(bob); len(got["channelPin"]) != 1 || got["channelPin"][0]["pinned"] != true || int(got["channelPin"][0]["pinCount"].(float64)) != 1 {
		t.Fatalf("bob channelPin: %v", got)
	}
	if got := events(eve); len(got["channelPin"]) != 0 {
		t.Fatalf("eve received private channelPin: %v", got)
	}
	events(alice)

	send(bob, "listPins", map[string]any{"channel": privID})
	if got := events(bob); len(got["pins"]) != 1 || len(got["pins"][0]["pins"].([]any)) != 1 {
		t.Fatalf("bob listPins: %v", got)
	}

	send(bob, "unpinMessage", map[string]any{"id": privMsgID})
	if got := events(alice); len(got["channelPin"]) != 1 || got["channelPin"][0]["pinned"] != false || int(got["channelPin"][0]["pinCount"].(float64)) != 0 {
		t.Fatalf("alice unpin event: %v", got)
	}
	events(bob)

	// 4. Bookmarks: bob saves genMsgID, lists bookmarks, removes it.
	send(bob, "addBookmark", map[string]any{"id": genMsgID})
	if got := events(bob); len(got["bookmark"]) != 1 || got["bookmark"][0]["saved"] != true {
		t.Fatalf("bob addBookmark: %v", got)
	}
	send(bob, "listBookmarks", map[string]any{})
	if got := events(bob); len(got["bookmarks"]) != 1 || len(got["bookmarks"][0]["bookmarks"].([]any)) != 1 {
		t.Fatalf("bob listBookmarks: %v", got)
	}
	send(bob, "removeBookmark", map[string]any{"id": genMsgID})
	if got := events(bob); len(got["bookmark"]) != 1 || got["bookmark"][0]["saved"] != false {
		t.Fatalf("bob removeBookmark: %v", got)
	}

	// 5. Activity: alice has 1 unread followed thread (genMsgID).
	send(alice, "listActivity", map[string]any{})
	if got := events(alice); len(got["activity"]) != 1 || len(got["activity"][0]["threads"].([]any)) != 1 {
		t.Fatalf("alice listActivity: %v", got)
	}
}
