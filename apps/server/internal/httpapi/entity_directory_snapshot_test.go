package httpapi_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/catalogread"
	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

func errorCode(t *testing.T, routes http.Handler, target string) (int, string) {
	t.Helper()
	recorder := readRaw(routes, target)
	var body struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal(recorder.body, &body)
	return recorder.status, body.Error.Code
}

type rawResponse struct {
	status int
	body   []byte
	header http.Header
}

func readRaw(routes http.Handler, target string) rawResponse {
	request := httptest.NewRequest(http.MethodGet, target, nil)
	recorder := httptest.NewRecorder()
	routes.ServeHTTP(recorder, request)
	return rawResponse{status: recorder.Code, body: recorder.Body.Bytes(), header: recorder.Header()}
}

// A cursor whose snapshot is gone, or a search cursor after the catalog changed, answers 409
// directory_cursor_expired so the client starts again; a random walk continues, its keys never
// change.
func TestEntityDirectoryCursorAnswersRestartWhenItsOrderIsGone(t *testing.T) {
	fixture := newDirectoryFixture(t, "Ada", "Bea", "Cy", "Dee")
	_, next := walkPage(t, fixture.routes, fixture.summary+"&limit=2")
	fixture.handler.ClearEntityDirectoryCache()
	if status, code := errorCode(t, fixture.routes, fixture.summary+"&limit=2&cursor="+url.QueryEscape(next)); status != http.StatusConflict || code != "directory_cursor_expired" {
		t.Fatalf("snapshot gone: %d %q, want 409 directory_cursor_expired", status, code)
	}
	if _, first := walkPage(t, fixture.routes, fixture.summary+"&limit=2"); first == "" {
		t.Fatal("restarting from the first page does not page again")
	}

	_, searchNext := walkPage(t, fixture.routes, fixture.summary+"&q=e&limit=1")
	_, randomNext := walkPage(t, fixture.routes, fixture.summary+"&sort=random&limit=1")
	if _, err := fixture.database.CreateCatalogEntity(context.Background(), storage.CreateCatalogEntityParams{
		LibraryID: fixture.library.ID, Kind: storage.CatalogEntityPerformer, Name: "Eve"}); err != nil {
		t.Fatal(err)
	}
	if status, code := errorCode(t, fixture.routes, fixture.summary+"&q=e&limit=1&cursor="+url.QueryEscape(searchNext)); status != http.StatusConflict || code != "directory_cursor_expired" {
		t.Fatalf("search after a catalog change: %d %q, want 409", status, code)
	}
	if status, _ := errorCode(t, fixture.routes, fixture.summary+"&sort=random&limit=1&cursor="+url.QueryEscape(randomNext)); status != http.StatusOK {
		t.Fatalf("random after a catalog change: %d, want 200", status)
	}
}

// The cache's counted bytes include keys, bodies, ETags and snapshots, and stay within the
// bound with entries capped, whatever requests arrive (keys were not counted).
func TestEntityDirectoryCacheStaysWithinItsBoundUnderAFloodOfKeys(t *testing.T) {
	fixture := newDirectoryFixture(t, "Ada", "Bea", "Cy")
	_, next := walkPage(t, fixture.routes, fixture.summary+"&limit=1")
	for index := range 3000 {
		// Distinct cursors, searches and attribute values: none may add an entry.
		for _, query := range []string{
			"&limit=1&cursor=" + url.QueryEscape(next) + strings.Repeat("x", index%7),
			"&q=" + strconv.Itoa(index) + strings.Repeat("y", 150) + "&limit=1",
			"&country=" + strconv.Itoa(index) + strings.Repeat("z", 100) + "&limit=1",
		} {
			readRaw(fixture.routes, fixture.summary+query)
		}
	}
	_, entries, _ := fixture.handler.EntityDirectoryCacheStats()
	if entries > 2 {
		t.Fatalf("cursors, searches and attribute filters added %d entries", entries)
	}
	for limit := 1; limit <= 500; limit++ {
		for _, path := range []string{fixture.summary, fixture.base} {
			readRaw(fixture.routes, path+"&limit="+strconv.Itoa(limit))
		}
	}
	counted, entries, held := fixture.handler.EntityDirectoryCacheStats()
	bound, cap := httpapi.EntityDirectoryCacheLimits()
	if counted > bound || entries > cap || held > counted {
		t.Fatalf("counted %d of %d bytes, %d of %d entries, entries hold %d bytes", counted, bound, entries, cap, held)
	}
}

