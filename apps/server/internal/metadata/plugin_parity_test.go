package metadata_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/extensions"
	"github.com/Velvet-Project/velvet-server/internal/metadata"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// Parity fixtures live in testdata/plugin-parity/<plugin directory>.
// envelope.json is a plugin's recorded answer to the provider responses its
// own tests replay (velvet-plugins plugins/<directory>/testdata), and
// built-in-claims.json is what Core's former built-in adapter stored for those
// same responses, captured before that adapter was removed. Parity means Core
// stores the same claims from the envelope, with the plugin's evidence kept
// unchanged as sourceEvidence under plugin provenance.

func parityFixture(t *testing.T, plugin, name string) []byte {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("testdata", "plugin-parity", plugin, name))
	if err != nil {
		t.Fatal(err)
	}
	return body
}

// recordedPlugin replays a plugin's recorded envelope as a ready plugin.
func recordedPlugin(t *testing.T, id, directory string) *pluginProvidersStub {
	t.Helper()
	var envelope struct {
		Outcome string                          `json:"outcome"`
		Claims  []extensions.MetadataFetchClaim `json:"claims"`
	}
	if err := json.Unmarshal(parityFixture(t, directory, "envelope.json"), &envelope); err != nil {
		t.Fatal(err)
	}
	return &pluginProvidersStub{status: extensions.MetadataProviderPlugin{ID: id, Version: "0.0.0",
		State: extensions.MetadataPluginReady}, result: extensions.MetadataProviderResult{Outcome: envelope.Outcome,
		Claims: envelope.Claims}}
}

// builtInClaims reads the claims the removed built-in adapter stored.
func builtInClaims(t *testing.T, directory string) []storage.ProviderMetadataClaim {
	t.Helper()
	var values []struct {
		Field      string          `json:"field"`
		Value      json.RawMessage `json:"value"`
		Evidence   json.RawMessage `json:"evidence"`
		Confidence float64         `json:"confidence"`
		Authority  int64           `json:"authority"`
	}
	if err := json.Unmarshal(parityFixture(t, directory, "built-in-claims.json"), &values); err != nil {
		t.Fatal(err)
	}
	claims := make([]storage.ProviderMetadataClaim, 0, len(values))
	for _, value := range values {
		claims = append(claims, storage.ProviderMetadataClaim{Field: value.Field, ValueJSON: value.Value,
			EvidenceJSON: value.Evidence, Confidence: value.Confidence, Authority: value.Authority})
	}
	return claims
}

func requireClaimParity(t *testing.T, builtIn, plugin []storage.ProviderMetadataClaim, pluginID string) {
	t.Helper()
	if len(builtIn) == 0 || len(builtIn) != len(plugin) {
		t.Fatalf("claim count differs: built-in %d, plugin %d", len(builtIn), len(plugin))
	}
	for index := range builtIn {
		want, got := builtIn[index], plugin[index]
		var evidence struct {
			Plugin struct {
				ID       string `json:"id"`
				Contract string `json:"contract"`
			} `json:"plugin"`
			SourceEvidence json.RawMessage `json:"sourceEvidence"`
		}
		if err := json.Unmarshal(got.EvidenceJSON, &evidence); err != nil || evidence.Plugin.ID != pluginID ||
			evidence.Plugin.Contract != extensions.MetadataProviderContract {
			t.Fatalf("claim %d lacks plugin provenance: %s", index, got.EvidenceJSON)
		}
		if want.Field != got.Field || !jsonEqual(t, want.ValueJSON, got.ValueJSON) ||
			!jsonEqual(t, want.EvidenceJSON, evidence.SourceEvidence) || want.Confidence != got.Confidence ||
			want.Authority != got.Authority || got.ObservedAt.IsZero() {
			t.Fatalf("claim %d differs:\nbuilt-in %s %s %s\nplugin   %s %s %s", index, want.Field, want.ValueJSON,
				want.EvidenceJSON, got.Field, got.ValueJSON, evidence.SourceEvidence)
		}
	}
}

func jsonEqual(t *testing.T, left, right json.RawMessage) bool {
	t.Helper()
	var a, b any
	if json.Unmarshal(left, &a) != nil || json.Unmarshal(right, &b) != nil {
		return false
	}
	encodedA, _ := json.Marshal(a)
	encodedB, _ := json.Marshal(b)
	return bytes.Equal(encodedA, encodedB)
}

