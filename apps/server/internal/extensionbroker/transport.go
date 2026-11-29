package extensionbroker

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/netguard"
)

var deniedAddressPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("169.254.0.0/16"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("224.0.0.0/4"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("::/128"),
	netip.MustParsePrefix("::1/128"),
	netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("100::/64"),
	netip.MustParsePrefix("2001:2::/48"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("fc00::/7"),
	netip.MustParsePrefix("fe80::/10"),
	netip.MustParsePrefix("ff00::/8"),
	netip.MustParsePrefix("64:ff9b::/96"),
	netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2002::/16"),
}

func newSafeTransport(resolver AddressResolver, dialContext DialContextFunc) *http.Transport {
	if resolver == nil {
		resolver = net.DefaultResolver
	}
	if dialContext == nil {
		dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
		dialContext = dialer.DialContext
	}
	return &http.Transport{
		Proxy:                  nil,
		DialContext:            safeDialContext(resolver, dialContext),
		ForceAttemptHTTP2:      true,
		MaxIdleConns:           32,
		MaxIdleConnsPerHost:    4,
		MaxConnsPerHost:        8,
		IdleConnTimeout:        30 * time.Second,
		TLSHandshakeTimeout:    10 * time.Second,
		ResponseHeaderTimeout:  20 * time.Second,
		MaxResponseHeaderBytes: 64 << 10,
		ExpectContinueTimeout:  time.Second,
		TLSClientConfig:        &tls.Config{MinVersion: tls.VersionTLS12},
	}
}

func safeDialContext(resolver AddressResolver, dialContext DialContextFunc) DialContextFunc {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil || port != "443" || !validDomainName(host) {
			return nil, fmt.Errorf("%w: invalid dial target", ErrDenied)
		}
		addresses, err := resolver.LookupIPAddr(ctx, host)
		if err != nil {
			return nil, fmt.Errorf("resolve approved extension host: %w", err)
		}
		if len(addresses) < 1 || len(addresses) > 16 {
			return nil, fmt.Errorf("%w: invalid DNS answer count", ErrDenied)
		}
		for _, resolved := range addresses {
			if !publicAddress(resolved.IP) {
				return nil, fmt.Errorf("%w: host resolved to a non-public address", ErrDenied)
			}
		}
		var lastErr error
		for _, resolved := range addresses {
			connection, dialErr := dialContext(ctx, network, net.JoinHostPort(resolved.IP.String(), port))
			if dialErr == nil {
				return connection, nil
			}
			lastErr = dialErr
		}
		return nil, fmt.Errorf("dial approved extension host: %w", lastErr)
	}
}

func publicAddress(ip net.IP) bool {
	address, ok := netip.AddrFromSlice(ip)
	if !ok || !netguard.IsPublicAddr(address) {
		return false
	}
	address = address.Unmap()
	for _, prefix := range deniedAddressPrefixes {
		if prefix.Contains(address) {
			return false
		}
	}
	return true
}

// instanceMetadataAddresses are well-known cloud instance-metadata and
// platform endpoints, refused even on the local network.
var instanceMetadataAddresses = []netip.Prefix{
	netip.MustParsePrefix("169.254.169.254/32"),
	netip.MustParsePrefix("169.254.169.253/32"),
	netip.MustParsePrefix("169.254.169.123/32"),
	netip.MustParsePrefix("169.254.170.2/32"),
	netip.MustParsePrefix("169.254.170.23/32"),
	netip.MustParsePrefix("100.100.100.200/32"),
	netip.MustParsePrefix("168.63.129.16/32"),
	netip.MustParsePrefix("192.0.0.192/32"),
	netip.MustParsePrefix("fd00:ec2::/64"),
	netip.MustParsePrefix("fd20:ce::254/128"),
}

// localAddressPrefixes are the only destinations local-network mode dials:
// private, ULA, CGNAT, loopback and link-local unicast.
var localAddressPrefixes = []netip.Prefix{
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("169.254.0.0/16"),
	netip.MustParsePrefix("fc00::/7"),
	netip.MustParsePrefix("::1/128"),
	netip.MustParsePrefix("fe80::/10"),
}

// localDialRules are the local-network dial rules: local addresses only,
// never instance metadata, broadcast or Core's own ports.
type localDialRules struct {
	selfPorts  []int
	interfaces func() ([]net.Addr, error)
}

func newLocalTransport(resolver AddressResolver, dialContext DialContextFunc, rules localDialRules) *http.Transport {
	transport := newSafeTransport(resolver, dialContext)
	if resolver == nil {
		resolver = net.DefaultResolver
	}
	if dialContext == nil {
		dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
		dialContext = dialer.DialContext
	}
	transport.DialContext = localDialContext(resolver, dialContext, rules)
	transport.MaxIdleConns, transport.MaxIdleConnsPerHost = 8, 2
	return transport
}

// localDialContext checks every resolved address on every new connection,
// so a later DNS answer cannot move the peer.
func localDialContext(resolver AddressResolver, dialContext DialContextFunc, rules localDialRules) DialContextFunc {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		host, portText, err := net.SplitHostPort(address)
		port, portErr := strconv.Atoi(portText)
		if err != nil || portErr != nil || port < 1 || port > 65535 ||
			(!validDomainName(host) && !validLocalHost(normalizeHost(host))) {
			return nil, fmt.Errorf("%w: invalid dial target", ErrDenied)
		}
		var addresses []netip.Addr
		if literal, err := netip.ParseAddr(host); err == nil {
			addresses = []netip.Addr{literal}
		} else {
			resolved, err := resolver.LookupIPAddr(ctx, host)
			if err != nil {
				return nil, fmt.Errorf("resolve local provider host: %w", err)
			}
			if len(resolved) < 1 || len(resolved) > 16 {
				return nil, fmt.Errorf("%w: invalid DNS answer count", ErrDenied)
			}
			for _, item := range resolved {
				ip, ok := netip.AddrFromSlice(item.IP)
				if !ok {
					return nil, fmt.Errorf("%w: invalid DNS answer", ErrDenied)
				}
				addresses = append(addresses, ip)
			}
		}
		own := rules.ownAddresses()
		// One refused address refuses the whole answer.
		for _, ip := range addresses {
			if !rules.allowed(ip, port, own) {
				return nil, fmt.Errorf("%w: host resolved to a refused address", ErrDenied)
			}
		}
		var lastErr error
		for _, ip := range addresses {
			connection, dialErr := dialContext(ctx, network, net.JoinHostPort(ip.Unmap().String(), portText))
			if dialErr == nil {
				return connection, nil
			}
			lastErr = dialErr
		}
		return nil, fmt.Errorf("dial local provider host: %w", lastErr)
	}
}

