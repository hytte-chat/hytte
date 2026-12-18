package ws

import (
	"testing"

	"hyttechat.com/hytte/internal/chat"
	"hyttechat.com/hytte/internal/db"
)

func TestHuddleJoinSignalMediaAndDisconnectCleanup(t *testing.T) {
	database := openDB(t)
	a := mkUser(t, database, "alice")
	b := mkUser(t, database, "bob")
	e := mkUser(t, database, "eve")

	h := NewHub(chat.New(database), "")
	go h.Run()
	alice := listener(t, h, a.ID, "alice")
	bob := listener(t, h, b.ID, "bob")
	eve := listener(t, h, e.ID, "eve")
	events(alice)
	events(bob)
	events(eve)

	// Private channel with only alice and bob (eve is NOT a member).
	send(alice, "createChannel", map[string]any{"name": "secret-call", "private": true, "members": []string{"bob"}})
	evs := events(alice)
	var privID int64
	for _, ch := range evs["channel"] {
		c := ch["channel"].(map[string]any)
		if c["name"] == "secret-call" {
			privID = int64(c["id"].(float64))
		}
	}
	if privID == 0 {
		t.Fatalf("private channel not created: %v", evs)
	}
	events(bob)
	events(eve)

	// 1. Eve (non-member) must be rejected from joining the private huddle.
	send(eve, "huddleJoin", map[string]any{"channel": privID, "muted": false})
	if eEvs := events(eve); len(eEvs["chatError"]) == 0 || len(eEvs["huddleJoined"]) != 0 {
		t.Fatalf("expected chatError for non-member huddleJoin, got %v", eEvs)
	}

	// 2. Alice joins the private huddle.
	send(alice, "huddleJoin", map[string]any{"channel": privID, "muted": false, "cam": false})
	aEvs := events(alice)
	if len(aEvs["huddleJoined"]) != 1 {
		t.Fatalf("expected huddleJoined for alice, got %v", aEvs)
	}
	alicePeer, _ := aEvs["huddleJoined"][0]["peerId"].(string)
	if alicePeer == "" {
		t.Fatalf("expected non-empty peerId: %v", aEvs["huddleJoined"][0])
	}

	// Bob (member) sees huddleParticipants; Eve (non-member) must NOT see it.
	bEvs := events(bob)
	if len(bEvs["huddleParticipants"]) == 0 {
		t.Fatalf("expected bob to receive huddleParticipants, got %v", bEvs)
	}
	if eEvs := events(eve); len(eEvs["huddleParticipants"]) != 0 {
		t.Fatalf("eve must not receive private channel huddleParticipants: %v", eEvs)
	}

	// 3. Bob joins; Bob gets Alice in existing peers.
	send(bob, "huddleJoin", map[string]any{"channel": privID, "muted": true, "cam": false})
	bEvs = events(bob)
	if len(bEvs["huddleJoined"]) != 1 {
		t.Fatalf("expected huddleJoined for bob, got %v", bEvs)
	}
	bobPeer, _ := bEvs["huddleJoined"][0]["peerId"].(string)
	existing, _ := bEvs["huddleJoined"][0]["peers"].([]any)
	if bobPeer == "" || len(existing) != 1 || existing[0].(map[string]any)["peerId"] != alicePeer {
		t.Fatalf("expected bob to see alice in existing peers, got %v", bEvs["huddleJoined"][0])
	}
	events(alice)

	// 4. SDP offer, answer, and ICE relay strictly peer-to-peer.
	send(bob, "huddleOffer", map[string]any{
		"channel": privID,
		"to":      alicePeer,
		"sdp":     map[string]string{"type": "offer", "sdp": "v=0\r\nfake-sdp"},
	})
	aEvs = events(alice)
	if len(aEvs["huddleOffer"]) != 1 || aEvs["huddleOffer"][0]["from"] != bobPeer || aEvs["huddleOffer"][0]["fromUser"] != "bob" {
		t.Fatalf("unexpected offer relay to alice: %v", aEvs)
	}
	if eEvs := events(eve); len(eEvs["huddleOffer"]) != 0 {
		t.Fatalf("eve must not receive offer relay")
	}

	send(alice, "huddleAnswer", map[string]any{
		"channel": privID,
		"to":      bobPeer,
		"sdp":     map[string]string{"type": "answer", "sdp": "v=0\r\nfake-answer"},
	})
	send(alice, "huddleICE", map[string]any{
		"channel":   privID,
		"to":        bobPeer,
		"candidate": map[string]any{"candidate": "candidate:1 1 UDP 123 127.0.0.1 9999 typ host"},
	})
	bEvs = events(bob)
	if len(bEvs["huddleAnswer"]) != 1 || bEvs["huddleAnswer"][0]["from"] != alicePeer {
		t.Fatalf("unexpected answer relay to bob: %v", bEvs)
	}
	if len(bEvs["huddleICE"]) != 1 || bEvs["huddleICE"][0]["from"] != alicePeer {
		t.Fatalf("unexpected ICE relay to bob: %v", bEvs)
	}

	// 5. Media state update broadcasts cam/speaking/muted flags.
	send(bob, "huddleMediaState", map[string]any{
		"channel":  privID,
		"muted":    false,
		"cam":      true,
		"screen":   true,
		"speaking": true,
	})
	aEvs = events(alice)
	var sawBobCam bool
	for _, pEv := range aEvs["huddleParticipants"] {
		for _, raw := range pEv["peers"].([]any) {
			p := raw.(map[string]any)
			if p["peerId"] == bobPeer && p["cam"] == true && p["screen"] == true && p["speaking"] == true && p["muted"] == false {
				sawBobCam = true
			}
		}
	}
	if !sawBobCam {
		t.Fatalf("expected updated media state for bob, got %v", aEvs)
	}

	// 6. Switching to #general automatically leaves privID.
	send(alice, "huddleJoin", map[string]any{"channel": db.GeneralID, "muted": false})
	events(alice)
	bEvs = events(bob)
	var privHasOnlyBob bool
	for _, pEv := range bEvs["huddleParticipants"] {
		if int64(pEv["channel"].(float64)) == privID {
			peers := pEv["peers"].([]any)
			if len(peers) == 1 && peers[0].(map[string]any)["peerId"] == bobPeer {
				privHasOnlyBob = true
			}
		}
	}
	if !privHasOnlyBob {
		t.Fatalf("expected alice removed from privID on room switch, got %v", bEvs)
	}

	// 7. Disconnect auto-cleanup: unregistering alice empties #general huddle.
	h.unregister <- alice
	bEvs = events(bob)
	var generalEmpty bool
	for _, pEv := range bEvs["huddleParticipants"] {
		if int64(pEv["channel"].(float64)) == db.GeneralID && len(pEv["peers"].([]any)) == 0 {
			generalEmpty = true
		}
	}
	if !generalEmpty {
		t.Fatalf("expected #general huddle auto-cleaned on disconnect, got %v", bEvs)
	}
}

