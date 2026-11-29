package storage_test

import (
	"context"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// requeueInTheBackgroundDuringTheRead makes the next regeneration lose its
// race: after it reads the failed asset, source recovery queues the asset
// again at background priority. It returns that background job's ID.
func requeueInTheBackgroundDuringTheRead(t *testing.T, database *storage.Database, libraryID,
	assetID string) (*string, func()) {
	t.Helper()
	var backgroundID string
	reset := storage.SetRegenerateAfterAssetReadForTest(func() {
		storage.SetRegenerateAfterAssetReadForTest(nil)
		_, job, created, err := database.RegenerateThumbnail(context.Background(), libraryID, assetID,
			"source-recovery", false)
		if err != nil || !created {
			t.Errorf("background requeue = %v, created %t", err, created)
		}
		backgroundID = job.ID
	})
	return &backgroundID, reset
}

// A person's explicit regeneration that loses its race to
// source recovery's background requeue still runs at the person's priority:
// the background job is promoted, and the request reports it so.
func TestAnExplicitRegenerationThatLosesTheRaceStillPromotes(t *testing.T) {
	ctx := context.Background()
	database, libraryID, asset := failedThumbnail(t)
	backgroundID, reset := requeueInTheBackgroundDuringTheRead(t, database, libraryID, asset.ID)
	defer reset()
	_, job, created, err := database.RegenerateThumbnail(ctx, libraryID, asset.ID, "person", true)
	if err != nil {
		t.Fatalf("the regeneration failed: %v", err)
	}
	assertPromotedOver(t, database, libraryID, asset.ID, *backgroundID, job, created)
	if !storage.JobRequestInteractive(string(job.RequestJSON)) || storage.JobRequestSceneOpen(string(job.RequestJSON)) {
		t.Fatalf("the promoted job = %s; want a person's priority", job.RequestJSON)
	}
}

// The same race for a scene open's regeneration.
func TestASceneOpenRegenerationThatLosesTheRaceStillPromotes(t *testing.T) {
	ctx := context.Background()
	database, libraryID, asset := failedThumbnail(t)
	backgroundID, reset := requeueInTheBackgroundDuringTheRead(t, database, libraryID, asset.ID)
	defer reset()
	_, job, created, err := database.RegenerateSceneOpenAsset(ctx, libraryID, asset.ID, "scene-open-retry", "viewer")
	if err != nil {
		t.Fatalf("the regeneration failed: %v", err)
	}
	assertPromotedOver(t, database, libraryID, asset.ID, *backgroundID, job, created)
	if !storage.JobRequestSceneOpen(string(job.RequestJSON)) ||
		storage.JobRequestSceneOpenAccount(string(job.RequestJSON)) != "viewer" {
		t.Fatalf("the promoted job = %s; want the viewer's scene-open priority", job.RequestJSON)
	}
}

func assertPromotedOver(t *testing.T, database *storage.Database, libraryID, assetID, backgroundID string,
	job storage.Job, created bool) {
	t.Helper()
	ctx := context.Background()
	if backgroundID == "" {
		t.Fatal("the race never happened")
	}
	if !created || job.ID == "" || job.ID == backgroundID {
		t.Fatalf("the request reported job %s created=%t; want a promotion over the background job %s",
			job.ID, created, backgroundID)
	}
	current, err := database.GetGeneratedAsset(ctx, libraryID, assetID)
	if err != nil || current.Status != string(storage.GeneratedAssetPending) || current.JobID != job.ID {
		t.Fatalf("asset = %+v, %v; want pending on the promoted job %s", current, err, job.ID)
	}
	if replaced, err := database.GetJob(ctx, libraryID, backgroundID); err != nil || replaced.Status != storage.JobCancelled {
		t.Fatalf("background job = %+v, %v; want it replaced", replaced, err)
	}
}
