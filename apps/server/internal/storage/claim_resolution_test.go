package storage_test

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
	"github.com/Velvet-Project/velvet-server/internal/testsupport/storagetest"
)

// Entity claim resolution characterization. These tests pin what
// ResolveMetadataField, SetMetadataOverride, ClearMetadataOverride and
// ListMetadataClaims return today, so the Claim Resolution module can take
// over every entity path without changing a resolved value, explanation or
// candidate count.

func TestEntityClaimResolutionCharacterization(t *testing.T) {
	runEntityClaimResolutionCharacterization(t, storagetest.Open(t))
}

type entityClaimFixture struct {
	t        *testing.T
	ctx      context.Context
	database *storage.Database
	library  storage.Library
}

func newEntityClaimFixture(t *testing.T, database *storage.Database) entityClaimFixture {
	t.Helper()
	ctx := context.Background()
	library, err := database.CreateLibrary(ctx, storage.CreateLibraryParams{
		Name: "Claim resolution " + strconv.FormatInt(time.Now().UnixNano(), 10)})
	if err != nil {
		t.Fatal(err)
	}
	return entityClaimFixture{t: t, ctx: ctx, database: database, library: library}
}

func (fixture entityClaimFixture) entity(name string) storage.CatalogEntity {
	fixture.t.Helper()
	entity, err := fixture.database.CreateCatalogEntity(fixture.ctx, storage.CreateCatalogEntityParams{
		LibraryID: fixture.library.ID, Kind: storage.CatalogEntityPerformer, Name: name})
	if err != nil {
		fixture.t.Fatal(err)
	}
	return entity
}

func (fixture entityClaimFixture) provider(key string) storage.MetadataProvider {
	fixture.t.Helper()
	provider, err := fixture.database.CreateMetadataProvider(fixture.ctx, storage.CreateMetadataProviderParams{
		LibraryID: fixture.library.ID, Key: key, Name: key, Version: "1", AllowedFields: []string{"name", "overview"}})
	if err != nil {
		fixture.t.Fatal(err)
	}
	return provider
}

func (fixture entityClaimFixture) tmdbAdapterProvider(key string) storage.MetadataProvider {
	fixture.t.Helper()
	accepted := time.Now().UTC()
	provider, err := fixture.database.CreateMetadataProvider(fixture.ctx, storage.CreateMetadataProviderParams{
		LibraryID: fixture.library.ID, Key: key, Name: "TMDB", Version: "v3",
		Adapter: storage.MetadataProviderAdapterTMDB, ContentProfile: storage.MetadataContentProfileGeneral,
		Endpoint: "https://api.themoviedb.org/3", SecretReference: "VELVET_METADATA_TMDB_TOKEN",
		AllowedFields: []string{"external_alias", "name", "overview"}, RequestBudget: 20, TermsAcceptedAt: &accepted})
	if err != nil {
		fixture.t.Fatal(err)
	}
	return provider
}

func (fixture entityClaimFixture) tmdbPluginProvider(key string) storage.MetadataProvider {
	fixture.t.Helper()
	accepted := time.Now().UTC()
	provider, err := fixture.database.CreateMetadataProvider(fixture.ctx, storage.CreateMetadataProviderParams{
		LibraryID: fixture.library.ID, Key: key, Name: "TMDB plugin", Version: "1",
		Adapter: storage.MetadataProviderAdapterPlugin, PluginID: storage.MetadataTMDBPluginID,
		ContentProfile: storage.MetadataContentProfileGeneral, TermsAcceptedAt: &accepted,
		AllowedFields: []string{"external_alias", "name", "overview"}})
	if err != nil {
		fixture.t.Fatal(err)
	}
	return provider
}

func (fixture entityClaimFixture) claim(provider storage.MetadataProvider, entity storage.CatalogEntity, field, value string,
	authority int64, confidence float64, observed time.Time) {
	fixture.t.Helper()
	if _, err := fixture.database.AccumulateMetadataClaims(fixture.ctx, provider.ID, entity.ID, []storage.ProviderMetadataClaim{{
		Field: field, ValueJSON: json.RawMessage(value), EvidenceJSON: json.RawMessage(`{}`),
		Confidence: confidence, Authority: authority, ObservedAt: observed,
	}}); err != nil {
		fixture.t.Fatalf("accumulate %s claim %s: %v", provider.Key, value, err)
	}
}

func (fixture entityClaimFixture) resolve(entity storage.CatalogEntity, field string) storage.MetadataResolution {
	fixture.t.Helper()
	resolution, err := fixture.database.ResolveMetadataField(fixture.ctx, entity.ID, field)
	if err != nil {
		fixture.t.Fatalf("resolve %s: %v", field, err)
	}
	return resolution
}

