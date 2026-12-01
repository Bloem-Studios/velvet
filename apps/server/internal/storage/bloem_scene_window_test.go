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
