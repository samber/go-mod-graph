package proxy

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"syscall"
	"time"
)

// ErrBlockedAddress means the destination resolves to a private, loopback, link-local,
// multicast, reserved or cloud-metadata address.
var ErrBlockedAddress = errors.New("destination address is not allowed")

// ConnectTimeout bounds one TCP connection attempt (spec: 10 s connect).
const ConnectTimeout = 10 * time.Second

// extraBlocked lists ranges that the netip predicates (IsPrivate, IsLoopback, IsLinkLocal*,
// IsMulticast, IsUnspecified) do not cover. Cloud metadata endpoints live in these or in
// the link-local range: 169.254.169.254 (AWS, GCP, Azure, Clever Cloud), 100.100.100.200
// (Alibaba, inside CGNAT), 192.0.0.192 (Oracle, inside 192.0.0.0/24), fd00:ec2::254 (AWS, inside fc00::/7).
var extraBlocked = mustPrefixes(
	"0.0.0.0/8",       // "this network"
	"100.64.0.0/10",   // carrier-grade NAT
	"192.0.0.0/24",    // IETF protocol assignments
	"192.0.2.0/24",    // documentation
	"198.18.0.0/15",   // benchmarking
	"198.51.100.0/24", // documentation
	"203.0.113.0/24",  // documentation
	"240.0.0.0/4",     // reserved, includes 255.255.255.255
	"64:ff9b::/96",    // NAT64: embeds an IPv4 address that could be private
	"64:ff9b:1::/48",  // local-use NAT64
	"2001::/32",       // Teredo
	"2001:db8::/32",   // documentation
	"2002::/16",       // 6to4: embeds an IPv4 address that could be private
	"100::/64",        // discard-only
)

func mustPrefixes(cidrs ...string) []netip.Prefix {
	out := make([]netip.Prefix, 0, len(cidrs))
	for _, c := range cidrs {
		out = append(out, netip.MustParsePrefix(c))
	}
	return out
}

// IsBlockedAddr reports whether a connection to addr must be refused.
func IsBlockedAddr(addr netip.Addr) bool {
	// An IPv4-mapped IPv6 address (::ffff:127.0.0.1) reaches the IPv4 stack: judge the IPv4 form.
	addr = addr.Unmap().WithZone("")
	if !addr.IsValid() || addr.IsLoopback() || addr.IsPrivate() || addr.IsUnspecified() ||
		addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsInterfaceLocalMulticast() ||
		addr.IsMulticast() {
		return true
	}
	for _, p := range extraBlocked {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

// Resolver resolves host names. *net.Resolver satisfies it; tests inject a fake.
type Resolver interface {
	LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
}

// DialFunc opens a connection. It receives an IP literal address, never a host name.
type DialFunc func(ctx context.Context, network, addr string) (net.Conn, error)

// SafeDialer resolves the host itself, refuses the whole connection if any answer is blocked
// (a mixed answer is a rebinding signal), then dials the vetted IP literals.
type SafeDialer struct {
	Resolver Resolver
	// Dial opens the connection to a vetted IP. Defaults to DefaultDial.
	Dial DialFunc
}

// DialContext implements the http.Transport DialContext signature.
func (d SafeDialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("split dial address %q: %w", addr, err)
	}

	var ips []netip.Addr
	if ip, parseErr := netip.ParseAddr(host); parseErr == nil {
		ips = []netip.Addr{ip}
	} else {
		resolver := d.Resolver
		if resolver == nil {
			resolver = net.DefaultResolver
		}
		ips, err = resolver.LookupNetIP(ctx, "ip", host)
		if err != nil {
			return nil, fmt.Errorf("resolve %q: %w", host, err)
		}
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("resolve %q: no address", host)
	}
	for _, ip := range ips {
		if IsBlockedAddr(ip) {
			return nil, fmt.Errorf("%w: %s resolves to %s", ErrBlockedAddress, host, ip)
		}
	}

	dial := d.Dial
	if dial == nil {
		dial = DefaultDial
	}
	var lastErr error
	for _, ip := range ips {
		conn, dialErr := dial(ctx, network, net.JoinHostPort(ip.String(), port))
		if dialErr == nil {
			return conn, nil
		}
		lastErr = dialErr
	}
	return nil, lastErr
}

// DefaultDial dials with ConnectTimeout and re-checks the address at connect time,
// as a second layer behind the resolver check.
func DefaultDial(ctx context.Context, network, addr string) (net.Conn, error) {
	d := net.Dialer{
		Timeout: ConnectTimeout,
		Control: func(_, address string, _ syscall.RawConn) error {
			ap, err := netip.ParseAddrPort(address)
			if err != nil {
				return fmt.Errorf("parse dial address %q: %w", address, err)
			}
			if IsBlockedAddr(ap.Addr()) {
				return fmt.Errorf("%w: %s", ErrBlockedAddress, ap.Addr())
			}
			return nil
		},
	}
	return d.DialContext(ctx, network, addr)
}
