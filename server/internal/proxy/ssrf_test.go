package proxy

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIsBlockedAddr(t *testing.T) {
	tests := []struct {
		ip      string
		blocked bool
	}{
		{"127.0.0.1", true},
		{"127.255.255.255", true},
		{"10.0.0.1", true},
		{"172.16.0.1", true},
		{"172.31.255.255", true},
		{"172.32.0.1", false},
		{"192.168.1.1", true},
		{"169.254.169.254", true}, // cloud metadata
		{"169.254.0.1", true},
		{"100.64.0.1", true},
		{"100.100.100.200", true}, // Alibaba metadata
		{"192.0.0.192", true},     // Oracle metadata
		{"0.0.0.0", true},
		{"0.1.2.3", true},
		{"224.0.0.1", true},
		{"239.255.255.255", true},
		{"255.255.255.255", true},
		{"240.0.0.1", true},
		{"198.18.0.1", true},
		{"::1", true},
		{"::", true},
		{"fe80::1", true},
		{"fc00::1", true},
		{"fd00:ec2::254", true}, // AWS IPv6 metadata
		{"ff02::1", true},
		{"::ffff:127.0.0.1", true}, // IPv4-mapped IPv6
		{"::ffff:10.0.0.1", true},
		{"::ffff:169.254.169.254", true},
		{"64:ff9b::a00:1", true}, // NAT64 wrapping 10.0.0.1
		{"2002:7f00:1::1", true}, // 6to4 wrapping 127.0.0.1
		{"fe80::1%eth0", true},   // zone must not hide link-local
		{"8.8.8.8", false},
		{"93.184.216.34", false},
		{"172.15.255.255", false},
		{"2606:4700:4700::1111", false},
		{"::ffff:8.8.8.8", false},
	}
	for _, tt := range tests {
		t.Run(tt.ip, func(t *testing.T) {
			assert.Equal(t, tt.blocked, IsBlockedAddr(netip.MustParseAddr(tt.ip)))
		})
	}
	assert.True(t, IsBlockedAddr(netip.Addr{}), "invalid address must be blocked")
}

type fakeResolver map[string][]netip.Addr

func (f fakeResolver) LookupNetIP(_ context.Context, _, host string) ([]netip.Addr, error) {
	ips, ok := f[host]
	if !ok {
		return nil, errors.New("no such host")
	}
	return ips, nil
}

func TestSafeDialer(t *testing.T) {
	dialed := []string{}
	dialer := SafeDialer{
		Resolver: fakeResolver{
			"public.test":  {netip.MustParseAddr("93.184.216.34")},
			"private.test": {netip.MustParseAddr("10.1.2.3")},
			"mixed.test":   {netip.MustParseAddr("93.184.216.34"), netip.MustParseAddr("127.0.0.1")},
			"mapped.test":  {netip.MustParseAddr("::ffff:169.254.169.254")},
			"empty.test":   {},
		},
		Dial: func(_ context.Context, _, addr string) (net.Conn, error) {
			dialed = append(dialed, addr)
			c, _ := net.Pipe()
			return c, nil
		},
	}

	tests := []struct {
		name       string
		addr       string
		wantErr    error
		anyErr     bool
		wantDialed string
	}{
		{name: "public host", addr: "public.test:443", wantDialed: "93.184.216.34:443"},
		{name: "public IP literal", addr: "8.8.8.8:443", wantDialed: "8.8.8.8:443"},
		{name: "host resolving to private IP", addr: "private.test:443", wantErr: ErrBlockedAddress},
		{name: "mixed answer is refused whole", addr: "mixed.test:443", wantErr: ErrBlockedAddress},
		{name: "host resolving to mapped metadata IP", addr: "mapped.test:443", wantErr: ErrBlockedAddress},
		{name: "loopback literal", addr: "127.0.0.1:443", wantErr: ErrBlockedAddress},
		{name: "IPv6 loopback literal", addr: "[::1]:443", wantErr: ErrBlockedAddress},
		{name: "metadata literal", addr: "169.254.169.254:80", wantErr: ErrBlockedAddress},
		{name: "unresolvable host", addr: "nxdomain.test:443", anyErr: true},
		{name: "no address", addr: "empty.test:443", anyErr: true},
		{name: "missing port", addr: "public.test", anyErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dialed = dialed[:0]
			conn, err := dialer.DialContext(context.Background(), "tcp", tt.addr)
			if tt.wantErr != nil || tt.anyErr {
				require.Error(t, err)
				if tt.wantErr != nil {
					require.ErrorIs(t, err, tt.wantErr)
				}
				assert.Empty(t, dialed, "a refused destination must never be dialed")
				return
			}
			require.NoError(t, err)
			require.NoError(t, conn.Close())
			assert.Equal(t, []string{tt.wantDialed}, dialed)
		})
	}
}

func TestSafeDialerTriesNextAddressOnConnectFailure(t *testing.T) {
	var tried []string
	dialer := SafeDialer{
		Resolver: fakeResolver{"two.test": {netip.MustParseAddr("93.184.216.34"), netip.MustParseAddr("8.8.8.8")}},
		Dial: func(_ context.Context, _, addr string) (net.Conn, error) {
			tried = append(tried, addr)
			if len(tried) == 1 {
				return nil, errors.New("connection refused")
			}
			c, _ := net.Pipe()
			return c, nil
		},
	}
	conn, err := dialer.DialContext(context.Background(), "tcp", "two.test:443")
	require.NoError(t, err)
	require.NoError(t, conn.Close())
	assert.Equal(t, []string{"93.184.216.34:443", "8.8.8.8:443"}, tried)
}

// DefaultDial re-checks the address at connect time, independently of the resolver layer.
func TestDefaultDialRefusesLoopbackAtConnectTime(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })

	conn, err := DefaultDial(context.Background(), "tcp", ln.Addr().String())
	if conn != nil {
		_ = conn.Close()
	}
	require.ErrorIs(t, err, ErrBlockedAddress)
}
