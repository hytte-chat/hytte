package db

import (
	"errors"
	"testing"
	"time"
)

func TestPollsSingleMultiAnonymousAndClose(t *testing.T) {
	d := openTest(t)
	alice := mkUser(t, d, "alice")
	bob := mkUser(t, d, "bob")

	// Single-choice anonymous poll.
	m1, err := d.AddMessage(GeneralID, 0, alice.ID, "E2:poll1")
	if err != nil {
		t.Fatal(err)
	}
	if err := d.CreatePoll(m1.ID, GeneralID, false, true, 0); err != nil {
		t.Fatal(err)
	}

	// Alice votes tagA, then switches to tagB -> single choice replaces tagA.
	st, err := d.TogglePollVote(m1.ID, "tagA", alice.ID)
	if err != nil || st.TotalVoters != 1 || st.Votes["tagA"].Count != 1 {
		t.Fatalf("alice vote tagA: %+v err=%v", st, err)
	}
	if len(st.Votes["tagA"].Users) != 0 {
		t.Fatalf("anonymous poll leaked voter names: %v", st.Votes["tagA"].Users)
	}
	if len(st.MyTags) != 1 || st.MyTags[0] != "tagA" {
		t.Fatalf("expected MyTags=[tagA], got %v", st.MyTags)
	}

	st, err = d.TogglePollVote(m1.ID, "tagB", alice.ID)
	if err != nil || st.TotalVoters != 1 || st.Votes["tagA"] != nil || st.Votes["tagB"].Count != 1 {
		t.Fatalf("alice switch to tagB: %+v err=%v", st, err)
	}

	// Broadcast view (viewerID=0) has no MyTags and no Users.
	pub, err := d.GetPoll(m1.ID, 0)
	if err != nil || len(pub.MyTags) != 0 || len(pub.Votes["tagB"].Users) != 0 {
		t.Fatalf("anonymous broadcast view: %+v err=%v", pub, err)
	}

	// Bob votes tagB, then toggles tagB off.
	st, err = d.TogglePollVote(m1.ID, "tagB", bob.ID)
	if err != nil || st.TotalVoters != 2 || st.Votes["tagB"].Count != 2 {
		t.Fatalf("bob vote tagB: %+v err=%v", st, err)
	}
	st, err = d.TogglePollVote(m1.ID, "tagB", bob.ID)
	if err != nil || st.TotalVoters != 1 || st.Votes["tagB"].Count != 1 {
		t.Fatalf("bob unvote tagB: %+v err=%v", st, err)
	}

	// Closing poll prevents further votes.
	if _, err := d.ClosePoll(m1.ID, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := d.TogglePollVote(m1.ID, "tagA", bob.ID); !errors.Is(err, ErrPollClosed) {
		t.Fatalf("vote after close: got %v, want ErrPollClosed", err)
	}

	// Multi-choice non-anonymous poll.
	m2, err := d.AddMessage(GeneralID, 0, alice.ID, "E2:poll2")
	if err != nil {
		t.Fatal(err)
	}
	if err := d.CreatePoll(m2.ID, GeneralID, true, false, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := d.TogglePollVote(m2.ID, "tag1", alice.ID); err != nil {
		t.Fatal(err)
	}
	st2, err := d.TogglePollVote(m2.ID, "tag2", alice.ID)
	if err != nil || st2.TotalVoters != 1 || st2.Votes["tag1"].Count != 1 || st2.Votes["tag2"].Count != 1 {
		t.Fatalf("multi vote: %+v err=%v", st2, err)
	}
	if len(st2.Votes["tag1"].Users) != 1 || st2.Votes["tag1"].Users[0] != "alice" {
		t.Fatalf("non-anonymous users = %v", st2.Votes["tag1"].Users)
	}

	// FillPolls populates polls on a slice of messages.
	msgs := []Message{m1, m2}
	if err := d.FillPolls(alice.ID, msgs); err != nil {
		t.Fatal(err)
	}
	if msgs[0].Poll == nil || msgs[1].Poll == nil || len(msgs[1].Poll.MyTags) != 2 {
		t.Fatalf("FillPolls unexpected: %+v %+v", msgs[0].Poll, msgs[1].Poll)
	}
}

func TestUserStatusAndExpiry(t *testing.T) {
	d := openTest(t)
	alice := mkUser(t, d, "alice")

	// Set status with bidi control character stripped.
	future := time.Now().Add(time.Hour).UnixMilli()
	st, err := d.SetUserStatus(alice.ID, "🎯", "Focus\u202E mode", future)
	if err != nil {
		t.Fatal(err)
	}
	if st.Emoji != "🎯" || st.Text != "Focus mode" || st.ExpiresAt != future {
		t.Fatalf("unexpected status: %+v", st)
	}
	u, err := d.User(alice.ID)
	if err != nil || u.StatusEmoji != "🎯" || u.StatusText != "Focus mode" {
		t.Fatalf("User() status = %+v, err=%v", u, err)
	}

	// Expired status is omitted by Users().
	past := time.Now().Add(-time.Minute).UnixMilli()
	if _, err := d.SetUserStatus(alice.ID, "📅", "Old meeting", past); err != nil {
		t.Fatal(err)
	}
	u, err = d.User(alice.ID)
	if err != nil || u.StatusEmoji != "" || u.StatusText != "" || u.StatusExpiresAt != 0 {
		t.Fatalf("expired status should be hidden: %+v", u)
	}

	// Custom emoji shortcode up to 34 chars (:name:) is accepted.
	stCustom, err := d.SetUserStatus(alice.ID, ":party_parrot_extra_long_name:", "Shipping", 0)
	if err != nil || stCustom.Emoji != ":party_parrot_extra_long_name:" {
		t.Fatalf("custom emoji status = %+v, err=%v", stCustom, err)
	}
}

func TestDNDAndQuietHoursSuppression(t *testing.T) {
	// DND snooze.
	now := time.Date(2026, 12, 16, 14, 0, 0, 0, time.UTC)
	ns := DefaultNotifySettings()
	ns.DNDUntil = now.Add(30 * time.Minute).UnixMilli()
	if !ns.MutedAt(now) {
		t.Fatal("expected DND to mute at now")
	}
	if ns.MutedAt(now.Add(31 * time.Minute)) {
		t.Fatal("expected DND to end after 31m")
	}

	// Overnight quiet hours (22:00 -> 08:00 Europe/Berlin, UTC+1 in December).
	ns.DNDUntil = 0
	ns.QuietHours = &QuietHours{Enabled: true, Start: "22:00", End: "08:00", TZ: "Europe/Berlin"}
	if err := ns.Check(); err != nil {
		t.Fatalf("Check failed: %v", err)
	}
	// 21:30 UTC == 22:30 Berlin -> muted.
	if !ns.MutedAt(time.Date(2026, 12, 16, 21, 30, 0, 0, time.UTC)) {
		t.Fatal("expected 22:30 Berlin to be muted")
	}
	// 06:30 UTC == 07:30 Berlin -> muted.
	if !ns.MutedAt(time.Date(2026, 12, 16, 6, 30, 0, 0, time.UTC)) {
		t.Fatal("expected 07:30 Berlin to be muted")
	}
	// 08:00 UTC == 09:00 Berlin -> not muted.
	if ns.MutedAt(time.Date(2026, 12, 16, 8, 0, 0, 0, time.UTC)) {
		t.Fatal("expected 09:00 Berlin not to be muted")
	}

	// PushTargets skips users whose DND is active.
	d := openTest(t)
	alice := mkUser(t, d, "alice")
	bob := mkUser(t, d, "bob")
	tok, err := d.CreateSession(bob.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.SavePushSubscription(bob.ID, tok, "https://fcm.googleapis.com/sub/1", "p256", "auth"); err != nil {
		t.Fatal(err)
	}
	gen, err := d.GetChannel(GeneralID)
	if err != nil {
		t.Fatal(err)
	}
	targets, err := d.PushTargets(gen, alice.ID)
	if err != nil || len(targets) != 1 {
		t.Fatalf("expected 1 push target before DND, got %d err=%v", len(targets), err)
	}
	muted := DefaultNotifySettings()
	muted.DNDUntil = time.Now().Add(time.Hour).UnixMilli()
	if err := d.SetNotifySettings(bob.ID, muted); err != nil {
		t.Fatal(err)
	}
	targets, err = d.PushTargets(gen, alice.ID)
	if err != nil || len(targets) != 0 {
		t.Fatalf("expected 0 push targets during DND, got %d err=%v", len(targets), err)
	}
}

func TestCustomEmojiDB(t *testing.T) {
	d := openTest(t)
	alice := mkUser(t, d, "alice")

	if ValidEmojiName("a") || ValidEmojiName("bad name") || ValidEmojiName("Upper") {
		t.Fatal("invalid emoji names accepted")
	}
	if !ValidEmojiName("party_parrot") || !ValidEmojiName("ship-it") {
		t.Fatal("valid emoji names rejected")
	}

	em, err := d.AddCustomEmoji("party_parrot", "image/gif", "0123456789abcdef0123456789abcdef.gif", alice.ID)
	if err != nil || em.Name != "party_parrot" || em.URL != "/emoji/party_parrot" || em.CreatedBy != "alice" {
		t.Fatalf("AddCustomEmoji = %+v, err=%v", em, err)
	}
	if _, err := d.AddCustomEmoji("PARTY_PARROT", "image/png", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa.png", alice.ID); !errors.Is(err, ErrEmojiExists) {
		t.Fatalf("duplicate emoji: got %v, want ErrEmojiExists", err)
	}
	list, err := d.ListCustomEmoji()
	if err != nil || len(list) != 1 {
		t.Fatalf("ListCustomEmoji len=%d err=%v", len(list), err)
	}
	fn, err := d.DeleteCustomEmoji("party_parrot")
	if err != nil || fn != "0123456789abcdef0123456789abcdef.gif" {
		t.Fatalf("DeleteCustomEmoji = %q err=%v", fn, err)
	}
	s, err := d.Settings()
	if err != nil || s.CustomEmoji != "admins" {
		t.Fatalf("default CustomEmoji setting = %q err=%v", s.CustomEmoji, err)
	}
}
