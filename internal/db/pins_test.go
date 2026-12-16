package db

import (
	"testing"
)

func TestPinsAndBookmarks(t *testing.T) {
	d := openTest(t)
	alice := mkUser(t, d, "alice")
	bob := mkUser(t, d, "bob")

	m1, err := d.AddMessage(GeneralID, 0, alice.ID, "E2:m1")
	if err != nil {
		t.Fatal(err)
	}
	m2, err := d.AddMessage(GeneralID, 0, bob.ID, "E2:m2")
	if err != nil {
		t.Fatal(err)
	}

	// Pin m1 twice (idempotent).
	pin1, count, err := d.PinMessage(GeneralID, m1.ID, alice.ID)
	if err != nil {
		t.Fatalf("PinMessage: %v", err)
	}
	if count != 1 || !pin1.Message.Pinned || pin1.PinnedBy != "alice" {
		t.Fatalf("unexpected pin1: count=%d pinned=%v by=%q", count, pin1.Message.Pinned, pin1.PinnedBy)
	}
	_, count2, err := d.PinMessage(GeneralID, m1.ID, bob.ID)
	if err != nil || count2 != 1 {
		t.Fatalf("duplicate pin: count=%d err=%v", count2, err)
	}

	if _, count, err = d.PinMessage(GeneralID, m2.ID, bob.ID); err != nil || count != 2 {
		t.Fatalf("pin m2: count=%d err=%v", count, err)
	}

	ch, err := d.GetChannel(GeneralID)
	if err != nil || ch.PinCount != 2 {
		t.Fatalf("GetChannel PinCount=%d err=%v", ch.PinCount, err)
	}

	pins, err := d.ListPins(GeneralID)
	if err != nil || len(pins) != 2 {
		t.Fatalf("ListPins len=%d err=%v", len(pins), err)
	}
	if pins[0].Message.ID != m2.ID || pins[1].Message.ID != m1.ID {
		t.Errorf("ListPins order = [%d, %d], want [%d, %d]", pins[0].Message.ID, pins[1].Message.ID, m2.ID, m1.ID)
	}

	// Unpin m1.
	count, err = d.UnpinMessage(GeneralID, m1.ID)
	if err != nil || count != 1 {
		t.Fatalf("UnpinMessage: count=%d err=%v", count, err)
	}
	gotM1, err := d.GetMessage(m1.ID)
	if err != nil || gotM1.Pinned {
		t.Fatalf("expected m1 unpinned, got pinned=%v err=%v", gotM1.Pinned, err)
	}

	// Deleting pinned m2 cascades channel_pins.
	if _, err := d.DeleteMessage(m2.ID, bob.ID); err != nil {
		t.Fatal(err)
	}
	if n, err := d.PinCount(GeneralID); err != nil || n != 0 {
		t.Fatalf("PinCount after delete = %d, err=%v", n, err)
	}

	// Bookmarks + private channel membership isolation.
	priv, err := d.CreateChannel(NewChannel{Name: "secret", Kind: KindPrivate, Members: []int64{bob.ID}}, alice.ID)
	if err != nil {
		t.Fatal(err)
	}
	pm, err := d.AddMessage(priv.ID, 0, alice.ID, "E2:secret")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.AddBookmark(bob.ID, m1.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := d.AddBookmark(bob.ID, pm.ID); err != nil {
		t.Fatal(err)
	}
	ids, err := d.BookmarkedIDs(bob.ID)
	if err != nil || len(ids) != 2 {
		t.Fatalf("BookmarkedIDs = %v, err=%v", ids, err)
	}
	bms, err := d.ListBookmarks(bob.ID)
	if err != nil || len(bms) != 2 {
		t.Fatalf("ListBookmarks len=%d err=%v", len(bms), err)
	}

	// After Bob leaves the private channel, pm must no longer appear in his bookmarks.
	if err := d.RemoveMember(priv.ID, bob.ID); err != nil {
		t.Fatal(err)
	}
	bms, err = d.ListBookmarks(bob.ID)
	if err != nil || len(bms) != 1 || bms[0].Message.ID != m1.ID {
		t.Fatalf("ListBookmarks after leave = %+v, err=%v", bms, err)
	}
	if err := d.RemoveBookmark(bob.ID, m1.ID); err != nil {
		t.Fatal(err)
	}
	if ids, err = d.BookmarkedIDs(bob.ID); err != nil || len(ids) != 0 {
		t.Fatalf("BookmarkedIDs after remove = %v, err=%v", ids, err)
	}
}

func TestMessageContextAndHistoryAfter(t *testing.T) {
	d := openTest(t)
	alice := mkUser(t, d, "alice")

	var ids []int
	for i := 0; i < 15; i++ {
		m, err := d.AddMessage(GeneralID, 0, alice.ID, "E2:msg")
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, m.ID)
	}

	// Window of half=3 around index 7 (ids[7]): expect ids[4..10], both moreBefore and moreAfter true.
	msgs, mb, ma, err := d.MessageContext(GeneralID, 0, ids[7], 3)
	if err != nil {
		t.Fatalf("MessageContext: %v", err)
	}
	if !mb || !ma {
		t.Fatalf("expected moreBefore=true moreAfter=true, got %v %v", mb, ma)
	}
	if len(msgs) != 7 || msgs[0].ID != ids[4] || msgs[3].ID != ids[7] || msgs[6].ID != ids[10] {
		t.Fatalf("unexpected window: len=%d first=%d mid=%d last=%d", len(msgs), msgs[0].ID, msgs[3].ID, msgs[len(msgs)-1].ID)
	}

	// HistoryAfter from ids[10] with limit 3 -> ids[11], ids[12], ids[13], more=true.
	after, more, err := d.HistoryAfter(GeneralID, 0, ids[10], 3)
	if err != nil {
		t.Fatal(err)
	}
	if !more || len(after) != 3 || after[0].ID != ids[11] || after[2].ID != ids[13] {
		t.Fatalf("HistoryAfter: len=%d more=%v", len(after), more)
	}

	// Thread reply context.
	var rids []int
	for i := 0; i < 5; i++ {
		r, err := d.AddMessage(GeneralID, ids[0], alice.ID, "E2:reply")
		if err != nil {
			t.Fatal(err)
		}
		rids = append(rids, r.ID)
	}
	rmsgs, rmb, rma, err := d.MessageContext(GeneralID, ids[0], rids[2], 1)
	if err != nil || !rmb || !rma || len(rmsgs) != 3 || rmsgs[1].ID != rids[2] {
		t.Fatalf("thread MessageContext: len=%d mb=%v ma=%v err=%v", len(rmsgs), rmb, rma, err)
	}
}

