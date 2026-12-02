package db

import (
	"database/sql"
	"errors"
	"path/filepath"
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

func TestUsers(t *testing.T) {
	d := openTest(t)
	u, err := d.CreateUser("Alice", "password1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.CreateUser("alice", "password1"); !errors.Is(err, ErrUserExists) {
		t.Errorf("case-insensitive duplicate: got %v", err)
	}
	if _, err := d.CreateUser("bad name", "password1"); !errors.Is(err, ErrInvalidUsername) {
		t.Errorf("invalid username: got %v", err)
	}
	if _, err := d.CreateUser("bob", "short"); !errors.Is(err, ErrWeakPassword) {
		t.Errorf("weak password: got %v", err)
	}
	if got, err := d.AuthenticateUser("ALICE", "password1"); err != nil || got.Username != "Alice" {
		t.Errorf("auth = %+v, %v", got, err)
	}
	if _, err := d.AuthenticateUser("alice", "nope"); !errors.Is(err, ErrBadCredentials) {
		t.Errorf("wrong password: got %v", err)
	}
	if _, err := d.AuthenticateUser("ghost", "password1"); !errors.Is(err, ErrBadCredentials) {
		t.Errorf("unknown user: got %v", err)
	}
	if err := d.ChangePassword(u.ID, "nope", "password2"); !errors.Is(err, ErrBadCredentials) {
		t.Errorf("change with wrong old: got %v", err)
	}
	if err := d.ChangePassword(u.ID, "password1", "password2"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.AuthenticateUser("alice", "password2"); err != nil {
		t.Errorf("auth with new password: %v", err)
	}
}

func TestSessions(t *testing.T) {
	d := openTest(t)
	u, _ := d.CreateUser("alice", "password1")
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
	a, _ := d.CreateUser("alice", "password1")
	b, _ := d.CreateUser("bob", "password1")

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

	d.ToggleReaction(m.ID, "👍", a.ID)
	m, _ = d.ToggleReaction(m.ID, "👍", b.ID)
	if got := m.Reactions["👍"]; len(got) != 2 || got[0] != "alice" || got[1] != "bob" {
		t.Errorf("reactions = %v", m.Reactions)
	}
	m, _ = d.ToggleReaction(m.ID, "👍", a.ID)
	if got := m.Reactions["👍"]; len(got) != 1 || got[0] != "bob" {
		t.Errorf("after toggle off = %v", m.Reactions)
	}
	if _, err := d.ToggleReaction(999, "👍", a.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("react to missing message: %v", err)
	}

	m2, _ := d.AddMessage(GeneralID, 0, b.ID, "second")
	all, more, _ := d.History(GeneralID, 0, 0, 50)
	if more || len(all) != 2 || all[0].Reactions["👍"][0] != "bob" || all[1].Author != "bob" {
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
	a, _ := d.CreateUser("alice", "password1")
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
	a, _ := d.CreateUser("alice", "password1")
	b, _ := d.CreateUser("bob", "password1")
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
	d.ToggleReaction(r1.ID, "👍", a.ID)
	if _, err := d.DeleteMessage(root.ID, a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := d.GetMessage(r1.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("reply survived root deletion: %v", err)
	}
}

func TestChannels(t *testing.T) {
	d := openTest(t)
	a, _ := d.CreateUser("alice", "password1")
	b, _ := d.CreateUser("bob", "password1")
	c, _ := d.CreateUser("carol", "password1")

	if _, err := d.CreateChannel(NewChannel{Name: "Bad Name", Kind: KindChannel}, a.ID); !errors.Is(err, ErrInvalidChannelName) {
		t.Errorf("bad name: %v", err)
	}
	if _, err := d.CreateChannel(NewChannel{Name: "general", Kind: KindChannel}, a.ID); !errors.Is(err, ErrChannelExists) {
		t.Errorf("duplicate: %v", err)
	}
	if _, err := d.CreateChannel(NewChannel{Name: "sec", Kind: KindChannel, E2E: true, Salt: "short", Check: "ENC:x"}, a.ID); !errors.Is(err, ErrBadE2E) {
		t.Errorf("e2e without proper salt: %v", err)
	}
	salt := "AAAAAAAAAAAAAAAAAAAAAA=="
	sec, err := d.CreateChannel(NewChannel{Name: "secret", Kind: KindPrivate, E2E: true, Salt: salt, Check: "ENC:abc", Members: []int64{b.ID}}, a.ID)
	if err != nil || !sec.E2E || sec.Salt != salt || len(sec.Members) != 2 {
		t.Fatalf("private = %+v, %v", sec, err)
	}
	if !sec.HasMember(b.ID) || sec.HasMember(c.ID) {
		t.Errorf("membership: %v", sec.Members)
	}
	if err := d.SetCheck(sec.ID, "ENC:other"); !errors.Is(err, ErrNotFound) {
		t.Errorf("check replaced: %v", err)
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
	dm, created, err := d.OpenDM([]int64{a.ID, b.ID}, false, "", "")
	if err != nil || !created || dm.Kind != KindDM {
		t.Fatalf("dm = %+v %v %v", dm, created, err)
	}
	again, created, _ := d.OpenDM([]int64{b.ID, a.ID}, true, salt, "ENC:x")
	if created || again.ID != dm.ID || again.E2E {
		t.Errorf("dm reopened = %+v created=%v", again, created)
	}
	grp, _, err := d.OpenDM([]int64{a.ID, b.ID, c.ID}, false, "", "")
	if err != nil || grp.Kind != KindGroup || len(grp.Members) != 3 {
		t.Errorf("group = %+v %v", grp, err)
	}
	if _, _, err := d.OpenDM([]int64{a.ID}, false, "", ""); !errors.Is(err, ErrGroupSize) {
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
	e, _ := d.CreateUser("erin", "password1")
	if n := unread(e.ID); n != 0 {
		t.Errorf("new user unread = %d", n)
	}
}

func TestEnsureGeneral(t *testing.T) {
	d := openTest(t)
	a, _ := d.CreateUser("alice", "password1")
	if err := d.EnsureGeneral(true); err != nil {
		t.Fatal(err)
	}
	g, _ := d.GetChannel(GeneralID)
	if !g.E2E || g.Salt == "" || g.Check != "" {
		t.Fatalf("general after enabling = %+v", g)
	}
	if err := d.SetCheck(GeneralID, "ENC:check"); err != nil {
		t.Fatal(err)
	}
	d.AddMessage(GeneralID, 0, a.ID, "ENC:msg")
	// With history, the setting no longer changes.
	d.EnsureGeneral(false)
	if g, _ = d.GetChannel(GeneralID); !g.E2E {
		t.Error("general with history was switched off")
	}
}

// An existing v1 database (one shared room) upgrades into #general.
func TestMigrateFromV1(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v1.db")
	raw, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		migrations[0],
		`PRAGMA user_version = 1`,
		`INSERT INTO users (username, password_hash, created_at) VALUES ('alice', 'x', 0), ('bob', 'x', 0)`,
		`INSERT INTO messages (user_id, content, time) VALUES (1, 'ENC:old', 'Mon Jan  5 10:00:00 2026'), (2, 'ENC:older', 'garbage')`,
	} {
		if _, err := raw.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	raw.Close()

	d, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	g, err := d.GetChannel(GeneralID)
	if err != nil || g.Name != "general" || !g.E2E || g.Salt != "" {
		t.Fatalf("general = %+v, %v (legacy E2E keeps the fixed salt)", g, err)
	}
	msgs, _, _ := d.History(GeneralID, 0, 0, 50)
	if len(msgs) != 2 || msgs[0].TS == 0 {
		t.Fatalf("migrated messages = %+v", msgs)
	}
	cs, _ := d.ChannelsFor(2)
	if cs[0].Unread != 0 {
		t.Errorf("existing user has %d unread after migration", cs[0].Unread)
	}
}

func TestThreadReads(t *testing.T) {
	d := openTest(t)
	a, _ := d.CreateUser("alice", "password1")
	b, _ := d.CreateUser("bob", "password1")
	c, _ := d.CreateUser("carol", "password1")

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

	// FollowChannel re-follows carol even if she had unfollowed.
	d.SetFollow(root.ID, c.ID, false)
	if err := d.FollowChannel(root.ID, GeneralID, b.ID); err != nil {
		t.Fatal(err)
	}
	r2, _ := d.AddMessage(GeneralID, root.ID, b.ID, "ping @channel")
	csC, _ = d.ChannelsFor(c.ID)
	if csC[0].ThreadUnread != 2 || r2.ID == 0 {
		t.Errorf("carol ThreadUnread after FollowChannel = %d, want 2", csC[0].ThreadUnread)
	}
}
