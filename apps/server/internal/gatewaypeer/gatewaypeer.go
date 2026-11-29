// Package gatewaypeer recognises the Velvet Web gateway as a direct network
// peer of Velvet Server.
//
// Behind the gateway every browser request arrives from the gateway's own
// address, so a per-address budget in Core would be one budget for every Web
// user. Operators name the gateway explicitly (VELVET_WEB_GATEWAY_PEERS) as
// IP addresses, CIDR prefixes or DNS names; Core then leaves per-address
// budgeting of those requests to the gateway, which knows each browser's
// address. Only the direct TCP peer is compared: forwarded-address headers are
// never read, so naming the gateway grants nothing to anyone who is not it.
package gatewaypeer

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"
)

// MaxEntries bounds the configured peers.
const MaxEntries = 16

// refreshAfter is how long resolved DNS names are reused; a recreated
// gateway container is recognised again within it.
const refreshAfter = 30 * time.Second

// lookupTimeout bounds one resolution of every configured name.
const lookupTimeout = time.Second

// Resolver resolves a DNS name to addresses.
type Resolver func(ctx context.Context, host string) ([]netip.Addr, error)

// Set is the configured gateway peers. The zero value and nil match nothing.
type Set struct {
	prefixes []netip.Prefix
	names    []string
	resolve  Resolver
	now      func() time.Time

	mu         sync.Mutex
	resolved   map[string][]netip.Addr
	resolvedAt time.Time
}

// ErrInvalid reports an entry that is neither an address, a prefix nor a
// DNS name.
var ErrInvalid = errors.New("gateway peers must be IP addresses, CIDR prefixes or DNS names")

// Parse reads configured entries. Names are resolved lazily, at most once per
// refresh interval, with the system resolver unless resolve is set.
func Parse(entries []string, resolve Resolver) (*Set, error) {
	if len(entries) > MaxEntries {
		return nil, fmt.Errorf("at most %d gateway peers may be configured", MaxEntries)
	}
	if resolve == nil {
		resolve = func(ctx context.Context, host string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		}
	}
	set := &Set{resolve: resolve, now: time.Now, resolved: map[string][]netip.Addr{}}
	for _, entry := range entries {
		entry = strings.TrimSpace(entry)
		if address, err := netip.ParseAddr(entry); err == nil {
			address = address.Unmap()
			set.prefixes = append(set.prefixes, netip.PrefixFrom(address, address.BitLen()))
			continue
		}
		if prefix, err := netip.ParsePrefix(entry); err == nil {
			set.prefixes = append(set.prefixes, prefix.Masked())
			continue
		}
		if !validName(entry) {
			return nil, ErrInvalid
		}
		set.names = append(set.names, strings.ToLower(entry))
	}
	return set, nil
}

// Contains reports whether remoteAddr (a request's RemoteAddr) is a
// configured gateway peer. Name lookups never use a request's context: a
// cancelled request must not cost the gateway its exemption.
func (set *Set) Contains(remoteAddr string) bool {
	if set == nil || len(set.prefixes) == 0 && len(set.names) == 0 {
		return false
	}
	address, ok := peerAddress(remoteAddr)
	if !ok {
		return false
	}
	for _, prefix := range set.prefixes {
		if prefix.Contains(address) {
			return true
		}
	}
	for _, resolved := range set.resolvedNames() {
		if resolved == address {
			return true
		}
	}
	return false
}

// resolvedNames re-resolves the names at most once per refresh interval, on a
// context of its own bounded by lookupTimeout. A name whose lookup fails keeps
// the addresses it last resolved to; one that never resolved matches nothing.
func (set *Set) resolvedNames() []netip.Addr {
	if len(set.names) == 0 {
		return nil
	}
	set.mu.Lock()
	defer set.mu.Unlock()
	now := set.now()
	if set.resolvedAt.IsZero() || now.Sub(set.resolvedAt) >= refreshAfter {
		lookup, cancel := context.WithTimeout(context.Background(), lookupTimeout)
		for _, name := range set.names {
			found, err := set.resolve(lookup, name)
			if err != nil || len(found) == 0 {
				continue
			}
			addresses := make([]netip.Addr, 0, len(found))
			for _, address := range found {
				addresses = append(addresses, address.Unmap())
			}
			set.resolved[name] = addresses
		}
		cancel()
		set.resolvedAt = now
	}
	var addresses []netip.Addr
	for _, name := range set.names {
		addresses = append(addresses, set.resolved[name]...)
	}
	return addresses
}

func peerAddress(remoteAddr string) (netip.Addr, bool) {
	if addressPort, err := netip.ParseAddrPort(strings.TrimSpace(remoteAddr)); err == nil {
		return addressPort.Addr().Unmap(), true
	}
	address, err := netip.ParseAddr(strings.TrimSpace(remoteAddr))
	return address.Unmap(), err == nil
}

func validName(name string) bool {
	if name == "" || len(name) > 253 {
		return false
	}
	for _, label := range strings.Split(strings.TrimSuffix(name, "."), ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, character := range label {
			if !(character >= 'a' && character <= 'z' || character >= 'A' && character <= 'Z' ||
				character >= '0' && character <= '9' || character == '-' || character == '_') {
				return false
			}
		}
	}
	return true
}
