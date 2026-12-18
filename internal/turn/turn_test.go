package turn

import (
	"bytes"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/pion/logging"
	pionturn "github.com/pion/turn/v4"
)

func TestGenerateCredentialMatchesPionAuthHandler(t *testing.T) {
	const secret = "super-secret-turn-key"
	const realm = "chat.example.com"

	user, pass := GenerateCredential(secret, "alice@test", time.Hour)
	if !strings.HasSuffix(user, ":alicetest") {
		t.Fatalf("unexpected username format: %q", user)
	}
	if pass == "" {
		t.Fatal("empty credential")
	}

	// Verify pion's TURN REST auth handler accepts our generated username/password.
	lf := logging.NewDefaultLoggerFactory()
	auth := pionturn.LongTermTURNRESTAuthHandler(secret, lf.NewLogger("test"))
	key, ok := auth(user, realm, &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 12345})
	if !ok {
		t.Fatal("pion LongTermTURNRESTAuthHandler rejected generated credential")
	}
	wantKey := pionturn.GenerateAuthKey(user, realm, pass)
	if !bytes.Equal(key, wantKey) {
		t.Fatalf("auth key mismatch: got %x, want %x", key, wantKey)
	}

	// Expired credentials must be rejected.
	expUser, _ := GenerateCredentialAt(secret, "alice", time.Now().Add(-time.Minute))
	if _, ok := auth(expUser, realm, &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 12345}); ok {
		t.Fatal("expired credential should be rejected")
	}
}

func TestSafePermissionHandler(t *testing.T) {
	remote := &net.UDPAddr{IP: net.ParseIP("198.51.100.10"), Port: 40000}
	local := &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 40000}

	// Remote client cannot relay to metadata, loopback, multicast, or unspecified.
	for _, blocked := range []string{"169.254.169.254", "127.0.0.1", "::1", "0.0.0.0", "224.0.0.1", "fe80::1"} {
		if safePermissionHandler(remote, net.ParseIP(blocked)) {
			t.Errorf("remote client should not be allowed to relay to %s", blocked)
		}
	}
	// Remote client CAN relay to normal unicast peers.
	if !safePermissionHandler(remote, net.ParseIP("203.0.113.5")) {
		t.Error("remote client should be allowed to relay to public peer IP")
	}
	// Loopback client can relay to loopback (local dev/tests), still blocked from metadata.
	if !safePermissionHandler(local, net.ParseIP("127.0.0.1")) {
		t.Error("loopback client should be allowed to relay to loopback")
	}
	if safePermissionHandler(local, net.ParseIP("169.254.169.254")) {
		t.Error("loopback client should still be blocked from link-local metadata")
	}
}

func TestEmbeddedTurnServerAllocateAndRelay(t *testing.T) {
	srv, err := Start(Config{
		Bind:     "127.0.0.1",
		Port:     -1, // ephemeral
		PublicIP: "127.0.0.1",
		Realm:    "hytte-test",
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer srv.Close()

	if srv.Port() <= 0 {
		t.Fatalf("expected ephemeral port > 0, got %d", srv.Port())
	}
	if srv.Secret() == "" {
		t.Fatal("expected auto-generated TURN secret")
	}

	user, pass := GenerateCredential(srv.Secret(), "alice", time.Hour)

	conn, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("ListenPacket: %v", err)
	}
	defer conn.Close()

	client, err := pionturn.NewClient(&pionturn.ClientConfig{
		STUNServerAddr: net.JoinHostPort("127.0.0.1", strconv.Itoa(srv.Port())),
		TURNServerAddr: net.JoinHostPort("127.0.0.1", strconv.Itoa(srv.Port())),
		Conn:           conn,
		Username:       user,
		Password:       pass,
		Realm:          srv.Realm(),
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	defer client.Close()

	if err := client.Listen(); err != nil {
		t.Fatalf("client.Listen: %v", err)
	}

	relayConn, err := client.Allocate()
	if err != nil {
		t.Fatalf("client.Allocate: %v", err)
	}
	defer relayConn.Close()

	// Send a packet from an echo peer to the allocated relay address and verify receipt.
	echo, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("echo listen: %v", err)
	}
	defer echo.Close()

	payload := []byte("hello-through-hytte-turn")
	if _, err := relayConn.WriteTo(payload, echo.LocalAddr()); err != nil {
		t.Fatalf("relayConn.WriteTo: %v", err)
	}

	buf := make([]byte, 128)
	_ = echo.SetReadDeadline(time.Now().Add(3 * time.Second))
	n, from, err := echo.ReadFrom(buf)
	if err != nil {
		t.Fatalf("echo.ReadFrom: %v", err)
	}
	if string(buf[:n]) != string(payload) {
		t.Fatalf("relayed payload mismatch: got %q, want %q", buf[:n], payload)
	}
	if _, err := echo.WriteTo([]byte("pong"), from); err != nil {
		t.Fatalf("echo reply: %v", err)
	}

	_ = relayConn.SetReadDeadline(time.Now().Add(3 * time.Second))
	n, _, err = relayConn.ReadFrom(buf)
	if err != nil {
		t.Fatalf("relayConn.ReadFrom: %v", err)
	}
	if string(buf[:n]) != "pong" {
		t.Fatalf("echo reply mismatch: got %q, want pong", buf[:n])
	}
}
