package boundedhttp

import (
	"net/netip"
	"slices"
)

// Metadata and platform services that hand out credentials or trust the caller,
// at addresses that no general rule below covers. Go calls all those that start
// with "fd" private.
var metadata = []netip.Prefix{
	netip.MustParsePrefix("fd00:ec2::/32"),             // AWS
	netip.MustParsePrefix("fd20:ce::254/128"),          // Google Cloud
	netip.MustParsePrefix("fd00:c1::a9fe:a9fe/128"),    // Oracle Cloud
	netip.MustParsePrefix("fd00:42::42/128"),           // Scaleway
	netip.MustParsePrefix("fd00:a9fe:a9fe::1/128"),     // Akamai (Linode)
	netip.MustParsePrefix("fd00:100:100:100::200/128"), // Alibaba Cloud
	netip.MustParsePrefix("100.100.100.200/32"),        // Alibaba Cloud
	netip.MustParsePrefix("168.63.129.16/32"),          // Azure
	netip.MustParsePrefix("192.0.0.192/32"),            // Oracle Cloud
}

var (
	thisNetwork = netip.MustParsePrefix("0.0.0.0/8") // Linux sends 0.0.0.0 to itself
	broadcast   = netip.MustParseAddr("255.255.255.255")
	nat64       = netip.MustParsePrefix("64:ff9b::/96")
	localNAT64  = netip.MustParsePrefix("64:ff9b:1::/48")
	translated  = netip.MustParsePrefix("::ffff:0:0:0/96")
	sixToFour   = netip.MustParsePrefix("2002::/16")
	compatible  = netip.MustParsePrefix("::/96")
)

// IsLocal reports whether a is loopback or private, and not forbidden.
func IsLocal(a netip.Addr) bool {
	a = a.Unmap().WithZone("")
	return !IsForbidden(a) && (a.IsLoopback() || a.IsPrivate())
}

// IsForbidden reports whether a must never be contacted: link-local, cloud
// metadata, unspecified, multicast and invalid addresses. An IPv4 address
// inside an IPv6 one is judged too, because a gateway may translate it.
func IsForbidden(a netip.Addr) bool {
	a = a.Unmap().WithZone("")
	if a.IsLoopback() {
		return false
	}
	if !a.IsValid() || a.IsUnspecified() || a.IsMulticast() || a.IsLinkLocalUnicast() ||
		a == broadcast || thisNetwork.Contains(a) ||
		slices.ContainsFunc(metadata, func(p netip.Prefix) bool { return p.Contains(a) }) {
		return true
	}
	if a.Is4() {
		return false
	}
	b := a.As16()
	switch {
	case localNAT64.Contains(a):
		return true // the network decides where in it the IPv4 address goes
	case nat64.Contains(a), compatible.Contains(a), translated.Contains(a):
		return IsForbidden(netip.AddrFrom4([4]byte(b[12:16])))
	case sixToFour.Contains(a):
		return IsForbidden(netip.AddrFrom4([4]byte(b[2:6])))
	}
	return false
}
