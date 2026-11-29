package jobs_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// matchSceneIDs reads the scenes a fingerprint job asks to match.
func matchSceneIDs(t *testing.T, job storage.Job) []string {
	t.Helper()
	var request struct {
		SceneIDs []string `json:"metadataRefreshSceneIds"`
	}
	if err := json.Unmarshal(job.RequestJSON, &request); err != nil {
		t.Fatal(err)
	}
	return request.SceneIDs
}

// The request to match is the typed field, set on purpose. The idempotency
// key only deduplicates: a force-scene-fingerprint: key alone asks for
// nothing.
func TestFingerprintMatchIsRequestedByTheTypedFieldNotTheKey(t *testing.T) {
	ctx := context.Background()
	fixture := newFingerprintMatchFixture(t)
	params := storage.SeekAssetParameters{Kind: storage.SeekAssetFingerprint, RenditionID: fixture.rendition,
		IntervalMS: 10_000, Interactive: true}
	asset, job, _, err := fixture.database.RequestSeekAsset(ctx, fixture.libraryID, fixture.blobID,
		"force-scene-fingerprint:"+fixture.sceneID, params)
	if err != nil || matchSceneIDs(t, job) != nil {
		t.Fatalf("a key prefix asked for a match: %s, %v", job.RequestJSON, err)
	}
	params.MetadataRefreshSceneID = fixture.sceneID
	attached, attachedJob, created, err := fixture.database.RequestSeekAsset(ctx, fixture.libraryID, fixture.blobID,
		"another-request", params)
	if err != nil || created || attached.ID != asset.ID || attachedJob.ID != job.ID ||
		!reflect.DeepEqual(matchSceneIDs(t, attachedJob), []string{fixture.sceneID}) {
		t.Fatalf("typed request did not attach to the pending fingerprint: %#v %s %v %v",
			attached, attachedJob.RequestJSON, created, err)
	}
	if _, _, _, err := fixture.database.RequestSeekAsset(ctx, fixture.libraryID, fixture.blobID, "again", params); err != nil {
		t.Fatal(err)
	}
	again, err := fixture.database.GetJob(ctx, fixture.libraryID, job.ID)
	if err != nil || !reflect.DeepEqual(matchSceneIDs(t, again), []string{fixture.sceneID}) {
		t.Fatalf("a repeat attached the scene twice: %s, %v", again.RequestJSON, err)
	}
	params.MetadataRefreshSceneID = "not-a-scene"
	if _, _, _, err := fixture.database.RequestSeekAsset(ctx, fixture.libraryID, fixture.blobID,
		"bad-scene", params); !errors.Is(err, storage.ErrGeneratedAssetInvalid) {
		t.Fatalf("a malformed scene was accepted: %v", err)
	}
}

// Regenerating a ready fingerprint for a scene asks to match that scene on
// the new job.
func TestRegeneratedSceneFingerprintAsksToMatchTheScene(t *testing.T) {
	ctx := context.Background()
	fixture := newFingerprintMatchFixture(t)
	asset, job := fixture.queueFingerprint(t, "background-fingerprint")
	runFingerprintToSuccess(t, fixture, fixture.database, job.ID, 0)
	regenerated, regeneratedJob, created, err := fixture.database.RegenerateSceneFingerprint(ctx,
		fixture.libraryID, asset.ID, "force-scene-fingerprint:"+fixture.sceneID+":retry", fixture.sceneID)
	if err != nil || !created || regenerated.ID != asset.ID || regeneratedJob.ID == job.ID ||
		!storage.JobRequestInteractive(string(regeneratedJob.RequestJSON)) ||
		!reflect.DeepEqual(matchSceneIDs(t, regeneratedJob), []string{fixture.sceneID}) {
		t.Fatalf("regenerated fingerprint = %#v %s %v %v", regenerated, regeneratedJob.RequestJSON, created, err)
	}
}
