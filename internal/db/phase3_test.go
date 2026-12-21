package db

import (
	"errors"
	"testing"
	"time"
)

func TestPhase3Sessions(t *testing.T) {
	d := openTest(t)
	alice := mkUser(t, d, "alice")
	bob := mkUser(t, d, "bob")

	tok1, err := d.CreateSessionWithMeta(alice.ID, "Mozilla/5.0 (Macintosh; Intel Mac OS X) Chrome/125.0")
	if err != nil {
		t.Fatal(err)
	}
	tok2, err := d.CreateSessionWithMeta(alice.ID, "Mozilla/5.0 (iPhone) Safari/605.1")
	if err != nil {
		t.Fatal(err)
	}
	if err := d.SavePushSubscription(alice.ID, tok2, "https://push.example.com/sub1", "k1", "a1"); err != nil {
		t.Fatal(err)
	}

	list, err := d.ListSessions(alice.ID, tok1)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 {
		t.Fatalf("len(sessions) = %d, want 2", len(list))
	}
	var otherID string
	sawCurrent, sawPush := false, false
	for _, si := range list {
		if si.Current {
			sawCurrent = true
		} else {
			otherID = si.ID
		}
		if si.HasPush {
			sawPush = true
		}
	}
	if !sawCurrent || !sawPush || otherID == "" {
		t.Fatalf("unexpected sessions: %+v", list)
	}

	// Bob cannot revoke Alice's session.
	if _, err := d.RevokeSession(bob.ID, otherID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("bob revoke = %v, want ErrNotFound", err)
	}
	// Alice revokes her other device.
	hash, err := d.RevokeSession(alice.ID, otherID)
	if err != nil || hash != TokenHash(tok2) {
		t.Fatalf("RevokeSession = (%q, %v), want hash %q", hash, err, TokenHash(tok2))
	}
	if _, err := d.ValidateSession(tok2); !errors.Is(err, ErrNotFound) {
		t.Fatalf("revoked session still valid: %v", err)
	}
	if _, err := d.ValidateSession(tok1); err != nil {
		t.Fatalf("current session broken: %v", err)
	}
}

func TestPhase3OIDCIdentities(t *testing.T) {
	d := openTest(t)

	const iss = "https://idp.example.com/realms/team"
	u1, err := d.CreateOIDCUser("Alice.Nord", "alice@example.com", "Alice Nord", true, false, iss, "sub-1")
	if err != nil {
		t.Fatal(err)
	}
	if u1.Username != "alice_nord" {
		t.Fatalf("sanitized username = %q, want alice_nord", u1.Username)
	}
	// First user becomes owner & admin.
	if ok, _ := d.IsOwner(u1.ID); !ok {
		t.Fatal("first OIDC user should be owner")
	}
	if needs, err := d.UserNeedsKeys(u1.ID); err != nil || !needs {
		t.Fatalf("UserNeedsKeys = (%v, %v), want (true, nil)", needs, err)
	}
	// Cannot unlink only sign-in method when auth_hash is empty.
	if err := d.UnlinkOIDC(u1.ID, iss, "sub-1"); !errors.Is(err, ErrCannotUnlinkOnly) {
		t.Fatalf("UnlinkOIDC without password = %v, want ErrCannotUnlinkOnly", err)
	}

	// Complete E2E key setup.
	if kid, err := d.CompleteOIDCKeys(u1.ID, account(11)); err != nil || kid == 0 {
		t.Fatalf("CompleteOIDCKeys = (%d, %v)", kid, err)
	}
	if needs, err := d.UserNeedsKeys(u1.ID); err != nil || needs {
		t.Fatalf("UserNeedsKeys after setup = (%v, %v), want (false, nil)", needs, err)
	}

	// Lookup works.
	found, err := d.FindOIDCUser(iss, "sub-1")
	if err != nil || found.ID != u1.ID {
		t.Fatalf("FindOIDCUser = (%+v, %v)", found, err)
	}

	// Second user cannot steal sub-1.
	u2 := mkUser(t, d, "bob")
	if err := d.LinkOIDC(iss, "sub-1", u2.ID, "bob@example.com"); !errors.Is(err, ErrOIDCAlreadyLinked) {
		t.Fatalf("duplicate LinkOIDC = %v, want ErrOIDCAlreadyLinked", err)
	}
	// Now that u1 has a password/auth_hash, unlinking succeeds.
	if err := d.UnlinkOIDC(u1.ID, iss, "sub-1"); err != nil {
		t.Fatalf("UnlinkOIDC after key setup: %v", err)
	}
	if has, _ := d.UserHasOIDC(u1.ID); has {
		t.Fatal("expected UserHasOIDC=false after unlink")
	}

	// Deleting a user removes their OIDC identity link so the same (iss, sub) can re-provision.
	u3, err := d.CreateOIDCUser("carol", "carol@example.com", "Carol", true, false, iss, "sub-carol")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.DeleteUser(u3.ID); err != nil {
		t.Fatalf("DeleteUser: %v", err)
	}
	u3Again, err := d.CreateOIDCUser("carol", "carol@example.com", "Carol", true, false, iss, "sub-carol")
	if err != nil || u3Again.ID == u3.ID {
		t.Fatalf("re-provision after DeleteUser = (%+v, %v)", u3Again, err)
	}
}

