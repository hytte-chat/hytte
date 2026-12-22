package client

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"hyttechat.com/hytte/pkg/e2e"
)

// TestBotNoteChecks: a bot accepts a command only when it was signed by
// the named sender's current, trusted key, for this conversation, recently,
// and once.
func TestBotNoteChecks(t *testing.T) {
	mk := func(keyID int64) *e2e.Identity {
		id, err := e2e.GenerateIdentity()
		if err != nil {
			t.Fatal(err)
		}
		id.KeyID = keyID
		return id
	}
	botID, alice, mallory := mk(10), mk(20), mk(30)
	bot, err := New(Config{Server: "http://127.0.0.1:1", BotToken: BotTokenPrefix + "x", Identity: botID})
	if err != nil {
		t.Fatal(err)
	}
	bot.st.me = "deploy"
	for name, id := range map[string]*e2e.Identity{"alice": alice, "mallory": mallory} {
		u := &User{Name: name, Keys: []IdentityKey{{ID: id.KeyID, DH: id.PubDH, Sign: id.PubSign}}}
		bot.st.users[name] = u
		bot.st.keyOwner[id.KeyID] = keyOwner{name: name, dh: id.PubDH, sign: id.PubSign, trusted: true}
	}
	var got []*CommandCtx
	done := make(chan struct{}, 10)
	h := Handlers{Command: func(x *CommandCtx) { got = append(got, x); done <- struct{}{} }}

	command := func(signer *e2e.Identity, b commandBody) string {
		body, _ := json.Marshal(b)
		sealed, err := e2e.SealTo(signer, botID.PubDH, botID.KeyID, e2e.SealBotCommand, string(body))
		if err != nil {
			t.Fatal(err)
		}
		return sealed
	}
	relay := func(from string, channel int64, sealed string) []byte {
		data, _ := json.Marshal(relayEvent{From: from, Channel: channel, Sealed: sealed})
		return data
	}
	accepted := func() bool {
		select {
		case <-done:
			return true
		case <-time.After(100 * time.Millisecond):
			return false
		}
	}
	now := time.Now().UnixMilli()
	good := commandBody{Cmd: "Deploy", Args: " prod ", Channel: 5, TS: now, Nonce: "n1"}

	note := command(alice, good)
	bot.onBotCommand(h, relay("alice", 5, note))
	if !accepted() || got[0].Invoker != "alice" || got[0].Command != "deploy" || got[0].Args != "prod" {
		t.Fatalf("good command: %+v", got)
	}
	for name, ev := range map[string][]byte{
		"replayed":                relay("alice", 5, note),
		"other conversation":      relay("alice", 6, command(alice, commandBody{Cmd: "x", Channel: 5, TS: now, Nonce: "n2"})),
		"stale":                   relay("alice", 5, command(alice, commandBody{Cmd: "x", Channel: 5, TS: now - 3*60*1000, Nonce: "n3"})),
		"future":                  relay("alice", 5, command(alice, commandBody{Cmd: "x", Channel: 5, TS: now + 3*60*1000, Nonce: "n4"})),
		"no nonce":                relay("alice", 5, command(alice, commandBody{Cmd: "x", Channel: 5, TS: now})),
		"mallory claims alice":    relay("alice", 5, command(mallory, commandBody{Cmd: "x", Channel: 5, TS: now, Nonce: "n5"})),
		"server swaps the sender": relay("mallory", 5, command(alice, commandBody{Cmd: "x", Channel: 5, TS: now, Nonce: "n6"})),
		"garbage":                 relay("alice", 5, "T1:10:"+strings.Repeat("A", 200)),
	} {
		bot.onBotCommand(h, ev)
		if accepted() {
			t.Fatalf("%s: accepted", name)
		}
	}

	// A forged signature: alice's key id, signed by mallory's key.
	forger := *mallory
	forger.KeyID = alice.KeyID
	bot.onBotCommand(h, relay("alice", 5, command(&forger, commandBody{Cmd: "x", Channel: 5, TS: now, Nonce: "n7"})))
	if accepted() {
		t.Fatal("forged signature accepted")
	}

	// An untrusted (changed, unapproved) key: refused until approved.
	bot.st.keyOwner[alice.KeyID] = keyOwner{name: "alice", dh: alice.PubDH, sign: alice.PubSign, trusted: false}
	bot.onBotCommand(h, relay("alice", 5, command(alice, commandBody{Cmd: "x", Channel: 5, TS: now, Nonce: "n8"})))
	if accepted() {
		t.Fatal("untrusted key accepted")
	}
	// ...and sealing to an untrusted key is refused too.
	if _, err := bot.sealFor("alice", e2e.SealBotEphemeral, "hi"); err != ErrUntrustedKey {
		t.Fatalf("seal to untrusted: %v", err)
	}
}
