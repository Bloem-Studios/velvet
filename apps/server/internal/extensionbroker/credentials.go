package extensionbroker

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"strings"
)

var (
	extensionIDPattern         = regexp.MustCompile(`^app\.velvet\.[a-z0-9.-]{1,108}$`)
	credentialHandlePattern    = regexp.MustCompile(`^[a-z][a-z0-9._-]{0,63}$`)
	credentialReferencePattern = regexp.MustCompile(`^VELVET_PLUGIN_CREDENTIAL_[A-Z0-9_]{1,160}$`)
)

func ValidCredentialHandle(handle string) bool {
	return credentialHandlePattern.MatchString(strings.TrimSpace(handle))
}

type EnvironmentCredentialBinding struct {
	ExtensionID  string
	Handle       string
	EnvReference string
	HeaderName   string
	Prefix       string
}

type EnvironmentCredentialStore struct {
	bindings map[string]EnvironmentCredentialBinding
}

func NewEnvironmentCredentialStore(bindings []EnvironmentCredentialBinding) (*EnvironmentCredentialStore, error) {
	if len(bindings) > 256 {
		return nil, fmt.Errorf("%w: too many credential bindings", ErrDenied)
	}
	store := &EnvironmentCredentialStore{bindings: make(map[string]EnvironmentCredentialBinding, len(bindings))}
	for _, binding := range bindings {
		binding.ExtensionID = strings.TrimSpace(binding.ExtensionID)
		binding.Handle = strings.TrimSpace(binding.Handle)
		binding.EnvReference = strings.TrimSpace(binding.EnvReference)
		binding.HeaderName = http.CanonicalHeaderKey(strings.TrimSpace(binding.HeaderName))
		if !extensionIDPattern.MatchString(binding.ExtensionID) || !credentialHandlePattern.MatchString(binding.Handle) ||
			!credentialReferencePattern.MatchString(binding.EnvReference) || !validCredentialHeader(binding.HeaderName) ||
			len(binding.Prefix) > 32 || strings.ContainsAny(binding.Prefix, "\x00\r\n") {
			return nil, fmt.Errorf("%w: invalid credential binding", ErrDenied)
		}
		key := credentialBindingKey(binding.ExtensionID, binding.Handle)
		if _, exists := store.bindings[key]; exists {
			return nil, fmt.Errorf("%w: duplicate credential binding", ErrDenied)
		}
		store.bindings[key] = binding
	}
	return store, nil
}

func (store *EnvironmentCredentialStore) ResolveExtensionCredential(ctx context.Context, extensionID, handle string) (Credential, error) {
	if err := ctx.Err(); err != nil {
		return Credential{}, err
	}
	binding, found := store.bindings[credentialBindingKey(strings.TrimSpace(extensionID), strings.TrimSpace(handle))]
	if !found {
		return Credential{}, ErrCredentialUnavailable
	}
	secret, found := os.LookupEnv(binding.EnvReference)
	if !found || strings.TrimSpace(secret) == "" || len(secret) > 8192 || strings.ContainsAny(secret, "\x00\r\n") {
		return Credential{}, ErrCredentialUnavailable
	}
	return Credential{HeaderName: binding.HeaderName, HeaderValue: binding.Prefix + secret}, nil
}

func credentialBindingKey(extensionID, handle string) string {
	return extensionID + "\x00" + handle
}

func validCredentialHeader(name string) bool {
	if name == "" || len(name) > 80 || !validHeaderToken(name) {
		return false
	}
	switch strings.ToLower(name) {
	case "host", "cookie", "set-cookie", "connection", "content-length", "keep-alive", "proxy-authorization",
		"proxy-authenticate", "te", "trailer", "transfer-encoding", "upgrade":
		return false
	default:
		return true
	}
}

func validHeaderToken(value string) bool {
	for _, character := range value {
		if !(character >= 'a' && character <= 'z') && !(character >= 'A' && character <= 'Z') &&
			!(character >= '0' && character <= '9') && !strings.ContainsRune("!#$%&'*+-.^_`|~", character) {
			return false
		}
	}
	return value != ""
}

// ValidCredentialHeaderName reports whether a credential may be sent in the
// named request header.
func ValidCredentialHeaderName(name string) bool {
	return validCredentialHeader(http.CanonicalHeaderKey(strings.TrimSpace(name)))
}

// ValidQueryCredentialName reports whether a credential may be sent as the
// named query parameter.
func ValidQueryCredentialName(name string) bool {
	return queryCredentialPattern.MatchString(name)
}

// ValidHostName reports whether host is a lowercase domain name the broker
// accepts.
func ValidHostName(host string) bool {
	return validDomainName(host)
}
