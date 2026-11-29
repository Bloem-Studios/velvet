package httpapi_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/catalogread"
	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// directoryResponse is one raw entity-directory answer.
type directoryResponse struct {
	status int
	etag   string
	cache  string
	body   map[string]any
}

// readDirectory reads target; "&fields=summary" in these tests stands for the summary path
// (.../entity-directory/summary), which takes the same parameters.
func readDirectory(t *testing.T, routes http.Handler, target string, header http.Header) directoryResponse {
	t.Helper()
	if strings.Contains(target, "&fields=summary") {
		target = strings.Replace(strings.Replace(target, "&fields=summary", "", 1), "/entity-directory?", "/entity-directory/summary?", 1)
	}
	request := httptest.NewRequest(http.MethodGet, target, nil)
	for name, values := range header {
		for _, value := range values {
			request.Header.Add(name, value)
		}
	}
	recorder := httptest.NewRecorder()
	routes.ServeHTTP(recorder, request)
	result := directoryResponse{status: recorder.Code, etag: recorder.Header().Get("ETag"),
		cache: recorder.Header().Get("Cache-Control")}
	if recorder.Code == http.StatusOK {
		if err := json.Unmarshal(recorder.Body.Bytes(), &result.body); err != nil {
			t.Fatalf("%s: decode: %v", target, err)
		}
	} else if recorder.Code == http.StatusNotModified && recorder.Body.Len() != 0 {
		t.Fatalf("%s: 304 with a body: %q", target, recorder.Body.String())
	}
	return result
}

func directoryNames(body map[string]any) []string {
	names := []string{}
	for _, raw := range body["items"].([]any) {
		names = append(names, raw.(map[string]any)["name"].(string))
	}
	return names
}

type directoryFixture struct {
	database  *storage.Database
	library   storage.Library
	scene     storage.Scene
	handler   *httpapi.Handler
	routes    http.Handler
	base      string
	summary   string
	performer map[string]string
}

func newDirectoryFixture(t *testing.T, names ...string) directoryFixture {
	t.Helper()
	database, library, scene := createHTTPCatalogFixture(t)
	ctx := context.Background()
	fixture := directoryFixture{database: database, library: library, scene: scene, performer: map[string]string{}}
	for _, name := range names {
		created, err := database.CreateCatalogEntity(ctx, storage.CreateCatalogEntityParams{
			LibraryID: library.ID, Kind: storage.CatalogEntityPerformer, Name: name,
		})
		if err != nil {
			t.Fatal(err)
		}
		fixture.performer[name] = created.ID
		time.Sleep(2 * time.Millisecond)
	}
	// The stored content categories and formats follow the writes above, as the server's refresh
	// loop drains them.
	if err := database.RefreshContentCategoriesNow(ctx); err != nil {
		t.Fatal(err)
	}
	fixture.handler = httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity: identityResolverStub{principal: httpapi.Principal{
			Kind: httpapi.PrincipalOIDCUser, Subject: "directory-reader-subject-7f3a", Roles: []string{"user"},
		}},
		Audit: database, Entities: database, Scenes: database, Catalog: catalogread.New(database),
	})
	fixture.routes = fixture.handler.Routes()
	fixture.base = "/api/v1/libraries/" + library.ID + "/entity-directory?kind=performer"
	fixture.summary = "/api/v1/libraries/" + library.ID + "/entity-directory/summary?kind=performer"
	return fixture
}

