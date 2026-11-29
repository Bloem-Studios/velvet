package httpapi_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	jobservice "github.com/Velvet-Project/velvet-server/internal/jobs"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// Enabling a provider searches existing scenes only when the operator asks
// (searchExisting), and the Search existing scenes action queues the same
// search for an enabled provider that declares scene discovery.
func TestOperatorChoosesWhenAProviderSearchesExistingScenes(t *testing.T) {
	database, library, scene := createHTTPCatalogFixture(t)
	ctx := context.Background()
	create := func(key, adapter string) storage.MetadataProvider {
		t.Helper()
		provider, err := database.CreateMetadataProvider(ctx, storage.CreateMetadataProviderParams{
			LibraryID: library.ID, Key: key, Name: key, Version: "1", Adapter: adapter,
			ContentProfile: storage.MetadataContentProfileAdult, Endpoint: "https://" + key + ".example/graphql",
			AllowedFields: []string{"external_alias"},
		})
		if err != nil {
			t.Fatal(err)
		}
		return provider
	}
	privateBox := create("privatebox", storage.MetadataProviderAdapterStashBox)
	custom := create("custom", storage.MetadataProviderAdapterCustomJSON)
	service, err := jobservice.New(database)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	handlerFor := func(principal httpapi.Principal) http.Handler {
		return httpapi.NewTestHandler(t, httpapi.Dependencies{
			Identity: identityResolverStub{principal: principal}, Audit: database, Metadata: database,
			Jobs: service, JobRecords: database, Entities: database, Scenes: database,
		}).Routes()
	}
	admin := handlerFor(httpapi.Principal{Kind: httpapi.PrincipalOIDCUser, Subject: "metadata-admin",
		Roles: []string{"admin"}})
	user := handlerFor(httpapi.Principal{Kind: httpapi.PrincipalOIDCUser, Subject: "viewer", Roles: []string{"user"}})
	providers := "/api/v1/libraries/" + library.ID + "/metadata/providers"
	policy := func(provider storage.MetadataProvider, body map[string]any, want int) map[string]any {
		t.Helper()
		request := map[string]any{"outboundEnabled": true, "includeDrafts": false, "includeFingerprints": false,
			"autoGalleryPull": false, "refreshIntervalHours": 24, "contentProfile": "adult"}
		for key, value := range body {
			request[key] = value
		}
		return performJSONRequest(t, admin, http.MethodPatch, providers+"/"+provider.ID+"/policy", request, want)
	}
	discoveryTargets := func() []storage.MetadataProviderRefreshTarget {
		t.Helper()
		targets, err := database.ListDueMetadataProviderRefreshTargets(ctx, time.Now().UTC().Add(time.Second), 100)
		if err != nil {
			t.Fatal(err)
		}
		return targets
	}
	errorCode := func(body map[string]any) any {
		apiError, _ := body["error"].(map[string]any)
		return apiError["code"]
	}

	listed := performJSONRequest(t, admin, http.MethodGet, providers, nil, http.StatusOK)
	declared := map[any]any{}
	for _, item := range listed["items"].([]any) {
		provider := item.(map[string]any)
		declared[provider["key"]] = provider["sceneDiscovery"]
	}
	if declared["privatebox"] != true || declared["custom"] != false {
		t.Fatalf("providers declare scene discovery %v", declared)
	}

	search := providers + "/" + privateBox.ID + "/discoveries"
	if refused := performJSONRequest(t, admin, http.MethodPost, search, nil,
		http.StatusConflict); errorCode(refused) != "metadata_provider_not_enabled" {
		t.Fatalf("searching with a provider that is not enabled = %#v", refused)
	}

	policy(privateBox, nil, http.StatusOK)
	if targets := discoveryTargets(); len(targets) != 0 {
		t.Fatalf("enabling without searchExisting enrolled %#v", targets)
	}
	policy(privateBox, map[string]any{"searchExisting": true}, http.StatusOK)
	if targets := discoveryTargets(); len(targets) != 1 || targets[0].ProviderID != privateBox.ID ||
		targets[0].EntityID != scene.ID || targets[0].Purpose != "discovery" {
		t.Fatalf("enabling with searchExisting enrolled %#v", targets)
	}

	performJSONRequest(t, user, http.MethodPost, search, nil, http.StatusForbidden)
	queued := performJSONRequest(t, admin, http.MethodPost, search, nil, http.StatusAccepted)
	if queued["providerId"] != privateBox.ID || queued["queued"] != true {
		t.Fatalf("search existing scenes = %#v", queued)
	}

	policy(custom, nil, http.StatusOK)
	if refused := performJSONRequest(t, admin, http.MethodPost, providers+"/"+custom.ID+"/discoveries", nil,
		http.StatusUnprocessableEntity); errorCode(refused) != "metadata_discovery_unsupported" {
		t.Fatalf("searching with a provider without scene discovery = %#v", refused)
	}
	if refused := policy(custom, map[string]any{"searchExisting": true},
		http.StatusUnprocessableEntity); errorCode(refused) != "metadata_discovery_unsupported" {
		t.Fatalf("searchExisting for a provider without scene discovery = %#v", refused)
	}
	performJSONRequest(t, admin, http.MethodPost, "/api/v1/libraries/"+library.ID+
		"/metadata/providers/00000000-0000-4000-8000-00000000ffff/discoveries", nil, http.StatusNotFound)

	// A provider of another library is not found under this library's path,
	// and nothing is queued for it.
	other, err := database.CreateLibrary(ctx, storage.CreateLibraryParams{Name: "Other library"})
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := database.CreateMetadataProviderWithCredential(ctx, storage.CreateMetadataProviderParams{
		LibraryID: other.ID, Key: "foreignbox", Name: "foreignbox", Version: "1",
		Adapter: storage.MetadataProviderAdapterStashBox, ContentProfile: storage.MetadataContentProfileAdult,
		Endpoint: "https://foreign.example/graphql", AllowedFields: []string{"external_alias"},
	}, "nonce", "ciphertext", "operator", true)
	if err != nil {
		t.Fatal(err)
	}
	if refused := performJSONRequest(t, admin, http.MethodPost, providers+"/"+foreign.ID+"/discoveries", nil,
		http.StatusNotFound); errorCode(refused) != "metadata_not_found" {
		t.Fatalf("searching with another library's provider = %#v", refused)
	}
	events, err := database.ListMetadataProviderEvents(ctx, foreign.ID, 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range events {
		if event.Action == storage.MetadataProviderDiscoveryRequested {
			t.Fatalf("another library's provider recorded a search: %#v", event)
		}
	}
}

// A Velvet portable import keeps the source's discovery state. The deprecated
// enrichMissingProviderAliases flag is accepted and ignored, on a first and a
// resumed import alike.
func TestPortableImportIgnoresTheDeprecatedDiscoveryFlag(t *testing.T) {
	database, _, _ := createHTTPCatalogFixture(t)
	ctx := context.Background()
	library, err := database.CreateLibrary(ctx, storage.CreateLibraryParams{Name: "Portable target"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.CreateMetadataProviderWithCredential(ctx, storage.CreateMetadataProviderParams{
		LibraryID: library.ID, Key: "privatebox", Name: "privatebox", Version: "1",
		Adapter: storage.MetadataProviderAdapterStashBox, ContentProfile: storage.MetadataContentProfileAdult,
		Endpoint: "https://stash.example/graphql", AllowedFields: []string{"external_alias"},
	}, "nonce", "ciphertext", "operator", true); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	snapshot, err := storage.FinalizePortableCatalog(storage.PortableCatalogSnapshot{
		Scenes: []storage.PortableCatalogScene{{Scene: storage.Scene{ID: "00000000-0000-4000-8000-000000000301",
			LibraryID: library.ID, Title: "Unidentified", CreatedAt: now, UpdatedAt: now},
			Aliases: []storage.ExternalAlias{}}},
		Entities: []storage.PortableCatalogEntity{}, Blobs: []storage.PortableCatalogBlob{},
		Sources: []storage.PortableCatalogSource{}, Locations: []storage.PortableCatalogLocation{},
		Relationships: []storage.PortableCatalogRelationship{}, GroupMemberships: []storage.PortableGroupMembership{},
		Markers: []storage.PortableCatalogMarker{}, DedupeDecisions: []storage.PortableDedupeDecision{},
		Images:         storage.ImageGallerySnapshot{Version: 1, Images: []storage.PortableImage{}, Galleries: []storage.PortableGallery{}},
		UserReferences: []storage.PortableCatalogUserReference{}, GeneratedAssets: []storage.PortableGeneratedAssetReference{},
	})
	if err != nil {
		t.Fatal(err)
	}
	routes := httpapi.NewTestHandler(t, httpapi.Dependencies{ImageGalleries: database, Audit: database,
		Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser,
			Subject: "catalog-admin", Roles: []string{"admin"}}}}).Routes()
	body := map[string]any{"snapshot": snapshot, "dryRun": false, "sourceRemap": map[string]string{},
		"pathRemap": map[string]string{}, "enrichMissingProviderAliases": true}
	imported := performJSONRequest(t, routes, http.MethodPost, "/api/v1/libraries/"+library.ID+"/catalog-import",
		body, http.StatusOK)
	if imported["applied"] != true || imported["metadataLookupCount"] != float64(0) {
		t.Fatalf("portable import with the deprecated flag = %#v", imported)
	}
	resumed := performJSONRequest(t, routes, http.MethodPost, "/api/v1/libraries/"+library.ID+"/catalog-import",
		body, http.StatusOK)
	if resumed["resumed"] != true || resumed["metadataLookupCount"] != float64(0) {
		t.Fatalf("resumed portable import with the deprecated flag = %#v", resumed)
	}
	due, err := database.ListDueMetadataProviderRefreshTargets(ctx, time.Now().UTC().Add(time.Second), 100)
	if err != nil || len(due) != 0 {
		t.Fatalf("a portable import enrolled discovery: %#v, %v", due, err)
	}
}
