package extensions

import (
	"context"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/extensionbroker"
)

type HTTPBrokerInvocation struct {
	invocation         *extensionbroker.Invocation
	registry           *Registry
	installation       Installation
	credentialHandles  map[string]struct{}
	credentialsGranted bool
}

func (registry *Registry) SetHTTPBroker(broker *extensionbroker.Service) {
	registry.mu.Lock()
	registry.httpBroker = broker
	registry.mu.Unlock()
}

func (registry *Registry) BeginHTTPBrokerInvocation(ctx context.Context, id string) (*HTTPBrokerInvocation, error) {
	items, err := registry.List(ctx)
	if err != nil {
		return nil, err
	}
	index := findInstallation(items, id)
	if index < 0 {
		return nil, ErrNotFound
	}
	return registry.beginHTTPBrokerInvocation(ctx, items[index], nil)
}

func (registry *Registry) beginHTTPBrokerInvocation(ctx context.Context, item Installation, options *invocationOptions) (*HTTPBrokerInvocation, error) {
	// A lazy broker must retain the authority of the package Runner started,
	// even if an administrator has since approved a replacement with this ID.
	items, err := registry.List(ctx)
	if err != nil {
		return nil, err
	}
	index := findInstallation(items, item.Manifest.ID)
	if index < 0 || !sameInvocationAuthority(items[index], item) {
		return nil, ErrInvalid
	}
	if item.State != StateEnabled || item.Manifest.HTTPBroker == nil ||
		!permissionsSubset([]Permission{PermissionHTTPFetch}, item.GrantedPermissions) {
		return nil, ErrInvalid
	}
	registry.mu.Lock()
	broker := registry.httpBroker
	registry.mu.Unlock()
	if broker == nil {
		return nil, ErrInvalid
	}
	declaration := item.Manifest.HTTPBroker
	policy := extensionbroker.Policy{ExtensionID: item.Manifest.ID,
		AllowedHosts: declaration.AllowedHosts, ProviderEndpointHosts: declaration.ProviderEndpointHosts,
		AllowedMethods: declaration.AllowedMethods,
		MaxRequests:    declaration.MaxRequests, MaxRequestBytes: declaration.MaxRequestBytes,
		MaxResponseBytes: declaration.MaxResponseBytes, Timeout: time.Duration(declaration.TimeoutSeconds) * time.Second,
		MaxRedirects: declaration.MaxRedirects, MinRequestIntervals: declaration.MinRequestIntervals()}
	if options != nil {
		policy.Credentials = options.credentials
		// Provider hosts reach the broker only for a manifest that declares
		// them; every other extension keeps its exact manifest hosts.
		if declaration.ProviderEndpointHosts {
			policy.ProviderHosts = options.providerHosts
		}
		if declaration.AdministratorBaseURL {
			policy.ProviderBaseURL = options.providerBaseURL
			policy.ProviderBaseURLLocalNetwork = declaration.AdministratorBaseURLLocalNetwork && options.providerBaseURLLocal
		}
		if options.maxRequests > 0 && options.maxRequests < policy.MaxRequests {
			policy.MaxRequests = options.maxRequests
		}
		if options.maxResponseBytes > 0 && options.maxResponseBytes < policy.MaxResponseBytes {
			policy.MaxResponseBytes = options.maxResponseBytes
		}
	}
	invocation, err := broker.Begin(policy)
	if err != nil {
		return nil, ErrInvalid
	}
	handles := make(map[string]struct{}, len(declaration.CredentialHandles))
	for _, handle := range declaration.CredentialHandles {
		handles[handle] = struct{}{}
	}
	return &HTTPBrokerInvocation{invocation: invocation, registry: registry, installation: item, credentialHandles: handles,
		credentialsGranted: permissionsSubset([]Permission{PermissionProviderCredential}, item.GrantedPermissions)}, nil
}

func (invocation *HTTPBrokerInvocation) Do(ctx context.Context, request extensionbroker.Request) (extensionbroker.Response, error) {
	items, err := invocation.registry.List(ctx)
	if err != nil {
		return extensionbroker.Response{}, err
	}
	index := findInstallation(items, invocation.installation.Manifest.ID)
	if index < 0 || !sameInvocationAuthority(items[index], invocation.installation) || items[index].State != StateEnabled ||
		!permissionsSubset([]Permission{PermissionHTTPFetch}, items[index].GrantedPermissions) {
		return extensionbroker.Response{}, ErrInvalid
	}
	if request.CredentialHandle != "" {
		if !invocation.credentialsGranted ||
			!permissionsSubset([]Permission{PermissionProviderCredential}, items[index].GrantedPermissions) {
			return extensionbroker.Response{}, ErrInvalid
		}
		if _, declared := invocation.credentialHandles[request.CredentialHandle]; !declared {
			return extensionbroker.Response{}, ErrInvalid
		}
	}
	return invocation.invocation.Do(ctx, request)
}

func sameInvocationAuthority(current, captured Installation) bool {
	return current.Manifest.ID == captured.Manifest.ID && current.State == captured.State && current.Digest == captured.Digest &&
		current.UpdatedAt.Equal(captured.UpdatedAt) && current.CredentialDigest == captured.CredentialDigest &&
		permissionsSubset(current.GrantedPermissions, captured.GrantedPermissions) &&
		permissionsSubset(captured.GrantedPermissions, current.GrantedPermissions)
}
