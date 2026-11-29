package metadata_test

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/extensions"
	"github.com/Velvet-Project/velvet-server/internal/metadata"
	"github.com/Velvet-Project/velvet-server/internal/storage"
	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"
)

type pluginConnectionRepositoryStub struct {
	setupRepositoryStub
	existing []storage.MetadataProvider
	params   storage.CreateMetadataProviderParams
	sealed   bool
}

func (repository *pluginConnectionRepositoryStub) ListMetadataProviders(context.Context, string) ([]storage.MetadataProvider, error) {
	return repository.existing, nil
}

func (repository *pluginConnectionRepositoryStub) CreateSealedMetadataProvider(_ context.Context, params storage.CreateMetadataProviderParams,
	seal storage.MetadataProviderCredentialSealer, _ string) (storage.MetadataProvider, error) {
	repository.params, repository.sealed = params, seal != nil
	if seal != nil {
		if _, _, err := seal("stored:00000000-0000-4000-8000-000000000002", "media.example.com"); err != nil {
			return storage.MetadataProvider{}, err
		}
	}
	return storage.MetadataProvider{ID: "provider-2", Key: params.Key, Name: params.Name, Endpoint: params.Endpoint}, nil
}

func pluginConnectionService(t *testing.T, status extensions.MetadataProviderPlugin) (*metadata.ProviderSetupService,
	*pluginConnectionRepositoryStub, *setupTransport) {
	t.Helper()
	vault, err := metadata.NewCredentialVault(&credentialRepositoryStub{}, []byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	repository, transport := &pluginConnectionRepositoryStub{}, &setupTransport{}
	service := metadata.NewProviderSetupService(repository, vault, &http.Client{Transport: transport})
	plugins := readyPlugin()
	plugins.status = status
	service.SetPlugins(plugins)
	return service, repository, transport
}

func TestPluginConnectionFollowsTheManifest(t *testing.T) {
	selfHosted := extensions.MetadataProviderPlugin{ID: "app.velvet.metadata.self-hosted", Name: "Self Hosted", Version: "0.1.0",
		State: extensions.MetadataPluginReady, ProviderEndpointHosts: true, AdministratorBaseURL: true,
		CredentialHandles: []string{"provider-key"}}
	service, repository, transport := pluginConnectionService(t, selfHosted)
	request := metadata.ProviderSetupRequest{Preset: metadata.ProviderPresetPlugin, PluginID: selfHosted.ID,
		APIKey: "instance-key", Endpoint: "https://Media.Example.com/app/"}
	if err := service.TestCredential(context.Background(), request); err != nil {
		t.Fatalf("setup test: %v", err)
	}
	repository.existing = []storage.MetadataProvider{{Key: "plugin-self-hosted"}}
	created, err := service.Create(context.Background(), "library-1", request, "metadata-admin")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	params := repository.params
	if created.Key != "plugin-self-hosted-2" || params.Name != "Self Hosted 2" || params.Endpoint != "https://media.example.com/app" ||
		params.PluginID != selfHosted.ID || params.Adapter != storage.MetadataProviderAdapterPlugin || !repository.sealed ||
		len(params.HostApprovals) != 1 || params.HostApprovals[0] != "media.example.com" || len(params.ImageHosts) != 0 ||
		len(transport.requests) != 0 {
		t.Fatalf("unexpected connection: %#v %#v", created, params)
	}
	for _, bad := range []metadata.ProviderSetupRequest{
		{Preset: metadata.ProviderPresetPlugin, PluginID: selfHosted.ID, Endpoint: "https://media.example.com"},
		{Preset: metadata.ProviderPresetPlugin, PluginID: selfHosted.ID, APIKey: "k", Endpoint: "http://media.example.com"},
		{Preset: metadata.ProviderPresetPlugin, PluginID: selfHosted.ID, APIKey: "k", Endpoint: "https://10.1.2.3"},
		{Preset: metadata.ProviderPresetPlugin, PluginID: selfHosted.ID, APIKey: "k", Endpoint: "https://media.example.com:8989"},
		{Preset: metadata.ProviderPresetPlugin, PluginID: selfHosted.ID, APIKey: "k", Endpoint: "https://media.example.com",
			IncludeImages: true},
		{Preset: metadata.ProviderPresetPlugin, APIKey: "k", Endpoint: "https://media.example.com"},
		{Preset: metadata.ProviderPresetStashDB, PluginID: selfHosted.ID, APIKey: "k"},
	} {
		if err := service.TestCredential(context.Background(), bad); !errors.Is(err, metadata.ErrProviderSetupInvalid) {
			t.Fatalf("%#v: err = %v", bad, err)
		}
	}
}

func TestPluginConnectionOnAFixedHostPlugin(t *testing.T) {
	fixed := extensions.MetadataProviderPlugin{ID: "app.velvet.metadata.fixed", Name: "Fixed", Version: "0.1.0",
		State: extensions.MetadataPluginReady, AllowedHosts: []string{"api.example.com"}}
	service, repository, _ := pluginConnectionService(t, fixed)
	if _, err := service.Create(context.Background(), "library-1", metadata.ProviderSetupRequest{Preset: metadata.ProviderPresetPlugin,
		PluginID: fixed.ID}, "metadata-admin"); err != nil {
		t.Fatalf("keyless create: %v", err)
	}
	if repository.params.Endpoint != "https://api.example.com" || repository.sealed || len(repository.params.HostApprovals) != 0 ||
		repository.params.Key != "plugin-fixed" {
		t.Fatalf("unexpected keyless connection: %#v", repository.params)
	}
	for _, bad := range []metadata.ProviderSetupRequest{
		{Preset: metadata.ProviderPresetPlugin, PluginID: fixed.ID, APIKey: "unused"},
		{Preset: metadata.ProviderPresetPlugin, PluginID: fixed.ID, Endpoint: "https://elsewhere.example.com"},
	} {
		if err := service.TestCredential(context.Background(), bad); !errors.Is(err, metadata.ErrProviderSetupInvalid) {
			t.Fatalf("%#v: err = %v", bad, err)
		}
	}
	notReady := fixed
	notReady.State = extensions.MetadataPluginDisabled
	service, _, _ = pluginConnectionService(t, notReady)
	if err := service.TestCredential(context.Background(), metadata.ProviderSetupRequest{Preset: metadata.ProviderPresetPlugin,
		PluginID: fixed.ID}); !errors.Is(err, metadata.ErrPluginUnavailable) {
		t.Fatalf("a disabled plugin was accepted: %v", err)
	}
}

func TestPluginConnectionStoresAKeyTheVaultResolvesForItsHost(t *testing.T) {
	database, err := storage.Open(context.Background(), storage.Config{DSN: storagetest.DSN(t)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	vault, err := metadata.NewCredentialVault(database, []byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	service := metadata.NewProviderSetupService(database, vault, nil)
	plugins := readyPlugin()
	plugins.status = extensions.MetadataProviderPlugin{ID: "app.velvet.metadata.self-hosted", Name: "Self Hosted", Version: "0.1.0",
		State: extensions.MetadataPluginReady, ProviderEndpointHosts: true, AdministratorBaseURL: true,
		CredentialHandles: []string{"provider-key"}}
	service.SetPlugins(plugins)
	request := metadata.ProviderSetupRequest{Preset: metadata.ProviderPresetPlugin, PluginID: plugins.status.ID,
		APIKey: "instance-key", Endpoint: "https://media.example.com/app"}
	first, err := service.Create(context.Background(), storage.DefaultLibraryID, request, "metadata-admin")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	second, err := service.Create(context.Background(), storage.DefaultLibraryID, request, "metadata-admin")
	if err != nil || second.Key == first.Key {
		t.Fatalf("second connection: %#v %v", second, err)
	}
	if !first.OutboundEnabled || first.ContentProfile != storage.MetadataContentProfileUnspecified {
		t.Fatalf("unexpected policy: %#v", first)
	}
	key, err := vault.ResolveForProvider(context.Background(), first.SecretReference, first.Endpoint)
	if err != nil || key != "instance-key" {
		t.Fatalf("stored key = %q, %v", key, err)
	}
	if _, err := vault.ResolveForProvider(context.Background(), first.SecretReference, "https://other.example.com"); err == nil {
		t.Fatal("the key resolved for another host")
	}
	endpoint, images := first.ApprovedProviderHosts()
	if endpoint != "media.example.com" || len(images) != 0 {
		t.Fatalf("approved hosts = %q %v", endpoint, images)
	}
}
