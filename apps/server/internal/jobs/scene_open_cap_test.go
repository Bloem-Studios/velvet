package jobs_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/jobs"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// addOverdueScenes creates count more scenes, each with an overdue
// timestamp.trade lookup, and returns their IDs.
func (fixture sceneOpenFixture) addOverdueScenes(t *testing.T, count int) []string {
	t.Helper()
	ctx := context.Background()
	ids := make([]string, 0, count)
	for index := range count {
		graph, err := fixture.database.CreateCanonicalSceneGraph(ctx, storage.CreateCanonicalSceneGraphParams{
			LibraryID: fixture.libraryID, Title: fmt.Sprintf("Burst %d", index),
			Editions: []storage.CreateEditionParams{{Name: "Default",
				Presentations: []storage.CreatePresentationParams{{Kind: "flat", Projection: "rectilinear",
					StereoLayout: "mono", EyeOrder: "not_applicable", FlatViewMode: "viewport",
					Renditions: []storage.CreateRenditionParams{{BlobID: fixture.blobID, Label: "Main",
						Container: "mp4", VideoCodec: "h264", Width: 640, Height: 360, DurationMS: 60_000}}}}}}})
		if err != nil {
			t.Fatal(err)
		}
		if err := fixture.database.DeferMetadataProviderRefresh(ctx, storage.MetadataProviderRefreshTarget{
			ProviderID: fixture.providerID, LibraryID: fixture.libraryID, EntityID: graph.Scene.ID,
			Purpose: "recurring", DueAt: time.Now().Add(-time.Hour).UTC()}); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, graph.Scene.ID)
	}
	return ids
}

// A burst of 1,000 opens across many scenes and accounts leaves a bounded
// interactive queue: no account has more than SceneOpenAccountLimit lookups
// waiting, the server no more than SceneOpenQueueLimit, and every open
// returns at once.
func TestBurstOfOpensLeavesABoundedInteractiveQueue(t *testing.T) {
	ctx := context.Background()
	fixture := newSceneOpenFixture(t)
	fixture.fillInteractivePool(t)
	scenes := fixture.addOverdueScenes(t, 150)
	perAccount := map[string]int{}
	started := time.Now()
	for open := range 1000 {
		account := fmt.Sprintf("account-%d", open%40)
		result, err := fixture.service.QueueSceneOpenLookups(ctx, scenes[open%len(scenes)], account)
		if err != nil {
			t.Fatalf("open %d: %v", open, err)
		}
		perAccount[account] += result.Queued
	}
	if elapsed := time.Since(started); elapsed > 30*time.Second {
		t.Fatalf("1,000 opens took %s", elapsed)
	}
	total := 0
	for account, queued := range perAccount {
		if queued > jobs.SceneOpenAccountLimit {
			t.Fatalf("%s queued %d lookups, cap %d", account, queued, jobs.SceneOpenAccountLimit)
		}
		total += queued
	}
	queued, err := fixture.database.CountQueuedInteractiveMetadataJobs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if queued > jobs.SceneOpenQueueLimit || total > jobs.SceneOpenQueueLimit {
		t.Fatalf("interactive queue = %d (queued by opens %d), cap %d", queued, total, jobs.SceneOpenQueueLimit)
	}
	if total == 0 {
		t.Fatal("the burst queued nothing")
	}
}

// One account alone is capped below the server-wide cap.
func TestOneAccountCannotFillTheInteractiveQueue(t *testing.T) {
	ctx := context.Background()
	fixture := newSceneOpenFixture(t)
	fixture.fillInteractivePool(t)
	scenes := fixture.addOverdueScenes(t, jobs.SceneOpenAccountLimit+5)
	total := 0
	for _, scene := range scenes {
		result, err := fixture.service.QueueSceneOpenLookups(ctx, scene, "account-a")
		if err != nil {
			t.Fatal(err)
		}
		total += result.Queued
	}
	if total != jobs.SceneOpenAccountLimit {
		t.Fatalf("one account queued %d lookups, cap %d", total, jobs.SceneOpenAccountLimit)
	}
	// Another account still gets its own room.
	other := fixture.addOverdueScenes(t, 1)
	if result, err := fixture.service.QueueSceneOpenLookups(ctx, other[0], "account-b"); err != nil || result.Queued != 1 {
		t.Fatalf("a second account's open = %+v, %v", result, err)
	}
}
