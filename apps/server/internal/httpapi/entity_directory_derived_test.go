package httpapi_test

import (
	"context"
	"net/http"
	"net/url"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/catalogread"
	"github.com/Velvet-Project/velvet-server/internal/httpapi"
)

// A writer of stored derived values (gender, category membership, per-format counts) marks them
// changed with one call: the next first page reads the directory's order again, and a walk already
// in progress keeps the snapshot it started on, by design.
func TestMarkingDerivedFieldsChangedRebuildsTheDirectoryButKeepsWalks(t *testing.T) {
	fixture := newDirectoryFixture(t, "Ada", "Bea", "Cy")
	entities := &countingEntities{Database: fixture.database}
	handler := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser,
			Subject: "directory-reader", Roles: []string{"user"}}},
		Audit: fixture.database, Entities: entities, Scenes: fixture.database, Catalog: catalogread.New(fixture.database),
	})
	routes := handler.Routes()
	_, walking := walkPage(t, routes, fixture.summary+"&limit=1")
	if err := fixture.database.MarkDirectoryDerivedFieldsChanged(context.Background(), "test"); err != nil {
		t.Fatal(err)
	}
	walkPage(t, routes, fixture.summary+"&limit=1")
	if got := entities.orders.Load(); got != 2 {
		t.Fatalf("the order was read %d times; marking derived fields changed must rebuild it once", got)
	}
	if page := readDirectory(t, routes, fixture.summary+"&limit=1&cursor="+url.QueryEscape(walking), nil); page.status != http.StatusOK {
		t.Fatalf("a walk in progress lost its snapshot: %d", page.status)
	}
}
