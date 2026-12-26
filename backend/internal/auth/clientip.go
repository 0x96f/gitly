package auth

import (
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// TrustedProxies is a list of networks whose X-Forwarded-For entries are
// believed. The zero value trusts nothing.
type TrustedProxies struct {
	prefixes []netip.Prefix
}

// defaultTrustedProxyCIDRs are loopback and private ranges. They cover the
// usual setup where Caddy and the web server run on the same host or Docker
// network as the backend.
var defaultTrustedProxyCIDRs = []string{
	"127.0.0.0/8",
	"::1/128",
	"10.0.0.0/8",
	"172.16.0.0/12",
	"192.168.0.0/16",
	"fc00::/7",
}

// DefaultTrustedProxies returns the loopback and private ranges trusted when
// GITLY_TRUSTED_PROXIES is unset.
func DefaultTrustedProxies() TrustedProxies {
	tp, err := ParseTrustedProxies(strings.Join(defaultTrustedProxyCIDRs, ","))
	if err != nil {
		panic(err)
	}
	return tp
}

// ParseTrustedProxies parses a comma-separated list of IP addresses and CIDR
// ranges. The single word "none" (any case) returns a list that trusts
// nothing. Any other entry that is not an IP or CIDR is an error.
func ParseTrustedProxies(raw string) (TrustedProxies, error) {
	raw = strings.TrimSpace(raw)
	if strings.EqualFold(raw, "none") {
		return TrustedProxies{}, nil
	}
	var tp TrustedProxies
	for _, part := range strings.Split(raw, ",") {
		entry := strings.TrimSpace(part)
		if entry == "" {
			continue
		}
		p, err := parseTrustedEntry(entry)
		if err != nil {
			return TrustedProxies{}, fmt.Errorf("invalid entry %q: want an IP address or CIDR such as 10.0.0.0/8, or the single word \"none\"", entry)
		}
		tp.prefixes = append(tp.prefixes, p)
	}
	if len(tp.prefixes) == 0 {
		return TrustedProxies{}, fmt.Errorf("no entries in %q: list IP addresses or CIDRs, or use \"none\" to trust no proxy", raw)
	}
	return tp, nil
}

func parseTrustedEntry(entry string) (netip.Prefix, error) {
	if strings.Contains(entry, "/") {
		p, err := netip.ParsePrefix(entry)
		if err != nil {
			return netip.Prefix{}, err
		}
		// Store ::ffff:a.b.c.d/n as the IPv4 range so it matches unmapped
		// client addresses.
		if p.Addr().Is4In6() && p.Bits() >= 96 {
			p = netip.PrefixFrom(p.Addr().Unmap(), p.Bits()-96)
		}
		return p.Masked(), nil
	}
	addr, err := netip.ParseAddr(entry)
	if err != nil {
		return netip.Prefix{}, err
	}
	if addr.Zone() != "" {
		return netip.Prefix{}, fmt.Errorf("zones are not allowed")
	}
	addr = addr.Unmap()
	return netip.PrefixFrom(addr, addr.BitLen()), nil
}

// Empty reports whether the list trusts no address.
func (tp TrustedProxies) Empty() bool {
	return len(tp.prefixes) == 0
}

// String returns the list as comma-separated CIDRs, or "none".
func (tp TrustedProxies) String() string {
	if tp.Empty() {
		return "none"
	}
	parts := make([]string, len(tp.prefixes))
	for i, p := range tp.prefixes {
		parts[i] = p.String()
	}
	return strings.Join(parts, ",")
}

// Contains reports whether addr is inside a trusted network.
func (tp TrustedProxies) Contains(addr netip.Addr) bool {
	if !addr.IsValid() {
		return false
	}
	addr = addr.Unmap().WithZone("")
	for _, p := range tp.prefixes {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

// ContainsString is Contains for a textual IP. Unparseable input is never
// trusted.
func (tp TrustedProxies) ContainsString(ip string) bool {
	addr, ok := parseForwardedAddr(ip)
	return ok && tp.Contains(addr)
}

// ClientIP returns the address of the client that sent r, for use as a rate
// limit key.
//
// When the direct peer (RemoteAddr) is a trusted proxy, it walks the
// X-Forwarded-For entries from right to left. Each proxy appends the address
// it saw, so entries to the right were added by proxies we trust and entries
// to the left may be made up by the client. The walk skips trusted addresses
// and returns the first untrusted one. If an entry does not parse, the walk
// stops and returns the last trusted hop to its right. If every entry is
// trusted, it returns the leftmost one.
//
// When the direct peer is not trusted, X-Forwarded-For is ignored. X-Real-IP
// and Forwarded are never read. IPv4-mapped IPv6 addresses are returned in
// IPv4 form, so one client has one key.
func ClientIP(r *http.Request, trusted TrustedProxies) string {
	remoteRaw := strings.TrimSpace(r.RemoteAddr)
	remote, ok := parseForwardedAddr(remoteRaw)
	if !ok {
		if host, _, err := net.SplitHostPort(remoteRaw); err == nil && host != "" {
			return host
		}
		if remoteRaw != "" {
			return remoteRaw
		}
		return "unknown"
	}
	if !trusted.Contains(remote) {
		return remote.String()
	}

	// Several X-Forwarded-For headers form one list, in order.
	var entries []string
	for _, v := range r.Header.Values("X-Forwarded-For") {
		entries = append(entries, strings.Split(v, ",")...)
	}

	current := remote
	for i := len(entries) - 1; i >= 0; i-- {
		addr, ok := parseForwardedAddr(entries[i])
		if !ok {
			break
		}
		if !trusted.Contains(addr) {
			return addr.String()
		}
		current = addr
	}
	return current.String()
}

// parseForwardedAddr parses an IP with an optional port, as found in
// RemoteAddr or an X-Forwarded-For entry. It drops any zone and unmaps
// IPv4-mapped IPv6 addresses.
func parseForwardedAddr(s string) (netip.Addr, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return netip.Addr{}, false
	}
	addr, err := netip.ParseAddr(s)
	if err != nil {
		ap, perr := netip.ParseAddrPort(s)
		if perr != nil {
			return netip.Addr{}, false
		}
		addr = ap.Addr()
	}
	return addr.Unmap().WithZone(""), true
}