// L-13: pins no longer keep messages past the channel retention, and
// reports keep no copy of expired messages.
func TestPhase3RetentionIncludesPins(t *testing.T) {
	d := openTest(t)
	alice := mkUser(t, d, "alice")

	ch, err := d.CreateChannel(NewChannel{Name: "ephemeral", Kind: KindChannel}, alice.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.SetChannelRetention(ch.ID, 60); !errors.Is(err, ErrBadRetention) {
		t.Fatalf("short retention = %v, want ErrBadRetention", err)
	}
	if err := d.SetChannelRetention(ch.ID, 3600); err != nil {
		t.Fatalf("SetChannelRetention: %v", err)
	}

	oldMsg, err := d.AddMessage(ch.ID, 0, alice.ID, "E2:old")
	if err != nil {
		t.Fatal(err)
	}
	pinnedOld, err := d.AddMessage(ch.ID, 0, alice.ID, "E2:pinned")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := d.PinMessage(ch.ID, pinnedOld.ID, alice.ID); err != nil {
		t.Fatal(err)
	}
	freshMsg, err := d.AddMessage(ch.ID, 0, alice.ID, "E2:fresh")
	if err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	oldMs := now.Add(-2 * time.Hour).UnixMilli()
	oldSec := now.Add(-2 * time.Hour).Unix()
	if _, err := d.sql.Exec(`UPDATE messages SET created_at = ? WHERE id IN (?, ?)`, oldMs, oldMsg.ID, pinnedOld.ID); err != nil {
		t.Fatal(err)
	}
	if err := d.RecordUpload("oldfile1234567890abcdef1234567890", alice.ID, ch.ID, 2048); err != nil {
		t.Fatal(err)
	}
	if _, err := d.sql.Exec(`UPDATE uploads SET created_at = ? WHERE name = ?`, oldSec, "oldfile1234567890abcdef1234567890"); err != nil {
		t.Fatal(err)
	}

	openRep, err := d.AddReport("alice", oldMsg, ch, "spam", "old text")
	if err != nil {
		t.Fatal(err)
	}
	doneRep, err := d.AddReport("alice", pinnedOld, ch, "spam", "pinned text")
	if err != nil {
		t.Fatal(err)
	}
	pruned, err := d.PruneExpiredMessages(now)
	if err != nil {
		t.Fatal(err)
	}
	if len(pruned) != 1 || pruned[0].DeletedMsgs != 2 || len(pruned[0].DeletedUploads) != 1 {
		t.Fatalf("unexpected pruned result: %+v", pruned)
	}
	if _, err := d.GetMessage(oldMsg.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("old unpinned msg should be deleted, err=%v", err)
	}
	if _, err := d.GetMessage(pinnedOld.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("pinned old msg survived retention: %v", err)
	}
	if n, _ := d.PinCount(ch.ID); n != 0 {
		t.Fatalf("pins left: %d", n)
	}
	if r, _ := d.GetReport(openRep.ID); r.Envelope != "" || r.Content != "old text" {
		t.Fatalf("open report = %+v, want envelope scrubbed, text kept", r)
	}
	_ = doneRep
	if _, err := d.GetMessage(freshMsg.ID); err != nil {
		t.Fatalf("fresh msg should survive: %v", err)
	}
}

func TestPhase3InviteLinksAndStorageStats(t *testing.T) {
	d := openTest(t)
	admin := mkUser(t, d, "admin")

	inv, tok, err := d.CreateInviteLink("Design team", 1, time.Hour, admin.ID)
	if err != nil || tok == "" {
		t.Fatalf("CreateInviteLink = (%+v, %q, %v)", inv, tok, err)
	}
	if got, err := d.ValidateInviteToken(tok); err != nil || got.Label != "Design team" {
		t.Fatalf("ValidateInviteToken = (%+v, %v)", got, err)
	}
	bob, err := d.RegisterWithInvite(tok, "bob", account(41))
	if err != nil || bob.Username != "bob" {
		t.Fatalf("RegisterWithInvite = (%+v, %v)", bob, err)
	}
	// Second use exceeds max_uses=1.
	if _, err := d.RegisterWithInvite(tok, "carol", account(51)); !errors.Is(err, ErrBadInvite) {
		t.Fatalf("second invite use = %v, want ErrBadInvite", err)
	}

	// Revocation blocks an unlimited invite.
	inv2, tok2, err := d.CreateInviteLink("Unlimited", 0, 0, admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.RevokeInviteLink(inv2.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := d.ValidateInviteToken(tok2); !errors.Is(err, ErrBadInvite) {
		t.Fatalf("revoked invite validate = %v, want ErrBadInvite", err)
	}

	// Storage stats + PruneOldUploads.
	ch, err := d.CreateChannel(NewChannel{Name: "files", Kind: KindChannel}, admin.ID)
	if err != nil {
		t.Fatal(err)
	}
	_ = d.RecordUpload("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", admin.ID, ch.ID, 4096)
	_ = d.RecordUpload("bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", bob.ID, ch.ID, 1024)
	if _, err := d.sql.Exec(`UPDATE uploads SET created_at = ? WHERE name = ?`, time.Now().Add(-40*24*time.Hour).Unix(), "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"); err != nil {
		t.Fatal(err)
	}

	stats, err := d.StorageStats()
	if err != nil {
		t.Fatal(err)
	}
	if stats.TotalFiles != 2 || stats.TotalBytes != 5120 || len(stats.ByUser) != 2 || len(stats.ByChannel) != 1 {
		t.Fatalf("unexpected StorageStats: %+v", stats)
	}
	names, err := d.AllUploadNames()
	if err != nil || len(names) != 2 {
		t.Fatalf("AllUploadNames = (%v, %v)", names, err)
	}
	prunedNames, err := d.PruneOldUploads(time.Now().Add(-30 * 24 * time.Hour).Unix())
	if err != nil || len(prunedNames) != 1 || prunedNames[0] != "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb" {
		t.Fatalf("PruneOldUploads = (%v, %v)", prunedNames, err)
	}
}

// L-13: resolving scrubs the reported text; resolved reports expire.
func TestResolvedReportsScrubbedAndPruned(t *testing.T) {
	d := openTest(t)
	alice := mkUser(t, d, "alice")
	ch, err := d.CreateChannel(NewChannel{Name: "r", Kind: KindChannel}, alice.ID)
	if err != nil {
		t.Fatal(err)
	}
	m, _ := d.AddMessage(ch.ID, 0, alice.ID, "E2:x")
	rep, err := d.AddReport("alice", m, ch, "spam", "secret words")
	if err != nil {
		t.Fatal(err)
	}
	if err := d.ResolveReport(rep.ID, "admin", "dismissed"); err != nil {
		t.Fatal(err)
	}
	r, _ := d.GetReport(rep.ID)
	if r.Content != "" || r.Envelope != "" || r.Resolution != "dismissed" || r.Reason != "spam" {
		t.Fatalf("resolved report = %+v", r)
	}
	if n, _ := d.PruneResolvedReports(time.Now(), ResolvedReportTTL); n != 0 {
		t.Fatalf("fresh resolved report pruned")
	}
	if n, _ := d.PruneResolvedReports(time.Now().Add(ResolvedReportTTL+time.Hour), ResolvedReportTTL); n != 1 {
		t.Fatalf("old resolved report not pruned: %d", n)
	}
}
