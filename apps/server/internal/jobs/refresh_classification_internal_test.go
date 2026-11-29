package jobs

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	metadataservice "github.com/Velvet-Project/velvet-server/internal/metadata"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// TestScheduledRefreshRequestCarriesItsPurpose pins the typed purpose
// and compatibility actor that each refresh target records in its job.
func TestScheduledRefreshRequestCarriesItsPurpose(t *testing.T) {
	due := time.Date(2026, 11, 6, 12, 30, 15, 123456789, time.UTC)
	repository := &kindRecordingRepository{refreshScheduleRepository: refreshScheduleRepository{
		targets: []storage.MetadataProviderRefreshTarget{
			{ProviderID: "ready", LibraryID: "library", EntityID: "recurring", Purpose: "recurring", EntityKind: "scene", DueAt: due},
			{ProviderID: "ready", LibraryID: "library", EntityID: "interest", Purpose: "interest", EntityKind: "scene", DueAt: due},
			{ProviderID: "ready", LibraryID: "library", EntityID: "discovery", Purpose: "discovery", EntityKind: "scene", DueAt: due},
		}}}
	service := &Service{repository: repository, metadataProvider: &pluginReadinessRunner{ready: map[string]bool{"ready": true}}}
	if err := service.scheduleDueMetadataRefreshes(context.Background()); err != nil {
		t.Fatalf("schedule refreshes: %v", err)
	}
	want := []struct{ actor, purpose string }{
		{"system:metadata-refresh", "recurring"},
		{"system:metadata-refresh", "interest"},
		{"system:stash-migration-discovery", "discovery"},
	}
	if len(repository.requests) != len(want) {
		t.Fatalf("requests = %#v", repository.requests)
	}
	for index, expected := range want {
		if repository.requests[index].Actor != expected.actor || repository.requests[index].Purpose != expected.purpose {
			t.Fatalf("request %d = %#v, want %#v", index, repository.requests[index], expected)
		}
	}
}

func TestScheduledRefreshKeysIdentifyRunsWithinTheStorageLimit(t *testing.T) {
	base := storage.MetadataProviderRefreshTarget{
		ProviderID: "01937bc5-b567-7b2a-8d81-8fbd485079e5",
		EntityID:   "01937bc5-b567-7b2a-8d81-8fbd485079e6",
		DueAt:      time.Date(2026, 11, 6, 12, 30, 15, 123456789, time.UTC),
	}
	keys := map[string]bool{}
	for _, purpose := range []metadataservice.RefreshPurpose{
		metadataservice.RefreshRecurring, metadataservice.RefreshInterest, metadataservice.RefreshDiscovery,
	} {
		targets := []storage.MetadataProviderRefreshTarget{base, base, base, base, base, base, base}
		targets[1].DueAt = base.DueAt.Add(time.Nanosecond)
		targets[2].ProviderID = strings.Repeat("p", 200)
		targets[3].EntityID = strings.Repeat("e", 200)
		targets[4].SceneMatchTransferID = "01937bc5-b567-7b2a-8d81-8fbd485079e7"
		targets[5].SceneMatchTransferID = "01937bc5-b567-7b2a-8d81-8fbd485079e8"
		targets[6].SceneMatchTransferID = strings.Repeat("t", 200)
		for _, target := range targets {
			key := scheduledMetadataRefreshKey(purpose, target)
			if len(key) == 0 || len(key) > storage.MaxJobIdempotencyKeyBytes || keys[key] {
				t.Fatalf("invalid or duplicate %s refresh key %q (%d bytes)", purpose, key, len(key))
			}
			keys[key] = true
			target.DueAt = target.DueAt.In(time.FixedZone("test offset", 3600))
			if scheduledMetadataRefreshKey(purpose, target) != key {
				t.Fatalf("%s refresh key changed for the same due instant", purpose)
			}
		}
	}
}

// conflictingCreateRepository answers every job creation as an older
// server's job under the same key with a different request.
type conflictingCreateRepository struct {
	refreshScheduleRepository
}

func (repository *conflictingCreateRepository) CreateJob(ctx context.Context, params storage.CreateJobParams) (storage.Job, bool, error) {
	_, _, _ = repository.refreshScheduleRepository.CreateJob(ctx, params)
	return storage.Job{}, false, fmt.Errorf("%w: idempotency key belongs to a different request", storage.ErrJobConflict)
}

// TestScheduledRefreshAdvancesPastAJobQueuedBeforeTypedPurpose covers an
// upgrade: a job an older server queued for the same due time, whose
// request has no purpose, must not stall every later scheduling pass.
func TestScheduledRefreshAdvancesPastAJobQueuedBeforeTypedPurpose(t *testing.T) {
	due := time.Now().UTC().Truncate(time.Second)
	repository := &conflictingCreateRepository{refreshScheduleRepository{targets: []storage.MetadataProviderRefreshTarget{
		{ProviderID: "ready", LibraryID: "library", EntityID: "sceneA", Purpose: "recurring", DueAt: due},
		{ProviderID: "ready", LibraryID: "library", EntityID: "sceneB", Purpose: "discovery", DueAt: due},
	}}}
	service := &Service{repository: repository, metadataProvider: &pluginReadinessRunner{ready: map[string]bool{"ready": true}}}
	if err := service.scheduleDueMetadataRefreshes(context.Background()); err != nil {
		t.Fatalf("schedule refreshes: %v", err)
	}
	if len(repository.created) != 2 || len(repository.scheduled) != 2 {
		t.Fatalf("targets did not advance past existing jobs: created=%v scheduled=%v", repository.created, repository.scheduled)
	}
}