func TestUnreadThreadsAndPinningSetting(t *testing.T) {
	d := openTest(t)
	alice := mkUser(t, d, "alice")
	bob := mkUser(t, d, "bob")

	root, err := d.AddMessage(GeneralID, 0, alice.ID, "E2:root")
	if err != nil {
		t.Fatal(err)
	}
	r1, err := d.AddMessage(GeneralID, root.ID, bob.ID, "E2:r1")
	if err != nil {
		t.Fatal(err)
	}
	r2, err := d.AddMessage(GeneralID, root.ID, bob.ID, "E2:r2")
	if err != nil {
		t.Fatal(err)
	}

	// Alice is the root author, so she implicitly follows and has 2 unread replies.
	threads, err := d.UnreadThreads(alice.ID, 20)
	if err != nil || len(threads) != 1 || threads[0].ID != root.ID || threads[0].UnreadReplies != 2 {
		t.Fatalf("UnreadThreads = %+v, err=%v", threads, err)
	}

	// Marking read up to r1 leaves 1 unread reply; up to r2 clears it.
	if err := d.MarkThreadRead(alice.ID, root.ID, r1.ID); err != nil {
		t.Fatal(err)
	}
	threads, err = d.UnreadThreads(alice.ID, 20)
	if err != nil || len(threads) != 1 || threads[0].UnreadReplies != 1 {
		t.Fatalf("after r1 read: %+v, err=%v", threads, err)
	}
	if err := d.MarkThreadRead(alice.ID, root.ID, r2.ID); err != nil {
		t.Fatal(err)
	}
	threads, err = d.UnreadThreads(alice.ID, 20)
	if err != nil || len(threads) != 0 {
		t.Fatalf("after r2 read: %+v, err=%v", threads, err)
	}

	// Pinning setting defaults to "everyone" and accepts "admins".
	s, err := d.Settings()
	if err != nil || s.Pinning != "everyone" {
		t.Fatalf("default Pinning = %q, err=%v", s.Pinning, err)
	}
	if err := d.SetSetting(SettingPinning, "admins"); err != nil {
		t.Fatal(err)
	}
	s, err = d.Settings()
	if err != nil || s.Pinning != "admins" {
		t.Fatalf("updated Pinning = %q, err=%v", s.Pinning, err)
	}
}
