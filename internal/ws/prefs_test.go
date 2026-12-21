package ws

import (
	"testing"

	"hyttechat.com/hytte/internal/chat"
)

// Sealed sidebar preferences sync between one user's tabs, never reach
// anyone else, and can't be overwritten by a tab that saw an old version.
func TestPrefsSync(t *testing.T) {
	database := openDB(t)
	a := mkUser(t, database, "alice")
	b := mkUser(t, database, "bob")
	h := NewHub(chat.New(database), "")
	go h.Run()
	tab1 := listener(t, h, a.ID, "alice")
	tab2 := listener(t, h, a.ID, "alice")
	bob := listener(t, h, b.ID, "bob")
	for _, c := range []*Client{tab1, tab2, bob} {
		events(c)
	}

	send(tab1, "getPrefs", map[string]any{})
	got := events(tab1)["prefs"]
	if len(got) != 1 || got[0]["version"].(float64) != 0 {
		t.Fatalf("initial prefs: %v", got)
	}

	send(tab1, "setPrefs", map[string]any{"data": "S1:1:AAAA", "version": 0, "rid": "r1"})
	e1, e2, eb := events(tab1), events(tab2), events(bob)
	if len(e1["prefs"]) != 1 || e1["prefs"][0]["rid"] != "r1" || e1["prefs"][0]["version"].(float64) != 1 {
		t.Fatalf("saving tab: %v", e1)
	}
	if len(e2["prefs"]) != 1 || e2["prefs"][0]["data"] != "S1:1:AAAA" {
		t.Fatalf("other tab: %v", e2)
	}
	if len(eb["prefs"]) != 0 {
		t.Fatalf("bob got alice's prefs: %v", eb)
	}

	// tab2 saves on top of version 0 (it didn't see version 1): conflict,
	// answered with the stored prefs, nothing broadcast.
	send(tab2, "setPrefs", map[string]any{"data": "S1:1:BBBB", "version": 0, "rid": "r2"})
	e1, e2 = events(tab1), events(tab2)
	if len(e2["prefsConflict"]) != 1 || e2["prefsConflict"][0]["data"] != "S1:1:AAAA" || e2["prefsConflict"][0]["rid"] != "r2" {
		t.Fatalf("conflict: %v", e2)
	}
	if len(e1["prefs"]) != 0 {
		t.Fatalf("conflict was broadcast: %v", e1)
	}

	// Plaintext is refused.
	send(tab1, "setPrefs", map[string]any{"data": `{"fav":[1]}`, "version": 1})
	if got := events(tab1); len(got["chatError"]) != 1 || got["chatError"][0]["message"] != "invalid preferences" {
		t.Fatalf("plaintext prefs: %v", got)
	}
}
