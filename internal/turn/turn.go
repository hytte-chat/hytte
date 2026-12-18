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
	"strconv"
	"strings"
	"time"

	"github.com/pion/logging"
	pionturn "github.com/pion/turn/v4"
)

const (
	DefaultPort          = 3478
	DefaultRealm         = "hytte"
	DefaultCredentialTTL = 12 * time.Hour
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
				PermissionHandler:     safePermissionHandler,
			},
		},
		ListenerConfigs: []pionturn.ListenerConfig{
			{
				Listener:              tcpLn,
				RelayAddressGenerator: relayGen,
				PermissionHandler:     safePermissionHandler,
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

// safePermissionHandler prevents the embedded TURN server from being abused as
// an SSRF bounce into host loopback, link-local cloud metadata (169.254.169.254),
// unspecified addresses, or multicast ranges. Loopback-to-loopback is permitted
// so local development and automated tests work cleanly.
func safePermissionHandler(clientAddr net.Addr, peerIP net.IP) bool {
	if peerIP == nil || peerIP.IsUnspecified() || peerIP.IsMulticast() || peerIP.IsLinkLocalUnicast() || peerIP.IsLinkLocalMulticast() {
		return false
	}
	if peerIP.IsLoopback() {
		return clientIsLoopback(clientAddr)
	}
	return true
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
