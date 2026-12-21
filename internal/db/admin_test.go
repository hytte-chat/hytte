package db

import (
	"errors"
	"strconv"
	"strings"
	"testing"
)

func TestAdminRoles(t *testing.T) {
	d := openTest(t)
	p, _, err := d.CreatePendingUser("pending")
	if err != nil {
		t.Fatal(err)
	}
	a := mkUser(t, d, "alice")
	b := mkUser(t, d, "bob")

	// D10.1: the first account is the admin (a pending one counts too: it
	// was created by whoever runs the server).
	for _, c := range []struct {
		id   int64
		want bool
	}{{p.ID, true}, {a.ID, false}, {b.ID, false}} {
		if got, _ := d.IsAdmin(c.id); got != c.want {
			t.Errorf("IsAdmin(%d) = %v, want %v", c.id, got, c.want)
		}
	}
	if err := d.SetAdmin(a.ID, true); err != nil {
		t.Fatal(err)
	}
	// The last active admin can't be demoted, disabled or deleted.
	if err := d.SetAdmin(p.ID, false); err != nil {
		t.Fatalf("demote with another admin: %v", err)
	}
	if err := d.SetAdmin(a.ID, false); !errors.Is(err, ErrLastAdmin) {
		t.Errorf("demote last admin: %v", err)
	}
	if err := d.SetDisabled(a.ID, true); !errors.Is(err, ErrLastAdmin) {
		t.Errorf("disable last admin: %v", err)
	}
	if _, err := d.DeleteUser(a.ID); !errors.Is(err, ErrLastAdmin) {
		t.Errorf("delete last admin: %v", err)
	}
	if ids, _ := d.AdminIDs(); len(ids) != 1 || ids[0] != a.ID {
		t.Errorf("AdminIDs = %v", ids)
	}
	if err := d.SetAdmin(999, true); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown user: %v", err)
	}
}

