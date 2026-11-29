package httpapi_test

import (
	"context"
	"net/http"
	"reflect"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	jobservice "github.com/Velvet-Project/velvet-server/internal/jobs"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

func TestProcessingMonitorControlsAreDurableAndAdministratorOnly(t *testing.T) {
	db, library, _ := createHTTPCatalogFixture(t)
	ctx := context.Background()
	service, err := jobservice.New(db)
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	principal := identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser, Subject: "processing-admin", Roles: []string{"admin"}}}
	admin := httpapi.NewTestHandler(t, httpapi.Dependencies{Identity: principal, Audit: db, Jobs: service, JobRecords: db})
	path := "/api/v1/processing"
	initial := performJSONRequest(t, admin.Routes(), http.MethodGet, path, nil, http.StatusOK)
	if initial["paused"] != false || initial["mode"] != "standard" || initial["backgroundCPUPercent"] != float64(50) {
		t.Fatalf("unexpected initial policy: %#v", initial)
	}
	for _, key := range []string{"one", "two", "three"} {
		_, _, err := db.CreateJob(ctx, storage.CreateJobParams{LibraryID: library.ID, Type: storage.JobTypeSyntheticMedia, IdempotencyKey: key, MaxAttempts: 1, ProgressTotal: 10})
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, invalid := range []any{nil, "20", 9, 101, 12.5} {
		performJSONRequest(t, admin.Routes(), http.MethodPatch, path, map[string]any{"backgroundCPUPercent": invalid}, http.StatusBadRequest)
	}
	performJSONRequest(t, admin.Routes(), http.MethodPatch, path, map[string]any{"backgroundCPUPercent": 35}, http.StatusOK)
	changed := performJSONRequest(t, admin.Routes(), http.MethodPut, path, map[string]any{"paused": true, "mode": "low"}, http.StatusOK)
	if changed["paused"] != true || changed["mode"] != "low" || changed["queued"] != float64(3) {
		t.Fatalf("control/counts did not round trip: %#v", changed)
	}
	if err := service.Close(); err != nil {
		t.Fatal(err)
	}
	restarted, err := jobservice.New(db)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	fresh := httpapi.NewTestHandler(t, httpapi.Dependencies{Identity: principal, Audit: db, Jobs: restarted, JobRecords: db})
	persisted := performJSONRequest(t, fresh.Routes(), http.MethodGet, path, nil, http.StatusOK)
	if persisted["paused"] != true || persisted["mode"] != "low" || persisted["backgroundCPUPercent"] != float64(35) {
		t.Fatalf("restart lost administrator preference: %#v", persisted)
	}
	performJSONRequest(t, fresh.Routes(), http.MethodPut, path, map[string]any{"paused": false, "mode": "unbounded"}, http.StatusBadRequest)
	user := httpapi.NewTestHandler(t, httpapi.Dependencies{Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser, Subject: "viewer", Roles: []string{"user"}}}, Audit: db, Jobs: restarted, JobRecords: db})
	performJSONRequest(t, user.Routes(), http.MethodGet, path, nil, http.StatusForbidden)
	performJSONRequest(t, user.Routes(), http.MethodPut, path, map[string]any{"paused": false, "mode": "high"}, http.StatusForbidden)
}

