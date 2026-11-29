package httpapi_test

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"sync/atomic"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/catalogread"
	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// A cached first page is served only while the snapshot its cursor walks is held: once the
// snapshot is gone, the first page is read again (rebuilding it), so the restart a 409 asks for
// gets a cursor that works (the cached body outlived its snapshot and handed out
// the same dead cursor again).
func TestAFirstPageIsNotServedOnceItsSnapshotIsGone(t *testing.T) {
	fixture := newDirectoryFixture(t, "Ada", "Bea", "Cy")
	first := readDirectory(t, fixture.routes, fixture.summary+"&limit=1", nil)
	fixture.handler.ExpireEntityDirectorySnapshots()
	if status, code := errorCode(t, fixture.routes, fixture.summary+"&limit=1&cursor="+url.QueryEscape(first.body["nextCursor"].(string))); status != http.StatusConflict || code != "directory_cursor_expired" {
		t.Fatalf("a cursor whose snapshot expired: %d %q", status, code)
	}
	restarted := readDirectory(t, fixture.routes, fixture.summary+"&limit=1", nil)
	next, _ := restarted.body["nextCursor"].(string)
	if after := readDirectory(t, fixture.routes, fixture.summary+"&limit=1&cursor="+url.QueryEscape(next), nil); after.status != http.StatusOK {
		t.Fatalf("the restart's cursor answered %d", after.status)
	}
}

// largeOrderStore answers every whole-order read with 150,000 IDs and their scene counts: more
// than one cache entry may hold.
type largeOrderStore struct {
	*storage.Database
	firstID string
	orders  atomic.Int64
}

func (store *largeOrderStore) ListCatalogEntityDirectoryOrder(context.Context, string, storage.CatalogEntityKind,
	storage.EntityDirectoryFilters) (storage.DirectoryOrder, error) {
	store.orders.Add(1)
	ids := make([]string, 150_000)
	counts := make(map[string]int64, len(ids))
	for index := range ids {
		ids[index] = fmt.Sprintf("%08d-0000-4000-8000-000000000000", index)
		counts[ids[index]] = 1
	}
	delete(counts, ids[0])
	ids[0], counts[store.firstID] = store.firstID, 1
	return storage.DirectoryOrder{IDs: ids, SceneCounts: counts}, nil
}

// An order too large to keep is never promised by a snapshot cursor: its walk pages by keyset
// instead (continuing while the catalog is unchanged), and the order is not read again on every
// first page (every second page of a 150k-entity directory answered 409).
func TestAnOrderTooLargeToKeepStillPages(t *testing.T) {
	fixture := newDirectoryFixture(t, "Ada", "Bea", "Cy")
	store := &largeOrderStore{Database: fixture.database, firstID: fixture.performer["Ada"]}
	handler := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser,
			Subject: "directory-reader", Roles: []string{"user"}}},
		Audit: fixture.database, Entities: store, Scenes: fixture.database, Catalog: catalogread.New(fixture.database),
	})
	routes := handler.Routes()
	target := fixture.summary + "&video=vr&limit=1"
	for range 3 {
		page := readDirectory(t, routes, target, nil)
		if page.status != http.StatusOK {
			t.Fatalf("first page: %d", page.status)
		}
		for steps := 0; ; steps++ {
			next, _ := page.body["nextCursor"].(string)
			if next == "" {
				break
			}
			if steps > 5 {
				t.Fatal("the walk does not end")
			}
			if page = readDirectory(t, routes, target+"&cursor="+url.QueryEscape(next), nil); page.status != http.StatusOK {
				t.Fatalf("a later page of an order too large to keep: %d", page.status)
			}
		}
	}
	if reads := store.orders.Load(); reads != 1 {
		t.Fatalf("the oversized order was read %d times", reads)
	}
}
