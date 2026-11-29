package httpapi_test

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// refreshRecorder stands in for the job service's recalculation start.
type refreshRecorder struct {
	httpapi.JobService
	libraries []string
}

func (recorder *refreshRecorder) StartFeaturedCategoryRefresh(_ context.Context, libraryID string) (bool, error) {
	recorder.libraries = append(recorder.libraries, libraryID)
	return true, nil
}

// The featured read serves the stored calculation with the curation on top;
// the curation is administrator only, shows on the next read, and a new
// overlap share starts a recalculation.
func TestFeaturedCategoriesReadAndAdministratorCuration(t *testing.T) {
	db, library, scene := createHTTPCatalogFixture(t)
	ctx := context.Background()
	entity := func(kind storage.CatalogEntityKind, name string) storage.CatalogEntity {
		t.Helper()
		created, err := db.CreateCatalogEntity(ctx, storage.CreateCatalogEntityParams{LibraryID: library.ID, Kind: kind, Name: name})
		if err != nil {
			t.Fatal(err)
		}
		return created
	}
	outdoor, gay, unused := entity(storage.CatalogEntityTag, "Outdoor"), entity(storage.CatalogEntityTag, "Gay"),
		entity(storage.CatalogEntityTag, "Unused")
	if err := db.SetSceneCatalogEntities(ctx, scene.ID, storage.CatalogEntityTag, []string{outdoor.ID, gay.ID}); err != nil {
		t.Fatal(err)
	}
	identity := &identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser, Subject: "viewer",
		Roles: []string{"user"}}}
	recorder := &refreshRecorder{}
	routes := httpapi.NewTestHandler(t, httpapi.Dependencies{Identity: identity, Scenes: db, Audit: db, Entities: db,
		Libraries: db, Jobs: recorder}).Routes()
	base := "/api/v1/libraries/" + library.ID + "/featured-categories"
	names := func(page map[string]any) []string {
		result := []string{}
		for _, raw := range page["items"].([]any) {
			item := raw.(map[string]any)
			entry := item["name"].(string)
			if item["pinned"].(bool) {
				entry += "*"
			}
			if len(item["tagIds"].([]any)) == 0 {
				t.Fatalf("%s has no tagIds", entry)
			}
			result = append(result, entry)
		}
		return result
	}

	page := performJSONRequest(t, routes, http.MethodGet, base, nil, http.StatusOK)
	if len(names(page)) != 0 || page["computedAt"] != nil || page["limit"].(float64) != 60 || page["overlapThreshold"].(float64) != 0.7 {
		t.Fatalf("featured before any calculation = %v", page)
	}
	performJSONRequest(t, routes, http.MethodGet, base+"?category=everything", nil, http.StatusBadRequest)
	performJSONRequest(t, routes, http.MethodGet, "/api/v1/libraries/00000000-0000-4000-8000-000000000000/featured-categories",
		nil, http.StatusNotFound)

	curation := map[string]any{"limit": 10, "overlapThreshold": 0.7, "pinned": []string{gay.ID}, "hidden": []string{}}
	performJSONRequest(t, routes, http.MethodGet, base+"/curation", nil, http.StatusForbidden)
	performJSONRequest(t, routes, http.MethodPut, base+"/curation", curation, http.StatusForbidden)

	identity.principal = httpapi.Principal{Kind: httpapi.PrincipalOIDCUser, Subject: "admin", Roles: []string{"admin"}}
	saved := performJSONRequest(t, routes, http.MethodPut, base+"/curation", curation, http.StatusOK)
	if saved["pinned"].([]any)[0] != gay.ID || saved["limit"].(float64) != 10 {
		t.Fatalf("saved curation = %v", saved)
	}
	// The revision that orders saves is internal, not part of the published shape.
	if _, ok := saved["revision"]; ok {
		t.Fatalf("the saved curation shows its internal revision: %v", saved)
	}
	if read := performJSONRequest(t, routes, http.MethodGet, base+"/curation", nil, http.StatusOK); read["revision"] != nil ||
		len(read) != 4 {
		t.Fatalf("the curation read = %v", read)
	}
	if len(recorder.libraries) != 1 {
		t.Fatalf("a curation change started %d recalculations", len(recorder.libraries))
	}
	performJSONRequest(t, routes, http.MethodPut, base+"/curation", curation, http.StatusOK)
	if len(recorder.libraries) != 1 {
		t.Fatal("saving the same curation again started a recalculation")
	}
	for _, body := range []map[string]any{
		{"limit": 10, "overlapThreshold": 0.7, "pinned": []string{unused.ID}, "hidden": []string{unused.ID}},
		{"limit": 10, "overlapThreshold": 0.2, "pinned": []string{}, "hidden": []string{}},
		{"limit": 201, "overlapThreshold": 0.7, "pinned": []string{}, "hidden": []string{}},
		{"limit": 10, "pinned": []string{}, "hidden": []string{}},
	} {
		performJSONRequest(t, routes, http.MethodPut, base+"/curation", body, http.StatusBadRequest)
	}

	// The pin is computed with the calculation the save started; before it the read is empty.
	identity.principal = httpapi.Principal{Kind: httpapi.PrincipalOIDCUser, Subject: "viewer", Roles: []string{"user"}}
	if got := names(performJSONRequest(t, routes, http.MethodGet, base, nil, http.StatusOK)); len(got) != 0 {
		t.Fatalf("featured before a calculation = %v", got)
	}
	performJSONRequest(t, routes, http.MethodGet, base+"/status", nil, http.StatusForbidden)
	claim, ok, err := db.ClaimFeaturedCategoryRun(ctx, library.ID, "server-a", time.Minute)
	if err != nil || !ok {
		t.Fatalf("claim = %v %v", ok, err)
	}
	if err := db.RefreshFeaturedCategories(ctx, library.ID, claim, nil); err != nil {
		t.Fatal(err)
	}
	if got := names(performJSONRequest(t, routes, http.MethodGet, base+"?category=straight", nil, http.StatusOK)); len(got) != 0 {
		t.Fatalf("straight hides the only scene, got %v", got)
	}
	page = performJSONRequest(t, routes, http.MethodGet, base, nil, http.StatusOK)
	if tile := page["items"].([]any)[0].(map[string]any); tile["cover"] != nil {
		t.Fatalf("an artwork-free tile must have a null cover: %v", tile)
	}
	if page["computedAt"] == nil {
		t.Fatalf("computedAt after a calculation = %v", page)
	}
	if got := names(page); len(got) == 0 || got[0] != "Gay*" {
		t.Fatalf("after a calculation = %v", got)
	}

	// A new overlap share starts a recalculation.
	identity.principal = httpapi.Principal{Kind: httpapi.PrincipalOIDCUser, Subject: "admin", Roles: []string{"admin"}}
	curation["overlapThreshold"] = 0.9
	performJSONRequest(t, routes, http.MethodPut, base+"/curation", curation, http.StatusOK)
	if !slices.Equal(recorder.libraries, []string{library.ID, library.ID}) {
		t.Fatalf("recalculations started = %v", recorder.libraries)
	}

	// The status names the calculation and the last run.
	if status := performJSONRequest(t, routes, http.MethodGet, base+"/status", nil, http.StatusOK); status["running"] != true {
		t.Fatalf("status while the lease is held = %v", status)
	}
	if err := db.FinishFeaturedCategoryRun(ctx, library.ID, claim, time.Now().UTC(), "the disk went away"); err != nil {
		t.Fatal(err)
	}
	status := performJSONRequest(t, routes, http.MethodGet, base+"/status", nil, http.StatusOK)
	if status["computedAt"] == nil || status["running"] != false || status["lastOutcome"] != "failed" ||
		status["lastError"] != "the disk went away" {
		t.Fatalf("status = %v", status)
	}

	// A pin and a hide in one family are refused with both names.
	doggy, doggystyle := entity(storage.CatalogEntityTag, "Doggy Style"), entity(storage.CatalogEntityTag, "Doggystyle")
	conflict := map[string]any{"limit": 10, "overlapThreshold": 0.7, "pinned": []string{doggystyle.ID}, "hidden": []string{doggy.ID}}
	request := httptest.NewRequest(http.MethodPut, base+"/curation", bytes.NewReader(mustJSON(t, conflict)))
	recorded := httptest.NewRecorder()
	routes.ServeHTTP(recorded, request)
	if recorded.Code != http.StatusBadRequest || !strings.Contains(recorded.Body.String(), "featured_categories_conflict") ||
		!strings.Contains(recorded.Body.String(), "Doggystyle (pinned) and Doggy Style (hidden)") {
		t.Fatalf("conflict = %d %s", recorded.Code, recorded.Body.String())
	}
}

