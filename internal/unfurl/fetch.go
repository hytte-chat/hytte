// Package unfurl fetches link previews and proxies media for them, without
// letting a link reach anything but the public internet.
package unfurl

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"
)

// UserAgent is sent with every request. Embed fixers answer link-preview
// bots only; this one says honestly what it is and which bot it acts like.
var UserAgent = "hytte-linkpreview/1 (+https://hyttechat.com; like facebookexternalhit/1.1)"

var (
	ErrBadURL     = errors.New("not a previewable link")
	ErrBlocked    = errors.New("address not allowed")
	ErrTooLarge   = errors.New("response too large")
	ErrBadContent = errors.New("unsupported content")
)

const maxRedirects = 5

// blockedPrefixes are non-public ranges netip's predicates don't cover.
var blockedPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),       // "this network"
	netip.MustParsePrefix("100.64.0.0/10"),   // CGNAT
	netip.MustParsePrefix("192.0.0.0/24"),    // IETF protocol assignments
	netip.MustParsePrefix("192.0.2.0/24"),    // TEST-NET-1
	netip.MustParsePrefix("198.18.0.0/15"),   // benchmarking
	netip.MustParsePrefix("198.51.100.0/24"), // TEST-NET-2
	netip.MustParsePrefix("203.0.113.0/24"),  // TEST-NET-3
	netip.MustParsePrefix("240.0.0.0/4"),     // reserved + broadcast
	netip.MustParsePrefix("64:ff9b::/96"),    // NAT64: may embed a private IPv4
	netip.MustParsePrefix("64:ff9b:1::/48"),  // local-use NAT64
	netip.MustParsePrefix("2002::/16"),       // 6to4: may embed a private IPv4
	netip.MustParsePrefix("2001:db8::/32"),   // documentation
	netip.MustParsePrefix("100::/64"),        // discard
	netip.MustParsePrefix("2001::/32"),       // Teredo (I-10)
	netip.MustParsePrefix("::/96"),           // IPv4-compatible IPv6 (I-10)
	netip.MustParsePrefix("fec0::/10"),       // deprecated IPv6 site-local (I-10)
	netip.MustParsePrefix("2001:2::/48"),     // IPv6 benchmarking (I-10)
	netip.MustParsePrefix("2001:10::/28"),    // ORCHID (I-10)
	netip.MustParsePrefix("2001:20::/28"),    // ORCHIDv2 (I-10)
	netip.MustParsePrefix("192.88.99.0/24"),  // 6to4 relay anycast (I-10)
	netip.MustParsePrefix("::ffff:0:0:0/96"), // SIIT IPv4-translated (I-10)
}

// PublicIP reports whether ip is a public unicast address.
func PublicIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsValid() || ip.IsLoopback() || ip.IsPrivate() || ip.IsUnspecified() || ip.IsMulticast() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsInterfaceLocalMulticast() {
		return false
	}
	for _, p := range blockedPrefixes {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

// Fetcher makes outgoing requests for previews and media. Every connection
// is checked after DNS resolution, so redirects and DNS rebinding can't
// reach private addresses.
type Fetcher struct {
	// AllowPrivate and AnyPort lift the address and port checks (tests).
	AllowPrivate bool
	AnyPort      bool

	page  *http.Client // short requests: pages, images
	media *http.Client // streaming video: no overall deadline
}

// NewFetcher returns a Fetcher with the network guard installed.
func NewFetcher() *Fetcher {
	f := &Fetcher{}
	f.page = f.client(5 * time.Second)
	f.media = f.client(0)
	return f
}

func (f *Fetcher) client(timeout time.Duration) *http.Client {
	dialer := &net.Dialer{Timeout: 5 * time.Second, Control: f.control}
	tr := &http.Transport{
		Proxy:                 nil, // a proxy would make the guard check the proxy, not the target
		DialContext:           dialer.DialContext,
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: 10 * time.Second,
		MaxIdleConns:          32,
		IdleConnTimeout:       60 * time.Second,
		ForceAttemptHTTP2:     true,
	}
	return &http.Client{
		Transport: tr,
		Timeout:   timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= maxRedirects {
				return errors.New("too many redirects")
			}
			return f.CheckURL(req.URL)
		},
	}
}

// control runs on every connection attempt with the resolved address.
func (f *Fetcher) control(network, address string, _ syscall.RawConn) error {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return ErrBlocked
	}
	if !f.AnyPort && port != "80" && port != "443" {
		return ErrBlocked
	}
	ip, err := netip.ParseAddr(host)
	if err != nil || (!f.AllowPrivate && !PublicIP(ip)) {
		return ErrBlocked
	}
	return nil
}

// CheckURL accepts http(s) URLs on standard ports without credentials.
func (f *Fetcher) CheckURL(u *url.URL) error {
	if u == nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return ErrBadURL
	}
	if p := u.Port(); p != "" && !f.AnyPort && p != "80" && p != "443" {
		return ErrBadURL
	}
	host := u.Hostname()
	if ip, err := netip.ParseAddr(host); err == nil && !f.AllowPrivate && !PublicIP(ip) {
		return ErrBlocked
	}
	if !f.AllowPrivate && (strings.EqualFold(host, "localhost") || strings.HasSuffix(strings.ToLower(host), ".localhost")) {
		return ErrBlocked
	}
	return nil
}

// ParseURL parses and checks a link.
func (f *Fetcher) ParseURL(raw string) (*url.URL, error) {
	if len(raw) > 2048 {
		return nil, ErrBadURL
	}
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil, ErrBadURL
	}
	u.Fragment = ""
	return u, f.CheckURL(u)
}

func (f *Fetcher) get(ctx context.Context, c *http.Client, u *url.URL, accept string, hdr http.Header) (*http.Response, error) {
	if err := f.CheckURL(u); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, ErrBadURL
	}
	req.Header.Set("User-Agent", UserAgent)
	req.Header.Set("Accept", accept)
	req.Header.Set("Accept-Language", "en")
	for k, v := range hdr {
		req.Header[k] = v
	}
	resp, err := c.Do(req)
	if err != nil {
		var uerr *url.Error
		if errors.As(err, &uerr) && errors.Is(uerr.Err, ErrBlocked) {
			return nil, ErrBlocked
		}
		var oerr *net.OpError
		if errors.As(err, &oerr) && errors.Is(oerr.Err, ErrBlocked) {
			return nil, ErrBlocked
		}
		if strings.Contains(err.Error(), ErrBlocked.Error()) {
			return nil, ErrBlocked
		}
		return nil, fmt.Errorf("fetching: %w", err)
	}
	return resp, nil
}
