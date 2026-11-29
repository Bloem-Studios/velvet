package netguard

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"testing"
)

func TestIsPublicAddr(t *testing.T) {
	tests := []struct {
		address string
		public  bool
	}{
		{"8.8.8.8", true}, {"1.1.1.1", true}, {"2001:4860:4860::8888", true},
		{"127.0.0.1", false}, {"10.0.0.1", false}, {"100.64.0.1", false}, {"169.254.1.1", false},
		{"192.0.0.1", false}, {"192.0.2.1", false}, {"198.18.0.1", false}, {"198.51.100.1", false},
		{"203.0.113.1", false}, {"224.0.0.1", false}, {"255.255.255.255", false}, {"::", false},
		{"::1", false}, {"fc00::1", false}, {"fe80::1", false}, {"ff02::1", false}, {"64:ff9b::1", false},
		{"64:ff9b:1::1", false}, {"2001:db8::1", false}, {"::ffff:127.0.0.1", false},
	}
	for _, test := range tests {
		t.Run(test.address, func(t *testing.T) {
			address := netip.MustParseAddr(test.address)
			if got := IsPublicAddr(address); got != test.public {
				t.Fatalf("IsPublicAddr(%s) = %v, want %v", address, got, test.public)
			}
		})
	}
}

func TestGuardedDialContextRejectsLoopback(t *testing.T) {
	dial := GuardedDialContext(nil, nil)
	_, err := dial(context.Background(), "tcp", "127.0.0.1:80")
	if !errors.Is(err, ErrDeniedAddress) {
		t.Fatalf("dial loopback error = %v, want ErrDeniedAddress", err)
	}
}

func TestGuardedClientRejectsLoopback(t *testing.T) {
	client := &http.Client{Transport: NewTransport()}
	_, err := client.Get("http://127.0.0.1:1")
	if !errors.Is(err, ErrDeniedAddress) {
		t.Fatalf("guarded client loopback error = %v, want ErrDeniedAddress", err)
	}
}

func TestGuardedDialContextDialsCheckedAddress(t *testing.T) {
	resolver := resolverFunc(func(context.Context, string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("8.8.8.8")}}, nil
	})
	var target string
	dial := GuardedDialContext(resolver, func(_ context.Context, _, address string) (net.Conn, error) {
		target = address
		return nil, errors.New("expected test dial failure")
	})
	_, _ = dial(context.Background(), "tcp", "example.com:443")
	if target != "8.8.8.8:443" {
		t.Fatalf("dial target = %q, want checked IP", target)
	}
}

type resolverFunc func(context.Context, string) ([]net.IPAddr, error)

func (fn resolverFunc) LookupIPAddr(ctx context.Context, host string) ([]net.IPAddr, error) {
	return fn(ctx, host)
}
