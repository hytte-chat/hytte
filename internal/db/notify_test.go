package db

import (
	"errors"
	"fmt"
	"testing"
)

func TestNotifySettings(t *testing.T) {
	d := openTest(t)
	u := mkUser(t, d, "alice")
	s, err := d.GetNotifySettings(u.ID)
	if err != nil || s != DefaultNotifySettings() {
		t.Fatalf("defaults = %+v, %v", s, err)
	}
	want := NotifySettings{Desktop: NotifyAll, Push: NotifyNothing, Sound: false, SoundName: "bell", Volume: 30, Keywords: "S1:4:abc"}
	if err := d.SetNotifySettings(u.ID, want); err != nil {
		t.Fatal(err)
	}
	if got, _ := d.GetNotifySettings(u.ID); got != want {
		t.Fatalf("saved = %+v", got)
	}
	for _, bad := range []NotifySettings{
		{Desktop: "loud", Push: NotifyAll, SoundName: "chime"},
		{Desktop: NotifyAll, Push: NotifyAll, SoundName: "air-horn"},
		{Desktop: NotifyAll, Push: NotifyAll, SoundName: "chime", Volume: 101},
		{Desktop: NotifyAll, Push: NotifyAll, SoundName: "chime", Keywords: "plain words"},
	} {
		if err := d.SetNotifySettings(u.ID, bad); !errors.Is(err, ErrBadProfile) {
			t.Errorf("%+v accepted: %v", bad, err)
		}
	}

	if err := d.SetChannelNotify(u.ID, GeneralID, "loud"); !errors.Is(err, ErrBadProfile) {
		t.Errorf("bad level: %v", err)
	}
	d.SetChannelNotify(u.ID, GeneralID, NotifyNothing)
	if m, _ := d.ChannelNotify(u.ID); m[GeneralID] != NotifyNothing {
		t.Fatalf("override = %v", m)
	}
	d.SetChannelNotify(u.ID, GeneralID, "default")
	if m, _ := d.ChannelNotify(u.ID); len(m) != 0 {
		t.Fatalf("after default = %v", m)
	}
}

