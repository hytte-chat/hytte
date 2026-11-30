package db

import (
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

	m, err := d.AddMessage(a.ID, "hi")
	if err != nil || m.Author != "alice" || m.Content != "hi" {
		t.Fatalf("add = %+v, %v", m, err)
	}
	if _, err := d.EditMessage(m.ID, b.ID, "hijack"); !errors.Is(err, ErrNotFound) {
		t.Errorf("edit by non-owner: %v", err)
	}
	if err := d.DeleteMessage(m.ID, b.ID); !errors.Is(err, ErrNotFound) {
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

	m2, _ := d.AddMessage(b.ID, "second")
	all, _ := d.GetMessages()
	if len(all) != 2 || all[0].Reactions["👍"][0] != "bob" || all[1].Author != "bob" {
		t.Errorf("get all = %+v", all)
	}
	if err := d.DeleteMessage(m2.ID, b.ID); err != nil {
		t.Fatal(err)
	}
	d.ClearMessages()
	m3, _ := d.AddMessage(a.ID, "after clear")
	if m3.ID <= m2.ID {
		t.Errorf("ID reused after clear: %d <= %d", m3.ID, m2.ID)
	}
}
