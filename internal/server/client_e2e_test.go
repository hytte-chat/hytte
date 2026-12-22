package server

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"hyttechat.com/hytte/internal/db"
	"hyttechat.com/hytte/pkg/client"
	"hyttechat.com/hytte/pkg/e2e"
)

// recorder collects client events for assertions.
type recorder struct {
	mu   sync.Mutex
	msgs []*client.Message
	reac []*client.Message
	poll map[int]*client.PollState
}

func (r *recorder) handlers() client.Handlers {
	return client.Handlers{
		Message:  func(m *client.Message) { r.mu.Lock(); r.msgs = append(r.msgs, m); r.mu.Unlock() },
		Edit:     func(m *client.Message) { r.mu.Lock(); r.msgs = append(r.msgs, m); r.mu.Unlock() },
		Reaction: func(m *client.Message) { r.mu.Lock(); r.reac = append(r.reac, m); r.mu.Unlock() },
		PollUpdate: func(_ int64, id int, st *client.PollState) {
			r.mu.Lock()
			if r.poll == nil {
				r.poll = map[int]*client.PollState{}
			}
			r.poll[id] = st
			r.mu.Unlock()
		},
	}
}

func (r *recorder) find(f func(*client.Message) bool, reactions bool) *client.Message {
	r.mu.Lock()
	defer r.mu.Unlock()
	list := r.msgs
	if reactions {
		list = r.reac
	}
	for _, m := range list {
		if f(m) {
			return m
		}
	}
	return nil
}

