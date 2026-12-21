// Package turn provides RFC-style time-limited TURN REST credentials (compatible
// with Coturn's --use-auth-secret and pion/turn) plus an optional embedded
// pure-Go STUN/TURN relay server so self-hosters can keep deploying a single
// static hytte binary even behind strict NATs.
package turn

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"hyttechat.com/hytte/internal/netguard"

	"github.com/pion/logging"
	pionturn "github.com/pion/turn/v4"
)

const (
	DefaultPort  = 3478
	DefaultRealm = "hytte"
	// DefaultCredentialTTL bounds how long leaked huddle TURN credentials
	// work (M-3). pion re-checks the expiry on every allocation refresh, so
	// it also caps a relayed call's length: keep it above any normal call.
	DefaultCredentialTTL = 4 * time.Hour
)

// GenerateCredential produces a draft-uberti-behave-turn-rest-00 time-limited
// username ("<unix-expiry>:<user>") and base64 HMAC-SHA1 credential.
func GenerateCredential(secret, user string, ttl time.Duration) (username, credential string) {
	if ttl <= 0 {
		ttl = DefaultCredentialTTL
	}
	return GenerateCredentialAt(secret, user, time.Now().Add(ttl))
}

// GenerateCredentialAt produces a time-limited TURN REST credential expiring at exp.
func GenerateCredentialAt(secret, user string, exp time.Time) (username, credential string) {
	cleanUser := sanitizeUser(user)
	if cleanUser == "" {
		cleanUser = "hytte"
	}
	username = fmt.Sprintf("%d:%s", exp.Unix(), cleanUser)
	mac := hmac.New(sha1.New, []byte(secret))
	_, _ = mac.Write([]byte(username))
	credential = base64.StdEncoding.EncodeToString(mac.Sum(nil))
	return username, credential
}

