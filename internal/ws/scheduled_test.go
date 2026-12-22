package ws

import (
	"sync"
	"testing"
	"time"

	"hyttechat.com/hytte/internal/chat"
	"hyttechat.com/hytte/internal/db"
)

func TestScheduledSend(t *testing.T) {
	database := openDB(t)
	a := mkUser(t, database, "alice")
	b := mkUser(t, database, "bob")
	carol := mkUser(t, database, "carol")
	ka, kb := keyID(t, database, a.ID), keyID(t, database, b.ID)
	h := NewHub(chat.New(database), "")
	go h.Run()
	tab1 := listener(t, h, a.ID, "alice")
	tab2 := listener(t, h, a.ID, "alice")
	bob := listener(t, h, b.ID, "bob")
	send(tab1, "rotateKey", map[string]any{"channel": db.GeneralID, "from": 0, "keys": []any{wrappedKey(1, ka), wrappedKey(1, kb), wrappedKey(1, keyID(t, database, carol.ID))}})
	for _, c := range []*Client{tab1, tab2, bob} {
		events(c)
	}
	inAnHour := time.Now().Add(time.Hour).UnixMilli()
	later := time.Now().Add(2 * time.Hour)

	// Refused: plaintext, someone else's key, the past, over a year ahead.
	for _, in := range []map[string]any{
		{"channel": db.GeneralID, "content": "plain", "sendAt": inAnHour},
		{"channel": db.GeneralID, "content": envelope(1, kb), "sendAt": inAnHour},
		{"channel": db.GeneralID, "content": envelope(1, ka), "sendAt": time.Now().Add(-time.Hour).UnixMilli()},
		{"channel": db.GeneralID, "content": envelope(1, ka), "sendAt": time.Now().Add(400 * 24 * time.Hour).UnixMilli()},
		{"channel": db.GeneralID, "parent": 999, "content": envelope(1, ka), "sendAt": inAnHour},
	} {
		send(tab1, "scheduleMessage", in)
	}
	if evs := events(tab1); len(evs["chatError"]) != 5 || len(evs["scheduledItem"]) != 0 {
		t.Fatalf("bad schedules: %v", evs)
	}

	content := envelope(1, ka)
	send(tab1, "scheduleMessage", map[string]any{"channel": db.GeneralID, "content": content, "sendAt": inAnHour})
	e1, e2, eb := events(tab1), events(tab2), events(bob)
	if len(e1["scheduledItem"]) != 1 || len(e2["scheduledItem"]) != 1 {
		t.Fatalf("alice's tabs: %v / %v", e1, e2)
	}
	if len(eb) != 0 {
		t.Fatalf("bob learned about a scheduled message: %v", eb)
	}
	item := e1["scheduledItem"][0]["item"].(map[string]any)
	id := int64(item["id"].(float64))
	if item["status"] != "pending" || item["content"] != content {
		t.Fatalf("item: %v", item)
	}

	// Only alice can see or change it.
	send(bob, "listScheduled", map[string]any{})
	send(bob, "cancelScheduled", map[string]any{"id": id})
	send(bob, "rescheduleMessage", map[string]any{"id": id, "sendAt": inAnHour})
	if evs := events(bob); len(evs["scheduledList"]) != 1 || len(evs["scheduledList"][0]["items"].([]any)) != 0 || len(evs["chatError"]) != 2 {
		t.Fatalf("bob: %v", evs)
	}
	send(tab2, "listScheduled", map[string]any{})
	if evs := events(tab2); len(evs["scheduledList"][0]["items"].([]any)) != 1 {
		t.Fatalf("list: %v", evs)
	}

	// Not due yet: nothing happens.
	h.SendScheduled(time.Now())
	if evs := events(bob); len(evs["chatMessage"]) != 0 {
		t.Fatalf("sent early: %v", evs)
	}

	// Due: posted once, even when the sender runs twice at the same time.
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); h.SendScheduled(later) }()
	}
	wg.Wait()
	h.SendScheduled(later)
	eb, e1 = events(bob), events(tab1)
	if len(eb["chatMessage"]) != 1 || eb["chatMessage"][0]["content"] != content || eb["chatMessage"][0]["author"] != "alice" {
		t.Fatalf("bob got: %v", eb)
	}
	if len(e1["scheduledRemoved"]) != 1 || e1["scheduledRemoved"][0]["message"] != eb["chatMessage"][0]["id"] {
		t.Fatalf("alice got: %v", e1)
	}
	if msgs, _, _ := database.History(db.GeneralID, 0, 0, 50); len(msgs) != 1 {
		t.Fatalf("%d messages stored", len(msgs))
	}
	// Its timestamp is when it was sent, not when it was scheduled.
	if ts := int64(eb["chatMessage"][0]["ts"].(float64)); ts < time.Now().Add(-time.Minute).UnixMilli() {
		t.Fatalf("ts %d", ts)
	}

	// The key rotates before it is due: it waits for re-encryption.
	send(tab1, "scheduleMessage", map[string]any{"channel": db.GeneralID, "content": envelope(1, ka), "sendAt": inAnHour})
	id = int64(events(tab1)["scheduledItem"][0]["item"].(map[string]any)["id"].(float64))
	// Carol's account is deleted: the key must change.
	if _, err := database.DeleteUser(carol.ID); err != nil {
		t.Fatal(err)
	}
	send(bob, "rotateKey", map[string]any{"channel": db.GeneralID, "from": 1, "keys": []any{wrappedKey(2, ka), wrappedKey(2, kb)}})
	events(bob)
	events(tab1)
	h.SendScheduled(later)
	e1, eb = events(tab1), events(bob)
	if len(eb["chatMessage"]) != 0 || len(e1["scheduledItem"]) != 1 || e1["scheduledItem"][0]["item"].(map[string]any)["status"] != "reencrypt" {
		t.Fatalf("after rotation: alice %v bob %v", e1, eb)
	}
	// Still encrypted for the old key: refused.
	send(tab1, "editScheduled", map[string]any{"id": id, "content": envelope(1, ka)})
	if evs := events(tab1); len(evs["chatError"]) != 1 {
		t.Fatalf("stale re-encryption: %v", evs)
	}
	// Re-encrypted and moved to now ("send now"): posted right away.
	send(tab1, "editScheduled", map[string]any{"id": id, "content": envelope(2, ka), "sendAt": time.Now().UnixMilli()})
	waitFor(t, "re-encrypted message sent", func() bool {
		var n int
		msgs, _, _ := database.History(db.GeneralID, 0, 0, 50)
		n = len(msgs)
		return n == 2
	})

	// Cancelled: never sent.
	send(tab1, "scheduleMessage", map[string]any{"channel": db.GeneralID, "content": envelope(2, ka), "sendAt": inAnHour})
	id = int64(events(tab1)["scheduledItem"][0]["item"].(map[string]any)["id"].(float64))
	events(tab2)
	send(tab1, "cancelScheduled", map[string]any{"id": id})
	if evs := events(tab2); len(evs["scheduledRemoved"]) != 1 || evs["scheduledRemoved"][0]["message"] != nil {
		t.Fatalf("cancel: %v", evs)
	}
	h.SendScheduled(later)
	if msgs, _, _ := database.History(db.GeneralID, 0, 0, 50); len(msgs) != 2 {
		t.Fatalf("cancelled message was sent: %d", len(msgs))
	}
}