func TestHuddleMultiDeviceCapAndReplaceOther(t *testing.T) {
	database := openDB(t)
	a := mkUser(t, database, "alice")
	b := mkUser(t, database, "bob")

	h := NewHub(chat.New(database), "")
	go h.Run()
	defer h.Close()

	alice1 := listener(t, h, a.ID, "alice")
	alice2 := listener(t, h, a.ID, "alice")
	alice3 := listener(t, h, a.ID, "alice")
	bob := listener(t, h, b.ID, "bob")
	events(alice1)
	events(alice2)
	events(alice3)
	events(bob)

	// 1. Alice joins on device 1.
	send(alice1, "huddleJoin", map[string]any{"channel": db.GeneralID, "muted": false})
	if evs := events(alice1); len(evs["huddleJoined"]) != 1 {
		t.Fatalf("alice1 join failed: %v", evs)
	}
	events(alice2)
	events(bob)

	// 2. Alice joins as a second (companion/presenter) device: allowed and marked companion=true.
	send(alice2, "huddleJoin", map[string]any{"channel": db.GeneralID, "muted": true, "companion": true})
	a2Evs := events(alice2)
	if len(a2Evs["huddleJoined"]) != 1 {
		t.Fatalf("alice2 companion join failed: %v", a2Evs)
	}
	bEvs := events(bob)
	sawCompanion := false
	for _, pEv := range bEvs["huddleParticipants"] {
		peers := pEv["peers"].([]any)
		if len(peers) == 2 {
			for _, raw := range peers {
				if raw.(map[string]any)["companion"] == true {
					sawCompanion = true
				}
			}
		}
	}
	if !sawCompanion {
		t.Fatalf("expected companion=true on second device in huddleParticipants, got %v", bEvs)
	}

	// 3. A third simultaneous device for the same user is rejected by MaxHuddleConnsPerUser.
	send(alice3, "huddleJoin", map[string]any{"channel": db.GeneralID, "muted": true})
	if a3Evs := events(alice3); len(a3Evs["chatError"]) == 0 || len(a3Evs["huddleJoined"]) != 0 {
		t.Fatalf("expected 3rd device rejected with chatError, got %v", a3Evs)
	}

	// 4. Device 3 joining with replaceOther=true cleanly kicks device 1 & 2 and takes over.
	events(alice1)
	events(alice2)
	send(alice3, "huddleJoin", map[string]any{"channel": db.GeneralID, "muted": false, "replaceOther": true})
	a3Evs := events(alice3)
	if len(a3Evs["huddleJoined"]) != 1 {
		t.Fatalf("alice3 replaceOther join failed: %v", a3Evs)
	}
	if existing := a3Evs["huddleJoined"][0]["peers"].([]any); len(existing) != 0 {
		t.Fatalf("expected 0 remaining peers after replacing alice1 & alice2, got %v", existing)
	}
	if k1 := events(alice1); len(k1["huddleKicked"]) != 1 {
		t.Fatalf("expected alice1 kicked when moved to alice3, got %v", k1)
	}
	if k2 := events(alice2); len(k2["huddleKicked"]) != 1 {
		t.Fatalf("expected alice2 kicked when moved to alice3, got %v", k2)
	}
}