func sanitizeUser(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// RandomSecret returns a 32-byte cryptographically random hex secret for an
// ephemeral embedded TURN server when HYTTE_TURN_SECRET is not set.
func RandomSecret() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// Config configures the embedded STUN/TURN server.
type Config struct {
	Bind     string // Listen address (default "0.0.0.0")
	Port     int    // UDP + TCP listen port (default 3478; pass -1 for ephemeral test port)
	PublicIP string // Public IP advertised in relay candidates (required unless resolved)
	Domain   string // Optional fallback hostname to resolve when PublicIP is empty
	Realm    string // TURN realm (default "hytte")
	Secret   string // Shared HMAC secret (generated randomly if empty)
	MinPort  uint16 // Optional UDP relay port range lower bound (both MinPort & MaxPort required)
	MaxPort  uint16 // Optional UDP relay port range upper bound
}

// Server wraps a running embedded pion/turn server.
type Server struct {
	srv      *pionturn.Server
	udpConn  net.PacketConn
	tcpLn    net.Listener
	port     int
	publicIP net.IP
	realm    string
	secret   string
}

// Start starts the embedded UDP+TCP STUN/TURN server.
func Start(cfg Config) (*Server, error) {
	bind := strings.TrimSpace(cfg.Bind)
	if bind == "" {
		bind = "0.0.0.0"
	}
	port := cfg.Port
	if port == 0 {
		port = DefaultPort
	} else if port < 0 {
		port = 0 // ephemeral port for tests
	}
	realm := strings.TrimSpace(cfg.Realm)
	if realm == "" {
		realm = DefaultRealm
	}
	secret := strings.TrimSpace(cfg.Secret)
	if secret == "" {
		var err error
		secret, err = RandomSecret()
		if err != nil {
			return nil, fmt.Errorf("generating TURN secret: %w", err)
		}
	}

	publicIP, err := resolvePublicIP(cfg.PublicIP, cfg.Domain, bind)
	if err != nil {
		return nil, err
	}

	udpAddr := net.JoinHostPort(bind, strconv.Itoa(port))
	udpConn, err := net.ListenPacket("udp4", udpAddr)
	if err != nil {
		return nil, fmt.Errorf("TURN UDP listen on %s: %w", udpAddr, err)
	}
	actualPort := udpConn.LocalAddr().(*net.UDPAddr).Port

	// Also listen on TCP on the same port so clients behind UDP-blocking
	// corporate firewalls can still relay media over TURN/TCP.
	tcpAddr := net.JoinHostPort(bind, strconv.Itoa(actualPort))
	tcpLn, err := net.Listen("tcp4", tcpAddr)
	if err != nil {
		_ = udpConn.Close()
		return nil, fmt.Errorf("TURN TCP listen on %s: %w", tcpAddr, err)
	}

	var relayGen pionturn.RelayAddressGenerator
	if cfg.MinPort > 0 && cfg.MaxPort >= cfg.MinPort {
		relayGen = &pionturn.RelayAddressGeneratorPortRange{
			RelayAddress: publicIP,
			Address:      bind,
			MinPort:      cfg.MinPort,
			MaxPort:      cfg.MaxPort,
		}
	} else {
		relayGen = &pionturn.RelayAddressGeneratorStatic{
			RelayAddress: publicIP,
			Address:      bind,
		}
	}

	guard := newPermissionGuard(publicIP)

	lf := logging.NewDefaultLoggerFactory()
	lf.DefaultLogLevel = logging.LogLevelWarn

	authHandler := pionturn.LongTermTURNRESTAuthHandler(secret, lf.NewLogger("turn-auth"))

	srv, err := pionturn.NewServer(pionturn.ServerConfig{
		Realm:         realm,
		AuthHandler:   authHandler,
		LoggerFactory: lf,
		PacketConnConfigs: []pionturn.PacketConnConfig{
			{
				PacketConn:            udpConn,
				RelayAddressGenerator: relayGen,
				PermissionHandler:     guard.allow,
			},
		},
		ListenerConfigs: []pionturn.ListenerConfig{
			{
				Listener:              tcpLn,
				RelayAddressGenerator: relayGen,
				PermissionHandler:     guard.allow,
			},
		},
	})
	if err != nil {
		_ = tcpLn.Close()
		_ = udpConn.Close()
		return nil, fmt.Errorf("starting embedded TURN server: %w", err)
	}

	return &Server{
		srv:      srv,
		udpConn:  udpConn,
		tcpLn:    tcpLn,
		port:     actualPort,
		publicIP: publicIP,
		realm:    realm,
		secret:   secret,
	}, nil
}

// Close shuts down the embedded TURN server and its sockets.
func (s *Server) Close() error {
	if s == nil {
		return nil
	}
	var errs []error
	if s.srv != nil {
		if err := s.srv.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (s *Server) Port() int        { return s.port }
func (s *Server) PublicIP() net.IP { return s.publicIP }
func (s *Server) Realm() string    { return s.realm }
func (s *Server) Secret() string   { return s.secret }

// resolvePublicIP determines the relay IP advertised to peers.
func resolvePublicIP(explicit, domain, bind string) (net.IP, error) {
	if s := strings.TrimSpace(explicit); s != "" {
		ip := net.ParseIP(s)
		if ip == nil {
			return nil, fmt.Errorf("invalid --turn-public-ip %q (must be an IPv4 or IPv6 address)", s)
		}
		return ip, nil
	}
	if ip := net.ParseIP(bind); ip != nil && ip.IsLoopback() {
		return ip, nil
	}
	if d := strings.TrimSpace(domain); d != "" {
		if ips, err := net.LookupIP(d); err == nil {
			for _, ip := range ips {
				if v4 := ip.To4(); v4 != nil {
					return v4, nil
				}
			}
			if len(ips) > 0 {
				return ips[0], nil
			}
		}
	}
	return nil, errors.New("--turn-enable requires --turn-public-ip (or a resolvable --domain) so peers know the server's reachable relay IP")
}

// permissionGuard decides which peers the embedded TURN server relays to,
// so it can't be used as an SSRF bounce into the host or its networks (M-3):
//
//   - never: unspecified, multicast, link-local (cloud metadata
//     169.254.169.254) or any other address of this host;
//   - loopback only for loopback clients (local development and tests);
//   - the advertised relay IP itself, so two relayed peers can reach each
//     other's allocations;
//   - otherwise only public unicast addresses (netguard.PublicIP). When the
//     server itself advertises a private address (a LAN-only deployment)
//     private-range peers are allowed too, since that is where clients are.
type permissionGuard struct {
	relay netip.Addr
	lan   bool

	mu      sync.Mutex
	self    map[netip.Addr]bool
	selfAt  time.Time
	listIPs func() ([]net.Addr, error)
}

func newPermissionGuard(relay net.IP) *permissionGuard {
	g := &permissionGuard{listIPs: net.InterfaceAddrs}
	if a, ok := netip.AddrFromSlice(relay); ok {
		g.relay = a.Unmap()
		g.lan = !netguard.PublicIP(g.relay) && !g.relay.IsLoopback()
	}
	return g
}

// selfIPs returns this host's interface addresses, refreshed every minute.
func (g *permissionGuard) selfIPs() map[netip.Addr]bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.self != nil && time.Since(g.selfAt) < time.Minute {
		return g.self
	}
	m := map[netip.Addr]bool{}
	if addrs, err := g.listIPs(); err == nil {
		for _, a := range addrs {
			if p, err := netip.ParsePrefix(a.String()); err == nil {
				m[p.Addr().Unmap()] = true
			} else if ip, err := netip.ParseAddr(a.String()); err == nil {
				m[ip.Unmap()] = true
			}
		}
	}
	g.self, g.selfAt = m, time.Now()
	return m
}

var cgnat = netip.MustParsePrefix("100.64.0.0/10")

func (g *permissionGuard) allow(clientAddr net.Addr, peerIP net.IP) bool {
	peer, ok := netip.AddrFromSlice(peerIP)
	if !ok {
		return false
	}
	peer = peer.Unmap()
	switch {
	case !peer.IsValid(), peer.IsUnspecified(), peer.IsMulticast(), peer.IsLinkLocalUnicast(),
		peer.IsLinkLocalMulticast(), peer.IsInterfaceLocalMulticast():
		return false
	case peer.IsLoopback():
		return clientIsLoopback(clientAddr)
	case g.relay.IsValid() && peer == g.relay:
		return true
	case g.selfIPs()[peer]:
		return false
	case netguard.PublicIP(peer):
		return true
	case g.lan && (peer.IsPrivate() || cgnat.Contains(peer)):
		return true
	}
	return false
}

func clientIsLoopback(addr net.Addr) bool {
	switch a := addr.(type) {
	case *net.UDPAddr:
		return a.IP != nil && a.IP.IsLoopback()
	case *net.TCPAddr:
		return a.IP != nil && a.IP.IsLoopback()
	default:
		if addr == nil {
			return false
		}
		host, _, err := net.SplitHostPort(addr.String())
		if err != nil {
			return false
		}
		ip := net.ParseIP(host)
		return ip != nil && ip.IsLoopback()
	}
}