func TestDisable(t *testing.T) {
	d := openTest(t)
	mkUser(t, d, "admin")
	u := mkUser(t, d, "bob")
	acc := account(userSeed)
	tok, err := d.CreateSession(u.ID)
	if err != nil {
		t.Fatal(err)
	}
	setup, err := d.NewSetupToken(u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.SetDisabled(u.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := d.ValidateSession(tok); !errors.Is(err, ErrNotFound) {
		t.Errorf("session after disable: %v", err)
	}
	if _, err := d.AuthenticateUser("bob", acc.Auth); !errors.Is(err, ErrDisabled) {
		t.Errorf("login while disabled: %v", err)
	}
	if _, err := d.AuthenticateUser("bob", "wrong"); !errors.Is(err, ErrBadCredentials) {
		t.Errorf("wrong password while disabled must not reveal the state: %v", err)
	}
	if _, err := d.SetupInfo(setup); !errors.Is(err, ErrBadSetupToken) {
		t.Errorf("setup link of a disabled user: %v", err)
	}
	if err := d.SetDisabled(u.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := d.AuthenticateUser("bob", acc.Auth); err != nil {
		t.Errorf("login after enable: %v", err)
	}
}

func TestDeleteUser(t *testing.T) {
	d := openTest(t)
	a := mkUser(t, d, "alice")
	b := mkUser(t, d, "bob")
	c := mkUser(t, d, "carol")
	if _, err := d.CreateSession(b.ID); err != nil {
		t.Fatal(err)
	}

	pub, err := d.AddMessage(GeneralID, 0, b.ID, "hello")
	if err != nil {
		t.Fatal(err)
	}
	dm, _, err := d.OpenDM([]int64{a.ID, b.ID})
	if err != nil {
		t.Fatal(err)
	}
	priv, err := d.CreateChannel(NewChannel{Name: "team", Kind: KindPrivate, Members: []int64{b.ID, c.ID}}, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	// A channel with a key: losing a member makes the next key due.
	if _, err := d.sql.Exec(`UPDATE channels SET key_epoch = 1 WHERE id = ?`, priv.ID); err != nil {
		t.Fatal(err)
	}

	gone, err := d.DeleteUser(b.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gone.Name != "bob" || len(gone.Channels) != 1 || gone.Channels[0] != dm.ID || len(gone.Left) != 1 || gone.Left[0] != priv.ID {
		t.Errorf("DeleteUser = %+v", gone)
	}
	// D10.5: messages in shared conversations stay, by the tombstone.
	m, err := d.GetMessage(pub.ID)
	if err != nil || !strings.HasPrefix(m.Author, DeletedPrefix) {
		t.Errorf("message after delete = %+v, %v", m, err)
	}
	if _, err := d.GetChannel(dm.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("1:1 DM after delete: %v", err)
	}
	after, err := d.GetChannel(priv.ID)
	if err != nil || after.HasMember(b.ID) || !after.Rotate {
		t.Errorf("private channel after delete = %+v, %v", after, err)
	}
	if _, err := d.AuthenticateUser("bob", account(0).Auth); !errors.Is(err, ErrBadCredentials) {
		t.Errorf("login after delete: %v", err)
	}
	// The name is free again; the old identity still verifies old signatures.
	if _, err := d.CreateUser("bob", account(200)); err != nil {
		t.Errorf("name reuse: %v", err)
	}
	all, _ := d.Users()
	found := false
	for _, u := range all {
		if u.ID == b.ID {
			found = true
			if !u.Deleted || len(u.Keys) == 0 || u.Name != DeletedPrefix+strconv.FormatInt(b.ID, 10) {
				t.Errorf("tombstone = %+v", u)
			}
		}
	}
	if !found {
		t.Error("tombstone not listed")
	}
	list, _ := d.AdminUsers()
	for _, u := range list {
		if u.ID == b.ID {
			t.Error("deleted user in the admin list")
		}
	}
	if _, err := d.DeleteUser(b.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("delete twice: %v", err)
	}
}

func TestSettings(t *testing.T) {
	d := openTest(t)
	s, err := d.Settings()
	if err != nil {
		t.Fatal(err)
	}
	if s.Registration || s.RequireMFA || s.ChannelCreation != "everyone" || s.Broadcast != "everyone" {
		t.Errorf("defaults = %+v", s)
	}
	for _, kv := range [][2]string{{SettingRegistration, "on"}, {SettingRequireMFA, "on"}, {SettingChannelCreation, "admins"}, {SettingBroadcast, "admins"}} {
		if err := d.SetSetting(kv[0], kv[1]); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.SetSetting(SettingBroadcast, "nobody"); err == nil {
		t.Error("invalid value accepted")
	}
	if err := d.SetSetting("nope", "on"); err == nil {
		t.Error("unknown setting accepted")
	}
	s, _ = d.Settings()
	if !s.Registration || !s.RequireMFA || s.ChannelCreation != "admins" || s.Broadcast != "admins" {
		t.Errorf("after set = %+v", s)
	}
}

func TestAuditLog(t *testing.T) {
	d := openTest(t)
	for _, a := range []string{"disable", "enable", "promote"} {
		if err := d.Audit("alice", a, "bob", ""); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := d.sql.Exec(`INSERT INTO audit_log (ts, actor, action) VALUES (1, 'x', 'ancient')`); err != nil {
		t.Fatal(err)
	}
	d.Audit("alice", "delete", "bob", "")
	log, err := d.AuditLog(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(log) != 4 || log[0].Action != "delete" || log[3].Action != "disable" {
		t.Errorf("log = %+v", log)
	}
}

func TestReports(t *testing.T) {
	d := openTest(t)
	a := mkUser(t, d, "alice")
	b := mkUser(t, d, "bob")
	m, err := d.AddMessage(GeneralID, 0, b.ID, "E2:…")
	if err != nil {
		t.Fatal(err)
	}
	ch, _ := d.GetChannel(GeneralID)
	if _, err := d.AddReport("alice", m, ch, "  ", "text"); !errors.Is(err, ErrBadReport) {
		t.Errorf("empty reason: %v", err)
	}
	r, err := d.AddReport("alice", m, ch, "spam", "buy now")
	if err != nil || r.Author != "bob" || r.ChannelName != "general" {
		t.Fatalf("report = %+v, %v", r, err)
	}
	dm, _, _ := d.OpenDM([]int64{a.ID, b.ID})
	dmMsg, _ := d.AddMessage(dm.ID, 0, b.ID, "E2:…")
	r2, err := d.AddReport("alice", dmMsg, dm, "rude", "…")
	if err != nil || r2.ChannelName != "(direct message)" {
		t.Errorf("dm report = %+v, %v", r2, err)
	}
	if n, _ := d.OpenReportCount(); n != 2 {
		t.Errorf("open = %d", n)
	}

	if _, err := d.RemoveMessage(m.ID); err != nil {
		t.Fatal(err)
	}
	if err := d.ResolveReport(r.ID, "alice", "removed"); err != nil {
		t.Fatal(err)
	}
	if err := d.ResolveReport(r.ID, "alice", "dismissed"); !errors.Is(err, ErrNotFound) {
		t.Errorf("resolve twice: %v", err)
	}
	got, err := d.GetReport(r.ID)
	if err != nil || got.MessageID != 0 || got.Resolution != "removed" || got.ResolvedBy != "alice" || got.Content != "" { // L-13: scrubbed on resolve
		t.Errorf("resolved report = %+v, %v", got, err)
	}
	list, _ := d.Reports(10)
	if len(list) != 2 || list[0].ID != r2.ID || list[1].ID != r.ID {
		t.Errorf("list order = %+v", list)
	}
	if n, _ := d.OpenReportCount(); n != 1 {
		t.Errorf("open after resolve = %d", n)
	}
}

func TestAdminChannels(t *testing.T) {
	d := openTest(t)
	a := mkUser(t, d, "alice")
	b := mkUser(t, d, "bob")
	c, err := d.CreateChannel(NewChannel{Name: "random", Kind: KindChannel}, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	dm, _, _ := d.OpenDM([]int64{a.ID, b.ID})

	if err := d.RenameChannel(c.ID, "General"); !errors.Is(err, ErrChannelExists) {
		t.Errorf("rename to taken name: %v", err)
	}
	if err := d.RenameChannel(c.ID, "fun stuff"); !errors.Is(err, ErrInvalidChannelName) {
		t.Errorf("rename to invalid name: %v", err)
	}
	if err := d.RenameChannel(c.ID, "fun"); err != nil {
		t.Fatal(err)
	}
	if err := d.RenameChannel(dm.ID, "dm"); !errors.Is(err, ErrNotFound) {
		t.Errorf("rename a DM: %v", err)
	}
	if err := d.SetArchived(GeneralID, true); !errors.Is(err, ErrProtected) {
		t.Errorf("archive general: %v", err)
	}
	if err := d.SetArchived(c.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := d.GetChannel(c.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("archived channel is live: %v", err)
	}
	list, _ := d.AdminChannels()
	if len(list) != 2 || list[1].Name != "fun" || !list[1].Archived {
		t.Errorf("admin channels = %+v", list)
	}
	if err := d.SetArchived(c.ID, false); err != nil {
		t.Fatal(err)
	}
	if err := d.DeleteChannel(c.ID); err != nil {
		t.Fatal(err)
	}
	if err := d.DeleteChannel(GeneralID); !errors.Is(err, ErrProtected) {
		t.Errorf("delete general: %v", err)
	}
	if err := d.DeleteChannel(dm.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("delete a DM: %v", err)
	}
}

func TestUserEmailAndConfig(t *testing.T) {
	d := openTest(t)
	a := mkUser(t, d, "alice")
	b := mkUser(t, d, "bob")

	for _, bad := range []string{"plain", "@example.com", "alice@", "alice@localhost", "a@b@c.com", "alice @example.com", strings.Repeat("a", 250) + "@b.co"} {
		if err := d.SetEmail(b.ID, bad); !errors.Is(err, ErrBadEmail) {
			t.Errorf("SetEmail(%q) = %v, want ErrBadEmail", bad, err)
		}
	}
	if err := d.SetEmail(999, "nobody@example.com"); !errors.Is(err, ErrNotFound) {
		t.Errorf("SetEmail unknown = %v, want ErrNotFound", err)
	}
	if err := d.SetEmail(b.ID, "  bob@example.com  "); err != nil {
		t.Fatalf("SetEmail: %v", err)
	}
	if got, ver, err := d.UserEmailStatus(b.ID); err != nil || got != "bob@example.com" || ver {
		t.Fatalf("UserEmailStatus = (%q, %v, %v), want (bob@example.com, false, nil)", got, ver, err)
	}

	// Token verification flow + invalidation on address change.
	vtok, vaddr, err := d.NewEmailVerifyToken(b.ID)
	if err != nil || vaddr != "bob@example.com" {
		t.Fatalf("NewEmailVerifyToken = (%q, %q, %v)", vtok, vaddr, err)
	}
	if _, _, err := d.VerifyEmailToken("wrong"); !errors.Is(err, ErrBadVerifyToken) {
		t.Errorf("VerifyEmailToken(wrong) = %v, want ErrBadVerifyToken", err)
	}
	if u, em, err := d.VerifyEmailToken(vtok); err != nil || u.ID != b.ID || em != "bob@example.com" {
		t.Fatalf("VerifyEmailToken = (%+v, %q, %v)", u, em, err)
	}
	if _, _, err := d.VerifyEmailToken(vtok); !errors.Is(err, ErrBadVerifyToken) {
		t.Errorf("reusing verify token = %v, want ErrBadVerifyToken", err)
	}
	if _, ver, _ := d.UserEmailStatus(b.ID); !ver {
		t.Error("expected bob email verified after VerifyEmailToken")
	}
	// Saving the same address preserves verified=true; changing address resets verified=false.
	if changed, ver, err := d.SetUserEmail(b.ID, "bob@example.com"); err != nil || changed || !ver {
		t.Errorf("same email SetUserEmail = (%v, %v, %v), want (false, true, nil)", changed, ver, err)
	}
	if changed, ver, err := d.SetUserEmail(b.ID, "bob2@example.com"); err != nil || !changed || ver {
		t.Errorf("new email SetUserEmail = (%v, %v, %v), want (true, false, nil)", changed, ver, err)
	}
	if err := d.SetEmail(b.ID, "bob@example.com"); err != nil {
		t.Fatal(err)
	}

	// Completing a setup link automatically marks an assigned email verified.
	pend, setupTok, err := d.CreatePendingUser("dave")
	if err != nil {
		t.Fatal(err)
	}
	if err := d.SetEmail(pend.ID, "dave@example.com"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.CompleteSetup(setupTok, account(77)); err != nil {
		t.Fatalf("CompleteSetup: %v", err)
	}
	if em, ver, err := d.UserEmailStatus(pend.ID); err != nil || em != "dave@example.com" || !ver {
		t.Errorf("after CompleteSetup UserEmailStatus = (%q, %v, %v), want (dave@example.com, true, nil)", em, ver, err)
	}

	adminList, err := d.AdminUsers()
	if err != nil {
		t.Fatal(err)
	}
	foundEmail := ""
	for _, u := range adminList {
		if u.ID == b.ID {
			foundEmail = u.Email
		}
	}
	if foundEmail != "bob@example.com" {
		t.Errorf("AdminUsers email = %q, want bob@example.com", foundEmail)
	}

	// Clearing with "" works; deleting an account wipes any stored email.
	if err := d.SetEmail(a.ID, "alice@example.com"); err != nil {
		t.Fatal(err)
	}
	if err := d.SetEmail(a.ID, "   "); err != nil {
		t.Fatalf("clear email: %v", err)
	}
	if got, _ := d.UserEmail(a.ID); got != "" {
		t.Errorf("cleared email = %q, want empty", got)
	}
	if _, err := d.DeleteUser(b.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := d.UserEmail(b.ID); got != "" {
		t.Errorf("deleted user email = %q, want empty", got)
	}
	if err := d.SetEmail(b.ID, "again@example.com"); !errors.Is(err, ErrNotFound) {
		t.Errorf("SetEmail deleted = %v, want ErrNotFound", err)
	}

	// Generic key/value config store round-trip and upsert.
	if v, ok, err := d.ConfigGet("smtp.host"); err != nil || ok || v != "" {
		t.Fatalf("unset ConfigGet = (%q, %v, %v)", v, ok, err)
	}
	if err := d.ConfigSet("smtp.host", "smtp.one.test"); err != nil {
		t.Fatal(err)
	}
	if err := d.ConfigSet("smtp.host", "smtp.two.test"); err != nil {
		t.Fatal(err)
	}
	if err := d.ConfigSet("smtp.port", "587"); err != nil {
		t.Fatal(err)
	}
	if v, ok, err := d.ConfigGet("smtp.host"); err != nil || !ok || v != "smtp.two.test" {
		t.Errorf("ConfigGet = (%q, %v, %v)", v, ok, err)
	}
	all, err := d.ConfigAll()
	if err != nil || len(all) != 2 || all["smtp.host"] != "smtp.two.test" || all["smtp.port"] != "587" {
		t.Errorf("ConfigAll = %v, %v", all, err)
	}
}
