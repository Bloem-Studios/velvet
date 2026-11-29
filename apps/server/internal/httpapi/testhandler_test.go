package httpapi

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/assetstore"
	"github.com/Velvet-Project/velvet-server/internal/catalogread"
	"github.com/Velvet-Project/velvet-server/internal/extensions"
	"github.com/Velvet-Project/velvet-server/internal/filelifecycle"
	"github.com/Velvet-Project/velvet-server/internal/playback"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// NewTestHandler builds a handler from CompleteTestDependencies(t, deps).
func NewTestHandler(t testing.TB, deps Dependencies) *Handler {
	t.Helper()
	handler, err := New(CompleteTestDependencies(t, deps))
	if err != nil {
		t.Fatalf("build test handler: %v", err)
	}
	return handler
}

// CompleteTestDependencies fills every required dependency the test left out:
//
//   - Identity resolves nobody, so protected routes answer 401.
//   - Audit refuses every write, so administrative commands fail closed.
//   - ClientPolicies applies the deployment's default policy.
//   - ManagedAssets is a local store over GeneratedAssetRoot.
//   - PlaybackStartup is an empty tracker.
//
// Any other port the test did not supply panics when a request reaches it,
// naming the missing dependency in the stack.
func CompleteTestDependencies(t testing.TB, deps Dependencies) Dependencies {
	t.Helper()
	if deps.Identity == nil {
		deps.Identity = anonymousIdentity{}
	}
	if deps.Audit == nil {
		deps.Audit = refusingAudit{}
	}
	if deps.ClientPolicies == nil {
		deps.ClientPolicies = defaultClientPolicies{}
	}
	if deps.InspectionNotifier == nil {
		deps.InspectionNotifier = func() {}
	}
	if deps.LibrarySourceRemoved == nil {
		deps.LibrarySourceRemoved = func(string) {}
	}
	if deps.FileLifecycle == nil {
		service, err := filelifecycle.New(nil, filelifecycle.Config{})
		if err != nil {
			t.Fatalf("test file lifecycle: %v", err)
		}
		deps.FileLifecycle = service
	}
	if deps.Catalog == nil {
		deps.Catalog = catalogread.New(nil)
	}
	if deps.ManagedAssets == nil {
		store, err := assetstore.New(context.Background(), deps.GeneratedAssetRoot, assetstore.Config{})
		if err != nil {
			t.Fatalf("test managed assets: %v", err)
		}
		deps.ManagedAssets = store
	}
	if deps.PlaybackStartup == nil {
		deps.PlaybackStartup = playback.NewStartupTracker()
	}
	setDefault(&deps.Libraries, unconfiguredLibraries{})
	setDefault(&deps.LibrarySources, unconfiguredLibrarySources{})
	setDefault(&deps.LibraryScans, unconfiguredLibraryScans{})
	setDefault(&deps.Scenes, unconfiguredScenes{})
	setDefault(&deps.TimedActions, unconfiguredTimedActions{})
	setDefault(&deps.Discovery, unconfiguredDiscovery{})
	setDefault(&deps.Entities, unconfiguredEntities{})
	setDefault(&deps.AccountScope, unconfiguredAccountScope{})
	setDefault(&deps.ImageGalleries, unconfiguredImageGalleries{})
	setDefault(&deps.Artwork, unconfiguredArtwork{})
	setDefault(&deps.StashImports, unconfiguredStashImports{})
	setDefault(&deps.Metadata, unconfiguredMetadata{})
	setDefault(&deps.StudioRefreshes, unconfiguredStudioRefreshes{})
	setDefault(&deps.MatchReview, unconfiguredMatchReview{})
	setDefault(&deps.MatchEvidence, unconfiguredMatchEvidence{})
	setDefault(&deps.LibraryRefreshes, unconfiguredLibraryRefreshes{})
	setDefault(&deps.MetadataSetup, unconfiguredMetadataSetup{})
	setDefault(&deps.Dedupe, unconfiguredDedupe{})
	setDefault(&deps.DedupeDiscovery, unconfiguredDedupeDiscovery{})
	setDefault(&deps.Jobs, unconfiguredJobs{})
	setDefault(&deps.JobRecords, unconfiguredJobRecords{})
	setDefault(&deps.Assisted, unconfiguredAssisted{})
	setDefault(&deps.PlaybackPlanner, unconfiguredPlaybackPlanner{})
	setDefault(&deps.PlaybackSessions, unconfiguredPlaybackSessions{})
	setDefault(&deps.PerformanceJourneys, unconfiguredPerformanceJourneys{})
	setDefault(&deps.PluginCatalog, unconfiguredPluginCatalog{})
	setDefault(&deps.ExtensionProposals, unconfiguredExtensionProposals{})
	return deps
}

