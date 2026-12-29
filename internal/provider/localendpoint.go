package provider

import (
	"net/netip"
	"net/url"
	"slices"
	"strings"
)

// tailnetPrefix is RFC 6598's shared address space, which Tailscale numbers its machines from;
// netip's IsPrivate does not count it.
var tailnetPrefix = netip.MustParsePrefix("100.64.0.0/10")

// localSuffixes are the domains whose names only a local network answers: mDNS, the common router
// default, the two reserved for private use (RFC 8375, ICANN's .internal), RFC 6761's localhost and
// Tailscale's MagicDNS.
var localSuffixes = []string{".local", ".lan", ".home.arpa", ".internal", ".localhost", ".ts.net"}

// IsLocalEndpoint reports whether endpoint names a server on this machine or its own network, judged
// by the address alone: a loopback, private, link-local, unspecified or Tailscale address, a host
// name with no dot in it, or a name under one of localSuffixes.
//
// Nothing is resolved: the answer is asked for on every request, and a lookup would put a network
// round trip there. So a public name that points at a private address reads as hosted, and a proxy
// on this machine reads as local whatever it forwards to. An endpoint with no host in it (empty, no
// scheme) is not local.
func IsLocalEndpoint(endpoint string) bool {
	u, err := url.Parse(strings.TrimSpace(endpoint))
	if err != nil {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "" {
		return false
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		addr = addr.Unmap().WithZone("")
		return addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() ||
			addr.IsUnspecified() || tailnetPrefix.Contains(addr)
	}
	return !strings.Contains(host, ".") ||
		slices.ContainsFunc(localSuffixes, func(suffix string) bool { return strings.HasSuffix(host, suffix) })
}
