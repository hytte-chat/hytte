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

func testGuard(relay string, self ...string) *permissionGuard {
	g := newPermissionGuard(net.ParseIP(relay))
	g.listIPs = func() ([]net.Addr, error) {
		var out []net.Addr
		for _, s := range append([]string{"127.0.0.1/8", "::1/128"}, self...) {
			ip, n, _ := net.ParseCIDR(s)
			n.IP = ip
			out = append(out, n)
		}
		return out, nil
	}
	return g
}

// M-3 (audit-artefacts turn PoC): relaying into the host's networks.
func TestPermissionGuard(t *testing.T) {
	remote := &net.UDPAddr{IP: net.ParseIP("198.51.100.10"), Port: 40000}
	local := &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 40000}
	g := testGuard("8.8.4.4", "10.0.0.5/24", "172.17.0.1/16", "8.8.4.4/32", "8.8.8.200/24")

	for _, blocked := range []string{
		"169.254.169.254", "127.0.0.1", "::1", "0.0.0.0", "224.0.0.1", "fe80::1",
		"10.0.0.1", "192.168.1.1", "172.17.0.2", "fd00::1", "100.64.0.1", // private / ULA / CGNAT
		"64:ff9b::a00:1", "::ffff:10.0.0.1", "2002:a00:1::", // embedded private IPv4
		"203.0.113.5", "240.0.0.1", // reserved
		"8.8.8.200", // another address of this host
	} {
		if g.allow(remote, net.ParseIP(blocked)) {
			t.Errorf("remote client may relay to %s", blocked)
		}
	}
	for _, ok := range []string{"8.8.8.8", "1.1.1.1", "2606:4700::1111", "8.8.4.4" /* relay↔relay */} {
		if !g.allow(remote, net.ParseIP(ok)) {
			t.Errorf("remote client should relay to %s", ok)
		}
	}
	if !g.allow(local, net.ParseIP("127.0.0.1")) {
		t.Error("loopback client should relay to loopback")
	}
	if g.allow(local, net.ParseIP("169.254.169.254")) || g.allow(local, net.ParseIP("10.0.0.1")) {
		t.Error("loopback client reached metadata / private range")
	}

	// LAN-only deployment: private peers are where the clients are, but the
	// host itself and metadata stay off limits.
	lan := testGuard("192.168.1.10", "192.168.1.10/24")
	if !lan.allow(remote, net.ParseIP("192.168.1.20")) || !lan.allow(remote, net.ParseIP("192.168.1.10")) {
		t.Error("LAN deployment should relay between LAN peers")
	}
	if lan.allow(remote, net.ParseIP("169.254.169.254")) || lan.allow(remote, net.ParseIP("127.0.0.1")) {
		t.Error("LAN deployment reached metadata / loopback")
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