// PATCH writes only the fields it names: each admin control saves its own
// setting without re-applying the others from its page's snapshot.
func TestProcessingPatchChangesOnlyTheNamedFields(t *testing.T) {
	db, _, _ := createHTTPCatalogFixture(t)
	service, err := jobservice.New(db)
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	admin := identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser, Subject: "processing-admin", Roles: []string{"admin"}}}
	routes := httpapi.NewTestHandler(t, httpapi.Dependencies{Identity: admin, Audit: db, Jobs: service, JobRecords: db}).Routes()
	path := "/api/v1/processing"
	performJSONRequest(t, routes, http.MethodPatch, path, map[string]any{"metadataLookupsPaused": true}, http.StatusOK)
	performJSONRequest(t, routes, http.MethodPatch, path, map[string]any{"paused": true}, http.StatusOK)
	saved := performJSONRequest(t, routes, http.MethodPatch, path, map[string]any{"mode": "low"}, http.StatusOK)
	if saved["metadataLookupsPaused"] != true || saved["paused"] != true || saved["mode"] != "low" {
		t.Fatalf("each control's change must survive the others: %#v", saved)
	}
	if policy, err := db.GetProcessingPolicy(context.Background()); err != nil ||
		policy != (storage.ProcessingPolicy{Paused: true, Mode: "low", MetadataLookupsPaused: true}) {
		t.Fatalf("stored policy = %#v, %v", policy, err)
	}
	performJSONRequest(t, routes, http.MethodPatch, path, map[string]any{}, http.StatusBadRequest)
	performJSONRequest(t, routes, http.MethodPatch, path, map[string]any{"mode": "unbounded"}, http.StatusBadRequest)
	// PUT keeps its contract: paused and mode both required.
	performJSONRequest(t, routes, http.MethodPut, path, map[string]any{"paused": false}, http.StatusBadRequest)
	user := httpapi.NewTestHandler(t, httpapi.Dependencies{Identity: identityResolverStub{principal: httpapi.Principal{
		Kind: httpapi.PrincipalOIDCUser, Subject: "viewer", Roles: []string{"user"}}}, Audit: db, Jobs: service, JobRecords: db})
	performJSONRequest(t, user.Routes(), http.MethodPatch, path, map[string]any{"paused": false}, http.StatusForbidden)
}

// A field sent as null is refused, not read as absent: a PATCH naming
// paused, mode or metadataLookupsPaused as null is a 400 that changes
// nothing, whatever else it names.
func TestProcessingPatchRefusesExplicitNulls(t *testing.T) {
	db, _, _ := createHTTPCatalogFixture(t)
	service, err := jobservice.New(db)
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	admin := identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser, Subject: "processing-admin", Roles: []string{"admin"}}}
	routes := httpapi.NewTestHandler(t, httpapi.Dependencies{Identity: admin, Audit: db, Jobs: service, JobRecords: db}).Routes()
	path := "/api/v1/processing"
	want := storage.ProcessingPolicy{Paused: true, Mode: "high", MetadataLookupsPaused: true}
	if err := db.SetProcessingPolicy(context.Background(), want); err != nil {
		t.Fatal(err)
	}
	for _, body := range []map[string]any{
		{"paused": nil},
		{"paused": nil, "mode": "low"},
		{"mode": nil},
		{"mode": nil, "paused": false},
		{"metadataLookupsPaused": nil},
		{"metadataLookupsPaused": nil, "mode": "low"},
	} {
		performJSONRequest(t, routes, http.MethodPatch, path, body, http.StatusBadRequest)
		if policy, err := db.GetProcessingPolicy(context.Background()); err != nil || policy != want {
			t.Fatalf("PATCH %v changed the policy to %#v, %v", body, policy, err)
		}
	}
}

// A refused setting says why: null, or a value of the wrong type.
func TestProcessingPatchExplainsNullAndWrongType(t *testing.T) {
	db, _, _ := createHTTPCatalogFixture(t)
	service, err := jobservice.New(db)
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	admin := identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser, Subject: "processing-admin", Roles: []string{"admin"}}}
	routes := httpapi.NewTestHandler(t, httpapi.Dependencies{Identity: admin, Audit: db, Jobs: service, JobRecords: db}).Routes()
	message := func(body map[string]any) string {
		t.Helper()
		answer := performJSONRequest(t, routes, http.MethodPatch, "/api/v1/processing", body, http.StatusBadRequest)
		problem, _ := answer["error"].(map[string]any)
		text, _ := problem["message"].(string)
		return text
	}
	if got := message(map[string]any{"paused": nil}); got != "Processing settings must not be null." {
		t.Fatalf("null = %q", got)
	}
	for _, body := range []map[string]any{{"paused": "yes"}, {"mode": 3}, {"metadataLookupsPaused": "true"}} {
		if got := message(body); got != "Processing settings must be a boolean (paused, metadataLookupsPaused) or a mode name." {
			t.Fatalf("wrong type %v = %q", body, got)
		}
	}
}

