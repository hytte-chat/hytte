// Package netguard decides which IP addresses hytte may connect to on a
// user's behalf (link previews, media proxy, the embedded TURN relay), so
// none of them can be used to reach private or host-internal services.
package netguard

import "net/netip"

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
