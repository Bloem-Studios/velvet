package storage_test

import (
	"context"
	"errors"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// Bloem: a windowed grid reads any stretch of a scene list by offset, and a
// snapshot keeps scenes created later out of its pages and total.
func TestBloemScenePageOffsetAndSnapshot(t *testing.T) {
	ctx := context.Background()
	fixture := newSeekVideoFixture(t)
	first, _, _ := fixture.addVideo(t, "first.mp4", 'a', flatInspection())
	second, _, _ := fixture.addVideo(t, "second.mp4", 'b', flatInspection())
	third, _, _ := fixture.addVideo(t, "third.mp4", 'c', flatInspection())
	list := func(params storage.ListScenesPageParams) storage.ScenePage {
		t.Helper()
		params.LibraryID, params.Sort, params.Direction = fixture.library.ID, "created_at", "asc"
		page, err := fixture.database.ListScenesPage(ctx, params)
		if err != nil {
			t.Fatal(err)
		}
		return page
	}
	ids := func(page storage.ScenePage) []string {
		result := make([]string, len(page.Items))
		for index, item := range page.Items {
			result[index] = item.ID
		}
		return result
	}

	all := list(storage.ListScenesPageParams{Limit: 10})
	if got := ids(all); len(got) != 3 || got[0] != first || got[1] != second || got[2] != third {
		t.Fatalf("created order = %v, want first, second, third", got)
	}
	middle := list(storage.ListScenesPageParams{Limit: 1, Offset: 1})
	if got := ids(middle); len(got) != 1 || got[0] != second || !middle.HasMore || middle.Total != 3 {
		t.Fatalf("offset 1 = %v more=%v total=%d, want [second] more=true total=3", got, middle.HasMore, middle.Total)
	}
	last := list(storage.ListScenesPageParams{Limit: 2, Offset: 2})
	if got := ids(last); len(got) != 1 || got[0] != third || last.HasMore {
		t.Fatalf("offset 2 = %v more=%v, want [third] more=false", got, last.HasMore)
	}
	if past := list(storage.ListScenesPageParams{Limit: 2, Offset: 9}); len(past.Items) != 0 || past.Total != 3 {
		t.Fatalf("offset past the end = %v total=%d", ids(past), past.Total)
	}

	snapshot := all.Items[1].CreatedAt
	held := list(storage.ListScenesPageParams{Limit: 10, CreatedBefore: &snapshot})
	if got := ids(held); len(got) != 2 || got[0] != first || got[1] != second || held.Total != 2 {
		t.Fatalf("snapshot page = %v total=%d, want first, second and total 2", got, held.Total)
	}

	for name, params := range map[string]storage.ListScenesPageParams{
		"negative offset":    {Limit: 1, Offset: -1},
		"offset over bound":  {Limit: 1, Offset: storage.MaxScenePageOffset + 1},
		"offset with cursor": {Limit: 1, Offset: 1, AfterValue: "x", AfterID: first},
	} {
		params.LibraryID = fixture.library.ID
		if _, err := fixture.database.ListScenesPage(ctx, params); !errors.Is(err, storage.ErrInvalidCanonicalGraph) {
			t.Fatalf("%s: err = %v, want ErrInvalidCanonicalGraph", name, err)
		}
	}
}

// The release-date ordering reads its keys separately; its pages take the offset too.
func TestBloemScenePageOffsetByReleaseDate(t *testing.T) {
	ctx := context.Background()
	fixture := newSeekVideoFixture(t)
	older, _, _ := fixture.addVideo(t, "older.mp4", 'a', flatInspection())
	newer, _, _ := fixture.addVideo(t, "newer.mp4", 'b', flatInspection())
	for sceneID, date := range map[string]string{older: "2019-05-01", newer: "2024-02-03"} {
		value := date
		if _, err := fixture.database.UpdateScene(ctx, sceneID, storage.UpdateSceneParams{Title: "Scene " + date,
			Actor: "test", SceneMetadataPatch: storage.SceneMetadataPatch{ReleaseDate: &value}}); err != nil {
			t.Fatal(err)
		}
	}
	page, err := fixture.database.ListScenesPage(ctx, storage.ListScenesPageParams{LibraryID: fixture.library.ID,
		Limit: 1, Offset: 1, Sort: "release_date", Direction: "desc"})
	if err != nil || len(page.Items) != 1 || page.Items[0].ID != older || page.HasMore {
		t.Fatalf("release offset page = %#v %v, want [older]", page.Items, err)
	}
}

// Bloem: a scene search matches every word in the title or a performer, studio
// or tag name, and the relevance sort ranks the best matches first.
func TestBloemSceneSearch(t *testing.T) {
	ctx := context.Background()
	fixture := newSeekVideoFixture(t)
	titled := func(name string, seed byte, title string) string {
		t.Helper()
		id, _, _ := fixture.addVideo(t, name, seed, flatInspection())
		if _, err := fixture.database.UpdateScene(ctx, id, storage.UpdateSceneParams{Title: title, Actor: "test"}); err != nil {
			t.Fatal(err)
		}
		return id
	}
	inTitle := titled("a.mp4", 'a', "Riley Reid Squirts")
	withPerformer := titled("b.mp4", 'b', "Pool Party")
	withStudioAndTag := titled("c.mp4", 'c', "Late Night Riley")
	unrelated := titled("d.mp4", 'd', "Something Else")
	entity := func(kind storage.CatalogEntityKind, name, sceneID string) {
		t.Helper()
		created, err := fixture.database.CreateCatalogEntity(ctx, storage.CreateCatalogEntityParams{
			LibraryID: fixture.library.ID, Kind: kind, Name: name})
		if err != nil {
			t.Fatal(err)
		}
		if err := fixture.database.SetSceneCatalogEntities(ctx, sceneID, kind, []string{created.ID}); err != nil {
			t.Fatal(err)
		}
	}
	entity(storage.CatalogEntityPerformer, "Riley Reid", withPerformer)
	entity(storage.CatalogEntityStudio, "Brazzers", withStudioAndTag)
	entity(storage.CatalogEntityTag, "Anal", withStudioAndTag)
	_ = unrelated
	search := func(query string) []string {
		t.Helper()
		page, err := fixture.database.ListScenesPage(ctx, storage.ListScenesPageParams{LibraryID: fixture.library.ID,
			Limit: 10, Search: query, Sort: storage.SceneSortRelevance})
		if err != nil {
			t.Fatal(err)
		}
		ids := make([]string, len(page.Items))
		for index, item := range page.Items {
			ids[index] = item.ID
		}
		if int(page.Total) != len(ids) {
			t.Fatalf("%q total %d, %d items", query, page.Total, len(ids))
		}
		return ids
	}
	// Exact performer name and the phrase in a title rank first (newest first), then the rest.
	if got := search("riley reid"); len(got) != 2 || got[0] != withPerformer || got[1] != inTitle {
		t.Fatalf("riley reid = %v, want [performer scene, title scene]", got)
	}
	if got := search("brazzers riley anal"); len(got) != 1 || got[0] != withStudioAndTag {
		t.Fatalf("brazzers riley anal = %v, want the studio+tag scene", got)
	}
	if got := search("riley"); len(got) != 3 || got[2] != withPerformer {
		t.Fatalf("riley = %v, want the two titles first, then the performer scene", got)
	}
	if got := search("nobody here"); len(got) != 0 {
		t.Fatalf("nobody here = %v", got)
	}
	if _, err := fixture.database.ListScenesPage(ctx, storage.ListScenesPageParams{LibraryID: fixture.library.ID,
		Limit: 10, Sort: storage.SceneSortRelevance}); !errors.Is(err, storage.ErrInvalidCanonicalGraph) {
		t.Fatalf("relevance without a search: err = %v", err)
	}
}