// The metadata lookups pause is a separate, additive field: it reads false
// by default, an update that omits it keeps it, and the GPU/CPU pause and
// mode never change it.
func TestProcessingMonitorMetadataLookupsPauseIsSeparateAndAdditive(t *testing.T) {
	db, _, _ := createHTTPCatalogFixture(t)
	service, err := jobservice.New(db)
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	principal := identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser, Subject: "processing-admin", Roles: []string{"admin"}}}
	routes := httpapi.NewTestHandler(t, httpapi.Dependencies{Identity: principal, Audit: db, Jobs: service, JobRecords: db}).Routes()
	path := "/api/v1/processing"
	if initial := performJSONRequest(t, routes, http.MethodGet, path, nil, http.StatusOK); initial["metadataLookupsPaused"] != false {
		t.Fatalf("metadata lookups pause must default to running: %#v", initial)
	}
	paused := performJSONRequest(t, routes, http.MethodPut, path,
		map[string]any{"paused": false, "mode": "standard", "metadataLookupsPaused": true}, http.StatusOK)
	if paused["metadataLookupsPaused"] != true || paused["paused"] != false {
		t.Fatalf("metadata lookups pause did not round trip on its own: %#v", paused)
	}
	// An older client sends only paused and mode.
	older := performJSONRequest(t, routes, http.MethodPut, path, map[string]any{"paused": true, "mode": "low"}, http.StatusOK)
	if older["metadataLookupsPaused"] != true || older["paused"] != true || older["mode"] != "low" {
		t.Fatalf("an update without the field changed the metadata lookups pause: %#v", older)
	}
	policy, err := db.GetProcessingPolicy(context.Background())
	if err != nil || policy != (storage.ProcessingPolicy{Paused: true, Mode: "low", MetadataLookupsPaused: true}) {
		t.Fatalf("stored policy = %#v, %v", policy, err)
	}
	resumed := performJSONRequest(t, routes, http.MethodPut, path,
		map[string]any{"paused": true, "mode": "low", "metadataLookupsPaused": false}, http.StatusOK)
	if resumed["metadataLookupsPaused"] != false || resumed["paused"] != true {
		t.Fatalf("metadata lookups did not resume on their own: %#v", resumed)
	}
}

func TestProcessingPreviewSamplingValidatesBothEdgesAndPreservesOtherSettings(t *testing.T) {
	db, _, _ := createHTTPCatalogFixture(t)
	admin := identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser, Subject: "processing-admin", Roles: []string{"admin"}}}
	routes := httpapi.NewTestHandler(t, httpapi.Dependencies{Identity: admin, Audit: db, JobRecords: db}).Routes()
	path := "/api/v1/processing"
	skip := func(unit string, value any) map[string]any {
		return map[string]any{"unit": unit, "value": value}
	}
	defaultSkip := skip("seconds", float64(10))
	defaults := map[string]any{"start": defaultSkip, "end": defaultSkip}
	if got := performJSONRequest(t, routes, http.MethodGet, path, nil, http.StatusOK); !reflect.DeepEqual(got["previewSampling"], defaults) {
		t.Fatalf("preview sampling defaults = %#v", got["previewSampling"])
	}
	for _, start := range []any{skip("seconds", -1), skip("seconds", 601), skip("percent", 46),
		skip("percent", 1.5), skip("minutes", 1), skip("seconds", nil), map[string]any{"unit": "seconds"}, nil} {
		performJSONRequest(t, routes, http.MethodPatch, path, map[string]any{"mode": "high",
			"previewSampling": map[string]any{"start": start, "end": defaultSkip}}, http.StatusBadRequest)
	}
	performJSONRequest(t, routes, http.MethodPatch, path, map[string]any{"previewSampling": nil}, http.StatusBadRequest)
	got := performJSONRequest(t, routes, http.MethodGet, path, nil, http.StatusOK)
	if !reflect.DeepEqual(got["previewSampling"], defaults) || got["mode"] != "standard" {
		t.Fatalf("invalid update changed the stored policy: %#v", got)
	}
	want := map[string]any{"start": skip("seconds", float64(600)), "end": skip("percent", float64(45))}
	saved := performJSONRequest(t, routes, http.MethodPatch, path, map[string]any{"previewSampling": want}, http.StatusOK)
	if !reflect.DeepEqual(saved["previewSampling"], want) || saved["mode"] != "standard" {
		t.Fatalf("saved preview sampling = %#v", saved)
	}
	legacy := performJSONRequest(t, routes, http.MethodPut, path, map[string]any{"paused": true, "mode": "low"}, http.StatusOK)
	if !reflect.DeepEqual(legacy["previewSampling"], want) || legacy["paused"] != true || legacy["mode"] != "low" {
		t.Fatalf("legacy update changed preview sampling: %#v", legacy)
	}
}
