package httpapi_test

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// walkIDs reads one page and returns its IDs and next cursor.
func walkPage(t *testing.T, routes http.Handler, target string) ([]string, string) {
	t.Helper()
	page := readDirectory(t, routes, target, nil)
	if page.status != http.StatusOK {
		t.Fatalf("%s: status %d", target, page.status)
	}
	ids := []string{}
	for _, raw := range page.body["items"].([]any) {
		ids = append(ids, raw.(map[string]any)["id"].(string))
	}
	next, _ := page.body["nextCursor"].(string)
	return ids, next
}

// A cursor walk returns every entity that existed throughout it exactly once, whatever changes in
// between (renames, deletes and scene-count changes moved rows across the keyset,
// repeating some and skipping others).
func TestEntityDirectoryWalkSurvivesRenamesDeletesAndCountChanges(t *testing.T) {
	for _, item := range []struct {
		name   string
		sort   string
		change func(t *testing.T, fixture directoryFixture)
		gone   []string
	}{
		{"rename", "&sort=name", func(t *testing.T, fixture directoryFixture) {
			ctx := context.Background()
			for from, to := range map[string]string{"Ada": "Zed", "Bea": "Aaron"} {
				name := to
				if _, err := fixture.database.UpdateCatalogEntity(ctx, fixture.performer[from], storage.UpdateCatalogEntityParams{Name: &name}); err != nil {
					t.Fatal(err)
				}
			}
		}, nil},
		{"delete", "&sort=name", func(t *testing.T, fixture directoryFixture) {
			if err := fixture.database.DeleteCatalogEntity(context.Background(), fixture.performer["Ada"]); err != nil {
				t.Fatal(err)
			}
		}, []string{"Ada"}},
		{"scene count", "&sort=sceneCount&direction=desc", func(t *testing.T, fixture directoryFixture) {
			// Dee gains a scene and moves from the tail of the order to its head.
			if err := fixture.database.SetSceneCatalogEntities(context.Background(), fixture.scene.ID,
				storage.CatalogEntityPerformer, []string{fixture.performer["Dee"]}); err != nil {
				t.Fatal(err)
			}
		}, nil},
	} {
		t.Run(item.name, func(t *testing.T) {
			fixture := newDirectoryFixture(t, "Ada", "Bea", "Cy", "Dee", "Eve")
			base := fixture.summary + item.sort + "&limit=2"
			seen, next := walkPage(t, fixture.routes, base)
			item.change(t, fixture)
			for steps := 0; next != ""; steps++ {
				if steps > 10 {
					t.Fatal("walk does not end")
				}
				var ids []string
				ids, next = walkPage(t, fixture.routes, base+"&cursor="+url.QueryEscape(next))
				seen = append(seen, ids...)
			}
			for name, id := range fixture.performer {
				count := 0
				for _, seenID := range seen {
					if seenID == id {
						count++
					}
				}
				if slices.Contains(item.gone, name) {
					// A deleted entity is returned at most once (on the page read before it went).
					if count > 1 {
						t.Errorf("%s returned %d times", name, count)
					}
					continue
				}
				if count != 1 {
					t.Errorf("%s returned %d times in %v", name, count, seen)
				}
			}
		})
	}
}

// Filters whose values differ only in where a separator falls never share an answer (review
// finding: country=UK%1FUS was cached under the same key as country=UK&country=US).
func TestEntityDirectoryFiltersWithSeparatorsDoNotShareAnswers(t *testing.T) {
	fixture := newDirectoryFixture(t, "Ada", "Bea")
	ctx := context.Background()
	provider, err := fixture.database.CreateMetadataProvider(ctx, storage.CreateMetadataProviderParams{
		LibraryID: fixture.library.ID, Key: "profiles", Name: "Profiles", Version: "1", AllowedFields: []string{"country"},
	})
	if err != nil {
		t.Fatal(err)
	}
	for name, country := range map[string]string{"Ada": "UK", "Bea": "US"} {
		claimCountry(t, fixture, provider.ID, fixture.performer[name], country)
	}
	separated := readDirectory(t, fixture.routes, fixture.base+"&country=UK%1FUS&limit=5", nil)
	either := readDirectory(t, fixture.routes, fixture.base+"&country=UK&country=US&limit=5", nil)
	if names := directoryNames(separated.body); len(names) != 0 {
		t.Fatalf("one country containing a separator matched %v", names)
	}
	if names := directoryNames(either.body); !slices.Equal(names, []string{"Ada", "Bea"}) {
		t.Fatalf("UK or US after the separator request = %v, want [Ada Bea]", names)
	}
}