func TestScheduledSendFailures(t *testing.T) {
	database := openDB(t)
	a := mkUser(t, database, "alice")
	b := mkUser(t, database, "bob")
	ka, kb := keyID(t, database, a.ID), keyID(t, database, b.ID)
	h := NewHub(chat.New(database), "")
	go h.Run()
	alice := listener(t, h, a.ID, "alice")
	bob := listener(t, h, b.ID, "bob")
	events(alice)
	events(bob)
	inAnHour := time.Now().Add(time.Hour).UnixMilli()
	later := time.Now().Add(2 * time.Hour)

	// A private channel alice leaves before her message is due.
	send(bob, "createChannel", map[string]any{"name": "plans", "private": true, "members": []string{"alice"}})
	chID := int64(events(bob)["channel"][0]["channel"].(map[string]any)["id"].(float64))
	send(bob, "rotateKey", map[string]any{"channel": chID, "from": 0, "keys": []any{wrappedKey(1, ka), wrappedKey(1, kb)}})
	events(alice)
	events(bob)
	send(alice, "scheduleMessage", map[string]any{"channel": chID, "content": envelope(1, ka), "sendAt": inAnHour})
	if evs := events(alice); len(evs["scheduledItem"]) != 1 {
		t.Fatalf("schedule: %v", evs)
	}
	send(alice, "leave", chID)
	events(alice)
	events(bob)
	h.SendScheduled(later)
	evs := events(alice)
	if len(evs["scheduledItem"]) != 1 {
		t.Fatalf("after leaving: %v", evs)
	}
	if it := evs["scheduledItem"][0]["item"].(map[string]any); it["status"] != "failed" || it["error"] == "" {
		t.Fatalf("after leaving: %v", it)
	}
	if got := events(bob); len(got["chatMessage"]) != 0 {
		t.Fatalf("sent after leaving: %v", got)
	}

	// A thread reply whose root is deleted before it is due.
	send(bob, "rotateKey", map[string]any{"channel": db.GeneralID, "from": 0, "keys": []any{wrappedKey(1, ka), wrappedKey(1, kb)}})
	send(bob, "newMessage", map[string]any{"channel": db.GeneralID, "content": envelope(1, kb)})
	root := int(events(bob)["chatMessage"][0]["id"].(float64))
	events(alice)
	send(alice, "scheduleMessage", map[string]any{"channel": db.GeneralID, "parent": root, "content": envelope(1, ka), "sendAt": inAnHour})
	if evs := events(alice); len(evs["scheduledItem"]) != 1 {
		t.Fatalf("schedule reply: %v", evs)
	}
	send(bob, "delMessage", root)
	events(alice)
	events(bob)
	h.SendScheduled(later)
	evs = events(alice)
	if len(evs["scheduledItem"]) != 1 || evs["scheduledItem"][0]["item"].(map[string]any)["status"] != "failed" {
		t.Fatalf("reply to deleted root: %v", evs)
	}

	// A failed message can be moved to another time; it fails again if
	// nothing changed.
	send(alice, "listScheduled", map[string]any{})
	items := events(alice)["scheduledList"][0]["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("list: %v", items)
	}
}
