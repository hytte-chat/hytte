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
	if err != nil || got.MessageID != 0 || got.Resolution != "removed" || got.ResolvedBy != "alice" || got.Content != "buy now" {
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
