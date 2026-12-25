// Package egressguard makes outbound HTTP requests to targets someone else chose (an Agent Card's URL, a check's
// address) without letting them reach the machine's own network or the cloud's metadata service.
//
// A name is resolved once per connection, every address it resolves to is checked against a Policy, and the
// connection goes to a checked address literal: the name is never resolved again for that connection, so a name that
// answers differently the next time (DNS rebinding) cannot slip past the check. IPv6 forms that carry an IPv4 address
// (IPv4-mapped, IPv4-compatible, IPv4-translated, NAT64 64:ff9b::/96 and 6to4 2002::/16) are judged by that IPv4
// address. The Client also uses no proxy, refuses TLS below 1.2, credentials in URLs, schemes other than http and
// https, and the redirects its Options do not allow.
package egressguard

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
)

// Policy says which non-public addresses a request may reach.
type Policy string

const (
	// PublicOnly reaches public unicast addresses only. It is the default.
	PublicOnly Policy = "public_only"
	// AllowPrivate also reaches RFC 1918, fc00::/7 (ULA), fec0::/10, 100.64.0.0/10 (CGNAT), 192.0.0.0/24 and
	// 198.18/15 (the benchmark range, which fake-IP DNS proxies hand out).
	AllowPrivate Policy = "allow_private"
	// AllowLoopback also reaches loopback (127.0.0.0/8, ::1) and everything AllowPrivate reaches.
	AllowLoopback Policy = "allow_loopback"
)

// Valid says whether p is one of the three policies; "" is not (ParsePolicy reads it as PublicOnly).
func (p Policy) Valid() bool {
	switch p {
	case PublicOnly, AllowPrivate, AllowLoopback:
		return true
	}
	return false
}

// ParsePolicy reads a policy's name; "" is PublicOnly.
func ParsePolicy(s string) (Policy, error) {
	if s == "" {
		return PublicOnly, nil
	}
	if p := Policy(s); p.Valid() {
		return p, nil
	}
	return "", fmt.Errorf("egressguard: unknown policy %q (want %s, %s or %s)", s, PublicOnly, AllowPrivate, AllowLoopback)
}

// The errors a refusal wraps; test for them with errors.Is.
var (
	// ErrRefused: the target, or every address it resolves to, may not be reached under the policy.
	ErrRefused = errors.New("egressguard: refused")
	// ErrRedirect: a redirect was not followed (too many, another origin, a scheme, credentials or plain http).
	ErrRedirect = errors.New("egressguard: redirect not followed")
)

// Refused says why a connection to ip is refused under p, "" when it is allowed. An invalid policy counts as
// PublicOnly. The reasons are "unspecified", "link-local", "multicast", "reserved", "metadata", "loopback", "private"
// and "cgnat".
//
// Refused under every policy: unspecified (0.0.0.0/8, ::), link-local unicast and multicast (169.254/16 with the
// cloud metadata address in it, 224.0.0/24, fe80::/10, ff02::/16), multicast, 240/4 with the limited broadcast
// address, and the metadata addresses fd00:ec2::254 and 100.100.100.200. Loopback is refused unless p is
// AllowLoopback; private, CGNAT, 192.0.0/24 and 198.18/15 only under PublicOnly.
func Refused(ip net.IP, p Policy) string {
	a, ok := netip.AddrFromSlice(ip)
	if !ok {
		return "unspecified"
	}
	if !p.Valid() {
		p = PublicOnly
	}
	a = carriedIPv4(a)
	if a.Is4() {
		return refused4(a.As4(), p)
	}
	return refused6(a, p)
}

// carriedIPv4 is the IPv4 address an IPv6 address carries, or a unchanged. ::1 is IPv6 loopback, not an IPv4-compatible
// address.
func carriedIPv4(a netip.Addr) netip.Addr {
	if a.Is4() || a.Is4In6() {
		return a.Unmap()
	}
	if a == netip.IPv6Loopback() {
		return a
	}
	b := a.As16()
	zero := func(s []byte) bool {
		for _, x := range s {
			if x != 0 {
				return false
			}
		}
		return true
	}
	switch {
	case zero(b[:12]): // IPv4-compatible ::a.b.c.d (and :: itself, which stays unspecified as 0.0.0.0)
	case zero(b[:8]) && b[8] == 0xff && b[9] == 0xff && zero(b[10:12]): // IPv4-translated ::ffff:0:a.b.c.d
	case b[0] == 0x00 && b[1] == 0x64 && b[2] == 0xff && b[3] == 0x9b && zero(b[4:12]): // NAT64 64:ff9b::/96
	case b[0] == 0x20 && b[1] == 0x02: // 6to4 2002:aabb:ccdd::/48
		return netip.AddrFrom4([4]byte{b[2], b[3], b[4], b[5]})
	default:
		return a
	}
	return netip.AddrFrom4([4]byte{b[12], b[13], b[14], b[15]})
}

func refused4(b [4]byte, p Policy) string {
	switch {
	case b[0] == 0:
		return "unspecified"
	case b[0] == 169 && b[1] == 254, b[0] == 224 && b[1] == 0 && b[2] == 0:
		return "link-local"
	case b[0] >= 224 && b[0] <= 239:
		return "multicast"
	case b[0] >= 240:
		return "reserved"
	case b == [4]byte{100, 100, 100, 200}:
		return "metadata"
	case b[0] == 127:
		if p == AllowLoopback {
			return ""
		}
		return "loopback"
	case p != PublicOnly:
		return ""
	case b[0] == 10, b[0] == 172 && b[1]&0xf0 == 16, b[0] == 192 && b[1] == 168:
		return "private"
	case b[0] == 100 && b[1]&0xc0 == 64:
		return "cgnat"
	case b[0] == 192 && b[1] == 0 && b[2] == 0, b[0] == 198 && b[1]&0xfe == 18:
		return "reserved"
	}
	return ""
}

func refused6(a netip.Addr, p Policy) string {
	b := a.As16()
	switch {
	case a.IsUnspecified():
		return "unspecified"
	case a.IsLinkLocalUnicast(), a.IsLinkLocalMulticast():
		return "link-local"
	case a.IsMulticast():
		return "multicast"
	case a == netip.AddrFrom16([16]byte{0xfd, 0x00, 0x0e, 0xc2, 14: 0x02, 15: 0x54}): // fd00:ec2::254
		return "metadata"
	case a.IsLoopback():
		if p == AllowLoopback {
			return ""
		}
		return "loopback"
	case p != PublicOnly:
		return ""
	case b[0]&0xfe == 0xfc, b[0] == 0xfe && b[1]&0xc0 == 0xc0: // fc00::/7 ULA, fec0::/10 site-local
		return "private"
	}
	return ""
}
