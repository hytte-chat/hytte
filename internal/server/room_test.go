package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"hyttechat.com/hytte/internal/db"
)

func newRoomTestEnv(t *testing.T) (*notifyEnv, *settingsStore, *roomHub, *httptest.Server) {
	t.Helper()
	e := newNotifyEnv(t)
	settings, err := newSettingsStore(e.db, nil)
	if err != nil {
		t.Fatal(err)
	}
	rooms := newRoomHub()
	t.Cleanup(rooms.Close)
	auth := &authHandlers{db: e.db, settings: settings, limiter: newAuthLimiter(false)}
	roomRoutes(e.mux, &roomHandlers{
		auth:          auth,
		settings:      settings,
		rooms:         rooms,
		tmpl:          mustTemplate("room", "static/templates/room.html"),
		staticVersion: "test",
	})
	srv := httptest.NewServer(e.mux)
	t.Cleanup(srv.Close)
	return e, settings, rooms, srv
}

func dialRoomWS(t *testing.T, srv *httptest.Server, roomID, cookieTok string) (*websocket.Conn, *http.Response, error) {
	t.Helper()
	// L-10: no room id in the URL; it is the first frame.
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/room/ws"
	hdr := http.Header{}
	if cookieTok != "" {
		hdr.Set("Cookie", sessionCookie+"="+cookieTok)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{HTTPHeader: hdr})
	if err != nil {
		return c, resp, err
	}
	join, _ := json.Marshal(map[string]string{"type": "join", "roomId": roomID})
	if err := c.Write(ctx, websocket.MessageText, join); err != nil {
		return nil, resp, err
	}
	return c, resp, nil
}

func readRoomJSON(t *testing.T, c *websocket.Conn) map[string]any {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, raw, err := c.Read(ctx)
	if err != nil {
		t.Fatalf("reading room ws: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("unmarshal room ws: %v", err)
	}
	return m
}

func TestDisposableRoomPoliciesAndBlindRelay(t *testing.T) {
	e, settings, rooms, srv := newRoomTestEnv(t)
	roomID := "0123456789abcdef0123456789abcdef"

	// 1. Default policy is "members": guest rejected (401), member allowed.
	if _, resp, err := dialRoomWS(t, srv, roomID, ""); err == nil || resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for guest under members policy, got resp=%v err=%v", resp, err)
	}
	// Invalid room ID rejected even for authenticated member.
	bad, _, err := dialRoomWS(t, srv, "not-valid-hex", e.toks["alice"])
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	rctx, rcancel := context.WithTimeout(context.Background(), 3*time.Second)
	_, _, err = bad.Read(rctx)
	rcancel()
	if websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
		t.Fatalf("invalid room id: got %v, want policy-violation close", err)
	}

	// 2. Policy "off": even authenticated members get 403 on page & WS.
	if err := settings.set(db.SettingDisposableRooms, "off"); err != nil {
		t.Fatal(err)
	}
	if _, resp, err := dialRoomWS(t, srv, roomID, e.toks["alice"]); err == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 under off policy, got resp=%v err=%v", resp, err)
	}
	pageRec := httptest.NewRecorder()
	e.mux.ServeHTTP(pageRec, httptest.NewRequest("GET", "/room", nil))
	if pageRec.Code != http.StatusForbidden {
		t.Fatalf("GET /room under off policy = %d, want 403", pageRec.Code)
	}

	// 3. Policy "anyone": guests can connect, blind-relay, and auto-burn on last leave.
	if err := settings.set(db.SettingDisposableRooms, "anyone"); err != nil {
		t.Fatal(err)
	}
	c1, _, err := dialRoomWS(t, srv, roomID, "")
	if err != nil {
		t.Fatalf("guest c1 dial failed: %v", err)
	}
	j1 := readRoomJSON(t, c1)
	if j1["type"] != "joined" || int(j1["count"].(float64)) != 1 {
		t.Fatalf("unexpected c1 joined: %v", j1)
	}

	c2, _, err := dialRoomWS(t, srv, roomID, "")
	if err != nil {
		t.Fatalf("guest c2 dial failed: %v", err)
	}
	j2 := readRoomJSON(t, c2)
	if j2["type"] != "joined" || int(j2["count"].(float64)) != 2 {
		t.Fatalf("unexpected c2 joined: %v", j2)
	}
	p1 := readRoomJSON(t, c1)
	if p1["type"] != "peers" || int(p1["count"].(float64)) != 2 {
		t.Fatalf("expected peers count=2 on c1, got %v", p1)
	}

	// Blind relay: c1 sends opaque {iv, ct}, both receive it verbatim.
	payload, _ := json.Marshal(map[string]string{"type": "relay", "iv": "MTIzNDU2Nzg5MDEy", "ct": "Y2lwaGVydGV4dA=="})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := c1.Write(ctx, websocket.MessageText, payload); err != nil {
		t.Fatalf("c1 write: %v", err)
	}
	r1 := readRoomJSON(t, c1)
	r2 := readRoomJSON(t, c2)
	if r1["type"] != "relay" || r2["type"] != "relay" || r2["ct"] != "Y2lwaGVydGV4dA==" {
		t.Fatalf("unexpected relay payloads: r1=%v r2=%v", r1, r2)
	}

	// Auto-burn on last leave: closing c1 drops count to 1; closing c2 deletes room from memory.
	_ = c1.Close(websocket.StatusNormalClosure, "bye")
	p2 := readRoomJSON(t, c2)
	if p2["type"] != "peers" || int(p2["count"].(float64)) != 1 {
		t.Fatalf("expected peers count=1 after c1 left, got %v", p2)
	}
	_ = c2.Close(websocket.StatusNormalClosure, "bye")

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		rCnt, pCnt := rooms.activeCount()
		if rCnt == 0 && pCnt == 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if rCnt, pCnt := rooms.activeCount(); rCnt != 0 || pCnt != 0 {
		t.Fatalf("expected room auto-burned when last peer left, got rooms=%d peers=%d", rCnt, pCnt)
	}

	// 4. Manual burn: wipes room immediately and notifies every peer.
	b1, _, err := dialRoomWS(t, srv, roomID, "")
	if err != nil {
		t.Fatal(err)
	}
	_ = readRoomJSON(t, b1)
	b2, _, err := dialRoomWS(t, srv, roomID, "")
	if err != nil {
		t.Fatal(err)
	}
	_ = readRoomJSON(t, b2)
	_ = readRoomJSON(t, b1) // peers=2

	burnPkt, _ := json.Marshal(map[string]string{"type": "burn", "iv": "aXY=", "ct": "YnVybg=="})
	if err := b1.Write(ctx, websocket.MessageText, burnPkt); err != nil {
		t.Fatal(err)
	}
	ev1 := readRoomJSON(t, b1)
	ev2 := readRoomJSON(t, b2)
	if ev1["type"] != "burned" || ev2["type"] != "burned" {
		t.Fatalf("expected burned events on both peers, got ev1=%v ev2=%v", ev1, ev2)
	}
	if rCnt, pCnt := rooms.activeCount(); rCnt != 0 || pCnt != 0 {
		t.Fatalf("expected room immediately deleted on burn, got rooms=%d peers=%d", rCnt, pCnt)
	}
	_ = b1.Close(websocket.StatusNormalClosure, "")
	_ = b2.Close(websocket.StatusNormalClosure, "")
}

