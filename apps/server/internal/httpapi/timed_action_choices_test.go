package httpapi_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/extensions"
	"github.com/Velvet-Project/velvet-server/internal/userdata"
)

// Timed-action choices are user data: Core checks the scene and forwards a
// typed home-rails.v9 operation.
func TestTimedActionChoicesForwardTypedOperations(t *testing.T) {
	database, _, scene := createHTTPCatalogFixture(t)
	provider := &userDataForwarder{}
	routes := accountCollectionsHandler(t, database, provider, alicePrincipal, true)
	alice := extensions.ActorSubject(true, "https://issuer.example", "alice")
	before := time.Now().UTC()
	at := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	stored := userdata.TimedActionChoice{SceneID: scene.ID, Axis: "stroke", Variant: "soft", UpdatedAt: at}

	provider.result = userdata.Result{TimedActionChoice: &stored}
	saved := performJSONRequest(t, routes, http.MethodPut,
		withGeneration("/api/v1/timed-action-choices/"+scene.ID+"/stroke"), map[string]any{"variant": "soft"}, http.StatusOK)
	sent := provider.request
	if sent.Operation != userdata.OpPutTimedActionChoice || sent.SceneID != scene.ID || sent.Axis != "stroke" ||
		sent.Variant == nil || *sent.Variant != "soft" || sent.ClearGeneration == nil || sent.At.Before(before) ||
		provider.subject != alice {
		t.Fatalf("put_timed_action_choice was forwarded wrongly: %#v", provider)
	}
	if saved["axis"] != "stroke" || saved["variant"] != "soft" || saved["updatedAt"] != at.Format(time.RFC3339) ||
		len(saved) != 3 {
		t.Fatalf("the stored choice was not answered: %#v", saved)
	}

	provider.result = userdata.Result{TimedActionChoice: &userdata.TimedActionChoice{SceneID: scene.ID, Axis: "vibrate",
		UpdatedAt: at}}
	performJSONRequest(t, routes, http.MethodPut, withGeneration("/api/v1/timed-action-choices/"+scene.ID+"/vibrate"),
		map[string]any{"variant": ""}, http.StatusOK)
	if provider.request.Variant == nil || *provider.request.Variant != "" {
		t.Fatalf("the unnamed script is a choice: %#v", provider.request)
	}

	provider.result = userdata.Result{TimedActionChoices: []userdata.TimedActionChoice{stored}}
	listed := performJSONRequest(t, routes, http.MethodGet, "/api/v1/timed-action-choices/"+scene.ID, nil, http.StatusOK)
	if provider.request.Operation != userdata.OpGetTimedActionChoices || provider.request.SceneID != scene.ID ||
		len(listed["items"].([]any)) != 1 {
		t.Fatalf("choices were not read: %#v", listed)
	}
	provider.result = userdata.Result{}
	empty := performJSONRequest(t, routes, http.MethodGet, "/api/v1/timed-action-choices/"+scene.ID, nil, http.StatusOK)
	if items, ok := empty["items"].([]any); !ok || len(items) != 0 {
		t.Fatalf("no choices is [], not null: %#v", empty)
	}

	performJSONRequest(t, routes, http.MethodDelete, withGeneration("/api/v1/timed-action-choices/"+scene.ID+"/stroke"),
		nil, http.StatusNoContent)
	if provider.request.Operation != userdata.OpDeleteTimedActionChoice || provider.request.Axis != "stroke" ||
		provider.request.ClearGeneration == nil {
		t.Fatalf("delete_timed_action_choice was forwarded wrongly: %#v", provider.request)
	}
}

// Reads and writes name a scene, so an out-of-scope scene is a missing one,
// refused before the plugin.
func TestTimedActionChoicesNameAnInScopeScene(t *testing.T) {
	database, _, scene := createHTTPCatalogFixture(t)
	provider := &userDataForwarder{}
	routes := accountCollectionsHandler(t, database, provider, alicePrincipal, true)
	for _, operation := range []struct {
		method, path string
		body         any
	}{
		{http.MethodGet, "/api/v1/timed-action-choices/scene-missing", nil},
		{http.MethodPut, withGeneration("/api/v1/timed-action-choices/scene-missing/stroke"), map[string]any{"variant": "soft"}},
	} {
		body := performJSONRequest(t, routes, operation.method, operation.path, operation.body, http.StatusNotFound)
		if apiErrorCode(body) != "scene_not_found" || provider.request.Operation != "" {
			t.Fatalf("%s %s must be refused before the plugin: %#v", operation.method, operation.path, body)
		}
	}
	// Bounds are the catalog's (internal/userdata); a body that is not a choice is a 400 here.
	if body := performJSONRequest(t, routes, http.MethodPut, withGeneration("/api/v1/timed-action-choices/"+scene.ID+"/stroke"),
		map[string]any{"variant": 5}, http.StatusBadRequest); apiErrorCode(body) != "invalid_request" || provider.request.Operation != "" {
		t.Fatalf("a body that is not a choice: %#v", body)
	}
	performJSONRequest(t, routes, http.MethodPut, "/api/v1/timed-action-choices/"+scene.ID+"/stroke",
		map[string]any{"variant": "soft"}, http.StatusPreconditionRequired)
}

func TestTimedActionChoicesNeedAnUpgradedPlugin(t *testing.T) {
	database, _, scene := createHTTPCatalogFixture(t)
	outdated := accountCollectionsHandler(t, database, &userDataForwarder{err: userdata.ErrUpgradeRequired}, alicePrincipal, true)
	body := performJSONRequest(t, outdated, http.MethodGet, "/api/v1/timed-action-choices/"+scene.ID, nil,
		http.StatusServiceUnavailable)
	if apiErrorCode(body) != "user_data_upgrade_required" {
		t.Fatalf("an older plugin answers upgrade required: %#v", body)
	}
}
