package db

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestScheduledLimitsAndCascade(t *testing.T) {
	d := openTest(t)
	mkUser(t, d, "owner") // the first account is the admin, which can't be deleted
	alice := mkUser(t, d, "alice")
	bob := mkUser(t, d, "bob")
	at := time.Now().Add(time.Hour).UnixMilli()

	// The per-user cap counts waiting messages, not failed ones.
	for i := 0; i < MaxScheduledPerUser; i++ {
		if _, err := d.AddScheduled(alice.ID, GeneralID, 0, "E2:x", at); err != nil {
			t.Fatalf("#%d: %v", i, err)
		}
	}
	if _, err := d.AddScheduled(alice.ID, GeneralID, 0, "E2:x", at); !errors.Is(err, ErrTooManyScheduled) {
		t.Fatalf("over the cap: %v", err)
	}
	list, _ := d.ListScheduled(alice.ID)
	if _, err := d.SetScheduledStatus(list[0].ID, ScheduledFailed, "x"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.AddScheduled(alice.ID, GeneralID, 0, "E2:x", at); err != nil {
		t.Fatalf("after one failed: %v", err)
	}
	// Bob has his own cap, and a size cap.
	if _, err := d.AddScheduled(bob.ID, GeneralID, 0, "E2:"+strings.Repeat("A", MaxScheduledBytes), at); !errors.Is(err, ErrTooManyScheduled) {
		t.Fatalf("over the size cap: %v", err)
	}

	// Deleting the channel deletes its scheduled messages.
	ch, err := d.CreateChannel(NewChannel{Name: "random", Kind: KindChannel}, bob.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.AddScheduled(bob.ID, ch.ID, 0, "E2:y", at); err != nil {
		t.Fatal(err)
	}
	if err := d.DeleteChannel(ch.ID); err != nil {
		t.Fatal(err)
	}
	if l, _ := d.ListScheduled(bob.ID); len(l) != 0 {
		t.Fatalf("after channel delete: %+v", l)
	}

	// Deleting the account deletes its scheduled messages.
	if _, err := d.DeleteUser(alice.ID); err != nil {
		t.Fatal(err)
	}
	if l, _ := d.ListScheduled(alice.ID); len(l) != 0 {
		t.Fatalf("after account delete: %d left", len(l))
	}
}

func TestDeliverScheduledOnce(t *testing.T) {
	d := openTest(t)
	alice := mkUser(t, d, "alice")
	s, err := d.AddScheduled(alice.ID, GeneralID, 0, "E2:a", time.Now().UnixMilli())
	if err != nil {
		t.Fatal(err)
	}
	// Edited after it was picked up: the stale copy isn't delivered.
	if _, err := d.UpdateScheduled(alice.ID, s.ID, "E2:b", 0); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := d.DeliverScheduled(s); ok || err != nil {
		t.Fatalf("stale delivery: %v %v", ok, err)
	}
	due, _ := d.DueScheduled(time.Now(), 10)
	if len(due) != 1 || due[0].Content != "E2:b" {
		t.Fatalf("due: %+v", due)
	}
	m, ok, err := d.DeliverScheduled(due[0])
	if !ok || err != nil || m.Content != "E2:b" {
		t.Fatalf("deliver: %+v %v %v", m, ok, err)
	}
	if _, ok, _ := d.DeliverScheduled(due[0]); ok {
		t.Fatal("delivered twice")
	}
	if msgs, _, _ := d.History(GeneralID, 0, 0, 10); len(msgs) != 1 {
		t.Fatalf("%d messages", len(msgs))
	}
	// Someone else's can't be changed or cancelled.
	bob := mkUser(t, d, "bob")
	s2, _ := d.AddScheduled(alice.ID, GeneralID, 0, "E2:c", time.Now().Add(time.Hour).UnixMilli())
	if _, err := d.UpdateScheduled(bob.ID, s2.ID, "E2:d", 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("bob edits: %v", err)
	}
	if err := d.CancelScheduled(bob.ID, s2.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("bob cancels: %v", err)
	}
}