func TestPushSubscriptionsAndTargets(t *testing.T) {
	d := openTest(t)
	a := mkUser(t, d, "alice")
	b := mkUser(t, d, "bob")
	c := mkUser(t, d, "carol")
	ta, _ := d.CreateSession(a.ID)
	tb, _ := d.CreateSession(b.ID)
	tc, _ := d.CreateSession(c.ID)
	d.SavePushSubscription(a.ID, ta, "https://push.example/a", "pa", "aa")
	d.SavePushSubscription(b.ID, tb, "https://push.example/b", "pb", "ab")
	d.SavePushSubscription(c.ID, tc, "https://push.example/c", "pc", "ac")

	general, _ := d.GetChannel(GeneralID)
	names := func(ts []PushTarget) string {
		s := ""
		for _, t := range ts {
			s += fmt.Sprintf("%s:%s ", t.Endpoint[len(t.Endpoint)-1:], t.Level)
		}
		return s
	}
	got, err := d.PushTargets(general, a.ID)
	if err != nil || names(got) != "b:mentions c:mentions " {
		t.Fatalf("public channel = %q, %v (the author gets nothing)", names(got), err)
	}

	// Levels: the account's push level, a channel override on top.
	st := DefaultNotifySettings()
	st.Push = NotifyNothing
	d.SetNotifySettings(b.ID, st)
	d.SetChannelNotify(c.ID, GeneralID, NotifyAll)
	if got, _ = d.PushTargets(general, a.ID); names(got) != "c:all " {
		t.Fatalf("with levels = %q", names(got))
	}
	d.SetChannelNotify(b.ID, GeneralID, NotifyMentions) // overrides "nothing"
	if got, _ = d.PushTargets(general, a.ID); names(got) != "b:mentions c:all " {
		t.Fatalf("override over nothing = %q", names(got))
	}

	// Private: members only.
	priv, err := d.CreateChannel(NewChannel{Name: "sec", Kind: KindPrivate, Members: []int64{b.ID}}, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ = d.PushTargets(priv, a.ID); len(got) != 0 {
		t.Fatalf("private, bob's push is off = %q", names(got))
	}
	d.SetNotifySettings(b.ID, DefaultNotifySettings())
	if got, _ = d.PushTargets(priv, a.ID); names(got) != "b:mentions " {
		t.Fatalf("private = %q (members only)", names(got))
	}

	// Moving a subscription to another user/session, and the session's end.
	tb2, _ := d.CreateSession(b.ID)
	d.SavePushSubscription(b.ID, tb2, "https://push.example/c", "pc2", "ac2")          // carol's browser, now bob
	if got, _ = d.PushTargets(general, a.ID); names(got) != "b:mentions c:mentions " { // endpoint /c now delivers to bob, at bob's level
		t.Fatalf("moved = %q", names(got))
	}
	d.DeleteSession(tb2)
	if got, _ = d.PushTargets(general, a.ID); names(got) != "b:mentions " {
		t.Fatalf("after logout = %q (the session's subscription goes with it)", names(got))
	}
	d.DeletePushSubscription(a.ID, "https://push.example/b") // not alice's: no effect
	if got, _ = d.PushTargets(general, a.ID); len(got) != 1 {
		t.Fatal("deleted another user's subscription")
	}
	d.DropPushSubscription(got[0].ID)
	if got, _ = d.PushTargets(general, a.ID); len(got) != 0 {
		t.Fatalf("after drop = %q", names(got))
	}

	// At most maxPushPerUser per user, the newest kept.
	for i := 0; i < maxPushPerUser+3; i++ {
		d.SavePushSubscription(c.ID, tc, fmt.Sprintf("https://push.example/c%d", i), "p", "a")
	}
	var n int
	d.sql.QueryRow(`SELECT COUNT(*) FROM push_subscriptions WHERE user_id = ?`, c.ID).Scan(&n)
	if n != maxPushPerUser {
		t.Fatalf("kept %d subscriptions", n)
	}
	var oldest int
	d.sql.QueryRow(`SELECT COUNT(*) FROM push_subscriptions WHERE endpoint = 'https://push.example/c0'`).Scan(&oldest)
	if oldest != 0 {
		t.Fatal("the oldest subscription should have gone")
	}
}

func TestIsReadAndKeyOwner(t *testing.T) {
	d := openTest(t)
	a := mkUser(t, d, "alice")
	b := mkUser(t, d, "bob")
	root, _ := d.AddMessage(GeneralID, 0, a.ID, "root")
	reply, _ := d.AddMessage(GeneralID, root.ID, a.ID, "reply")
	if r, _ := d.IsRead(b.ID, GeneralID, root.ID, 0); r {
		t.Fatal("unread root reported read")
	}
	d.MarkRead(b.ID, GeneralID, root.ID)
	if r, _ := d.IsRead(b.ID, GeneralID, root.ID, 0); !r {
		t.Fatal("read root reported unread")
	}
	if r, _ := d.IsRead(b.ID, GeneralID, reply.ID, root.ID); r {
		t.Fatal("unread reply reported read")
	}
	d.MarkThreadRead(b.ID, root.ID, reply.ID)
	if r, _ := d.IsRead(b.ID, GeneralID, reply.ID, root.ID); !r {
		t.Fatal("read reply reported unread")
	}

	kid, _ := d.CurrentKeyID(a.ID)
	k, name, err := d.IdentityKeyOwner(kid)
	if err != nil || name != "alice" || k.ID != kid || k.DH == "" {
		t.Fatalf("owner = %+v %q %v", k, name, err)
	}
	if _, _, err := d.IdentityKeyOwner(9999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown key: %v", err)
	}
}
