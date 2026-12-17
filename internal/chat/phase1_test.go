package chat

import (
	"bytes"
	"encoding/base64"
	"errors"
	"path/filepath"
	"testing"

	"hyttechat.com/hytte/internal/db"
)

func openChatTest(t *testing.T) (*db.DB, *Chat) {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d, New(d)
}

func mkTestUser(t *testing.T, d *db.DB, name string, seed byte) db.User {
	t.Helper()
	fill := func(n int, b byte) string { return base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{b}, n)) }
	u, err := d.CreateUser(name, db.Account{
		Salt: fill(16, seed), KDF: db.DefaultKDF, Auth: fill(32, seed+1), Bundle: "bundle",
		PubDH: fill(32, seed+2), PubSign: fill(32, seed+3),
	})
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestGetMessageAndContextPermissions(t *testing.T) {
	d, ch := openChatTest(t)
	alice := mkTestUser(t, d, "alice", 1)
	bob := mkTestUser(t, d, "bob", 20)

	priv, err := d.CreateChannel(db.NewChannel{Name: "private-room", Kind: db.KindPrivate}, alice.ID)
	if err != nil {
		t.Fatal(err)
	}
	m, err := d.AddMessage(priv.ID, 0, alice.ID, "E2:secret")
	if err != nil {
		t.Fatal(err)
	}

	// Alice (member) can fetch the message and its context.
	got, gotCh, err := ch.GetMessage(alice.ID, m.ID)
	if err != nil || got.ID != m.ID || gotCh.ID != priv.ID {
		t.Fatalf("member GetMessage: got=%v ch=%v err=%v", got.ID, gotCh.ID, err)
	}
	msgs, _, _, target, _, _, err := ch.MessageContext(alice.ID, m.ID, 10)
	if err != nil || target.ID != m.ID || len(msgs) != 1 {
		t.Fatalf("member MessageContext: len=%d target=%d err=%v", len(msgs), target.ID, err)
	}

	// Bob (non-member) gets uniform ErrForbidden for private message and non-existent message.
	if _, _, err := ch.GetMessage(bob.ID, m.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("non-member GetMessage: got %v, want ErrForbidden", err)
	}
	if _, _, err := ch.GetMessage(bob.ID, 999999); !errors.Is(err, ErrForbidden) {
		t.Fatalf("missing GetMessage: got %v, want ErrForbidden", err)
	}
	if _, _, _, _, _, _, err := ch.MessageContext(bob.ID, m.ID, 10); !errors.Is(err, ErrForbidden) {
		t.Fatalf("non-member MessageContext: got %v, want ErrForbidden", err)
	}
	if _, err := ch.AddBookmark(bob.ID, m.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("non-member AddBookmark: got %v, want ErrForbidden", err)
	}
}

func TestPinPolicyEnforcement(t *testing.T) {
	d, ch := openChatTest(t)
	alice := mkTestUser(t, d, "alice", 1) // first user -> admin
	bob := mkTestUser(t, d, "bob", 20)    // regular user

	pubMsg, err := d.AddMessage(db.GeneralID, 0, alice.ID, "E2:pub")
	if err != nil {
		t.Fatal(err)
	}
	priv, err := d.CreateChannel(db.NewChannel{Name: "team", Kind: db.KindPrivate, Members: []int64{bob.ID}}, alice.ID)
	if err != nil {
		t.Fatal(err)
	}
	privMsg, err := d.AddMessage(priv.ID, 0, alice.ID, "E2:priv")
	if err != nil {
		t.Fatal(err)
	}

	// Restrict pinning in public channels to admins.
	if err := d.SetSetting(db.SettingPinning, "admins"); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := ch.PinMessage(bob.ID, pubMsg.ID); !errors.Is(err, ErrAdminsOnly) {
		t.Fatalf("non-admin pin in public channel: got %v, want ErrAdminsOnly", err)
	}
	if _, count, _, err := ch.PinMessage(alice.ID, pubMsg.ID); err != nil || count != 1 {
		t.Fatalf("admin pin in public channel: count=%d err=%v", count, err)
	}
	if _, _, err := ch.UnpinMessage(bob.ID, pubMsg.ID); !errors.Is(err, ErrAdminsOnly) {
		t.Fatalf("non-admin unpin in public channel: got %v, want ErrAdminsOnly", err)
	}

	// Members can still pin in private channels even when public pinning is admins-only.
	if _, count, _, err := ch.PinMessage(bob.ID, privMsg.ID); err != nil || count != 1 {
		t.Fatalf("member pin in private channel: count=%d err=%v", count, err)
	}
}
