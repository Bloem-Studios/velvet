package storage_test

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// Entity override paths through Claim Resolution: clearing an
// override always clears it, and resolve, set and clear report the same
// candidate count for the same data.

func TestEntityClaimOverridePaths(t *testing.T) {
	runEntityClaimOverridePaths(t, storagetest.Open(t))
}

func runEntityClaimOverridePaths(t *testing.T, database *storage.Database) {
	storage.SetClaimResolutionClockForTest(database, func() time.Time { return claimResolutionNow })
	fixture := newEntityClaimFixture(t, database)
	ctx := fixture.ctx
	expired := claimResolutionNow.AddDate(0, -7, 0)
	setOverride := func(t *testing.T, entity storage.CatalogEntity, field string) (storage.MetadataOverride, storage.MetadataResolution) {
		t.Helper()
		override, resolution, err := database.SetMetadataOverride(ctx, storage.SetMetadataOverrideParams{
			EntityID: entity.ID, Field: field, ValueJSON: json.RawMessage(`"Operator"`), Actor: "operator"})
		if err != nil {
			t.Fatal(err)
		}
		return override, resolution
	}

	t.Run("clearing succeeds when only expired TMDB claims remain", func(t *testing.T) {
		entity := fixture.entity("Expired only")
		fixture.claim(fixture.tmdbPluginProvider("tmdb-expired-only"), entity, "overview", `"Expired"`, 100, 1, expired)
		override, _ := setOverride(t, entity, "overview")

		cleared, err := database.ClearMetadataOverride(ctx, entity.ID, "overview", "operator")
		if err != nil {
			t.Fatalf("clearing an override with no eligible claim failed: %v", err)
		}
		if cleared != nil {
			t.Fatalf("clearing reported a resolved value with no eligible claim: %#v", cleared)
		}
		if resolution, err := database.ResolveMetadataField(ctx, entity.ID, "overview"); !errors.Is(err, storage.ErrMetadataResolutionNotFound) {
			t.Fatalf("the field still resolves after clearing: %#v %v", resolution, err)
		}
		history, err := database.ListMetadataOverrideHistory(ctx, entity.ID, "overview")
		if err != nil || len(history) != 1 || history[0].ID != override.ID || history[0].ClearedAt == nil ||
			history[0].ClearedBy != "operator" {
			t.Fatalf("the override was not cleared: %#v %v", history, err)
		}
		if _, err := database.ClearMetadataOverride(ctx, entity.ID, "overview", "operator"); !errors.Is(err, storage.ErrMetadataOverrideNotFound) {
			t.Fatalf("clearing again should find no active override: %v", err)
		}
	})

	t.Run("clearing succeeds when only the seeded manual claim exists", func(t *testing.T) {
		entity := fixture.entity("Manual only clear")
		setOverride(t, entity, "name")
		cleared, err := database.ClearMetadataOverride(ctx, entity.ID, "name", "operator")
		if err != nil || cleared != nil {
			t.Fatalf("clearing an override over a manual claim: %#v %v", cleared, err)
		}
		if resolution, err := database.ResolveMetadataField(ctx, entity.ID, "name"); !errors.Is(err, storage.ErrMetadataResolutionNotFound) {
			t.Fatalf("the manual claim resolved after clearing: %#v %v", resolution, err)
		}
	})

	t.Run("resolve, set and clear report the same candidate count", func(t *testing.T) {
		alpha, beta := fixture.provider("count-alpha"), fixture.provider("count-beta")
		entity := fixture.entity("Counts")
		fixture.claim(alpha, entity, "name", `"Alpha"`, 50, 0.5, claimResolutionNow.Add(-time.Hour))
		fixture.claim(beta, entity, "name", `"Beta"`, 40, 0.5, claimResolutionNow.Add(-time.Hour))
		fixture.claim(fixture.tmdbAdapterProvider("count-tmdb"), entity, "name", `"Expired"`, 100, 1, expired)
		const eligible = 2

		before := fixture.resolve(entity, "name")
		_, set := setOverride(t, entity, "name")
		during := fixture.resolve(entity, "name")
		cleared, err := database.ClearMetadataOverride(ctx, entity.ID, "name", "operator")
		if err != nil || cleared == nil {
			t.Fatalf("clear: %#v %v", cleared, err)
		}
		after := fixture.resolve(entity, "name")
		for label, count := range map[string]int64{"resolve before": before.CandidateCount, "set": set.CandidateCount,
			"resolve with override": during.CandidateCount, "clear": cleared.CandidateCount,
			"resolve after": after.CandidateCount} {
			if count != eligible {
				t.Errorf("%s reported %d candidates; want %d eligible provider claims", label, count, eligible)
			}
		}
	})
}
