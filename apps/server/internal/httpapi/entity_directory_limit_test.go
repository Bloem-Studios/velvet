package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/catalogread"
	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// The home page's performer row asks for the newest few performers:
// limit applies after the sort and the content category, total
// stays the filtered count, and a request without limit is unchanged. Under a
// category (rule v2) a performer is listed with a scene the
// category lists: the one scene, a woman with a trans woman, is Trans only.
func TestEntityDirectoryLimitReturnsTheNewestPerformersWithTheTrueTotal(t *testing.T) {
	database, library, scene := createHTTPCatalogFixture(t)
	ctx := context.Background()
	provider, err := database.CreateMetadataProvider(ctx, storage.CreateMetadataProviderParams{
		LibraryID: library.ID, Key: "profiles", Name: "Profiles", Version: "1", AllowedFields: []string{"gender"},
	})
	if err != nil {
		t.Fatal(err)
	}
	performers := map[string]string{}
	for _, item := range []struct{ name, gender string }{
		{"Oldest", "FEMALE"}, {"Older", "MALE"}, {"Middle", "FEMALE"}, {"Newer", "FEMALE"}, {"Newest trans", "TRANSGENDER_FEMALE"},
	} {
		created, err := database.CreateCatalogEntity(ctx, storage.CreateCatalogEntityParams{
			LibraryID: library.ID, Kind: storage.CatalogEntityPerformer, Name: item.name,
		})
		if err != nil {
			t.Fatal(err)
		}
		performers[item.name] = created.ID
		encoded, _ := json.Marshal(item.gender)
		if _, err := database.AccumulateMetadataClaims(ctx, provider.ID, created.ID, []storage.ProviderMetadataClaim{{
			Field: "gender", ValueJSON: encoded, EvidenceJSON: json.RawMessage(`{}`), Confidence: 1, Authority: 100,
			ObservedAt: time.Now().UTC(),
		}}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Millisecond)
	}
	if err := database.SetSceneCatalogEntities(ctx, scene.ID, storage.CatalogEntityPerformer,
		[]string{performers["Newer"], performers["Newest trans"]}); err != nil {
		t.Fatal(err)
	}
	if err := database.RefreshContentCategoriesNow(ctx); err != nil {
		t.Fatal(err)
	}
	routes := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity: identityResolverStub{principal: httpapi.Principal{
			Kind: httpapi.PrincipalOIDCUser, Subject: "directory-reader", Roles: []string{"user"},
		}},
		Audit: database, Entities: database, Scenes: database, Catalog: catalogread.New(database),
	}).Routes()
	base := "/api/v1/libraries/" + library.ID + "/entity-directory?kind=performer"
	read := func(query string) ([]string, []float64, float64) {
		t.Helper()
		response := performJSONRequest(t, routes, http.MethodGet, base+query, nil, http.StatusOK)
		names, counts := []string{}, []float64{}
		for _, raw := range response["items"].([]any) {
			item := raw.(map[string]any)
			names = append(names, item["name"].(string))
			counts = append(counts, item["sceneCount"].(float64))
		}
		return names, counts, response["total"].(float64)
	}

	names, counts, total := read("&sort=created_at&direction=desc&category=trans&limit=1")
	if !slices.Equal(names, []string{"Newest trans"}) || !slices.Equal(counts, []float64{1}) || total != 2 {
		t.Fatalf("newest trans performers = %v counts %v total %v", names, counts, total)
	}
	if names, _, total = read("&sort=created_at&direction=desc&category=straight&limit=2"); len(names) != 0 || total != 0 {
		t.Fatalf("newest straight performers = %v total %v, want none: no scene is Straight", names, total)
	}
	names, _, total = read("&sort=created_at&direction=desc&limit=2")
	if !slices.Equal(names, []string{"Newest trans", "Newer"}) || total != 5 {
		t.Fatalf("newest performers = %v total %v", names, total)
	}
	names, _, total = read("&limit=3")
	if !slices.Equal(names, []string{"Middle", "Newer", "Newest trans"}) || total != 5 {
		t.Fatalf("first performers by name = %v total %v", names, total)
	}
	names, _, total = read("&sort=created_at&direction=desc&limit=500")
	if len(names) != 5 || total != 5 {
		t.Fatalf("limit past the end = %v total %v", names, total)
	}
	// Without limit the whole directory comes back, cached or not.
	for range 2 {
		names, _, total = read("")
		if !slices.Equal(names, []string{"Middle", "Newer", "Newest trans", "Older", "Oldest"}) || total != 5 {
			t.Fatalf("whole directory = %v total %v", names, total)
		}
	}
	names, _, total = read("&sort=created_at&direction=desc&category=trans")
	if !slices.Equal(names, []string{"Newest trans", "Newer"}) || total != 2 {
		t.Fatalf("whole trans directory = %v total %v", names, total)
	}
	for _, limit := range []string{"0", "-1", "501", "ten", "1.5"} {
		performJSONRequest(t, routes, http.MethodGet, base+"&limit="+limit, nil, http.StatusBadRequest)
	}
}
