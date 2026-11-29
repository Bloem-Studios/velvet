package jobs

import (
	"context"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/generatedassets"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

type presentationListingRepository struct {
	Repository
	listings int
}

func (repository *presentationListingRepository) ListPresentationAssetTargetPage(context.Context,
	storage.PresentationAssetTargetPage) ([]storage.PresentationAssetRepairTarget, string, error) {
	repository.listings++
	return nil, "", nil
}

type idleAssetRunner struct{}

func (idleAssetRunner) Run(context.Context, string, string) (storage.GeneratedAsset, error) {
	return storage.GeneratedAsset{}, nil
}

func (idleAssetRunner) Capabilities(context.Context) ([]generatedassets.Capability, error) {
	return nil, nil
}

// The fake runs no hardware: fingerprints decode in software, no playback
// encoder is sensed and capability results are not recorded.
func (idleAssetRunner) FingerprintHardwareReady(context.Context) bool { return false }

func (idleAssetRunner) SensedPlaybackEncoder(context.Context) (generatedassets.Capability, bool, error) {
	return generatedassets.Capability{}, false, nil
}

func (idleAssetRunner) RecordCapabilityResult(string, bool) {}

func TestIdlePresentationPassWaitsUntilWokenOrRecovered(t *testing.T) {
	repository := &presentationListingRepository{}
	service := &Service{repository: repository, generatedAssets: idleAssetRunner{}}
	ctx := context.Background()
	for range 3 {
		if err := service.scheduleMissingPresentationAssets(ctx, true); err != nil {
			t.Fatal(err)
		}
	}
	if repository.listings != 1 {
		t.Fatalf("an idle background loop scanned renditions %d times, want once", repository.listings)
	}
	if err := service.scheduleMissingPresentationAssets(ctx, false); err != nil || repository.listings != 2 {
		t.Fatalf("an explicit recovery did not look again: %d listings, %v", repository.listings, err)
	}
	service.WakePresentationAssets()
	if err := service.scheduleMissingPresentationAssets(ctx, true); err != nil || repository.listings != 3 {
		t.Fatalf("a wake did not let the background loop look again: %d listings, %v", repository.listings, err)
	}
}
