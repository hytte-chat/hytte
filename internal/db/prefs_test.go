package db

import (
	"errors"
	"strings"
	"testing"
)

func TestPrefsCompareAndSwap(t *testing.T) {
	d := openTest(t)
	alice := mkUser(t, d, "alice").ID
	bob := mkUser(t, d, "bob").ID

	p, err := d.GetPrefs(alice)
	if err != nil || p.Version != 0 || p.Data != "" {
		t.Fatalf("empty prefs: %+v %v", p, err)
	}
	v1, err := d.SetPrefs(alice, "S1:1:AAAA", 0)
	if err != nil || v1.Version != 1 {
		t.Fatalf("first save: %+v %v", v1, err)
	}
	// A second device that also started from nothing loses the race.
	cur, err := d.SetPrefs(alice, "S1:1:BBBB", 0)
	if !errors.Is(err, ErrPrefsConflict) || cur.Version != 1 || cur.Data != "S1:1:AAAA" {
		t.Fatalf("stale create: %+v %v", cur, err)
	}
	v2, err := d.SetPrefs(alice, "S1:1:CCCC", 1)
	if err != nil || v2.Version != 2 {
		t.Fatalf("update: %+v %v", v2, err)
	}
	if _, err := d.SetPrefs(alice, "S1:1:DDDD", 1); !errors.Is(err, ErrPrefsConflict) {
		t.Fatalf("stale update: %v", err)
	}
	// Bob's prefs are his own.
	if p, _ := d.GetPrefs(bob); p.Version != 0 {
		t.Fatalf("bob sees %+v", p)
	}
	if p, _ := d.GetPrefs(alice); p.Data != "S1:1:CCCC" || p.Version != 2 {
		t.Fatalf("stored: %+v", p)
	}
}

func TestPrefsValidation(t *testing.T) {
	d := openTest(t)
	alice := mkUser(t, d, "alice").ID
	for _, bad := range []string{
		"", "plain text", "S1::AAAA", "S1:0:AAAA", "S1:1:", "S1:1:AA AA", "S1:1:AAAA\n",
		"S1:1:" + strings.Repeat("A", MaxPrefsBytes),
	} {
		if _, err := d.SetPrefs(alice, bad, 0); !errors.Is(err, ErrBadPrefs) {
			t.Errorf("%.20q: %v", bad, err)
		}
	}
	if _, err := d.SetPrefs(alice, "S1:1:AAAA", -1); !errors.Is(err, ErrBadPrefs) {
		t.Errorf("negative base: %v", err)
	}
}

func TestPrefsDeletedWithUser(t *testing.T) {
	d := openTest(t)
	alice := mkUser(t, d, "alice").ID
	if _, err := d.SetPrefs(alice, "S1:1:AAAA", 0); err != nil {
		t.Fatal(err)
	}
	if _, err := d.sql.Exec(`DELETE FROM users WHERE id = ?`, alice); err != nil {
		t.Fatal(err)
	}
	var n int
	d.sql.QueryRow(`SELECT COUNT(*) FROM user_prefs`).Scan(&n)
	if n != 0 {
		t.Fatalf("%d prefs rows left", n)
	}
}
