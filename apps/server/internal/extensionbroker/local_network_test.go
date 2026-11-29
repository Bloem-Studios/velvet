package extensionbroker_test

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/extensionbroker"
)

var errDialed = errors.New("dialed")

func localPolicy(baseURL, host string) extensionbroker.Policy {
	return extensionbroker.Policy{ExtensionID: "app.velvet.metadata.selfhosted", ProviderEndpointHosts: true,
		ProviderHosts:   []extensionbroker.ProviderHost{{Host: host, Credentials: true}, {Host: "images.example.com"}},
		ProviderBaseURL: baseURL, ProviderBaseURLLocalNetwork: true, AllowedMethods: []string{http.MethodGet},
		MaxRequests: 16, MaxResponseBytes: 4096, Timeout: 2 * time.Second}
}

// localService answers every lookup with the next answer and records dials.
type localService struct {
	mu      sync.Mutex
	answers [][]string
	dialed  []string
}

func (fake *localService) service(t *testing.T) *extensionbroker.Service {
	t.Helper()
	service, err := extensionbroker.New(extensionbroker.Config{Credentials: credentialStoreFunc(nil), Audit: &auditRecorder{},
		MaxConcurrentRequests: 2, SelfPorts: []int{8080},
		LocalAddresses: func() ([]net.Addr, error) {
			return []net.Addr{&net.IPNet{IP: net.ParseIP("192.168.1.10"), Mask: net.CIDRMask(24, 32)},
				&net.IPNet{IP: net.ParseIP("127.0.0.1"), Mask: net.CIDRMask(8, 32)}}, nil
		},
		Resolver: resolverFunc(func(context.Context, string) ([]net.IPAddr, error) {
			fake.mu.Lock()
			defer fake.mu.Unlock()
			answer := fake.answers[0]
			if len(fake.answers) > 1 {
				fake.answers = fake.answers[1:]
			}
			addresses := []net.IPAddr{}
			for _, value := range answer {
				addresses = append(addresses, net.IPAddr{IP: net.ParseIP(value)})
			}
			return addresses, nil
		}),
		DialContext: func(_ context.Context, _, address string) (net.Conn, error) {
			fake.mu.Lock()
			defer fake.mu.Unlock()
			fake.dialed = append(fake.dialed, address)
			return nil, errDialed
		}})
	if err != nil {
		t.Fatal(err)
	}
	return service
}

func doLocal(t *testing.T, service *extensionbroker.Service, baseURL, host, target string) error {
	t.Helper()
	invocation, err := service.Begin(localPolicy(baseURL, host))
	if err != nil {
		t.Fatalf("begin %s: %v", baseURL, err)
	}
	_, err = invocation.Do(context.Background(), extensionbroker.Request{RequestID: "local", Method: http.MethodGet, URL: target})
	return err
}

func TestLocalNetworkDialRules(t *testing.T) {
	tests := []struct {
		name, baseURL string
		allowed       bool
	}{
		{"private IPv4", "http://10.0.0.5:6969", true},
		{"private on a LAN", "http://192.168.1.20:6969", true},
		{"CGNAT", "http://100.64.1.1:6969", true},
		{"IPv6 ULA", "http://[fd12::1]:6969", true},
		{"loopback, other port", "http://127.0.0.1:6969", true},
		{"own address, other port", "http://192.168.1.10:6969", true},
		{"link-local", "http://169.254.10.10:6969", true},
		{"IPv6 link-local", "http://[fe80::1]:6969", true},
		{"public", "https://8.8.8.8", true},
		{"cloud metadata", "http://169.254.169.254", false},
		{"cloud metadata IPv6", "http://[fd00:ec2::254]", false},
		{"container metadata", "http://169.254.170.2", false},
		{"unspecified IPv4", "http://0.0.0.0:6969", false},
		{"unspecified IPv6", "http://[::]:6969", false},
		{"multicast", "http://224.0.0.1:6969", false},
		{"IPv6 multicast", "http://[ff02::1]:6969", false},
		{"limited broadcast", "http://255.255.255.255:6969", false},
		{"subnet broadcast", "http://192.168.1.255:6969", false},
		{"Core's port on loopback", "http://127.0.0.1:8080", false},
		{"Core's port on IPv6 loopback", "http://[::1]:8080", false},
		{"Core's port on its own address", "http://192.168.1.10:8080", false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			fake := &localService{answers: [][]string{{"10.0.0.9"}}}
			service := fake.service(t)
			parsed, err := url.Parse(test.baseURL)
			if err != nil {
				t.Fatal(err)
			}
			host := parsed.Hostname()
			err = doLocal(t, service, test.baseURL, host, test.baseURL+"/api/v3/system/status")
			if test.allowed != errors.Is(err, extensionbroker.ErrRequestFailed) || test.allowed == errors.Is(err, extensionbroker.ErrDenied) {
				t.Fatalf("err = %v, dialed = %v, want allowed=%v", err, fake.dialed, test.allowed)
			}
			if test.allowed != (len(fake.dialed) == 1) {
				t.Fatalf("dialed = %v", fake.dialed)
			}
		})
	}
}