func setDefault[T any](field *T, fallback any) {
	if any(*field) == nil {
		*field = fallback.(T)
	}
}

type anonymousIdentity struct{}

func (anonymousIdentity) ResolveIdentity(*http.Request) (Principal, error) {
	return Principal{}, ErrUnauthenticated
}

type refusingAudit struct{}

var errTestAuditUnavailable = errors.New("audit storage is not configured in this test")

func (refusingAudit) RecordAuthorizationAuditEvent(context.Context,
	storage.RecordAuthorizationAuditEventParams) (storage.AuthorizationAuditEvent, error) {
	return storage.AuthorizationAuditEvent{}, errTestAuditUnavailable
}

func (refusingAudit) ListAuthorizationAuditEvents(context.Context, int) ([]storage.AuthorizationAuditEvent, error) {
	return nil, errTestAuditUnavailable
}

type defaultClientPolicies struct{ unconfiguredClientPolicies }

func (defaultClientPolicies) ResolveClientPolicy(_ context.Context,
	policyContext storage.ClientPolicyContext) (storage.EffectiveClientPolicy, error) {
	return storage.DefaultClientPolicy(policyContext.Environment, time.Now()), nil
}

func (defaultClientPolicies) AuthorizeClientDownload(context.Context, string, string, string, string, int64,
	storage.EffectiveClientPolicy) error {
	return nil
}

// Each unconfigured port embeds its nil interface: the method a request
// reaches panics and names the dependency the test did not supply.
type (
	unconfiguredClientPolicies      struct{ ClientPolicyStore }
	unconfiguredLibraries           struct{ LibraryStore }
	unconfiguredLibrarySources      struct{ LibrarySourceStore }
	unconfiguredLibraryScans        struct{ LibraryScanService }
	unconfiguredScenes              struct{ CanonicalSceneStore }
	unconfiguredTimedActions        struct{ TimedActionStore }
	unconfiguredDiscovery           struct{ CatalogDiscoveryStore }
	unconfiguredEntities            struct{ CatalogEntityStore }
	unconfiguredAccountScope        struct{ AccountScopeStore }
	unconfiguredImageGalleries      struct{ ImageGalleryStore }
	unconfiguredArtwork             struct{ ArtworkStore }
	unconfiguredStashImports        struct{ StashImportService }
	unconfiguredMetadata            struct{ MetadataStore }
	unconfiguredStudioRefreshes     struct{ StudioRefreshService }
	unconfiguredMatchReview         struct{ MatchReviewService }
	unconfiguredMatchEvidence       struct{ MatchEvidenceService }
	unconfiguredLibraryRefreshes    struct{ LibraryRefreshService }
	unconfiguredMetadataSetup       struct{ MetadataSetupService }
	unconfiguredDedupe              struct{ DedupeStore }
	unconfiguredDedupeDiscovery     struct{ DedupeDiscoveryService }
	unconfiguredJobs                struct{ JobService }
	unconfiguredJobRecords          struct{ JobRecordStore }
	unconfiguredAssisted            struct{ AssistedService }
	unconfiguredPlaybackPlanner     struct{ PlaybackPlanner }
	unconfiguredPlaybackSessions    struct{ PlaybackSessionStore }
	unconfiguredPerformanceJourneys struct{ PerformanceJourneyStore }
	unconfiguredPluginCatalog       struct{ PluginCatalog }
	unconfiguredExtensionProposals  struct{ ExtensionProposalStore }
)

// PluginStatus reports no readiness, so a test that lists plugin-backed
// providers without a setup service sees them as not installed.
func (unconfiguredMetadataSetup) PluginStatus(context.Context,
	storage.MetadataProvider) (*extensions.MetadataProviderPlugin, error) {
	return nil, nil
}
