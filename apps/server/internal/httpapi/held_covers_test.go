package httpapi_test

import (
	"context"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/extensions"
	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// A provider whose plugin is not ready
// keeps its searches, and so holds those scenes' frame covers until an
// administrator removes or disables it. The provider view makes that
// visible: its plugin reports how many scenes it holds.
func TestAProviderWithoutItsPluginReportsTheScenesItHolds(t *testing.T) {
	ctx := context.Background()
	database, library, _ := createHTTPCatalogFixture(t)
	created, err := database.CreateMetadataProvider(ctx, storage.CreateMetadataProviderParams{LibraryID: library.ID,
		Key: "stashdb", Name: "StashDB", Version: "stash-box-v1", Adapter: storage.MetadataProviderAdapterPlugin,
		PluginID: storage.MetadataStashBoxPluginID, ContentProfile: storage.MetadataContentProfileAdult,
		Endpoint: "https://stashdb.example/graphql", HostApprovals: []string{"stashdb.example"},
		ImageHosts: []string{"images.stashdb.example"}, AllowedFields: []string{"external_alias", "scene_image_set"},
		RequestBudget: 25})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := database.UpdateMetadataProviderPolicy(ctx, created.ID, storage.UpdateMetadataProviderPolicyParams{
		OutboundEnabled: true, AutoGalleryPull: true, SearchExisting: true,
		ContentProfile: storage.MetadataContentProfileAdult}, "admin"); err != nil {
		t.Fatal(err)
	}
	setup := &pluginStatusFailingSetupStub{ready: map[string]extensions.MetadataProviderPlugin{}}
	handler := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser,
			Subject: "metadata-admin", Roles: []string{"admin"}}},
		Audit: database, Metadata: database, MetadataSetup: setup, Entities: database,
	})
	listed := performJSONRequest(t, handler.Routes(), "GET", "/api/v1/libraries/"+library.ID+"/metadata/providers", nil, 200)
	items := listed["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("providers = %v", items)
	}
	plugin := items[0].(map[string]any)["plugin"].(map[string]any)
	if plugin["state"] != string(extensions.MetadataPluginNotInstalled) || plugin["heldSceneCovers"] != float64(1) {
		t.Fatalf("plugin = %v; want not installed, holding the library's one scene", plugin)
	}
	// The view names the provider, the count and the
	// exact fix for the plugin's state.
	fix, _ := plugin["heldSceneCoversFix"].(map[string]any)
	if fix["code"] != "reinstall_plugin_or_turn_off_provider" || fix["message"] != "StashDB holds 1 scene cover "+
		"because its plugin "+storage.MetadataStashBoxPluginID+" is not installed. Reinstall the plugin, or turn "+
		"StashDB off to release it." {
		t.Fatalf("held scene covers fix = %#v", plugin["heldSceneCoversFix"])
	}
}

// Each state that is not ready names its own fix,
// and turning the provider off always releases the hold.
func TestHeldSceneCoversFixNamesTheFixForEachPluginState(t *testing.T) {
	for state, want := range map[string]struct{ code, message string }{
		extensions.MetadataPluginNotInstalled: {"reinstall_plugin_or_turn_off_provider", "TPDB holds 3 scene covers " +
			"because its plugin velvet.tpdb is not installed. Reinstall the plugin, or turn TPDB off to release them."},
		extensions.MetadataPluginDisabled: {"enable_plugin", "TPDB holds 3 scene covers because its plugin " +
			"velvet.tpdb is disabled. Enable the plugin. Turning TPDB off also releases them."},
		extensions.MetadataPluginIncompatible: {"grant_http_fetch_or_update_plugin", "TPDB holds 3 scene covers " +
			"because its plugin velvet.tpdb cannot fetch metadata. Grant it http.fetch, or update or replace the " +
			"plugin. Turning TPDB off also releases them."},
	} {
		code, message := httpapi.HeldSceneCoversFixForTest("TPDB", "velvet.tpdb", state, 3)
		if code != want.code || message != want.message {
			t.Errorf("%s: fix = %q %q; want %q %q", state, code, message, want.code, want.message)
		}
	}
}