// anyTagId keeps scenes with at least one of the tags; tagId requires each.
func TestSceneListAnyTagIDMatchesAnyOfTheTags(t *testing.T) {
	db, library, scene := createHTTPCatalogFixture(t)
	ctx := context.Background()
	first, err := db.CreateCatalogEntity(ctx, storage.CreateCatalogEntityParams{LibraryID: library.ID,
		Kind: storage.CatalogEntityTag, Name: "Doggy Style"})
	if err != nil {
		t.Fatal(err)
	}
	second, err := db.CreateCatalogEntity(ctx, storage.CreateCatalogEntityParams{LibraryID: library.ID,
		Kind: storage.CatalogEntityTag, Name: "Doggystyle"})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.SetSceneCatalogEntities(ctx, scene.ID, storage.CatalogEntityTag, []string{second.ID}); err != nil {
		t.Fatal(err)
	}
	routes := httpapi.NewTestHandler(t, httpapi.Dependencies{Identity: identityResolverStub{principal: alicePrincipal},
		Scenes: db, Audit: db, Entities: db, Libraries: db}).Routes()
	path := "/api/v1/libraries/" + library.ID + "/scenes?limit=10"
	count := func(query string) int {
		return len(performJSONRequest(t, routes, http.MethodGet, path+query, nil, http.StatusOK)["items"].([]any))
	}
	if got := count("&anyTagId=" + first.ID + "&anyTagId=" + second.ID); got != 1 {
		t.Fatalf("any of the family = %d scenes", got)
	}
	if got := count("&tagId=" + first.ID + "&tagId=" + second.ID); got != 0 {
		t.Fatalf("each of the tags = %d scenes", got)
	}
	if got := count("&anyTagId=" + first.ID); got != 0 {
		t.Fatalf("a tag the scene lacks = %d scenes", got)
	}
	// featuredCategory opens the stored family; before a calculation, the tag alone.
	if got := count("&featuredCategory=" + second.ID); got != 1 {
		t.Fatalf("featured category = %d scenes", got)
	}
	// A featuredCategory that is not a tag ID answers 400, not 500.
	for _, value := range []string{strings.Repeat("a", 37), "not-a-uuid", second.ID + "x"} {
		performJSONRequest(t, routes, http.MethodGet, path+"&featuredCategory="+value, nil, http.StatusBadRequest)
	}
	// Over the published bound answers 400, not 500.
	many := ""
	for range 51 {
		many += "&anyTagId=" + first.ID
	}
	performJSONRequest(t, routes, http.MethodGet, path+many, nil, http.StatusBadRequest)
}