func TestLocalNetworkRechecksEveryDial(t *testing.T) {
	fake := &localService{answers: [][]string{{"192.168.1.20"}, {"169.254.169.254"}, {"192.168.1.20", "127.0.0.1"}}}
	service := fake.service(t)
	base := "http://whisparr:6969"
	if err := doLocal(t, service, base, "whisparr", base+"/api"); !errors.Is(err, extensionbroker.ErrRequestFailed) {
		t.Fatalf("first dial err = %v", err)
	}
	if err := doLocal(t, service, base, "whisparr", base+"/api"); !errors.Is(err, extensionbroker.ErrDenied) {
		t.Fatalf("rebound name err = %v", err)
	}
	if err := doLocal(t, service, "http://whisparr:8080", "whisparr", "http://whisparr:8080/api"); !errors.Is(err, extensionbroker.ErrDenied) {
		t.Fatalf("an answer naming Core's port on loopback err = %v", err)
	}
	if len(fake.dialed) != 1 || fake.dialed[0] != "192.168.1.20:6969" {
		t.Fatalf("dialed = %v", fake.dialed)
	}
}

func TestLocalNetworkBaseURLConfinesSchemePortAndPath(t *testing.T) {
	fake := &localService{answers: [][]string{{"192.168.1.20"}}}
	service := fake.service(t)
	base := "http://192.168.1.20:6969/whisparr"
	for _, target := range []string{"https://192.168.1.20:6969/whisparr/api", "http://192.168.1.20:6970/whisparr/api",
		"http://192.168.1.20/whisparr/api", "http://192.168.1.20:6969/other", "http://192.168.1.20:6969/whisparr/../admin",
		"http://images.example.com/a.jpg", "http://192.168.1.21:6969/whisparr/api"} {
		if err := doLocal(t, service, base, "192.168.1.20", target); !errors.Is(err, extensionbroker.ErrDenied) {
			t.Fatalf("%s: err = %v", target, err)
		}
	}
	if len(fake.dialed) != 0 {
		t.Fatalf("dialed = %v", fake.dialed)
	}
}

func TestLocalNetworkNeedsTheOptIn(t *testing.T) {
	for _, base := range []string{"http://10.0.0.5:6969", "https://10.0.0.5", "http://whisparr", "https://media.example.com:8443"} {
		policy := localPolicy(base, "10.0.0.5")
		policy.ProviderBaseURLLocalNetwork = false
		if err := extensionbroker.ValidatePolicy(policy); !errors.Is(err, extensionbroker.ErrDenied) {
			t.Fatalf("%s: accepted without the local-network opt-in", base)
		}
	}
	for _, base := range []string{"ftp://10.0.0.5", "http://user@10.0.0.5", "http://[fe80::1%25eth0]", "http://10.0.0.5:0",
		"http://10.0.0.5:65536", "http://10.0.0.5/a?b", "http://under_score"} {
		if _, ok := extensionbroker.ParseLocalProviderBaseURL(base); ok {
			t.Fatalf("%s: parsed", base)
		}
	}
	policy := localPolicy("", "media.example.com")
	if err := extensionbroker.ValidatePolicy(policy); !errors.Is(err, extensionbroker.ErrDenied) {
		t.Fatal("the local-network flag needs a base URL")
	}
	for raw, want := range map[string]string{"http://Whisparr:80/": "http://whisparr", "https://10.0.0.5:443/app/": "https://10.0.0.5/app",
		"http://[FD12::1]:6969": "http://[fd12::1]:6969"} {
		if got, ok := extensionbroker.ParseLocalProviderBaseURL(raw); !ok || got != want {
			t.Fatalf("%s = %q, want %q", raw, got, want)
		}
	}
}
