package ws

import (
	"strings"
	"testing"

	"hyttechat.com/hytte/internal/chat"
	"hyttechat.com/hytte/internal/db"
)

func TestUserGroups(t *testing.T) {
	database := openDB(t)
	admin := mkUser(t, database, "admin") // first account: admin
	a := mkUser(t, database, "alice")
	b := mkUser(t, database, "bob")
	botUser, _, _, err := database.CreateBot("ci", "", "", admin.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	h := NewHub(chat.New(database), "")
	go h.Run()
	adm := listener(t, h, admin.ID, "admin")
	alice := listener(t, h, a.ID, "alice")
	bob := listener(t, h, b.ID, "bob")
	bot := listener(t, h, botUser.ID, "ci")
	all := []*Client{adm, alice, bob, bot}
	for _, c := range all {
		events(c)
	}
	errs := func(c *Client) int { return len(events(c)["chatError"]) }

	// Default setting: only admins create groups.
	send(alice, "createGroup", map[string]any{"handle": "backend", "name": "Backend", "members": []string{"alice", "bob"}})
	if n := errs(alice); n != 1 {
		t.Fatalf("alice created a group under 'admins': %d errors", n)
	}
	if err := database.SetSetting(db.SettingGroups, "everyone"); err != nil {
		t.Fatal(err)
	}
	send(bot, "createGroup", map[string]any{"handle": "bots", "name": "Bots"})
	if n := errs(bot); n != 1 {
		t.Fatalf("bot created a group: %d errors", n)
	}
	send(alice, "createGroup", map[string]any{"handle": "backend", "name": "Backend", "members": []string{"alice", "nobody"}})
	if n := errs(alice); n != 1 {
		t.Fatalf("unknown member accepted: %d errors", n)
	}
	send(alice, "createGroup", map[string]any{"handle": "backend", "name": "Backend", "members": []string{"alice", "bob"}})
	var id int64
	for _, c := range all {
		evs := events(c)
		if len(evs["group"]) != 1 {
			t.Fatalf("%s didn't get the group: %v", c.Username, evs)
		}
		g := evs["group"][0]["group"].(map[string]any)
		if g["handle"] != "backend" || len(g["members"].([]any)) != 2 || g["createdBy"] != "alice" {
			t.Fatalf("group: %v", g)
		}
		id = int64(g["id"].(float64))
	}

	// Bob is a member but not the creator: he can't change it, but he can leave.
	send(bob, "updateGroup", map[string]any{"id": id, "name": "Bob's"})
	send(bob, "groupMembers", map[string]any{"id": id, "add": []string{"admin"}})
	send(bob, "deleteGroup", map[string]any{"id": id})
	if n := errs(bob); n != 3 {
		t.Fatalf("bob changed alice's group: %d errors", n)
	}
	send(bob, "groupMembers", map[string]any{"id": id, "remove": []string{"bob"}})
	if g := events(adm)["group"]; len(g) != 1 || len(g[0]["group"].(map[string]any)["members"].([]any)) != 1 {
		t.Fatalf("bob leaving: %v", g)
	}
	events(alice)
	events(bob)
	events(bot)

	// The creator and admins can.
	send(alice, "updateGroup", map[string]any{"id": id, "name": "Backend team", "description": "APIs"})
	send(adm, "groupMembers", map[string]any{"id": id, "add": []string{"bob", "ci"}})
	evs := events(bob)
	if len(evs["group"]) != 2 {
		t.Fatalf("updates: %v", evs)
	}
	if g := evs["group"][1]["group"].(map[string]any); g["name"] != "Backend team" || len(g["members"].([]any)) != 3 {
		t.Fatalf("after updates: %v", g)
	}

	// Everyone gets the groups in hello.
	raw, err := bob.hello()
	if err != nil {
		t.Fatal(err)
	}
	if got := string(raw); !strings.Contains(got, `"groups":[{"id":`) || !strings.Contains(got, `"handle":"backend"`) || !strings.Contains(got, `"groups":"everyone"`) {
		t.Fatalf("hello: %s", got)
	}

	// Recorded in the audit log.
	log, err := database.AuditLog(20)
	if err != nil || len(log) < 3 || log[0].Action != "group members" || log[0].Target != "@backend" {
		t.Fatalf("audit: %+v %v", log, err)
	}

	send(adm, "deleteGroup", map[string]any{"id": id})
	for _, c := range all {
		if evs := events(c); len(evs["groupRemoved"]) != 1 {
			t.Fatalf("%s: delete: %v", c.Username, evs)
		}
	}
}