func expectClaimResolution(t *testing.T, label string, resolution storage.MetadataResolution, value, providerKey, reason string,
	candidates int64) {
	t.Helper()
	if string(resolution.ValueJSON) != value || resolution.Source != storage.MetadataResolutionClaim ||
		resolution.ProviderKey != providerKey || resolution.Reason != reason || resolution.CandidateCount != candidates ||
		resolution.ClaimID == nil || resolution.OverrideID != nil {
		t.Fatalf("%s: got value=%s source=%s provider=%s reason=%q candidates=%d claim=%v override=%v; want value=%s provider=%s reason=%q candidates=%d",
			label, resolution.ValueJSON, resolution.Source, resolution.ProviderKey, resolution.Reason, resolution.CandidateCount,
			resolution.ClaimID, resolution.OverrideID, value, providerKey, reason, candidates)
	}
}

// claimResolutionNow is the fixed clock the characterization resolves at. The
// last day of August has no six-month-earlier day in February, which pins
// calendar-month arithmetic, clamped to the shorter month, rather than a fixed
// duration.
var claimResolutionNow = time.Date(2026, 8, 31, 12, 0, 0, 0, time.UTC)

func runEntityClaimResolutionCharacterization(t *testing.T, database *storage.Database) {
	storage.SetClaimResolutionClockForTest(database, func() time.Time { return claimResolutionNow })
	fixture := newEntityClaimFixture(t, database)
	ctx := fixture.ctx
	alpha, beta, gamma := fixture.provider("alpha"), fixture.provider("beta"), fixture.provider("gamma")
	base := claimResolutionNow.Add(-24 * time.Hour)

	t.Run("single claim", func(t *testing.T) {
		entity := fixture.entity("Single")
		fixture.claim(alpha, entity, "name", `"Only"`, 10, 0.1, base)
		expectClaimResolution(t, "single", fixture.resolve(entity, "name"), `"Only"`, "alpha", "only provider claim", 1)
	})

	t.Run("authority beats confidence and recency", func(t *testing.T) {
		entity := fixture.entity("Authority")
		fixture.claim(alpha, entity, "name", `"High authority"`, 60, 0.2, base)
		fixture.claim(beta, entity, "name", `"Confident and newer"`, 50, 1, base.Add(time.Hour))
		fixture.claim(gamma, entity, "name", `"Lowest"`, 10, 1, base.Add(2*time.Hour))
		resolution := fixture.resolve(entity, "name")
		expectClaimResolution(t, "authority", resolution, `"High authority"`, "alpha", "highest authority", 3)
		if resolution.Authority != 60 || resolution.Confidence != 0.2 || !resolution.ObservedAt.Equal(base) ||
			resolution.ProviderVersion != "1" {
			t.Fatalf("winner details changed: %#v", resolution)
		}
	})

	t.Run("confidence breaks an authority tie", func(t *testing.T) {
		entity := fixture.entity("Confidence")
		fixture.claim(alpha, entity, "name", `"Less confident newer"`, 40, 0.5, base.Add(time.Hour))
		fixture.claim(beta, entity, "name", `"More confident"`, 40, 0.9, base)
		expectClaimResolution(t, "confidence", fixture.resolve(entity, "name"), `"More confident"`, "beta",
			"highest confidence among equal-authority claims", 2)
	})

	t.Run("observation time breaks an authority and confidence tie", func(t *testing.T) {
		entity := fixture.entity("Recency")
		fixture.claim(alpha, entity, "name", `"Older"`, 40, 0.5, base)
		fixture.claim(beta, entity, "name", `"Newer"`, 40, 0.5, base.Add(time.Minute))
		expectClaimResolution(t, "recency", fixture.resolve(entity, "name"), `"Newer"`, "beta",
			"most recently observed among equal-ranked claims", 2)
	})

	t.Run("claim identifier breaks a full tie", func(t *testing.T) {
		entity := fixture.entity("Identifier")
		fixture.claim(alpha, entity, "name", `"First"`, 40, 0.5, base)
		fixture.claim(beta, entity, "name", `"Second"`, 40, 0.5, base)
		claims, err := database.ListMetadataClaims(ctx, entity.ID, "name")
		if err != nil || len(claims) != 2 {
			t.Fatalf("list tied claims: %#v %v", claims, err)
		}
		lowest := claims[0]
		if claims[1].ID < lowest.ID {
			lowest = claims[1]
		}
		resolution := fixture.resolve(entity, "name")
		expectClaimResolution(t, "identifier", resolution, string(lowest.ValueJSON), lowest.Provider,
			"stable identifier tie-break among equal-ranked claims", 2)
		if *resolution.ClaimID != lowest.ID {
			t.Fatalf("tie-break did not pick the lowest claim id: %s vs %s", *resolution.ClaimID, lowest.ID)
		}
	})

	t.Run("an expired TMDB claim never wins and is not a candidate", func(t *testing.T) {
		adapter, plugin := fixture.tmdbAdapterProvider("tmdb"), fixture.tmdbPluginProvider("tmdb-plugin")
		expired := claimResolutionNow.AddDate(0, -7, 0)
		fresh := claimResolutionNow.AddDate(0, -5, 0)
		entity := fixture.entity("Expiry")
		fixture.claim(adapter, entity, "name", `"Expired adapter"`, 100, 1, expired)
		fixture.claim(plugin, entity, "name", `"Expired plugin"`, 100, 1, expired)
		fixture.claim(alpha, entity, "name", `"Old but non-expiring"`, 5, 0.1, expired.AddDate(-1, 0, 0))
		expectClaimResolution(t, "expired TMDB", fixture.resolve(entity, "name"), `"Old but non-expiring"`, "alpha",
			"only provider claim", 1)

		fixture.claim(plugin, entity, "name", `"Fresh plugin"`, 90, 1, fresh)
		expectClaimResolution(t, "fresh TMDB", fixture.resolve(entity, "name"), `"Fresh plugin"`, "tmdb-plugin",
			"highest authority", 2)

		onlyExpired := fixture.entity("Only expired")
		fixture.claim(adapter, onlyExpired, "overview", `"Expired overview"`, 100, 1, expired)
		if resolution, err := database.ResolveMetadataField(ctx, onlyExpired.ID, "overview"); !errors.Is(err, storage.ErrMetadataResolutionNotFound) {
			t.Fatalf("an entity with only expired TMDB claims resolved: %#v %v", resolution, err)
		}

		// The public claim list still shows every claim, expired or not, in rank order.
		claims, err := database.ListMetadataClaims(ctx, entity.ID, "name")
		if err != nil {
			t.Fatal(err)
		}
		got := []string{}
		for _, claim := range claims {
			got = append(got, string(claim.ValueJSON))
		}
		want := []string{`"Expired adapter"`, `"Expired plugin"`, `"Fresh plugin"`, `"Old but non-expiring"`}
		if len(got) != len(want) || got[2] != want[2] || got[3] != want[3] ||
			!((got[0] == want[0] && got[1] == want[1]) || (got[0] == want[1] && got[1] == want[0])) {
			t.Fatalf("claim list order changed: %v", got)
		}
		if claims[0].ObservedAt.Equal(claims[1].ObservedAt) && claims[0].ID > claims[1].ID {
			t.Fatalf("equal-ranked list claims are not in identifier order: %v", got)
		}
	})

	t.Run("the TMDB expiry boundary follows calendar months on the injected clock", func(t *testing.T) {
		tmdb := fixture.tmdbPluginProvider("tmdb-boundary")
		// On 2026-08-31 no February observation is still eligible: their six
		// months ended with February's last day. Every March observation is,
		// including those a rolled-over 2026-03-03 cutoff used to expire early.
		cutoff := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
		for _, testCase := range []struct {
			label    string
			observed time.Time
			eligible bool
		}{
			{"exactly at the cutoff", cutoff, true},
			{"one second before the cutoff", cutoff.Add(-time.Second), false},
			{"six clamped months before", time.Date(2026, 2, 28, 12, 0, 0, 0, time.UTC), false},
			{"one second after the cutoff", cutoff.Add(time.Second), true},
			{"before the old rolled-over cutoff", time.Date(2026, 3, 3, 11, 59, 59, 0, time.UTC), true},
		} {
			entity := fixture.entity("Boundary " + testCase.label)
			fixture.claim(tmdb, entity, "overview", `"TMDB"`, 100, 1, testCase.observed)
			fixture.claim(alpha, entity, "overview", `"Fallback"`, 1, 0.1, base)
			if testCase.eligible {
				expectClaimResolution(t, testCase.label, fixture.resolve(entity, "overview"), `"TMDB"`, "tmdb-boundary",
					"highest authority", 2)
			} else {
				expectClaimResolution(t, testCase.label, fixture.resolve(entity, "overview"), `"Fallback"`, "alpha",
					"only provider claim", 1)
			}
		}
		// The same clock drives the resolution ClearMetadataOverride returns.
		entity := fixture.entity("Boundary clear")
		fixture.claim(tmdb, entity, "overview", `"Expired"`, 100, 1, cutoff.Add(-time.Second))
		fixture.claim(alpha, entity, "overview", `"Fallback"`, 1, 0.1, base)
		if _, _, err := database.SetMetadataOverride(ctx, storage.SetMetadataOverrideParams{
			EntityID: entity.ID, Field: "overview", ValueJSON: json.RawMessage(`"Operator"`), Actor: "operator"}); err != nil {
			t.Fatal(err)
		}
		cleared, err := database.ClearMetadataOverride(ctx, entity.ID, "overview", "operator")
		if err != nil {
			t.Fatal(err)
		}
		expectClaimResolution(t, "cleared at boundary", *cleared, `"Fallback"`, "alpha", "only provider claim", 1)
	})

	t.Run("an active override wins and clearing it restores claim resolution", func(t *testing.T) {
		entity := fixture.entity("Override")
		fixture.claim(alpha, entity, "name", `"Provider"`, 50, 0.5, base)
		fixture.claim(fixture.tmdbAdapterProvider("tmdb-override"), entity, "name", `"Expired"`, 100, 1,
			claimResolutionNow.AddDate(0, -7, 0))
		override, set, err := database.SetMetadataOverride(ctx, storage.SetMetadataOverrideParams{
			EntityID: entity.ID, Field: "name", ValueJSON: json.RawMessage(`"Operator"`), Actor: "operator"})
		if err != nil {
			t.Fatal(err)
		}
		// Every path counts only eligible provider claims; the expired TMDB
		// claim is not a candidate.
		if set.Source != storage.MetadataResolutionOverride || string(set.ValueJSON) != `"Operator"` ||
			set.Reason != "active user override" || set.CandidateCount != 1 || set.OverrideID == nil ||
			*set.OverrideID != override.ID || set.ClaimID != nil || !set.ObservedAt.Equal(override.CreatedAt) {
			t.Fatalf("set override resolution changed: %#v", set)
		}
		resolved := fixture.resolve(entity, "name")
		if resolved.Source != storage.MetadataResolutionOverride || string(resolved.ValueJSON) != `"Operator"` ||
			resolved.Reason != "active user override" || resolved.CandidateCount != 1 || resolved.OverrideID == nil ||
			*resolved.OverrideID != override.ID || resolved.ClaimID != nil || resolved.ProviderKey != "" ||
			!resolved.ObservedAt.Equal(override.CreatedAt) {
			t.Fatalf("resolved override changed: %#v", resolved)
		}
		cleared, err := database.ClearMetadataOverride(ctx, entity.ID, "name", "operator")
		if err != nil {
			t.Fatal(err)
		}
		expectClaimResolution(t, "cleared", *cleared, `"Provider"`, "alpha", "only provider claim", 1)
		expectClaimResolution(t, "after clear", fixture.resolve(entity, "name"), `"Provider"`, "alpha", "only provider claim", 1)
	})

	t.Run("a manual claim without a provider row is not a resolution candidate", func(t *testing.T) {
		entity := fixture.entity("Manual only")
		if _, _, err := database.SetMetadataOverride(ctx, storage.SetMetadataOverrideParams{
			EntityID: entity.ID, Field: "name", ValueJSON: json.RawMessage(`"Manual"`), Actor: "operator"}); err != nil {
			t.Fatal(err)
		}
		claims, err := database.ListMetadataClaims(ctx, entity.ID, "name")
		if err != nil || len(claims) != 1 || claims[0].Provider != "manual" {
			t.Fatalf("override did not seed a manual claim: %#v %v", claims, err)
		}
		// The manual claim is not a candidate, so the override reports none.
		if resolved := fixture.resolve(entity, "name"); resolved.Source != storage.MetadataResolutionOverride ||
			resolved.CandidateCount != 0 {
			t.Fatalf("override over a manual claim: %#v", resolved)
		}

		fixture.claim(alpha, entity, "name", `"Provider"`, 1, 0.1, base)
		cleared, err := database.ClearMetadataOverride(ctx, entity.ID, "name", "operator")
		if err != nil {
			t.Fatal(err)
		}
		expectClaimResolution(t, "manual excluded", *cleared, `"Provider"`, "alpha", "only provider claim", 1)
	})

	t.Run("unknown fields and entities", func(t *testing.T) {
		entity := fixture.entity("Empty")
		for _, field := range []string{"name", "", "   "} {
			if _, err := database.ResolveMetadataField(ctx, entity.ID, field); !errors.Is(err, storage.ErrMetadataResolutionNotFound) {
				t.Fatalf("resolve %q: %v", field, err)
			}
		}
		if _, err := database.ResolveMetadataField(ctx, "", "name"); !errors.Is(err, storage.ErrMetadataResolutionNotFound) {
			t.Fatalf("resolve without entity: %v", err)
		}
	})
}