// Summary rows (.../entity-directory/summary) carry exactly what a Home row, browse tile or picker
// shows; the full path keeps its rows.
func TestEntityDirectorySummaryHasOnlyTheListFields(t *testing.T) {
	fixture := newDirectoryFixture(t, "Ada", "Bea")
	if err := fixture.database.SetSceneCatalogEntities(context.Background(), fixture.scene.ID,
		storage.CatalogEntityPerformer, []string{fixture.performer["Bea"]}); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{"&fields=summary", "&fields=summary&limit=1", "&fields=summary&sort=sceneCount&direction=desc&limit=5"} {
		response := readDirectory(t, fixture.routes, fixture.base+query, nil)
		if response.status != http.StatusOK {
			t.Fatalf("%s: status %d", query, response.status)
		}
		for _, raw := range response.body["items"].([]any) {
			item := raw.(map[string]any)
			keys := []string{}
			for key := range item {
				keys = append(keys, key)
			}
			slices.Sort(keys)
			if !slices.Equal(keys, []string{"artworkUrl", "id", "name", "sceneCount"}) {
				t.Fatalf("%s: summary row keys %v", query, keys)
			}
		}
	}
	full := readDirectory(t, fixture.routes, fixture.base, nil)
	if first := full.body["items"].([]any)[0].(map[string]any); first["libraryId"] == nil || first["createdAt"] == nil {
		t.Fatalf("a request without fields keeps the full rows: %v", first)
	}
	byScenes := readDirectory(t, fixture.routes, fixture.base+"&fields=summary&sort=sceneCount&direction=desc", nil)
	if top := byScenes.body["items"].([]any)[0].(map[string]any); top["name"] != "Bea" || top["sceneCount"] != float64(1) {
		t.Fatalf("summary scene counts: %v", top)
	}
	if bad := readDirectory(t, fixture.routes, strings.Replace(fixture.summary, "kind=performer", "kind=scene", 1), nil); bad.status != http.StatusBadRequest {
		t.Fatalf("summary path with an invalid kind: status %d", bad.status)
	}
}

// Every read carries an ETag built from the catalog state and is private, no-cache; an
// If-None-Match that names it is answered 304 with no body, from the cache or not.
func TestEntityDirectoryAnswersIfNoneMatchWith304(t *testing.T) {
	fixture := newDirectoryFixture(t, "Ada", "Bea", "Cy")
	for _, query := range []string{"", "&fields=summary&limit=2", "&sort=created_at&direction=desc&limit=100&fields=summary",
		"&q=a&limit=10&fields=summary", "&sort=random&limit=2"} {
		first := readDirectory(t, fixture.routes, fixture.base+query, nil)
		if first.status != http.StatusOK || !strings.HasPrefix(first.etag, `"`) || first.cache != "private, no-cache" {
			t.Fatalf("%q: status %d etag %q cache-control %q", query, first.status, first.etag, first.cache)
		}
		target := fixture.base + query
		if strings.Contains(query, "random") {
			// A random first page is new every time; its next page is stable.
			target = fixture.base + query + "&cursor=" + url.QueryEscape(first.body["nextCursor"].(string))
			first = readDirectory(t, fixture.routes, target, nil)
		}
		for range 2 {
			again := readDirectory(t, fixture.routes, target, http.Header{"If-None-Match": {first.etag}})
			if again.status != http.StatusNotModified || again.etag != first.etag || again.cache != "private, no-cache" {
				t.Fatalf("%q revalidation: status %d etag %q (want %q) cache-control %q", query, again.status, again.etag,
					first.etag, again.cache)
			}
		}
		if other := readDirectory(t, fixture.routes, target, http.Header{"If-None-Match": {`"0-stale"`}}); other.status != http.StatusOK {
			t.Fatalf("%q with a stale ETag: status %d", query, other.status)
		}
	}
}