func TestTimestampTradePluginStoresWhatTheBuiltInAdapterStored(t *testing.T) {
	plugins := recordedPlugin(t, storage.MetadataTimestampTradePluginID, "timestamp-trade")
	repository := &providerRepositoryStub{provider: storage.MetadataProvider{ID: "provider-1", LibraryID: "library-1",
		Key: "timestamp_trade", Name: "timestamp.trade", Version: "timestamp-trade-v1",
		Adapter: storage.MetadataProviderAdapterPlugin, PluginID: storage.MetadataTimestampTradePluginID,
		Enabled: true, OutboundEnabled: true, Endpoint: "https://timestamp.trade", SecretReference: "stored:provider-1",
		AllowedFields: []string{"marker_set", "external_alias", "urls"}, Timeout: 5 * time.Second,
		MaxResultBytes: 64 << 10, RequestBudget: 25},
		entity: storage.CatalogEntityGraph{Entity: storage.CatalogEntity{ID: "scene-1", LibraryID: "library-1",
			Kind: "scene", Name: "Scene"}, Aliases: []storage.CatalogEntityAlias{{Namespace: "stashdb", ExternalID: "stash-scene-1"}}}}
	if _, err := metadata.New(repository, metadata.Config{Secrets: secretResolverStub{value: "public"}, Plugins: plugins}).
		Run(context.Background(), "provider-1", "scene-1", "operator-1"); err != nil {
		t.Fatalf("plugin pull failed: %v", err)
	}
	requireClaimParity(t, builtInClaims(t, "timestamp-trade"), repository.claims, storage.MetadataTimestampTradePluginID)
	if request := plugins.calls[0].Request; request.Entity.Kind != "scene" || len(request.Entity.StashBoxIDs) != 1 ||
		request.Entity.StashBoxIDs[0] != "stash-scene-1" || request.Provider.Endpoint != "https://timestamp.trade" ||
		request.Provider.Key != "timestamp_trade" {
		t.Fatalf("plugin did not receive the identity the built-in adapter looked up: %#v", request)
	}
}

func theporndbParityRepository(adapter, pluginID string) *providerRepositoryStub {
	return &providerRepositoryStub{provider: storage.MetadataProvider{ID: "provider-1", LibraryID: "library-1",
		Key: "tpdb", Name: "ThePornDB markers", Version: "rest-v1", Adapter: adapter, PluginID: pluginID,
		Enabled: true, OutboundEnabled: true, Endpoint: "https://api.theporndb.net", SecretReference: "stored:provider-1",
		AllowedFields: []string{"marker_set"}, Timeout: 5 * time.Second, MaxResultBytes: 64 << 10, RequestBudget: 25},
		entity: storage.CatalogEntityGraph{Entity: storage.CatalogEntity{ID: "scene-1", LibraryID: "library-1",
			Kind: "scene", Name: "Scene"}, Aliases: []storage.CatalogEntityAlias{{Namespace: "tpdb", ExternalID: "tpdb-scene-1"}}}}
}

func TestThePornDBPluginStoresWhatTheBuiltInMarkerAdapterStored(t *testing.T) {
	plugins := recordedPlugin(t, storage.MetadataThePornDBPluginID, "theporndb")
	repository := theporndbParityRepository(storage.MetadataProviderAdapterPlugin, storage.MetadataThePornDBPluginID)
	if _, err := metadata.New(repository, metadata.Config{Secrets: secretResolverStub{value: "row-secret"}, Plugins: plugins}).
		Run(context.Background(), "provider-1", "scene-1", "operator-1"); err != nil {
		t.Fatalf("plugin pull failed: %v", err)
	}
	requireClaimParity(t, builtInClaims(t, "theporndb"), repository.claims, storage.MetadataThePornDBPluginID)
	call := plugins.calls[0]
	if call.Credential != "row-secret" || call.Request.Entity.ExternalID != "tpdb-scene-1" || call.Request.Provider.Key != "tpdb" ||
		call.Request.Provider.Endpoint != "https://api.theporndb.net" {
		t.Fatalf("plugin did not receive the identity and credential binding the built-in adapter used: %#v", call)
	}
}
