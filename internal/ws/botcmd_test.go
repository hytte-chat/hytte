package ws

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"hyttechat.com/hytte/internal/chat"
	"hyttechat.com/hytte/internal/db"
)

// sealedNote is a well-formed sealed note for keyID (contents opaque to the server).
func sealedNote(keyID int64) string {
	return fmt.Sprintf("T1:%d:%s", keyID, base64.StdEncoding.EncodeToString([]byte(strings.Repeat("x", 90))))
}

func TestBotCommandsAndInteractions(t *testing.T) {
	database := openDB(t)
	admin := mkUser(t, database, "admin")
	a := mkUser(t, database, "alice")
	b := mkUser(t, database, "bob")
	mkBot := func(name string, channels []int64) (db.User, int64) {
		u, _, _, err := database.CreateBot(name, "", "", admin.ID, channels)
		if err != nil {
			t.Fatal(err)
		}
		seed += 10
		k := func(n byte) string {
			return base64.StdEncoding.EncodeToString([]byte(strings.Repeat(string(rune('A'+n)), 32)))
		}
		key, _, err := database.RegisterBotKeys(u.ID, k(seed%20), k(seed%20+1), false)
		if err != nil {
			t.Fatal(err)
		}
		return u, key
	}
	deploy, kd := mkBot("deploy", []int64{db.GeneralID})
	other, ko := mkBot("other", nil)
	ka, kb, kadm := keyID(t, database, a.ID), keyID(t, database, b.ID), keyID(t, database, admin.ID)

	// Commands are public metadata: in hello, and broadcast on change.
	if _, err := database.SetBotCommands(other.ID, []db.BotCommand{{Name: "x"}}); err != nil {
		t.Fatal(err)
	}
	cmds, err := database.SetBotCommands(deploy.ID, []db.BotCommand{{Name: "/Deploy", Description: "Ship  it", Usage: "<env>"}, {Name: "roll"}})
	if err != nil || len(cmds) != 2 || cmds[0].Name != "deploy" || cmds[0].Description != "Ship it" {
		t.Fatalf("commands: %v %v", cmds, err)
	}
	for _, bad := range [][]db.BotCommand{
		{{Name: "Has Space"}}, {{Name: ""}}, {{Name: strings.Repeat("a", 33)}}, {{Name: "a"}, {Name: "A"}},
		{{Name: "a", Description: strings.Repeat("d", 101)}},
		make([]db.BotCommand, db.MaxBotCommands+1),
	} {
		if _, err := database.SetBotCommands(deploy.ID, bad); err == nil {
			t.Fatalf("accepted %v", bad)
		}
	}
	if _, err := database.SetBotCommands(a.ID, []db.BotCommand{{Name: "x"}}); err == nil {
		t.Fatal("a person registered commands")
	}

	h := NewHub(chat.New(database), "")
	go h.Run()
	alice := listener(t, h, a.ID, "alice")
	bob := listener(t, h, b.ID, "bob")
	adm := listener(t, h, admin.ID, "admin")
	hello := func(c *Client) map[string]any {
		data, err := c.hello()
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		json.Unmarshal(data, &m)
		return m
	}
	if bc := hello(alice)["botCommands"].(map[string]any); len(bc["deploy"].([]any)) != 2 || len(bc["other"].([]any)) != 1 {
		t.Fatalf("hello botCommands: %v", bc)
	}
	h.BotCommandsChanged("deploy", nil)
	if evs := events(bob)["botCommands"]; len(evs) != 1 || evs[0]["bot"] != "deploy" || len(evs[0]["commands"].([]any)) != 0 {
		t.Fatalf("botCommands event: %v", evs)
	}
	events(alice)
	events(adm)

	send(alice, "rotateKey", map[string]any{"channel": db.GeneralID, "from": 0, "keys": []any{
		wrappedKey(1, ka), wrappedKey(1, kb), wrappedKey(1, kadm), wrappedKey(1, kd)}})
	for _, c := range []*Client{alice, bob, adm} {
		events(c)
	}
	errText := func(c *Client) string {
		evs := events(c)["chatError"]
		if len(evs) != 1 {
			t.Fatalf("%s: want one error, got %v", c.Username, evs)
		}
		return evs[0]["message"].(string)
	}

	// Offline bot: refused with its name.
	send(alice, "botCommand", map[string]any{"bot": "deploy", "channel": db.GeneralID, "sealed": sealedNote(kd)})
	if e := errText(alice); e != "deploy is offline" {
		t.Fatalf("offline: %q", e)
	}
	bot := listener(t, h, deploy.ID, "deploy")
	otherBot := listener(t, h, other.ID, "other")
	events(bot)
	events(otherBot)
	for _, c := range []*Client{alice, bob, adm} {
		events(c)
	}

	// Relayed to the bot only, with the authenticated sender; nothing stored.
	note := sealedNote(kd)
	send(alice, "botCommand", map[string]any{"bot": "Deploy", "channel": db.GeneralID, "sealed": note, "from": "bob"})
	evs := events(bot)["botCommand"]
	if len(evs) != 1 || evs[0]["from"] != "alice" || evs[0]["sealed"] != note || evs[0]["channel"] != float64(db.GeneralID) {
		t.Fatalf("bot got: %v", evs)
	}
	if e := events(bob); len(e) != 0 {
		t.Fatalf("bob saw a command: %v", e)
	}
	if e := events(alice); len(e) != 0 {
		t.Fatalf("alice got: %v", e)
	}
	msgs, _, _, err := chat.New(database).History(a.ID, db.GeneralID, 0, 0, 50)
	if err != nil || len(msgs) != 0 {
		t.Fatalf("a command was stored: %v %v", msgs, err)
	}

	// Refused: sealed to another key, malformed, oversized, a bot not in
	// the conversation, a person, an unknown name, a bad thread, a bot
	// sending a command.
	for _, in := range []map[string]any{
		{"bot": "deploy", "channel": db.GeneralID, "sealed": sealedNote(ka)},
		{"bot": "deploy", "channel": db.GeneralID, "sealed": "S1:" + fmt.Sprint(kd) + ":AAAA"},
		{"bot": "deploy", "channel": db.GeneralID, "sealed": fmt.Sprintf("T1:%d:", kd)},
		{"bot": "deploy", "channel": db.GeneralID, "sealed": fmt.Sprintf("T1:%d:%s", kd, strings.Repeat("A", 70000))},
		{"bot": "other", "channel": db.GeneralID, "sealed": sealedNote(ko)},
		{"bot": "bob", "channel": db.GeneralID, "sealed": sealedNote(kb)},
		{"bot": "nobody", "channel": db.GeneralID, "sealed": sealedNote(kd)},
		{"bot": "deploy", "channel": db.GeneralID, "parent": 12345, "sealed": sealedNote(kd)},
	} {
		h.limiter = newWSLimiter() // refusals count against the limit too
		send(adm, "botCommand", in)
		errText(adm)
	}
	send(otherBot, "botCommand", map[string]any{"bot": "deploy", "channel": db.GeneralID, "sealed": sealedNote(kd)})
	if e := errText(otherBot); !strings.Contains(e, "bots can't") {
		t.Fatalf("bot invoking: %q", e)
	}
	if e := events(bot); len(e) != 0 {
		t.Fatalf("bot got a refused command: %v", e)
	}

	// Private conversation: non-members can't reach the bot there, and a
	// bot waiting for approval (no key, H-1) can't be reached at all.
	ops, err := database.CreateChannel(db.NewChannel{Name: "ops", Kind: db.KindPrivate, Members: []int64{b.ID}}, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := database.AddMembers(ops.ID, []int64{deploy.ID}); err != nil {
		t.Fatal(err)
	}
	send(alice, "rotateKey", map[string]any{"channel": ops.ID, "from": 0, "keys": []any{wrappedKey(1, ka), wrappedKey(1, kb)}})
	for _, c := range []*Client{alice, bob, adm, bot} {
		events(c)
	}
	send(alice, "botCommand", map[string]any{"bot": "deploy", "channel": ops.ID, "sealed": sealedNote(kd)})
	if e := errText(alice); !strings.Contains(e, "waiting for a member to approve") {
		t.Fatalf("pending bot: %q", e)
	}
	send(adm, "botCommand", map[string]any{"bot": "deploy", "channel": ops.ID, "sealed": sealedNote(kd)})
	if e := errText(adm); e != chat.ErrForbidden.Error() {
		t.Fatalf("non-member: %q", e)
	}
	send(alice, "shareKeys", map[string]any{"channel": ops.ID, "keys": []any{wrappedKey(1, kd)}})
	events(alice)
	events(bob)
	events(bot)
	send(alice, "botCommand", map[string]any{"bot": "deploy", "channel": ops.ID, "sealed": sealedNote(kd)})
	if evs := events(bot)["botCommand"]; len(evs) != 1 || evs[0]["channel"] != float64(ops.ID) {
		t.Fatalf("approved bot: %v", evs)
	}

	// Ephemeral replies reach the one person, are never stored, and only
	// bots send them, to members.
	reply := sealedNote(ka)
	send(bot, "botEphemeral", map[string]any{"to": "alice", "channel": db.GeneralID, "sealed": reply})
	if evs := events(alice)["botEphemeral"]; len(evs) != 1 || evs[0]["from"] != "deploy" || evs[0]["sealed"] != reply {
		t.Fatalf("ephemeral: %v", evs)
	}
	if e := events(bob); len(e) != 0 {
		t.Fatalf("bob saw an ephemeral reply: %v", e)
	}
	if msgs, _, _, _ := chat.New(database).History(a.ID, db.GeneralID, 0, 0, 50); len(msgs) != 0 {
		t.Fatalf("an ephemeral reply was stored: %v", msgs)
	}
	send(bob, "botEphemeral", map[string]any{"to": "alice", "channel": db.GeneralID, "sealed": reply})
	errText(bob)
	send(bot, "botEphemeral", map[string]any{"to": "admin", "channel": ops.ID, "sealed": sealedNote(kadm)})
	errText(bot)
	send(bot, "botEphemeral", map[string]any{"to": "alice", "channel": db.GeneralID, "sealed": sealedNote(kb)})
	errText(bot)
	if e := events(alice); len(e) != 0 {
		t.Fatalf("alice got a refused reply: %v", e)
	}

	// Buttons: a click on the bot's message goes to the bot; a click on a
	// person's message, or sealed to another key, is refused.
	send(bot, "newMessage", map[string]any{"channel": db.GeneralID, "content": envelope(1, kd)})
	send(bob, "newMessage", map[string]any{"channel": db.GeneralID, "content": envelope(1, kb)})
	posted := events(alice)["chatMessage"]
	if len(posted) != 2 {
		t.Fatalf("messages: %v", posted)
	}
	botMsg, bobMsg := posted[0]["id"], posted[1]["id"]
	events(bob)
	events(bot)
	events(adm)
	click := sealedNote(kd)
	send(alice, "botInteraction", map[string]any{"message": botMsg, "sealed": click})
	evs = events(bot)["botInteraction"]
	if len(evs) != 1 || evs[0]["from"] != "alice" || evs[0]["message"] != botMsg || evs[0]["sealed"] != click {
		t.Fatalf("interaction: %v", evs)
	}
	send(alice, "botInteraction", map[string]any{"message": bobMsg, "sealed": sealedNote(kb)})
	if e := errText(alice); e != chat.ErrNotBotMessage.Error() {
		t.Fatalf("click on bob's message: %q", e)
	}
	send(alice, "botInteraction", map[string]any{"message": botMsg, "sealed": sealedNote(ka)})
	errText(alice)
	send(otherBot, "botInteraction", map[string]any{"message": botMsg, "sealed": click})
	errText(otherBot)
	if e := events(bot); len(e) != 0 {
		t.Fatalf("bot got refused clicks: %v", e)
	}

	// Rate limit.
	h.limiter = newWSLimiter()
	limited := false
	for range 30 {
		send(bob, "botCommand", map[string]any{"bot": "deploy", "channel": db.GeneralID, "sealed": sealedNote(kd)})
	}
	for _, e := range events(bob)["chatError"] {
		limited = limited || strings.Contains(e["message"].(string), "too quickly")
	}
	if !limited {
		t.Fatal("no rate limit on bot commands")
	}

	// Deleting the bot drops its commands.
	if _, err := database.DeleteUser(deploy.ID); err != nil {
		t.Fatal(err)
	}
	if all, _ := database.BotCommands(); len(all["deploy"]) != 0 || len(all["other"]) != 1 {
		t.Fatalf("after delete: %v", all)
	}
}