// A catalog write (a new performer, a rename, a new scene that changes a count) changes every
// cached read's body and ETag, so neither the cache nor a 304 serves the old directory.
func TestEntityDirectoryCacheFollowsCatalogWrites(t *testing.T) {
	fixture := newDirectoryFixture(t, "Ada", "Bea")
	ctx := context.Background()
	queries := []string{"", "&fields=summary", "&sort=created_at&direction=desc&limit=100&fields=summary",
		"&sort=sceneCount&direction=desc&limit=10&fields=summary", "&limit=1&fields=summary"}
	etags := map[string]string{}
	snapshot := func() map[string]directoryResponse {
		t.Helper()
		result := map[string]directoryResponse{}
		for _, query := range queries {
			response := readDirectory(t, fixture.routes, fixture.base+query, nil)
			// Asked twice: the second answer comes from the cache and must match.
			cached := readDirectory(t, fixture.routes, fixture.base+query, nil)
			if response.status != http.StatusOK || cached.etag != response.etag {
				t.Fatalf("%q: status %d, cached etag %q vs %q", query, response.status, cached.etag, response.etag)
			}
			result[query] = response
		}
		return result
	}
	before := snapshot()
	for query, response := range before {
		etags[query] = response.etag
	}
	assertChanged := func(step string, check func(map[string]directoryResponse) error) {
		t.Helper()
		after := snapshot()
		for _, query := range queries {
			if after[query].etag == etags[query] {
				t.Fatalf("%s: %q kept ETag %s", step, query, etags[query])
			}
			stale := readDirectory(t, fixture.routes, fixture.base+query, http.Header{"If-None-Match": {etags[query]}})
			if stale.status != http.StatusOK {
				t.Fatalf("%s: %q revalidated the old ETag with %d", step, query, stale.status)
			}
			etags[query] = after[query].etag
		}
		if err := check(after); err != nil {
			t.Fatalf("%s: %v", step, err)
		}
	}

	created, err := fixture.database.CreateCatalogEntity(ctx, storage.CreateCatalogEntityParams{
		LibraryID: fixture.library.ID, Kind: storage.CatalogEntityPerformer, Name: "Cal"})
	if err != nil {
		t.Fatal(err)
	}
	assertChanged("new performer", func(after map[string]directoryResponse) error {
		if names := directoryNames(after[""].body); !slices.Equal(names, []string{"Ada", "Bea", "Cal"}) {
			return fmt.Errorf("directory %v", names)
		}
		if names := directoryNames(after["&sort=created_at&direction=desc&limit=100&fields=summary"].body); names[0] != "Cal" {
			return fmt.Errorf("newest first %v", names)
		}
		return nil
	})

	renamed := "Aaron"
	if _, err := fixture.database.UpdateCatalogEntity(ctx, created.ID, storage.UpdateCatalogEntityParams{Name: &renamed}); err != nil {
		t.Fatal(err)
	}
	assertChanged("rename", func(after map[string]directoryResponse) error {
		if names := directoryNames(after["&limit=1&fields=summary"].body); !slices.Equal(names, []string{"Aaron"}) {
			return fmt.Errorf("first by name %v", names)
		}
		return nil
	})

	locations, err := fixture.database.ListFileLocations(ctx, fixture.library.ID)
	if err != nil {
		t.Fatal(err)
	}
	graph, err := fixture.database.CreateCanonicalSceneGraph(ctx, storage.CreateCanonicalSceneGraphParams{
		LibraryID: fixture.library.ID, Title: "Second scene", Editions: []storage.CreateEditionParams{{Name: "Original",
			Presentations: []storage.CreatePresentationParams{{Kind: "flat", Projection: "rectilinear",
				StereoLayout: "mono", EyeOrder: "not_applicable", FlatViewMode: "native",
				Renditions: []storage.CreateRenditionParams{{BlobID: locations[0].BlobID, Label: "Original",
					Container: "mp4", VideoCodec: "hevc", AudioCodec: "ac3", Width: 1920, Height: 1080,
					Bitrate: 8_000_000, DurationMS: 60_000}},
			}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := fixture.database.SetSceneCatalogEntities(ctx, graph.Scene.ID, storage.CatalogEntityPerformer,
		[]string{fixture.performer["Bea"]}); err != nil {
		t.Fatal(err)
	}
	assertChanged("new scene", func(after map[string]directoryResponse) error {
		top := after["&sort=sceneCount&direction=desc&limit=10&fields=summary"].body["items"].([]any)[0].(map[string]any)
		if top["name"] != "Bea" || top["sceneCount"] != float64(1) {
			return fmt.Errorf("most scenes %v", top)
		}
		return nil
	})
}

// The cache keys hold no account, credential, search text or attribute value: searches and
// attribute filters are never cached, and every key is a kind, the catalog generation and a digest
// of the query's own parameters.
func TestEntityDirectoryCacheKeysHoldNoUserData(t *testing.T) {
	fixture := newDirectoryFixture(t, "Ada", "Bea", "Cy")
	header := http.Header{"Authorization": {"Bearer secret-token-5e6f"}, "Cookie": {"velvet_session=cookie-9d8c"},
		"Velvet-Device-Class": {"headset"}}
	first := readDirectory(t, fixture.routes, fixture.base+"&limit=1&fields=summary", header)
	for _, query := range []string{"", "&fields=summary&category=straight", "&q=private-search-text&limit=5",
		"&q=private-search-text", "&sort=sceneCount&direction=desc&gender=private-attribute-value&limit=2",
		"&limit=1&fields=summary&cursor=" + url.QueryEscape(first.body["nextCursor"].(string))} {
		if response := readDirectory(t, fixture.routes, fixture.base+query, header); response.status != http.StatusOK {
			t.Fatalf("%q: status %d", query, response.status)
		}
	}
	keys := fixture.handler.EntityDirectoryCacheKeys()
	// Two snapshots (all performers; straight) and three first pages; no search, attribute filter
	// or later page is kept.
	if len(keys) != 5 {
		t.Fatalf("cached %d keys, want 5: %q", len(keys), keys)
	}
	for _, key := range keys {
		for _, private := range []string{"directory-reader-subject-7f3a", "secret-token-5e6f", "cookie-9d8c", "headset",
			"private-search-text", "private-attribute-value", fixture.library.ID} {
			if strings.Contains(key, private) {
				t.Fatalf("cache key %q holds %q", key, private)
			}
		}
		if !strings.HasPrefix(key, "snapshot\x00") && !strings.HasPrefix(key, "page\x00") {
			t.Fatalf("cache key %q is not a snapshot or first-page key", key)
		}
	}
}

// A cursor continues only the query it came from, and needs a limit.
func TestEntityDirectoryCursorIsBoundToItsQuery(t *testing.T) {
	fixture := newDirectoryFixture(t, "Ada", "Bea", "Cy", "Dee")
	first := readDirectory(t, fixture.routes, fixture.base+"&limit=2&sort=created_at", nil)
	cursor := url.QueryEscape(first.body["nextCursor"].(string))
	for _, query := range []string{"&sort=created_at&cursor=" + cursor, "&limit=2&sort=name&cursor=" + cursor,
		"&limit=2&sort=created_at&direction=desc&cursor=" + cursor, "&limit=2&sort=created_at&q=a&cursor=" + cursor,
		"&limit=2&cursor=not-a-cursor"} {
		if response := readDirectory(t, fixture.routes, fixture.base+query, nil); response.status != http.StatusBadRequest {
			t.Fatalf("%q: status %d, want 400", query, response.status)
		}
	}
	// The page size may change mid-walk.
	next := readDirectory(t, fixture.routes, fixture.base+"&limit=3&sort=created_at&cursor="+cursor, nil)
	if names := directoryNames(next.body); !slices.Equal(names, []string{"Cy", "Dee"}) || next.body["nextCursor"] != nil ||
		next.body["total"] != float64(4) {
		t.Fatalf("second page %v next %v total %v", names, next.body["nextCursor"], next.body["total"])
	}
}

// Walking each sort through nextCursor returns the unpaged order once.
func TestEntityDirectoryHTTPCursorWalkMatchesTheWholeDirectory(t *testing.T) {
	fixture := newDirectoryFixture(t, "Ada", "Bea", "Cy", "Dee", "Eve", "Ada")
	for _, sort := range []string{"name", "created_at", "sceneCount", "birth_date", "random"} {
		for _, direction := range []string{"asc", "desc"} {
			query := "&fields=summary&sort=" + sort + "&direction=" + direction
			first := readDirectory(t, fixture.routes, fixture.base+query+"&limit=2", nil)
			ids := []string{}
			page := first
			for steps := 0; ; steps++ {
				if steps > 10 {
					t.Fatalf("%s: walk does not end", query)
				}
				for _, raw := range page.body["items"].([]any) {
					ids = append(ids, raw.(map[string]any)["id"].(string))
				}
				next, _ := page.body["nextCursor"].(string)
				if next == "" {
					break
				}
				page = readDirectory(t, fixture.routes, fixture.base+query+"&limit=2&cursor="+url.QueryEscape(next), nil)
			}
			unique := slices.Clone(ids)
			slices.Sort(unique)
			if len(slices.Compact(unique)) != 6 || len(ids) != 6 {
				t.Fatalf("%s: walked %v", query, ids)
			}
			if sort == "random" {
				continue
			}
			whole := readDirectory(t, fixture.routes, fixture.base+query, nil)
			wholeIDs := []string{}
			for _, raw := range whole.body["items"].([]any) {
				wholeIDs = append(wholeIDs, raw.(map[string]any)["id"].(string))
			}
			if !slices.Equal(ids, wholeIDs) {
				t.Fatalf("%s: walked %v, whole %v", query, ids, wholeIDs)
			}
		}
	}
}

// The letter index says where each letter starts as a cursor that continues the same request,
// on the full or the summary path, and is cached and revalidated like any read.
func TestEntityDirectoryLettersJumpWithCursors(t *testing.T) {
	fixture := newDirectoryFixture(t, "Ada", "Abe", "Bea", "Émile", "9 Lives", "Zed")
	letters := readDirectory(t, fixture.routes, strings.Replace(fixture.base, "/entity-directory?", "/entity-directory/letters?", 1), nil)
	if letters.status != http.StatusOK || letters.etag == "" {
		t.Fatalf("letters: status %d etag %q", letters.status, letters.etag)
	}
	got := []string{}
	for _, raw := range letters.body["letters"].([]any) {
		entry := raw.(map[string]any)
		letter := entry["letter"].(string)
		got = append(got, letter)
		cursor, _ := entry["cursor"].(string)
		for _, base := range []string{fixture.base, fixture.summary} {
			target := base + "&limit=1"
			if cursor != "" {
				target += "&cursor=" + url.QueryEscape(cursor)
			}
			page := readDirectory(t, fixture.routes, target, nil)
			if page.status != http.StatusOK {
				t.Fatalf("jump to %s: status %d", letter, page.status)
			}
			name := directoryNames(page.body)[0]
			if want := map[string]string{"#": "9 Lives", "A": "Abe", "B": "Bea", "E": "Émile", "Z": "Zed"}[letter]; name != want {
				t.Fatalf("jump to %s starts at %q, want %q", letter, name, want)
			}
		}
	}
	// Letters come in the directory's name order (the database collation may put É after Z).
	slices.Sort(got)
	if !slices.Equal(got, []string{"#", "A", "B", "E", "Z"}) {
		t.Fatalf("letters %v", got)
	}
	again := readDirectory(t, fixture.routes, strings.Replace(fixture.base, "/entity-directory?", "/entity-directory/letters?", 1),
		http.Header{"If-None-Match": {letters.etag}})
	if again.status != http.StatusNotModified {
		t.Fatalf("letters revalidation: status %d", again.status)
	}
	for _, query := range []string{"&limit=5", "&sort=created_at"} {
		bad := readDirectory(t, fixture.routes, strings.Replace(fixture.base, "/entity-directory?", "/entity-directory/letters?", 1)+query, nil)
		if bad.status != http.StatusBadRequest {
			t.Fatalf("letters%s: status %d", query, bad.status)
		}
	}
}

// parent keeps top-level or subsidiary studios and is refused for other kinds.
func TestEntityDirectoryParentFilter(t *testing.T) {
	fixture := newDirectoryFixture(t)
	ctx := context.Background()
	network, err := fixture.database.CreateCatalogEntity(ctx, storage.CreateCatalogEntityParams{
		LibraryID: fixture.library.ID, Kind: storage.CatalogEntityStudio, Name: "Network"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.database.CreateCatalogEntity(ctx, storage.CreateCatalogEntityParams{
		LibraryID: fixture.library.ID, Kind: storage.CatalogEntityStudio, Name: "Label", ParentID: network.ID}); err != nil {
		t.Fatal(err)
	}
	studios := strings.Replace(fixture.base, "kind=performer", "kind=studio", 1)
	for parent, want := range map[string][]string{"top": {"Network"}, "subsidiary": {"Label"}} {
		page := readDirectory(t, fixture.routes, studios+"&parent="+parent, nil)
		if names := directoryNames(page.body); !slices.Equal(names, want) {
			t.Fatalf("parent=%s: %v", parent, names)
		}
	}
	for _, target := range []string{fixture.base + "&parent=top", studios + "&parent=orphan"} {
		if bad := readDirectory(t, fixture.routes, target, nil); bad.status != http.StatusBadRequest {
			t.Fatalf("%s: status %d", target, bad.status)
		}
	}
}

func claimCountry(t *testing.T, fixture directoryFixture, providerID, entityID, country string) {
	t.Helper()
	encoded, _ := json.Marshal(country)
	if _, err := fixture.database.AccumulateMetadataClaims(context.Background(), providerID, entityID, []storage.ProviderMetadataClaim{{
		Field: "country", ValueJSON: encoded, EvidenceJSON: json.RawMessage(`{}`), Confidence: 1, Authority: 100,
		ObservedAt: time.Now().UTC(),
	}}); err != nil {
		t.Fatal(err)
	}
}
