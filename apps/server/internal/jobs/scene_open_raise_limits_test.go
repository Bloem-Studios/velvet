package jobs_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/jobs"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// A raise refused because the interactive queue is full leaves the scene to
// be checked again at its next open: once a place frees, the next open
// raises the waiting background lookup instead of waiting out the recheck
// window.
func TestRaiseStoppedByAFullQueueIsRetriedOnTheNextOpen(t *testing.T) {
	ctx := context.Background()
	fixture := newSceneOpenFixture(t)
	fixture.placeTarget(t, time.Now().Add(time.Hour))
	background := fmt.Sprintf(`{"providerId":%q,"entityId":%q,"actor":"system:metadata-refresh","purpose":"recurring","kind":"scene"}`,
		fixture.providerID, fixture.sceneID)
	if _, _, err := fixture.database.CreateJob(ctx, storage.CreateJobParams{LibraryID: fixture.libraryID,
		Type: storage.JobTypeMetadataProvider, IdempotencyKey: "waiting-background", MaxAttempts: 1,
		RequestJSON: []byte(background)}); err != nil {
		t.Fatal(err)
	}
	var first storage.Job
	for index := range jobs.SceneOpenQueueLimit {
		job, _, err := fixture.database.CreateJob(ctx, storage.CreateJobParams{LibraryID: fixture.libraryID,
			Type: storage.JobTypeMetadataProvider, IdempotencyKey: fmt.Sprintf("interactive-%d", index), MaxAttempts: 1,
			RequestJSON: []byte(fmt.Sprintf(`{"providerId":%q,"entityId":"fill-%d","actor":"system:metadata-refresh","interactive":true}`,
				fixture.providerID, index))})
		if err != nil {
			t.Fatal(err)
		}
		if index == 0 {
			first = job
		}
	}
	result, err := fixture.service.QueueSceneOpenLookups(ctx, fixture.sceneID, "account-a")
	if err != nil || result.Skipped != "queue_full" {
		t.Fatalf("open on a full queue = %+v, %v", result, err)
	}
	if _, err := fixture.database.RequestJobCancellation(ctx, fixture.libraryID, first.ID); err != nil {
		t.Fatal(err)
	}
	result, err = fixture.service.QueueSceneOpenLookups(ctx, fixture.sceneID, "account-a")
	if err != nil || result.Queued != 1 {
		t.Fatalf("open after a place freed = %+v, %v; want the background lookup raised", result, err)
	}
}