func TestRoomClientQueuedBytesCap(t *testing.T) {
	c := &roomClient{id: "slow", send: make(chan []byte, 32)}
	chunk := make([]byte, 6<<20) // 6 MiB
	if !c.enqueue(chunk) || !c.enqueue(chunk) {
		t.Fatal("first two 6 MiB frames (12 MiB <= 16 MiB cap) should enqueue")
	}
	if c.enqueue(chunk) {
		t.Fatal("third 6 MiB frame (18 MiB > 16 MiB cap) must be rejected to prevent OOM")
	}
	if got := c.queuedBytes.Load(); got != 12<<20 {
		t.Fatalf("queuedBytes = %d, want %d", got, 12<<20)
	}
}

// L-5: one member can't hold every room slot.
func TestRoomConnectionsCappedPerOwner(t *testing.T) {
	e, _, _, srv := newRoomTestEnv(t)
	var conns []*websocket.Conn
	for i := 0; i < maxRoomConnsPerOwner; i++ {
		c, _, err := dialRoomWS(t, srv, fmt.Sprintf("%032x", i), e.toks["alice"])
		if err != nil {
			t.Fatalf("conn %d: %v", i, err)
		}
		readRoomJSON(t, c)
		conns = append(conns, c)
	}
	if _, resp, err := dialRoomWS(t, srv, fmt.Sprintf("%032x", 99), e.toks["alice"]); err == nil || resp == nil || resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("conn over the cap: resp=%v err=%v", resp, err)
	}
	// Someone else still gets in.
	if c, _, err := dialRoomWS(t, srv, fmt.Sprintf("%032x", 99), e.toks["bob"]); err != nil {
		t.Fatalf("other member blocked: %v", err)
	} else {
		c.CloseNow()
	}
	for _, c := range conns {
		c.CloseNow()
	}
}