func eventually(t *testing.T, what string, f func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if f() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// TestGoClientEndToEnd runs a real server and talks to it with pkg/client:
// a human (password login) and two bots exchange end-to-end encrypted
// messages, files, reactions and poll votes, and the channel-key machinery
// (first key, key requests, sharing) works without a browser.
func TestGoClientEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a full server")
	}
	dir := t.TempDir()
	fastKDF := e2e.KDF{Alg: "argon2id", M: 19456, T: 2, P: 1}

	// Seed: alice (first account: admin), #deploys with two bots.
	database, err := db.Open(filepath.Join(dir, "hytte.db"))
	if err != nil {
		t.Fatal(err)
	}
	aliceID, _ := e2e.GenerateIdentity()
	reg, err := e2e.AccountFor("alice", "pw-alice-123", aliceID, &fastKDF)
	if err != nil {
		t.Fatal(err)
	}
	alice, err := database.CreateUser("alice", db.Account{Salt: reg.Salt, KDF: db.KDF(reg.KDF), Auth: reg.Auth, Bundle: reg.Bundle, PubDH: reg.PubDH, PubSign: reg.PubSign})
	if err != nil {
		t.Fatal(err)
	}
	deploys, err := database.CreateChannel(db.NewChannel{Name: "deploys", Kind: db.KindChannel}, alice.ID)
	if err != nil {
		t.Fatal(err)
	}
	_, ciTok, _, err := database.CreateBot("ci", "CI", "test", alice.ID, []int64{deploys.ID})
	if err != nil {
		t.Fatal(err)
	}
	_, lateTok, _, err := database.CreateBot("late", "", "test", alice.ID, []int64{deploys.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.CreateGroup("release", "Release crew", "", alice.ID, []int64{alice.ID}); err != nil {
		t.Fatal(err)
	}
	database.Close()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	go Run(Config{Port: port, Bind: "127.0.0.1", DataDir: dir, Version: "test"})
	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	eventually(t, "server start", func() bool {
		resp, err := http.Get(base + "/healthz")
		if err == nil {
			resp.Body.Close()
		}
		return err == nil
	})

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	newBot := func(tok string) *client.Client {
		id, _ := e2e.GenerateIdentity()
		c, err := client.New(client.Config{Server: base, BotToken: tok, Identity: id})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.RegisterBotKeys(ctx, id, false); err != nil {
			t.Fatalf("register bot keys: %v", err)
		}
		return c
	}

	// The ci bot has keys before alice creates #deploys' first key, so it
	// receives a wrapped key directly.
	ci := newBot(ciTok)

	ac, err := client.New(client.Config{Server: base})
	if err != nil {
		t.Fatal(err)
	}
	if err := ac.Login(ctx, "alice", "pw-alice-123", nil); err != nil {
		t.Fatalf("login: %v", err)
	}
	if s := ac.Session(); s == nil || s.Token == "" || s.KeyID != ac.Identity().KeyID {
		t.Fatalf("session = %+v", s)
	}
	var aliceEv, ciEv recorder
	ac.Handle(aliceEv.handlers())
	ci.Handle(ciEv.handlers())
	go ac.Run(ctx)
	go ci.Run(ctx)
	if err := ac.WaitReady(ctx); err != nil {
		t.Fatal(err)
	}
	if err := ci.WaitReady(ctx); err != nil {
		t.Fatal(err)
	}

	// User groups (1.3) arrive in hello.
	if g, ok := ci.Group("RELEASE"); !ok || g.Name != "Release crew" || len(g.Members) != 1 || g.Members[0] != "alice" {
		t.Fatalf("group = %+v %v", g, ok)
	}

	// Bots only see the conversations they were added to.
	if chs := ci.Channels(); len(chs) != 1 || chs[0].Name != "deploys" {
		t.Fatalf("bot channels = %+v", chs)
	}
	if _, ok := ac.ChannelByName("general"); !ok {
		t.Fatal("alice can't see #general")
	}

	// Alice posts first: her client creates #deploys' key (epoch 1).
	if _, err := ac.Send(ctx, deploys.ID, "hello bots"); err != nil {
		t.Fatalf("alice send: %v", err)
	}
	eventually(t, "ci reads alice's message", func() bool {
		return ciEv.find(func(m *client.Message) bool { return m.Text == "hello bots" && m.Verified && m.Author == "alice" }, false) != nil
	})

	// The ci bot replies; alice decrypts and verifies it.
	sent, err := ci.Send(ctx, deploys.ID, "Deployed v2.4.1 to prod ✅")
	if err != nil {
		t.Fatalf("bot send: %v", err)
	}
	if sent.ID == 0 || sent.Text != "Deployed v2.4.1 to prod ✅" {
		t.Fatalf("send echo = %+v", sent)
	}
	var got *client.Message
	eventually(t, "alice reads the bot's message", func() bool {
		got = aliceEv.find(func(m *client.Message) bool { return m.ID == sent.ID }, false)
		return got != nil
	})
	if !got.Verified || got.Author != "ci" || got.Err != nil {
		t.Fatalf("alice got %+v", got)
	}

	// A bot that registers keys later asks for the key; alice's client
	// shares it automatically, and the late bot can read history.
	late := newBot(lateTok)
	go late.Run(ctx)
	if err := late.WaitReady(ctx); err != nil {
		t.Fatal(err)
	}
	eventually(t, "late bot gets the key via key request", func() bool {
		msgs, _, err := late.History(ctx, deploys.ID, 0, 0, 50)
		if err != nil || len(msgs) < 2 {
			return false
		}
		for _, m := range msgs {
			if m.Err != nil || !m.Verified {
				return false
			}
		}
		return true
	})
	if _, err := late.Send(ctx, deploys.ID, "late but here"); err != nil {
		t.Fatalf("late send: %v", err)
	}

	// Encrypted file round trip.
	blob := bytes.Repeat([]byte("cabin blueprint "), 1000)
	fm, err := ci.SendFile(ctx, deploys.ID, "report.txt", blob, "Nightly report")
	if err != nil {
		t.Fatalf("send file: %v", err)
	}
	var fileMsg *client.Message
	eventually(t, "alice receives the file", func() bool {
		fileMsg = aliceEv.find(func(m *client.Message) bool { return m.ID == fm.ID }, false)
		return fileMsg != nil
	})
	if len(fileMsg.Attachments) != 1 || fileMsg.Attachments[0].Name != "report.txt" {
		t.Fatalf("attachments = %+v", fileMsg.Attachments)
	}
	data, err := ac.Download(ctx, fileMsg.Attachments[0])
	if err != nil || !bytes.Equal(data, blob) {
		t.Fatalf("download: %v (len %d)", err, len(data))
	}

	// Reactions are encrypted and tagged; the bot sees alice's emoji.
	if err := ac.React(ctx, got, "🔥"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "bot sees the reaction", func() bool {
		return ciEv.find(func(m *client.Message) bool {
			return m.ID == sent.ID && len(m.Reactions) == 1 && m.Reactions[0].Emoji == "🔥"
		}, true) != nil
	})

	// Polls: the bot asks, alice votes, the bot tallies by decrypted option.
	pm, err := ci.SendPoll(ctx, deploys.ID, "Ship it?", []string{"Yes", "No"}, false, false, time.Time{})
	if err != nil {
		t.Fatalf("send poll: %v", err)
	}
	var alicePoll *client.Message
	eventually(t, "alice receives the poll", func() bool {
		alicePoll = aliceEv.find(func(m *client.Message) bool { return m.ID == pm.ID && m.Poll != nil }, false)
		return alicePoll != nil
	})
	if err := ac.Vote(ctx, alicePoll, alicePoll.Poll.Options[0].ID); err != nil {
		t.Fatal(err)
	}
	eventually(t, "bot tallies the vote", func() bool {
		ciEv.mu.Lock()
		st := ciEv.poll[pm.ID]
		ciEv.mu.Unlock()
		return ci.PollTally(pm, st)["o1"] == 1
	})

	// Edits keep the envelope UUID and bump its sequence.
	if err := ci.Edit(ctx, sent, "Deployed v2.4.2 to prod ✅"); err != nil {
		t.Fatal(err)
	}

	// Scheduled send: due now, so the server posts it right away; one an
	// hour ahead waits and can be cancelled.
	sch, err := ci.Schedule(ctx, deploys.ID, 0, "Nightly build starting", time.Now())
	if err != nil || sch.ID == 0 || sch.Status != "pending" {
		t.Fatalf("schedule: %+v %v", sch, err)
	}
	eventually(t, "alice receives the scheduled message", func() bool {
		return aliceEv.find(func(m *client.Message) bool {
			return m.Text == "Nightly build starting" && m.Author == "ci" && m.Verified
		}, false) != nil
	})
	later, err := ci.Schedule(ctx, deploys.ID, 0, "never", time.Now().Add(time.Hour))
	if err != nil {
		t.Fatalf("schedule later: %v", err)
	}
	if err := ci.CancelScheduled(ctx, later.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := ci.Schedule(ctx, deploys.ID, 0, "too late", time.Now().Add(-time.Hour)); err == nil {
		t.Fatal("scheduled in the past")
	}
	soon, err := ci.Schedule(ctx, deploys.ID, 0, "check the list", time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	list, err := ci.ListScheduled(ctx)
	if err != nil || len(list) != 1 || list[0].ID != soon.ID || list[0].Text != "check the list" {
		t.Fatalf("list scheduled: %+v %v", list, err)
	}
	// Edit and reschedule (1.3): the text is encrypted again, the time moves.
	edited, err := ci.EditScheduled(ctx, list[0], "check the new list")
	if err != nil || edited.ID != soon.ID {
		t.Fatalf("edit scheduled: %+v %v", edited, err)
	}
	at := time.Now().Add(3 * time.Hour).Truncate(time.Millisecond)
	if err := ci.RescheduleMessage(ctx, soon.ID, at); err != nil {
		t.Fatal(err)
	}
	list, err = ci.ListScheduled(ctx)
	if err != nil || len(list) != 1 || list[0].Text != "check the new list" || !list[0].SendAt.Equal(at) || !list[0].Editable {
		t.Fatalf("after edit/reschedule: %+v %v", list, err)
	}
	if _, err := ci.EditScheduled(ctx, &client.Scheduled{ID: soon.ID}, "x"); err != client.ErrNotEditable {
		t.Fatalf("edit without opening it: %v", err)
	}
	if err := ci.CancelScheduled(ctx, soon.ID); err != nil {
		t.Fatal(err)
	}

	// Sidebar layout (1.3) from two devices of one account: a save that
	// loses the race is replayed on the other device's version.
	ctx2, stop2 := context.WithCancel(ctx)
	defer stop2()
	ac2, err := client.New(client.Config{Server: base, Session: ac.Session()})
	if err != nil {
		t.Fatal(err)
	}
	go ac2.Run(ctx2)
	if err := ac2.WaitReady(ctx); err != nil {
		t.Fatal(err)
	}
	work := client.NewSectionID()
	if _, err := ac.UpdateSidebar(ctx, client.AddSection(work, "Work"), client.PlaceChannel(deploys.ID, work)); err != nil {
		t.Fatal(err)
	}
	// Both devices save at once; every change must survive.
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := 0; i < 4; i++ {
		for k, dev := range []*client.Client{ac, ac2} {
			wg.Add(1)
			go func(dev *client.Client, ch int64) {
				defer wg.Done()
				_, err := dev.UpdateSidebar(ctx, client.PlaceChannel(ch, client.FavouritesSection))
				errs <- err
			}(dev, int64(100+i*2+k))
		}
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, dev := range []*client.Client{ac, ac2} {
		p, err := dev.SidebarPrefs(ctx)
		if err != nil || p.SectionOf(deploys.ID) != work || len(p.Favourites()) != 8 {
			t.Fatalf("merged layout: %+v %v", p, err)
		}
	}
	stop2()

	// Quote-replies, forwards and voice messages (1.3) survive the round trip.
	if _, err := ac.SendQuote(ctx, deploys.ID, 0, "nice", sent); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the bot reads the quote", func() bool {
		return ciEv.find(func(m *client.Message) bool {
			return m.Text == "nice" && m.Quote != nil && m.Quote.ID == sent.ID && m.Quote.A == "ci" && strings.HasPrefix(m.Quote.X, "Deployed v2.4")
		}, false) != nil
	})
	voice := e2e.Attachment{URL: fm.Attachments[0].URL, Key: fm.Attachments[0].Key, Name: "voice.webm", Type: "audio/webm", Size: 10, Voice: &e2e.VoiceMeta{D: 4.2}}
	if _, err := ci.SendPayload(ctx, deploys.ID, 0, e2e.MessagePayload{
		Text: "Forwarded from @alice", Attachments: []e2e.Attachment{voice},
		Forward: &e2e.Forward{A: "alice", T: "original words", From: "#general", C: "fyi"},
	}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "alice reads the forward with a voice message", func() bool {
		return aliceEv.find(func(m *client.Message) bool {
			return m.Forward != nil && m.Forward.T == "original words" && m.Forward.C == "fyi" &&
				len(m.Attachments) == 1 && m.Attachments[0].Voice != nil && m.Attachments[0].Voice.D == 4.2
		}, false) != nil
	})

	// Slash commands and buttons (1.3): the bot registers /deploy; alice
	// sees it, runs it, gets an ephemeral reply and a public message with
	// buttons, clicks Approve, and the bot updates its message.
	if _, err := ci.RegisterCommands(ctx, []client.BotCommand{{Name: "Bad Name"}}); err == nil {
		t.Fatal("bad command name accepted")
	}
	if _, err := ci.RegisterCommands(ctx, []client.BotCommand{{Name: "deploy", Description: "Deploy a build", Usage: "<env>"}}); err != nil {
		t.Fatalf("register commands: %v", err)
	}
	eventually(t, "alice learns ci's commands", func() bool {
		cmds := ac.BotCommands()["ci"]
		return len(cmds) == 1 && cmds[0].Name == "deploy" && cmds[0].Usage == "<env>"
	})
	if bots := ac.BotsIn(deploys.ID); len(bots) != 2 || bots[0] != "ci" {
		t.Fatalf("bots in #deploys = %v", bots)
	}
	if bots := ac.BotsIn(db.GeneralID); len(bots) != 0 {
		t.Fatalf("bots in #general = %v", bots)
	}
	var (
		emu        sync.Mutex
		ephemerals []*client.Ephemeral
		invoked    []*client.CommandCtx
		clicked    []*client.InteractionCtx
	)
	approve := &e2e.UI{Buttons: []e2e.UIButton{{ID: "approve", Label: "Approve", Style: "primary"}, {ID: "deny", Label: "Deny", Style: "danger", Confirm: "Really deny?"}}}
	ch := ciEv.handlers()
	ch.Command = func(x *client.CommandCtx) {
		emu.Lock()
		invoked = append(invoked, x)
		emu.Unlock()
		if err := x.Respond(ctx, "Deploying "+x.Args+"…", true); err != nil {
			t.Errorf("ephemeral: %v", err)
		}
		if _, err := x.Reply(ctx, e2e.MessagePayload{Text: "Deploy " + x.Args + " requested by @" + x.Invoker, UI: approve}); err != nil {
			t.Errorf("reply with buttons: %v", err)
		}
	}
	ch.Interaction = func(x *client.InteractionCtx) {
		emu.Lock()
		clicked = append(clicked, x)
		emu.Unlock()
		if err := x.Update(ctx, "✅ Approved by @"+x.Invoker, nil); err != nil {
			t.Errorf("update: %v", err)
		}
	}
	ci.Handle(ch)
	ah := aliceEv.handlers()
	ah.Ephemeral = func(e *client.Ephemeral) {
		emu.Lock()
		ephemerals = append(ephemerals, e)
		emu.Unlock()
	}
	ac.Handle(ah)
	if err := ac.RunCommand(ctx, "ci", deploys.ID, 0, "/deploy", " prod "); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the bot answers alice's command", func() bool {
		emu.Lock()
		defer emu.Unlock()
		return len(invoked) == 1 && len(ephemerals) == 1
	})
	if x := invoked[0]; x.Command != "deploy" || x.Args != "prod" || x.Invoker != "alice" || x.Channel != deploys.ID {
		t.Fatalf("command ctx = %+v", x)
	}
	if e := ephemerals[0]; e.From != "ci" || e.Text != "Deploying prod…" || e.Channel != deploys.ID {
		t.Fatalf("ephemeral = %+v", e)
	}
	var withUI *client.Message
	eventually(t, "alice gets the message with buttons", func() bool {
		withUI = aliceEv.find(func(m *client.Message) bool { return m.UI != nil && m.Author == "ci" }, false)
		return withUI != nil
	})
	if len(withUI.UI.Buttons) != 2 || withUI.UI.Buttons[1].Confirm != "Really deny?" {
		t.Fatalf("ui = %+v", withUI.UI)
	}
	if err := ac.Interact(ctx, got, "approve", ""); err != client.ErrNotBotUI {
		t.Fatalf("click on a message without buttons: %v", err)
	}
	if err := ac.Interact(ctx, withUI, "approve", ""); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the bot updates its message", func() bool {
		return aliceEv.find(func(m *client.Message) bool {
			return m.ID == withUI.ID && m.Text == "✅ Approved by @alice" && m.UI == nil && m.Verified
		}, false) != nil
	})
	if x := clicked[0]; x.Action != "approve" || x.Invoker != "alice" || x.Message != withUI.ID {
		t.Fatalf("interaction ctx = %+v", x)
	}
	// Ephemeral replies aren't stored.
	msgs, _, err := ac.History(ctx, deploys.ID, 0, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range msgs {
		if strings.Contains(m.Text, "Deploying prod") {
			t.Fatalf("ephemeral reply stored: %+v", m)
		}
	}
	// A revoked/garbage token is refused at connect without retry loops.
	bad, _ := client.New(client.Config{Server: base, BotToken: client.BotTokenPrefix + "00", Identity: aliceID})
	if err := bad.Run(ctx); err == nil {
		t.Fatal("bad token connected")
	}
}