// ownAddresses are this host's interface addresses and their IPv4
// broadcast addresses; known is false when they could not be listed.
type ownAddresses struct {
	hosts, broadcasts map[netip.Addr]struct{}
	known             bool
}

func (rules localDialRules) ownAddresses() ownAddresses {
	own := ownAddresses{hosts: map[netip.Addr]struct{}{}, broadcasts: map[netip.Addr]struct{}{}}
	list := rules.interfaces
	if list == nil {
		list = net.InterfaceAddrs
	}
	addresses, err := list()
	if err != nil {
		return ownAddresses{}
	}
	for _, item := range addresses {
		network, ok := item.(*net.IPNet)
		if !ok {
			continue
		}
		ip, ok := netip.AddrFromSlice(network.IP)
		if !ok {
			continue
		}
		ip = ip.Unmap()
		own.hosts[ip] = struct{}{}
		if mask := network.Mask; ip.Is4() && len(mask) >= net.IPv4len {
			mask = mask[len(mask)-net.IPv4len:]
			bytes := ip.As4()
			for index := range bytes {
				bytes[index] |= ^mask[index]
			}
			if broadcast := netip.AddrFrom4(bytes); broadcast != ip {
				own.broadcasts[broadcast] = struct{}{}
			}
		}
	}
	own.known = len(own.hosts) > 0
	return own
}

func (rules localDialRules) allowed(ip netip.Addr, port int, own ownAddresses) bool {
	ip = ip.Unmap()
	if !ip.IsValid() || ip.Zone() != "" || !localAddress(ip) ||
		ip.IsUnspecified() || ip.IsMulticast() || ip == netip.AddrFrom4([4]byte{255, 255, 255, 255}) {
		return false
	}
	if _, broadcast := own.broadcasts[ip]; broadcast {
		return false
	}
	for _, prefix := range instanceMetadataAddresses {
		if prefix.Contains(ip) {
			return false
		}
	}
	// Unknown interfaces could hide Core behind any address.
	_, ownHost := own.hosts[ip]
	if ip.IsLoopback() || ownHost || !own.known {
		for _, self := range rules.selfPorts {
			if port == self {
				return false
			}
		}
	}
	return true
}

func localAddress(ip netip.Addr) bool {
	for _, prefix := range localAddressPrefixes {
		if prefix.Contains(ip) {
			return true
		}
	}
	return false
}
