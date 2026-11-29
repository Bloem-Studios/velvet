package httpapi_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	jobservice "github.com/Velvet-Project/velvet-server/internal/jobs"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// The preview generation policy reads as trickle until an
// administrator changes it, a PATCH changes only the fields it names, and
// the monitor shows the policy beside the backlog it governs.
func TestProcessingPreviewGenerationRoundTripsAndKeepsOtherSettings(t *testing.T) {
	db, _, _ := createHTTPCatalogFixture(t)
	service, err := jobservice.New(db)
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	admin := identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser,
		Subject: "processing-admin", Roles: []string{"admin"}}}
	routes := httpapi.NewTestHandler(t, httpapi.Dependencies{Identity: admin, Audit: db, Jobs: service,
		JobRecords: db}).Routes()
	path := "/api/v1/processing"
	policyOf := func(body map[string]any) map[string]any {
		t.Helper()
		policy, ok := body["previewGeneration"].(map[string]any)
		if !ok {
			t.Fatalf("monitor without previewGeneration: %#v", body)
		}
		return policy
	}
	initial := performJSONRequest(t, routes, http.MethodGet, path, nil, http.StatusOK)
	if policy := policyOf(initial); policy["mode"] != "trickle" ||
		policy["tricklePerHour"] != float64(storage.DefaultPreviewTricklePerHour) || policy["backgroundGPU"] != false {
		t.Fatalf("initial preview generation = %#v", policy)
	}
	backlog, ok := initial["previewBacklog"].(map[string]any)
	if !ok || backlog["previews"] != float64(0) || backlog["stereoPreviews"] != float64(0) || backlog["scrubbers"] != float64(0) {
		t.Fatalf("initial backlog = %#v", initial["previewBacklog"])
	}

	performJSONRequest(t, routes, http.MethodPatch, path, map[string]any{"backgroundCPUPercent": 40}, http.StatusOK)
	saved := performJSONRequest(t, routes, http.MethodPatch, path, map[string]any{
		"previewGeneration": map[string]any{"tricklePerHour": 30}}, http.StatusOK)
	if policy := policyOf(saved); policy["mode"] != "trickle" || policy["tricklePerHour"] != float64(30) ||
		policy["backgroundGPU"] != false || saved["backgroundCPUPercent"] != float64(40) {
		t.Fatalf("rate change = %#v", saved)
	}
	saved = performJSONRequest(t, routes, http.MethodPatch, path, map[string]any{
		"previewGeneration": map[string]any{"mode": "on_demand_only", "backgroundGPU": true}}, http.StatusOK)
	if policy := policyOf(saved); policy["mode"] != "on_demand_only" || policy["tricklePerHour"] != float64(30) ||
		policy["backgroundGPU"] != true {
		t.Fatalf("mode change = %#v", policy)
	}
	stored, err := db.GetProcessingPolicy(context.Background())
	if err != nil || stored.PreviewGenerationPolicy() != (storage.PreviewGenerationPolicy{
		Mode: storage.PreviewGenerationOnDemandOnly, TricklePerHour: 30, BackgroundGPU: true}) || stored.CPUPercent() != 40 {
		t.Fatalf("stored policy = %#v, %v", stored, err)
	}

	for _, invalid := range []any{nil, "trickle", map[string]any{}, map[string]any{"mode": "fast"},
		map[string]any{"mode": nil}, map[string]any{"tricklePerHour": 0}, map[string]any{"tricklePerHour": 601},
		map[string]any{"tricklePerHour": 2.5}, map[string]any{"backgroundGPU": "yes"},
		map[string]any{"mode": "trickle", "speed": 3}} {
		performJSONRequest(t, routes, http.MethodPatch, path, map[string]any{"previewGeneration": invalid},
			http.StatusBadRequest)
	}
	// The rate only applies to the trickle: another mode saves whatever the rate field holds, and a
	// rate it cannot use leaves the stored one.
	for _, ignored := range []any{0, 601} {
		saved = performJSONRequest(t, routes, http.MethodPatch, path, map[string]any{
			"previewGeneration": map[string]any{"mode": "on_demand_only", "tricklePerHour": ignored}}, http.StatusOK)
		if policy := policyOf(saved); policy["mode"] != "on_demand_only" || policy["tricklePerHour"] != float64(30) {
			t.Fatalf("on demand only with rate %v = %#v", ignored, policy)
		}
	}
	for _, invalid := range []map[string]any{{"mode": "trickle", "tricklePerHour": 0},
		{"tricklePerHour": 601, "backgroundGPU": true}} {
		performJSONRequest(t, routes, http.MethodPatch, path, map[string]any{"previewGeneration": invalid},
			http.StatusBadRequest)
	}
	// Back to background: nothing was lost on the way.
	saved = performJSONRequest(t, routes, http.MethodPatch, path, map[string]any{
		"previewGeneration": map[string]any{"mode": "background"}}, http.StatusOK)
	if policy := policyOf(saved); policy["mode"] != "background" || policy["tricklePerHour"] != float64(30) ||
		policy["backgroundGPU"] != true {
		t.Fatalf("back to background = %#v", policy)
	}
	user := httpapi.NewTestHandler(t, httpapi.Dependencies{Identity: identityResolverStub{principal: httpapi.Principal{
		Kind: httpapi.PrincipalOIDCUser, Subject: "viewer", Roles: []string{"user"}}}, Audit: db, Jobs: service, JobRecords: db})
	performJSONRequest(t, user.Routes(), http.MethodPatch, path, map[string]any{
		"previewGeneration": map[string]any{"mode": "background"}}, http.StatusForbidden)
}
