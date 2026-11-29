package httpapi_test

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/catalogread"
	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	"github.com/Velvet-Project/velvet-server/internal/recommendations"
	"github.com/Velvet-Project/velvet-server/internal/storage"
	"github.com/Velvet-Project/velvet-server/internal/userdata"
)

// The category parameter (rule v2) selects the scene browse list, the
// recommendation candidate operations and the performer directory, binds
// each cursor to its category, and is not read by related scenes. A solo
// woman is Straight only (rule v3), two women are Gay (a Straight tag would not
// change that), and a trans performer makes a scene Trans; a performer is
// listed under a category with a scene it lists.
func TestContentCategoryParameterFiltersTheOperationsWebUses(t *testing.T) {
	db, library, seed := createHTTPCatalogFixture(t)
	ctx := context.Background()
	entity := func(kind storage.CatalogEntityKind, name string) storage.CatalogEntity {
		t.Helper()
		created, err := db.CreateCatalogEntity(ctx, storage.CreateCatalogEntityParams{LibraryID: library.ID, Kind: kind, Name: name})
		if err != nil {
			t.Fatal(err)
		}
		return created
	}
	link := func(sceneID string, kind storage.CatalogEntityKind, entities ...storage.CatalogEntity) {
		t.Helper()
		ids := []string{}
		for _, value := range entities {
			ids = append(ids, value.ID)
		}
		if err := db.SetSceneCatalogEntities(ctx, sceneID, kind, ids); err != nil {
			t.Fatal(err)
		}
	}
	provider, err := db.CreateMetadataProvider(ctx, storage.CreateMetadataProviderParams{
		LibraryID: library.ID, Key: "profiles", Name: "Profiles", Version: "1", AllowedFields: []string{"gender"},
	})
	if err != nil {
		t.Fatal(err)
	}
	performer := func(name, gender string) storage.CatalogEntity {
		t.Helper()
		created := entity(storage.CatalogEntityPerformer, name)
		encoded, _ := json.Marshal(gender)
		if _, err := db.AccumulateMetadataClaims(ctx, provider.ID, created.ID, []storage.ProviderMetadataClaim{{
			Field: "gender", ValueJSON: encoded, EvidenceJSON: json.RawMessage(`{}`), Confidence: 1, Authority: 100,
			ObservedAt: time.Now().UTC(),
		}}); err != nil {
			t.Fatal(err)
		}
		return created
	}
	bigTits := entity(storage.CatalogEntityTag, "Big Tits")
	gay := entity(storage.CatalogEntityTag, "Gay")
	female := performer("Female", "FEMALE")
	partner := performer("Female 2", "FEMALE")
	transFemale := performer("Trans", "TRANSGENDER_FEMALE")
	link(seed.ID, storage.CatalogEntityTag, bigTits)
	link(seed.ID, storage.CatalogEntityPerformer, female)

	files, _ := db.ListFileLocations(ctx, library.ID)
	titles := map[string]string{seed.ID: "plain-0"}
	scene := func(title string) string {
		t.Helper()
		graph, err := db.CreateCanonicalSceneGraph(ctx, storage.CreateCanonicalSceneGraphParams{LibraryID: library.ID, Title: title,
			Editions: []storage.CreateEditionParams{{Name: "Original", Presentations: []storage.CreatePresentationParams{{
				Kind: "flat", Projection: "rectilinear", StereoLayout: "mono", EyeOrder: "not_applicable", FlatViewMode: "native",
				Renditions: []storage.CreateRenditionParams{{BlobID: files[0].BlobID, Label: "Original", DurationMS: 60_000}}}}}}})
		if err != nil {
			t.Fatal(err)
		}
		titles[graph.Scene.ID] = title
		return graph.Scene.ID
	}
	for _, title := range []string{"plain-1", "plain-2", "plain-3"} {
		id := scene(title)
		link(id, storage.CatalogEntityTag, bigTits)
		link(id, storage.CatalogEntityPerformer, female)
	}
	gayScene := scene("gay")
	link(gayScene, storage.CatalogEntityTag, gay, bigTits)
	link(gayScene, storage.CatalogEntityPerformer, female, partner)
	transScene := scene("trans")
	link(transScene, storage.CatalogEntityPerformer, transFemale, female)
	// The stored categories follow the writes above; the server's refresh loop drains them.
	if err := db.RefreshContentCategoriesNow(ctx); err != nil {
		t.Fatal(err)
	}

	handler := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity: identityResolverStub{principal: alicePrincipal}, Scenes: db, Audit: db, Entities: db,
		Catalog: catalogread.New(db), Recommendations: recommendations.New(db),
		HomeRails: &userDataForwarder{result: userdata.Result{EntityFavorites: []userdata.EntityFavorite{{ID: female.ID, Name: female.Name}}}},
		Libraries: db, AccountScope: db,
	})
	routes := handler.Routes()
	ids := func(page map[string]any, scenePath bool) []string {
		result := []string{}
		for _, raw := range page["items"].([]any) {
			item := raw.(map[string]any)
			if !scenePath {
				item = item["scene"].(map[string]any)
			}
			result = append(result, titles[item["id"].(string)])
		}
		return result
	}
	walk := func(path string, scenePath bool) ([]string, []string) {
		t.Helper()
		seen, cursors := []string{}, []string{}
		page := performJSONRequest(t, routes, http.MethodGet, path, nil, http.StatusOK)
		for {
			items := ids(page, scenePath)
			cursor, _ := page["nextCursor"].(string)
			if cursor != "" && len(items) != 2 {
				t.Fatalf("%s: page of %d before the end", path, len(items))
			}
			seen = append(seen, items...)
			if cursor == "" {
				break
			}
			cursors = append(cursors, cursor)
			page = performJSONRequest(t, routes, http.MethodGet, path+"&cursor="+url.QueryEscape(cursor), nil, http.StatusOK)
		}
		sort.Strings(seen)
		return seen, cursors
	}

	scenesPath := "/api/v1/libraries/" + library.ID + "/scenes?limit=2"
	want := map[string][]string{
		"":         {"gay", "plain-0", "plain-1", "plain-2", "plain-3", "trans"},
		"straight": {"plain-0", "plain-1", "plain-2", "plain-3"},
		"gay":      {"gay"},
		"trans":    {"trans"},
	}
	sceneCursors := map[string]string{}
	for category, expected := range want {
		path := scenesPath
		if category != "" {
			path += "&category=" + category
		}
		got, cursors := walk(path, true)
		if !slices.Equal(got, expected) {
			t.Fatalf("scenes category=%q = %v, want %v", category, got, expected)
		}
		total := performJSONRequest(t, routes, http.MethodGet, path, nil, http.StatusOK)["total"]
		if total != float64(len(expected)) {
			t.Fatalf("scenes category=%q total = %v", category, total)
		}
		if len(cursors) > 0 {
			sceneCursors[category] = cursors[0]
		}
	}
	for from, cursor := range sceneCursors {
		for to := range want {
			if to == from {
				continue
			}
			path := scenesPath + "&cursor=" + url.QueryEscape(cursor)
			if to != "" {
				path += "&category=" + to
			}
			performJSONRequest(t, routes, http.MethodGet, path, nil, http.StatusBadRequest)
		}
	}
	performJSONRequest(t, routes, http.MethodGet, scenesPath+"&category=all", nil, http.StatusBadRequest)
	performJSONRequest(t, routes, http.MethodGet, scenesPath+"&category=Straight", nil, http.StatusBadRequest)

	for _, operation := range []string{"recommendations", "account-recommendations"} {
		base := "/api/v1/libraries/" + library.ID + "/" + operation + "?limit=2&seed=stable"
		candidateCursors := map[string]string{}
		for category, expected := range want {
			path := base
			if category != "" {
				path += "&category=" + category
			}
			got, cursors := walk(path, false)
			if !slices.Equal(got, expected) {
				t.Fatalf("%s category=%q = %v, want %v", operation, category, got, expected)
			}
			if len(cursors) > 0 {
				candidateCursors[category] = cursors[0]
			}
		}
		for from, cursor := range candidateCursors {
			for to := range want {
				if to == from {
					continue
				}
				path := base + "&cursor=" + url.QueryEscape(cursor)
				if to != "" {
					path += "&category=" + to
				}
				performJSONRequest(t, routes, http.MethodGet, path, nil, http.StatusBadRequest)
			}
		}
		performJSONRequest(t, routes, http.MethodGet, base+"&category=bi", nil, http.StatusBadRequest)
	}

	// The performer operation: scenes related to the trans performer are the
	// female performer's other scenes; straight hides the gay one.
	entityBase := "/api/v1/libraries/" + library.ID + "/entities/" + transFemale.ID + "/recommendations?limit=10&seed=stable"
	all := performJSONRequest(t, routes, http.MethodGet, entityBase, nil, http.StatusOK)
	straight := performJSONRequest(t, routes, http.MethodGet, entityBase+"&category=straight", nil, http.StatusOK)
	if got := ids(all, false); !slices.Contains(got, "gay") {
		t.Fatalf("performer recommendations without a category = %v", got)
	}
	if got := ids(straight, false); slices.Contains(got, "gay") || len(got) != 4 {
		t.Fatalf("performer recommendations category=straight = %v", got)
	}
	performJSONRequest(t, routes, http.MethodGet, entityBase+"&category=bi", nil, http.StatusBadRequest)

	// Related scenes take no category: one sent there changes nothing.
	related := "/api/v1/libraries/" + library.ID + "/scenes/" + seed.ID + "/recommendations?limit=10&seed=stable"
	plainRelated := ids(performJSONRequest(t, routes, http.MethodGet, related, nil, http.StatusOK), false)
	filteredRelated := ids(performJSONRequest(t, routes, http.MethodGet, related+"&category=straight", nil, http.StatusOK), false)
	if !slices.Contains(plainRelated, "gay") || !slices.Equal(plainRelated, filteredRelated) {
		t.Fatalf("related scenes must stay unfiltered: %v vs %v", plainRelated, filteredRelated)
	}

	// The performer directory lists the performers with a scene the category lists, cached per
	// category: Female 2's only scene is Gay; Female is in a Trans scene too.
	directory := func(query string) []string {
		t.Helper()
		page := performJSONRequest(t, routes, http.MethodGet, "/api/v1/libraries/"+library.ID+"/entity-directory?kind=performer"+query, nil, http.StatusOK)
		names := []string{}
		for _, raw := range page["items"].([]any) {
			names = append(names, raw.(map[string]any)["name"].(string))
		}
		return names
	}
	for range 2 {
		if got := directory(""); !slices.Equal(got, []string{"Female", "Female 2", "Trans"}) {
			t.Fatalf("directory = %v", got)
		}
		if got := directory("&category=straight"); !slices.Equal(got, []string{"Female"}) {
			t.Fatalf("directory category=straight = %v", got)
		}
		if got := directory("&category=trans"); !slices.Equal(got, []string{"Female", "Trans"}) {
			t.Fatalf("directory category=trans = %v", got)
		}
	}
	if got := directory("&category=gay&sort=created_at&direction=asc"); !slices.Equal(got, []string{"Female", "Female 2"}) {
		t.Fatalf("filtered directory category=gay = %v", got)
	}
	performJSONRequest(t, routes, http.MethodGet, "/api/v1/libraries/"+library.ID+"/entity-directory?kind=tag&category=straight", nil, http.StatusBadRequest)
	performJSONRequest(t, routes, http.MethodGet, "/api/v1/libraries/"+library.ID+"/entity-directory?kind=performer&category=bi", nil, http.StatusBadRequest)

	// The studio directory, its summary and its letters take the category too. A studio
	// lists with a scene in it and counts those scenes; until the upgrade's repair has counted the
	// studios, a read under a category says contentCategoriesPending.
	studioA := entity(storage.CatalogEntityStudio, "Studio A")
	studioB := entity(storage.CatalogEntityStudio, "Studio B")
	link(gayScene, storage.CatalogEntityStudio, studioA)
	link(titleScene(t, titles, "plain-1"), storage.CatalogEntityStudio, studioA)
	link(transScene, storage.CatalogEntityStudio, studioB)
	if err := db.RefreshContentCategoriesNow(ctx); err != nil {
		t.Fatal(err)
	}
	studios := func(path, query string) map[string]any {
		t.Helper()
		return performJSONRequest(t, routes, http.MethodGet, "/api/v1/libraries/"+library.ID+"/entity-directory"+path+
			"?kind=studio"+query, nil, http.StatusOK)
	}
	if page := studios("", "&category=gay"); page["contentCategoriesPending"] != true {
		t.Fatalf("a studio read under a category before the repair = %v, want pending", page)
	}
	if _, err := db.RunStudioContentMembershipRepair(ctx); err != nil {
		t.Fatal(err)
	}
	counts := func(page map[string]any) map[string]float64 {
		got := map[string]float64{}
		for _, raw := range page["items"].([]any) {
			item := raw.(map[string]any)
			got[item["name"].(string)] = item["sceneCount"].(float64)
		}
		return got
	}
	for range 2 {
		for _, check := range []struct {
			query string
			want  map[string]float64
		}{
			{"", map[string]float64{"Studio A": 2, "Studio B": 1}},
			{"&category=gay", map[string]float64{"Studio A": 1}},
			{"&category=straight", map[string]float64{"Studio A": 1}},
			{"&category=trans", map[string]float64{"Studio B": 1}},
			{"&category=gay&video=vr", map[string]float64{}},
			{"&category=gay&video=flat&sort=sceneCount&direction=desc", map[string]float64{"Studio A": 1}},
		} {
			for _, path := range []string{"", "/summary"} {
				page := studios(path, check.query)
				if got := counts(page); !maps.Equal(got, check.want) || page["contentCategoriesPending"] != nil {
					t.Fatalf("studios%s%s = %v (pending %v), want %v", path, check.query, got,
						page["contentCategoriesPending"], check.want)
				}
			}
		}
	}
	letters := studios("/letters", "&category=trans")["letters"].([]any)
	if len(letters) != 1 || letters[0].(map[string]any)["letter"] != "S" {
		t.Fatalf("studio letters category=trans = %v", letters)
	}
	performJSONRequest(t, routes, http.MethodGet, "/api/v1/libraries/"+library.ID+"/entity-directory/summary?kind=tag&category=gay", nil, http.StatusBadRequest)
}

// titleScene is the scene ID a title names in titles.
func titleScene(t *testing.T, titles map[string]string, title string) string {
	t.Helper()
	for id, value := range titles {
		if value == title {
			return id
		}
	}
	t.Fatalf("no scene titled %q", title)
	return ""
}
