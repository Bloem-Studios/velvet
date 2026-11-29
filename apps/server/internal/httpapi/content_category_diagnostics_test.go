package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/catalogread"
	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// An administrator reads what content category rule v2 decided in a library: the
// scenes and performers each category lists, the scenes in All only (no performers and no
// category tag), the scenes with known and unknown genders (and how many of them the genders did
// not decide), and the rows still queued for the refresh. Numbers only, and administrators only.
func TestContentCategoryDiagnosticsCountWhatTheRuleDecided(t *testing.T) {
	db, library, _ := createHTTPCatalogFixture(t)
	ctx := context.Background()
	provider, err := db.CreateMetadataProvider(ctx, storage.CreateMetadataProviderParams{
		LibraryID: library.ID, Key: "profiles", Name: "Profiles", Version: "1", AllowedFields: []string{"gender"},
	})
	if err != nil {
		t.Fatal(err)
	}
	performer := func(name, gender string) string {
		t.Helper()
		created, err := db.CreateCatalogEntity(ctx, storage.CreateCatalogEntityParams{LibraryID: library.ID,
			Kind: storage.CatalogEntityPerformer, Name: name})
		if err != nil {
			t.Fatal(err)
		}
		if gender != "" {
			encoded, _ := json.Marshal(gender)
			if _, err := db.AccumulateMetadataClaims(ctx, provider.ID, created.ID, []storage.ProviderMetadataClaim{{
				Field: "gender", ValueJSON: encoded, EvidenceJSON: json.RawMessage(`{}`), Confidence: 1, Authority: 100,
				ObservedAt: time.Now().UTC()}}); err != nil {
				t.Fatal(err)
			}
		}
		return created.ID
	}
	files, err := db.ListFileLocations(ctx, library.ID)
	if err != nil {
		t.Fatal(err)
	}
	scene := func(title string, performers ...string) {
		t.Helper()
		graph, err := db.CreateCanonicalSceneGraph(ctx, storage.CreateCanonicalSceneGraphParams{LibraryID: library.ID, Title: title,
			Editions: []storage.CreateEditionParams{{Name: "Original", Presentations: []storage.CreatePresentationParams{{
				Kind: "flat", Projection: "rectilinear", StereoLayout: "mono", EyeOrder: "not_applicable", FlatViewMode: "native",
				Renditions: []storage.CreateRenditionParams{{BlobID: files[0].BlobID, Label: "Original", DurationMS: 60_000}}}}}}})
		if err != nil {
			t.Fatal(err)
		}
		if err := db.SetSceneCatalogEntities(ctx, graph.Scene.ID, storage.CatalogEntityPerformer, performers); err != nil {
			t.Fatal(err)
		}
	}
	woman, man, unknown := performer("Woman", "FEMALE"), performer("Man", "MALE"), performer("Unknown", "")
	// The fixture's own scene has no performers and no tags: All only.
	scene("couple", woman, man)
	scene("mixed", woman, unknown)
	scene("pair", man, performer("Other man", "MALE"))
	admin := httpapi.NewTestHandler(t, httpapi.Dependencies{Discovery: db, Audit: db,
		Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser,
			Subject: "catalog-admin", Roles: []string{"admin"}}}}).Routes()
	path := "/api/v1/libraries/" + library.ID + "/content-categories"

	queued := performJSONRequest(t, admin, http.MethodGet, path, nil, http.StatusOK)
	if queued["pending"].(float64) == 0 {
		t.Fatalf("before the refresh nothing was pending: %#v", queued)
	}
	if err := db.RefreshContentCategoriesNow(ctx); err != nil {
		t.Fatal(err)
	}
	got := performJSONRequest(t, admin, http.MethodGet, path, nil, http.StatusOK)
	// The first drain ran the reconciliation over every scene; its cost varies.
	reconciliation, _ := got["reconciliation"].(map[string]any)
	if reconciliation["scenes"] != float64(4) || reconciliation["requeued"] != float64(0) ||
		reconciliation["finishedAt"] == nil || reconciliation["workMs"] == nil || reconciliation["elapsedMs"] == nil {
		t.Fatalf("reconciliation = %#v", reconciliation)
	}
	delete(got, "reconciliation")
	want := map[string]any{
		"ruleVersion": "3",
		// couple and mixed (its known woman does not decide, so Straight); pair is Gay.
		"scenes":              map[string]any{"straight": float64(2), "gay": float64(1), "trans": float64(0)},
		"performers":          map[string]any{"straight": float64(3), "gay": float64(2), "trans": float64(0)},
		"allOnlyScenes":       float64(1),
		"mixedScenes":         float64(1),
		"mixedFallbackScenes": float64(1),
		"pending":             float64(0),
		"parked":              float64(0),
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("diagnostics = %#v, want %#v", got, want)
	}

	user := httpapi.NewTestHandler(t, httpapi.Dependencies{Discovery: db,
		Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser,
			Subject: "catalog-user", Roles: []string{"user"}}}}).Routes()
	performJSONRequest(t, user, http.MethodGet, path, nil, http.StatusForbidden)
	performJSONRequest(t, admin, http.MethodGet, "/api/v1/libraries/missing/content-categories", nil, http.StatusNotFound)
}

// While a library's content categories are still being sorted (after an upgrade, or for a moment
// after a write), a scene or performer list under a category or VR choice says so, and such a
// directory page is not cached, so the flag never outlives the work (lists under a choice silently shrank during the backfill).
func TestListsUnderAChoiceSayWhileContentCategoriesArePending(t *testing.T) {
	db, library, scene := createHTTPCatalogFixture(t)
	ctx := context.Background()
	performer, err := db.CreateCatalogEntity(ctx, storage.CreateCatalogEntityParams{LibraryID: library.ID,
		Kind: storage.CatalogEntityPerformer, Name: "Solo"})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SetSceneCatalogEntities(ctx, scene.ID, storage.CatalogEntityPerformer, []string{performer.ID}); err != nil {
		t.Fatal(err)
	}
	handler := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser,
			Subject: "catalog-reader", Roles: []string{"user"}}},
		Audit: db, Entities: db, Scenes: db, Catalog: catalogread.New(db),
	})
	routes := handler.Routes()
	scenes := "/api/v1/libraries/" + library.ID + "/scenes?limit=10"
	performers := "/api/v1/libraries/" + library.ID + "/entity-directory/summary?kind=performer&limit=10"
	pending := func(path string) bool {
		t.Helper()
		value, _ := performJSONRequest(t, routes, http.MethodGet, path, nil, http.StatusOK)["contentCategoriesPending"].(bool)
		return value
	}
	for _, path := range []string{scenes + "&category=straight", scenes + "&video=vr", performers + "&category=straight",
		performers + "&video=flat"} {
		if !pending(path) {
			t.Fatalf("%s while queued: not pending", path)
		}
	}
	for _, path := range []string{scenes, performers} {
		if pending(path) {
			t.Fatalf("%s under no choice says pending", path)
		}
	}
	keys := len(handler.EntityDirectoryCacheKeys())
	if err := db.RefreshContentCategoriesNow(ctx); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{scenes + "&category=straight", performers + "&category=straight"} {
		if pending(path) {
			t.Fatalf("%s once drained: still pending", path)
		}
	}
	if got := len(handler.EntityDirectoryCacheKeys()); got <= keys {
		t.Fatalf("a drained page under a choice was not cached (%d keys, %d before)", got, keys)
	}
}
