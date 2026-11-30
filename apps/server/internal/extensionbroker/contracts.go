package extensionbroker

import (
	"context"
	"errors"
	"net"
	"net/http"
	"time"
)

const ContractVersion = "extension-broker-v1"

var (
	ErrDenied                = errors.New("extension broker request denied")
	ErrBudgetExhausted       = errors.New("extension broker request budget exhausted")
	ErrCredentialUnavailable = errors.New("extension credential unavailable")
	ErrRequestFailed         = errors.New("extension broker request failed")
	ErrResponseTooLarge      = errors.New("extension broker response exceeds limit")
	ErrAuditUnavailable      = errors.New("extension broker audit unavailable")
)

type Policy struct {
	ExtensionID      string
	AllowedHosts     []string
	AllowedMethods   []string
	MaxRequests      int
	MaxRequestBytes  int64
	MaxResponseBytes int64
	Timeout          time.Duration
	MaxRedirects     int
	// Credentials, when set, replaces the service credential store for this
	// invocation only. Core uses it to bind a credential it holds for one
	// caller (for example a metadata provider row) without registering it
	// globally. Header restrictions still apply to every resolved value.
	Credentials CredentialStore
	// ProviderEndpointHosts declares that hosts may also come from the
	// provider Core invokes the extension for. AllowedHosts may then be empty.
	ProviderEndpointHosts bool
	// ProviderHosts are the hosts an administrator approved for the one
	// provider this invocation serves: its endpoint host and its image hosts.
	// They require ProviderEndpointHosts. A credential is injected only into
	// requests to AllowedHosts and to provider hosts marked Credentials.
	ProviderHosts []ProviderHost
	// ProviderBaseURL, when set, is the administrator-entered base URL of a
	// self-hosted provider. Requests to its host must stay under its path,
	// and the invocation follows no redirects. It requires
	// ProviderEndpointHosts; address checks are unchanged.
	ProviderBaseURL string
	// ProviderBaseURLLocalNetwork lets the base URL use http, any port and
	// an internal address, under the local-network dial rules.
	ProviderBaseURLLocalNetwork bool
	// MinRequestIntervals spaces this extension's requests to each named
	// host across every invocation, at most one per interval.
	MinRequestIntervals map[string]time.Duration
}

// ProviderHost is one administrator-approved provider host. Credentials is
// true only for the provider's endpoint host, never for image hosts.
type ProviderHost struct {
	Host        string
	Credentials bool
}

type Request struct {
	RequestID        string
	Method           string
	URL              string
	Headers          map[string]string
	Body             []byte
	CredentialHandle string
}

type Response struct {
	StatusCode int
	Headers    http.Header
	Body       []byte
	// RetryAfter is the delay a 429 or 503 response asked for, measured
	// against Core's clock and clamped to MaximumRetryAfter. It is zero when
	// the response named none. The extension sees the same value as an
	// integer-seconds Retry-After header.
	RetryAfter time.Duration
}

type AuditEvent struct {
	ContractVersion string
	ExtensionID     string
	RequestID       string
	Method          string
	Host            string
	Outcome         string
	StatusCode      int
	OccurredAt      time.Time
}

type AuditRecorder interface {
	RecordExtensionBrokerAudit(context.Context, AuditEvent) error
}

// Credential is what a credential store resolves one handle to: a request
// header (HeaderName and HeaderValue) or, for a provider that only accepts
// its key in the URL, a query parameter (QueryName and QueryValue), never
// both. The store, which is Core's, chooses the header or parameter name; the
// extension only names the handle. The broker appends a query credential to
// the request after building it from the extension's URL, refuses a URL that
// already carries that parameter, and removes the value from the response
// before the extension sees it.
type Credential struct {
	HeaderName  string
	HeaderValue string
	QueryName   string
	QueryValue  string
}

type CredentialStore interface {
	ResolveExtensionCredential(context.Context, string, string) (Credential, error)
}

type AddressResolver interface {
	LookupIPAddr(context.Context, string) ([]net.IPAddr, error)
}

type DialContextFunc func(context.Context, string, string) (net.Conn, error)
