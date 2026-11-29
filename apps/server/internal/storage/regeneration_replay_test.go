package storage_test

import (
	"context"
	"strings"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// A person's regeneration keeps its durable
// idempotency when it promotes. Request K promotes the queued background job;
// once the promoted job finished, a replay of K is that job, and the ready
// output is left alone: a promotion is keyed by the request's own key, as
// before e14140ff. Both ways a request promotes are replayed: directly, and
// after it lost its race to a background requeue.
func TestAReplayedRegenerationIsTheJobItPromoted(t *testing.T) {
	for _, lostRace := range []bool{false, true} {
		ctx := context.Background()
		database, libraryID, asset := failedThumbnail(t)
		var backgroundID string
		if lostRace {
			id, reset := requeueInTheBackgroundDuringTheRead(t, database, libraryID, asset.ID)
			defer reset()
			defer func() { backgroundID = *id }()
		} else {
			_, background, _, err := database.RegenerateThumbnail(ctx, libraryID, asset.ID, "recovery", false)
			if err != nil {
				t.Fatal(err)
			}
			backgroundID = background.ID
		}
		_, promoted, created, err := database.RegenerateThumbnail(ctx, libraryID, asset.ID, "person-k", true)
		if err != nil || !created || !storage.JobRequestInteractive(string(promoted.RequestJSON)) {
			t.Fatalf("lost race %t: promotion = %+v created=%t, %v", lostRace, promoted, created, err)
		}
		if _, err := database.ClaimGeneratedAsset(ctx, asset.ID, promoted.ID); err != nil {
			t.Fatal(err)
		}
		if err := database.StartGeneratedAssetAttempt(ctx, asset.ID, promoted.ID, "test", "test:software"); err != nil {
			t.Fatal(err)
		}
		ready, err := database.CompleteGeneratedAsset(ctx, asset.ID, promoted.ID, asset.ID+".jpg",
			strings.Repeat("d", 64), 10)
		if err != nil {
			t.Fatal(err)
		}
		_, replayed, created, err := database.RegenerateThumbnail(ctx, libraryID, asset.ID, "person-k", true)
		if err != nil || created || replayed.ID != promoted.ID {
			t.Fatalf("lost race %t: replay of K = job %s created=%t, %v; want the promoted job %s (background %s)",
				lostRace, replayed.ID, created, err, promoted.ID, backgroundID)
		}
		after, err := database.GetGeneratedAsset(ctx, libraryID, asset.ID)
		if err != nil || after.Status != string(storage.GeneratedAssetReady) || after.JobID != promoted.ID ||
			after.Checksum != ready.Checksum {
			t.Fatalf("lost race %t: asset after the replay = %+v, %v; want the ready output untouched", lostRace, after, err)
		}
	}
}
