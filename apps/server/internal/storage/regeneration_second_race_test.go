package storage_test

import (
	"context"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// A person's regeneration lost its race to a
// background requeue (job B) and promotes B; after it read B, and before it
// locked B, a scene open's regeneration of the same asset replaced B with a
// scene-open job S. The person's request is re-evaluated against S and
// promotes it: the asset ends on a job at the person's priority, never left
// on the scene open's lower one.
func TestAPersonsRegenerationOutranksASceneOpenThatReplacedTheJobItRead(t *testing.T) {
	ctx := context.Background()
	database, libraryID, asset := failedThumbnail(t)
	backgroundID, resetRequeue := requeueInTheBackgroundDuringTheRead(t, database, libraryID, asset.ID)
	defer resetRequeue()
	var sceneOpenID string
	reset := storage.SetPromoteAfterAssetReadForTest(func() {
		storage.SetPromoteAfterAssetReadForTest(nil)
		_, job, created, err := database.RegenerateSceneOpenAsset(ctx, libraryID, asset.ID, "scene-open-retry", "viewer")
		if err != nil || !created || !storage.JobRequestSceneOpen(string(job.RequestJSON)) {
			t.Errorf("the scene open's promotion = %+v created=%t, %v", job, created, err)
		}
		sceneOpenID = job.ID
	})
	defer reset()
	_, job, created, err := database.RegenerateThumbnail(ctx, libraryID, asset.ID, "person", true)
	if err != nil {
		t.Fatalf("the regeneration failed: %v", err)
	}
	if *backgroundID == "" || sceneOpenID == "" {
		t.Fatalf("the interleaving never happened: background %q, scene open %q", *backgroundID, sceneOpenID)
	}
	if !created || job.ID == sceneOpenID || !storage.JobRequestInteractive(string(job.RequestJSON)) ||
		storage.JobRequestSceneOpen(string(job.RequestJSON)) {
		t.Fatalf("the person's request reported job %s (%s) created=%t; want a person's job over the scene open's %s",
			job.ID, job.RequestJSON, created, sceneOpenID)
	}
	current, err := database.GetGeneratedAsset(ctx, libraryID, asset.ID)
	if err != nil || current.Status != string(storage.GeneratedAssetPending) || current.JobID != job.ID {
		t.Fatalf("asset = %+v, %v; want pending on the person's job %s", current, err, job.ID)
	}
	for _, replaced := range []string{*backgroundID, sceneOpenID} {
		if old, err := database.GetJob(ctx, libraryID, replaced); err != nil || old.Status != storage.JobCancelled {
			t.Fatalf("replaced job %s = %+v, %v; want it cancelled", replaced, old, err)
		}
	}
}
