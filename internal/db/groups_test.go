package db

import (
	"errors"
	"testing"
	"time"
)

func TestGroupHandlesShareTheUsernameNamespace(t *testing.T) {
	d := openTest(t)
	mkUser(t, d, "owner")
	alice := mkUser(t, d, "Alice")
	bob := mkUser(t, d, "bob")

	// A group can't take a username, in any case, or a reserved word.
	for _, h := range []string{"alice", "ALICE", "bob"} {
		if _, err := d.CreateGroup(h, "x", "", alice.ID, nil); !errors.Is(err, ErrGroupHandle) {
			t.Errorf("group %q: %v", h, err)
		}
	}
	for _, h := range []string{"here", "Channel", "all", "everyone"} {
		if _, err := d.CreateGroup(h, "x", "", alice.ID, nil); !errors.Is(err, ErrGroupReserved) {
			t.Errorf("group %q: %v", h, err)
		}
	}
	for _, h := range []string{"", "bad handle", "x@y", "a234567890123456789012345678901234"} {
		if _, err := d.CreateGroup(h, "x", "", alice.ID, nil); !errors.Is(err, ErrBadGroup) {
			t.Errorf("group %q: %v", h, err)
		}
	}
	if _, err := d.CreateGroup("ok", "", "", alice.ID, nil); !errors.Is(err, ErrBadGroup) {
		t.Errorf("empty name: %v", err)
	}

	g, err := d.CreateGroup("Backend", "Backend team", "Servers & APIs", alice.ID, []int64{alice.ID, bob.ID, 9999})
	if err != nil {
		t.Fatal(err)
	}
	if g.CreatedBy != "Alice" || len(g.Members) != 2 || g.Members[0] != "Alice" || g.Members[1] != "bob" {
		t.Fatalf("group: %+v", g)
	}
	if _, err := d.CreateGroup("backend", "again", "", alice.ID, nil); !errors.Is(err, ErrGroupHandle) {
		t.Fatalf("duplicate group: %v", err)
	}

	// No account of any kind can take the group's handle.
	if _, err := d.CreateUser("BACKEND", account(200)); !errors.Is(err, ErrUserExists) {
		t.Errorf("user: %v", err)
	}
	if _, _, err := d.CreatePendingUser("backend"); !errors.Is(err, ErrUserExists) {
		t.Errorf("pending user: %v", err)
	}
	if _, _, _, err := d.CreateBot("backend", "", "", alice.ID, nil); !errors.Is(err, ErrUserExists) {
		t.Errorf("bot: %v", err)
	}
	_, tok, err := d.CreateInviteLink("x", 1, time.Hour, alice.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.RegisterWithInvite(tok, "Backend", account(210)); !errors.Is(err, ErrUserExists) {
		t.Errorf("invite: %v", err)
	}
	u, err := d.CreateOIDCUser("backend", "", "", false, false, "https://idp", "sub-1")
	if err != nil || u.Username == "backend" {
		t.Errorf("OIDC user: %+v %v", u, err)
	}
}

func TestGroupMembersAndDeletion(t *testing.T) {
	d := openTest(t)
	mkUser(t, d, "owner")
	alice := mkUser(t, d, "alice")
	bob := mkUser(t, d, "bob")
	carol := mkUser(t, d, "carol")
	g, err := d.CreateGroup("ops", "Ops", "", alice.ID, []int64{alice.ID})
	if err != nil {
		t.Fatal(err)
	}
	g, err = d.SetGroupMembers(g.ID, []int64{bob.ID, carol.ID, bob.ID}, []int64{alice.ID})
	if err != nil || len(g.Members) != 2 || g.Members[0] != "bob" || g.Members[1] != "carol" {
		t.Fatalf("members: %+v %v", g, err)
	}
	if g, err = d.UpdateGroup(g.ID, "Operations", "on call"); err != nil || g.Name != "Operations" || g.Description != "on call" {
		t.Fatalf("update: %+v %v", g, err)
	}
	if _, err := d.UpdateGroup(g.ID, "two\nlines", ""); !errors.Is(err, ErrBadGroup) {
		t.Fatalf("bad name: %v", err)
	}

	// A deleted account leaves its groups; its creator becomes nobody.
	if _, err := d.DeleteUser(bob.ID); err != nil {
		t.Fatal(err)
	}
	if g, _ = d.GetGroup(g.ID); len(g.Members) != 1 || g.Members[0] != "carol" {
		t.Fatalf("after deleting bob: %+v", g)
	}
	if _, err := d.DeleteUser(alice.ID); err != nil {
		t.Fatal(err)
	}
	if g, _ = d.GetGroup(g.ID); g.CreatedBy != "" {
		t.Fatalf("creator after deleting alice: %+v", g)
	}

	// Deleting the group deletes its memberships.
	if err := d.DeleteGroup(g.ID); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := d.sql.QueryRow(`SELECT COUNT(*) FROM user_group_members`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("memberships left: %d %v", n, err)
	}
	if err := d.DeleteGroup(g.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete again: %v", err)
	}
	if gs, _ := d.Groups(); len(gs) != 0 {
		t.Fatalf("groups: %+v", gs)
	}
}