// Directory answers vary by caller, so a shared cache that ignores private keeps them apart.
func TestEntityDirectoryAnswersVaryByAuthorization(t *testing.T) {
	fixture := newDirectoryFixture(t, "Ada")
	for _, path := range []string{fixture.base, fixture.summary + "&limit=1", strings.Replace(fixture.base, "/entity-directory?", "/entity-directory/letters?", 1)} {
		if vary := readRaw(fixture.routes, path).header.Get("Vary"); vary != "Authorization" {
			t.Fatalf("%s: Vary %q", path, vary)
		}
	}
}

// A random cursor's seed is bound to it: one with another seed is refused.
func TestEntityDirectoryRandomCursorSeedIsBound(t *testing.T) {
	fixture := newDirectoryFixture(t, "Ada", "Bea", "Cy")
	_, next := walkPage(t, fixture.routes, fixture.summary+"&sort=random&limit=1")
	payload, err := base64.RawURLEncoding.DecodeString(next)
	if err != nil {
		t.Fatal(err)
	}
	var cursor map[string]any
	if err := json.Unmarshal(payload, &cursor); err != nil {
		t.Fatal(err)
	}
	cursor["r"] = strings.Repeat("0", 32)
	tampered, _ := json.Marshal(cursor)
	target := fixture.summary + "&sort=random&limit=1&cursor=" + url.QueryEscape(base64.RawURLEncoding.EncodeToString(tampered))
	if status, _ := errorCode(t, fixture.routes, target); status != http.StatusBadRequest {
		t.Fatalf("a cursor with another seed: status %d, want 400", status)
	}
}

// countingEntities counts whole-directory reads.
type countingEntities struct {
	*storage.Database
	orders atomic.Int64
}

func (entities *countingEntities) ListCatalogEntityDirectoryOrder(ctx context.Context, libraryID string,
	kind storage.CatalogEntityKind, filters storage.EntityDirectoryFilters) (storage.DirectoryOrder, error) {
	entities.orders.Add(1)
	return entities.Database.ListCatalogEntityDirectoryOrder(ctx, libraryID, kind, filters)
}

// The order (and with it the total and the letters) is read once per catalog generation and
// query, then reused by every page and the letter index (each full page and the
// letters resolved every performer's gender again).
func TestEntityDirectoryReadsTheOrderOncePerGeneration(t *testing.T) {
	fixture := newDirectoryFixture(t, "Ada", "Bea", "Cy", "Dee")
	entities := &countingEntities{Database: fixture.database}
	handler := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser,
			Subject: "directory-reader", Roles: []string{"user"}}},
		Audit: fixture.database, Entities: entities, Scenes: fixture.database, Catalog: catalogread.New(fixture.database),
	})
	routes := handler.Routes()
	summary := fixture.summary + "&category=straight"
	_, next := walkPage(t, routes, summary+"&limit=2")
	walkPage(t, routes, summary+"&limit=2&cursor="+url.QueryEscape(next))
	walkPage(t, routes, summary+"&limit=3")
	readRaw(routes, strings.Replace(summary, "/entity-directory/summary?", "/entity-directory/letters?", 1))
	if got := entities.orders.Load(); got != 1 {
		t.Fatalf("the order was read %d times for one generation", got)
	}
}
