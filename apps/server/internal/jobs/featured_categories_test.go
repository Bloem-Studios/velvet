package jobs_test

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/contentcategory"
	"github.com/Velvet-Project/velvet-server/internal/jobs"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// featuredJobFixture opens a database of the test's own with one library.
func featuredJobFixture(t *testing.T) (*storage.Database, storage.Library) {
	t.Helper()
	ctx := context.Background()
	database := openClassificationDatabase(t)
	library, err := database.CreateLibrary(ctx, storage.CreateLibraryParams{Name: "Featured"})
	if err != nil {
		t.Fatal(err)
	}
	source, err := database.CreateLibrarySource(ctx, storage.CreateLibrarySourceParams{LibraryID: library.ID,
		Name: "Media", Kind: storage.LibrarySourceKindFilesystem, Locator: t.TempDir(), Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := database.CommitObservedFiles(ctx, []storage.ObservedFile{{LibraryID: library.ID, SourceID: source.ID,
		RelativePath: "scene.mp4", SHA256: strings.Repeat("c", 64), Size: 1, ModifiedAt: now, ObservedAt: now}}); err != nil {
		t.Fatal(err)
	}
	locations, _ := database.ListFileLocations(ctx, library.ID)
	tag, err := database.CreateCatalogEntity(ctx, storage.CreateCatalogEntityParams{LibraryID: library.ID,
		Kind: storage.CatalogEntityTag, Name: "Massage"})
	if err != nil {
		t.Fatal(err)
	}
	for _, studioName := range []string{"North", "South"} {
		graph, err := database.CreateCanonicalSceneGraph(ctx, storage.CreateCanonicalSceneGraphParams{LibraryID: library.ID,
			Title: studioName, Editions: []storage.CreateEditionParams{{Name: "Original", Presentations: []storage.CreatePresentationParams{{
				Kind: "flat", Projection: "rectilinear", StereoLayout: "mono", EyeOrder: "not_applicable", FlatViewMode: "native",
				Renditions: []storage.CreateRenditionParams{{BlobID: locations[0].BlobID, Label: "Original", DurationMS: 60_000}}}}}}})
		if err != nil {
			t.Fatal(err)
		}
		studio, err := database.CreateCatalogEntity(ctx, storage.CreateCatalogEntityParams{LibraryID: library.ID,
			Kind: storage.CatalogEntityStudio, Name: studioName})
		if err != nil {
			t.Fatal(err)
		}
		if err := database.SetSceneCatalogEntities(ctx, graph.Scene.ID, storage.CatalogEntityTag, []string{tag.ID}); err != nil {
			t.Fatal(err)
		}
		if err := database.SetSceneCatalogEntities(ctx, graph.Scene.ID, storage.CatalogEntityStudio, []string{studio.ID}); err != nil {
			t.Fatal(err)
		}
	}
	return database, library
}

func waitForRefreshes(t *testing.T, service *jobs.Service, want int, within time.Duration) {
	t.Helper()
	deadline := time.Now().Add(within)
	for service.FeaturedCategoryRefreshes() < want && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := service.FeaturedCategoryRefreshes(); got != want {
		t.Fatalf("recalculations = %d, want %d", got, want)
	}
}

// The recovery pass starts one library's recalculation per pass (a restart
// never scans every library at once), the run stores the result the featured
// read serves, records no operational job, and a library just calculated is
// not started again.
func TestRecoveryStartsOneFeaturedCategoriesRecalculationPerPass(t *testing.T) {
	ctx := context.Background()
	database, library := featuredJobFixture(t)
	libraries, err := database.ListLibraries(ctx)
	if err != nil || len(libraries) < 2 {
		t.Fatalf("libraries = %d %v", len(libraries), err)
	}
	service, err := jobs.New(database)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	if err := service.Recover(ctx); err != nil {
		t.Fatalf("recover: %v", err)
	}
	waitForRefreshes(t, service, 1, 3*time.Second)
	// The next pass is seconds away: nothing else started meanwhile.
	time.Sleep(200 * time.Millisecond)
	if got := service.FeaturedCategoryRefreshes(); got != 1 {
		t.Fatalf("one pass started %d recalculations", got)
	}
	if _, err := service.StartFeaturedCategoryRefresh(ctx, library.ID); err != nil {
		t.Fatal(err)
	}
	waitForRefreshes(t, service, 2, 3*time.Second)
	list, err := database.ListFeaturedCategories(ctx, library.ID, contentcategory.All)
	if err != nil || list.ComputedAt == nil || len(list.Items) != 1 || list.Items[0].Name != "Massage" ||
		list.Items[0].SceneCount != 2 || list.Items[0].StudioCount != 2 {
		t.Fatalf("featured after the recalculation = %+v, %v", list, err)
	}
	if recorded, err := database.ListJobs(ctx, storage.ListJobsParams{LibraryID: library.ID, Limit: 10}); err != nil ||
		len(recorded) != 0 {
		t.Fatalf("operational jobs = %d, %v", len(recorded), err)
	}
	status, err := database.GetFeaturedCategoryStatus(ctx, library.ID)
	if err != nil || status.Running || status.LastOutcome != "succeeded" || status.LastError != "" {
		t.Fatalf("status = %+v %v", status, err)
	}
}

// The recalculation defers while playback streams, but without holding the
// slot, takes no processing permit, and does nothing while another server
// holds the library's lease.
func TestFeaturedCategoriesRecalculationDefersForPlaybackAndTheLease(t *testing.T) {
	ctx := context.Background()
	database, library := featuredJobFixture(t)
	service, err := jobs.New(database)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	service.SetFeaturedCategoryTiming(jobs.FeaturedCategoryTiming{MaxDeferral: time.Hour, Retry: 20 * time.Millisecond})
	var streaming atomic.Bool
	streaming.Store(true)
	service.SetPHashBackfill(1, 0, streaming.Load)
	// A processing pause holds media work, not this database read.
	if err := database.SetProcessingPolicy(ctx, storage.ProcessingPolicy{Paused: true, Mode: "standard"}); err != nil {
		t.Fatal(err)
	}
	// Playback streams: the library is queued, not started.
	if started, err := service.StartFeaturedCategoryRefresh(ctx, library.ID); err != nil || started {
		t.Fatalf("start while streaming = %v %v", started, err)
	}
	// A second request for a queued library does not queue it twice.
	if started, _ := service.StartFeaturedCategoryRefresh(ctx, library.ID); started {
		t.Fatal("a second recalculation started")
	}
	time.Sleep(150 * time.Millisecond)
	if got := service.FeaturedCategoryRefreshes(); got != 0 {
		t.Fatalf("recalculated while playback streams: %d", got)
	}
	streaming.Store(false)
	waitForRefreshes(t, service, 1, 3*time.Second)
	time.Sleep(150 * time.Millisecond)
	if got := service.FeaturedCategoryRefreshes(); got != 1 {
		t.Fatalf("a library queued twice ran %d times", got)
	}

	// Another server holds the lease: this server's run ends without
	// recalculating, and the other's lease is untouched.
	if _, ok, err := database.ClaimFeaturedCategoryRun(ctx, library.ID, "another-server", time.Minute); err != nil || !ok {
		t.Fatalf("other server's claim = %v %v", ok, err)
	}
	if started, _ := service.StartFeaturedCategoryRefresh(ctx, library.ID); !started {
		t.Fatal("the run did not start")
	}
	time.Sleep(200 * time.Millisecond)
	if got := service.FeaturedCategoryRefreshes(); got != 1 {
		t.Fatalf("recalculated under another server's lease: %d", got)
	}
	status, err := database.GetFeaturedCategoryStatus(ctx, library.ID)
	if err != nil || !status.Running {
		t.Fatalf("the other server's lease = %+v %v", status, err)
	}
}

// Continuous playback cannot starve the page: past the longest deferral each
// queued library runs, one after another.
func TestContinuousPlaybackCannotStarveFeaturedCategories(t *testing.T) {
	ctx := context.Background()
	database, library := featuredJobFixture(t)
	other, err := database.CreateLibrary(ctx, storage.CreateLibraryParams{Name: "Other"})
	if err != nil {
		t.Fatal(err)
	}
	service, err := jobs.New(database)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	service.SetFeaturedCategoryTiming(jobs.FeaturedCategoryTiming{MaxDeferral: 200 * time.Millisecond,
		Retry: 20 * time.Millisecond, BusyPause: 10 * time.Millisecond})
	service.SetPHashBackfill(1, 0, func() bool { return true })
	for _, libraryID := range []string{library.ID, other.ID} {
		if started, err := service.StartFeaturedCategoryRefresh(ctx, libraryID); err != nil || started {
			t.Fatalf("start while streaming = %v %v", started, err)
		}
	}
	waitForRefreshes(t, service, 2, 3*time.Second)
	list, err := database.ListFeaturedCategories(ctx, library.ID, contentcategory.All)
	if err != nil || list.ComputedAt == nil || len(list.Items) != 1 {
		t.Fatalf("featured after the deferral = %+v, %v", list, err)
	}
}

// blockingFeaturedRepository holds a recalculation until it is released, to
// observe what happens while a run is going. With after set it holds the run
// once its result is written, as a run's last moments.
type blockingFeaturedRepository struct {
	*storage.Database
	entered chan struct{}
	release chan struct{}
	after   bool
	// renewed, when set, receives each lease renewal's result.
	renewed chan error
}

func (repository *blockingFeaturedRepository) RenewFeaturedCategoryRun(ctx context.Context, libraryID string,
	claim storage.FeaturedCategoryLease, lease time.Duration) error {
	err := repository.Database.RenewFeaturedCategoryRun(ctx, libraryID, claim, lease)
	if repository.renewed != nil {
		repository.renewed <- err
	}
	return err
}

func (repository *blockingFeaturedRepository) RefreshFeaturedCategories(ctx context.Context, libraryID string,
	claim storage.FeaturedCategoryLease, pace storage.FeaturedCategoryPace) error {
	if repository.after {
		if err := repository.Database.RefreshFeaturedCategories(ctx, libraryID, claim, pace); err != nil {
			return err
		}
	}
	select {
	case repository.entered <- struct{}{}:
	default:
	}
	select {
	case <-repository.release:
	case <-ctx.Done():
		return ctx.Err()
	}
	if repository.after {
		return nil
	}
	return repository.Database.RefreshFeaturedCategories(ctx, libraryID, claim, pace)
}

func newBlockingFeaturedService(t *testing.T) (*blockingFeaturedRepository, storage.Library, *jobs.Service) {
	t.Helper()
	database, library := featuredJobFixture(t)
	repository := &blockingFeaturedRepository{Database: database, entered: make(chan struct{}, 1),
		release: make(chan struct{})}
	service, err := jobs.New(repository)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	return repository, library, service
}

func waitEntered(t *testing.T, repository *blockingFeaturedRepository) {
	t.Helper()
	select {
	case <-repository.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("the recalculation did not start")
	}
}

// A curation saved while that library's run goes queues one more pass: the
// run read the older curation.
func TestFeaturedCategoriesSaveDuringARunQueuesAnotherPass(t *testing.T) {
	ctx := context.Background()
	repository, library, service := newBlockingFeaturedService(t)
	if started, err := service.StartFeaturedCategoryRefresh(ctx, library.ID); err != nil || !started {
		t.Fatalf("start = %v %v", started, err)
	}
	waitEntered(t, repository)
	if started, _ := service.StartFeaturedCategoryRefresh(ctx, library.ID); started {
		t.Fatal("a second run started beside the first")
	}
	close(repository.release)
	waitForRefreshes(t, service, 2, 3*time.Second)
}

// A run renews its lease every third of it while it goes, each renewal
// succeeds, another server cannot take the library meanwhile, renewal stops
// with the run, and the run still publishes. Renewals are driven by hand: the
// storage test proves a renewal extends the lease by the database's clock, and
// a short real lease raced that clock under load.
func TestFeaturedCategoriesRunRenewsItsLease(t *testing.T) {
	ctx := context.Background()
	repository, library, service := newBlockingFeaturedService(t)
	repository.renewed = make(chan error)
	const lease = time.Minute
	service.SetFeaturedCategoryTiming(jobs.FeaturedCategoryTiming{Lease: lease})
	armed := make(chan time.Duration, 1)
	ticks := make(chan time.Time)
	stopped := make(chan struct{})
	service.SetFeaturedLeaseRenewalForTest(func(every time.Duration) (<-chan time.Time, func()) {
		armed <- every
		return ticks, func() { close(stopped) }
	})
	if started, err := service.StartFeaturedCategoryRefresh(ctx, library.ID); err != nil || !started {
		t.Fatalf("start = %v %v", started, err)
	}
	waitEntered(t, repository)
	if every := <-armed; every != lease/3 {
		t.Fatalf("the run renews every %v, want every third of its %v lease", every, lease)
	}
	for renewal := range 3 {
		ticks <- time.Now()
		if err := <-repository.renewed; err != nil {
			t.Fatalf("renewal %d: %v", renewal+1, err)
		}
		if _, ok, err := repository.ClaimFeaturedCategoryRun(ctx, library.ID, "another-server", time.Minute); err != nil || ok {
			t.Fatalf("another server took a running library's lease: %v %v", ok, err)
		}
	}
	close(repository.release)
	waitForRefreshes(t, service, 1, 3*time.Second)
	select {
	case <-stopped:
	case <-time.After(3 * time.Second):
		t.Fatal("the lease renewal outlived the run")
	}
	status, err := repository.GetFeaturedCategoryStatus(ctx, library.ID)
	if err != nil || status.Running || status.LastOutcome != "succeeded" || status.ComputedAt == nil {
		t.Fatalf("status after a renewed run = %+v %v", status, err)
	}
}

// A run forced past the longest deferral is paced: while playback streams it
// waits between read pages (here, between content types) instead of reading
// at full speed, and it still finishes.
func TestFeaturedCategoriesForcedRunIsPacedWhilePlaybackStreams(t *testing.T) {
	ctx := context.Background()
	database, library := featuredJobFixture(t)
	service, err := jobs.New(database)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	const pause = 150 * time.Millisecond
	service.SetFeaturedCategoryTiming(jobs.FeaturedCategoryTiming{MaxDeferral: time.Millisecond,
		Retry: 5 * time.Millisecond, BusyPause: pause})
	service.SetPHashBackfill(1, 0, func() bool { return true })
	started := time.Now()
	if _, err := service.StartFeaturedCategoryRefresh(ctx, library.ID); err != nil {
		t.Fatal(err)
	}
	waitForRefreshes(t, service, 1, 5*time.Second)
	// Three pauses at least: between the four content types.
	if elapsed := time.Since(started); elapsed < 3*pause {
		t.Fatalf("a forced run during playback took %v, want it paced (at least %v)", elapsed, 3*pause)
	}
}

// dueBlockingRepository holds the first due check for one library, so a save
// can arrive while the recovery pass asks storage.
type dueBlockingRepository struct {
	*storage.Database
	libraryID string
	entered   chan struct{}
	release   chan struct{}
	held      atomic.Bool
}

func (repository *dueBlockingRepository) FeaturedCategoryRefreshDue(ctx context.Context, libraryID string,
	now time.Time) (bool, error) {
	if libraryID != repository.libraryID {
		return false, nil
	}
	if repository.held.CompareAndSwap(false, true) {
		repository.entered <- struct{}{}
		<-repository.release
		return true, nil
	}
	return repository.Database.FeaturedCategoryRefreshDue(ctx, libraryID, now)
}

// A save that queues a library while the recovery pass is asking whether it
// is due does not leave it queued twice.
func TestFeaturedCategoriesRecoveryRacingASaveQueuesOnce(t *testing.T) {
	ctx := context.Background()
	database, library := featuredJobFixture(t)
	repository := &dueBlockingRepository{Database: database, libraryID: library.ID,
		entered: make(chan struct{}), release: make(chan struct{})}
	service, err := jobs.New(repository)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	service.SetFeaturedCategoryTiming(jobs.FeaturedCategoryTiming{MaxDeferral: time.Hour, Retry: 10 * time.Millisecond})
	var streaming atomic.Bool
	streaming.Store(true)
	service.SetPHashBackfill(1, 0, streaming.Load)
	recovered := make(chan error, 1)
	go func() { recovered <- service.Recover(ctx) }()
	select {
	case <-repository.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the recovery pass did not ask whether the library is due")
	}
	if started, _ := service.StartFeaturedCategoryRefresh(ctx, library.ID); started {
		t.Fatal("a run started while playback streams")
	}
	close(repository.release)
	if err := <-recovered; err != nil {
		t.Fatal(err)
	}
	streaming.Store(false)
	waitForRefreshes(t, service, 1, 3*time.Second)
	time.Sleep(300 * time.Millisecond)
	if got := service.FeaturedCategoryRefreshes(); got != 1 {
		t.Fatalf("a library queued by both ran %d times", got)
	}
}

// A curation saved on another server while this one runs (the other server
// could not take the lease) makes this one run once more after it finishes.
func TestFeaturedCategoriesSaveOnAnotherServerRerunsAfterTheRun(t *testing.T) {
	ctx := context.Background()
	repository, library, service := newBlockingFeaturedService(t)
	repository.after = true
	if started, err := service.StartFeaturedCategoryRefresh(ctx, library.ID); err != nil || !started {
		t.Fatalf("start = %v %v", started, err)
	}
	waitEntered(t, repository)
	if _, err := repository.SetFeaturedCategoryCuration(ctx, library.ID,
		storage.FeaturedCategoryCuration{Limit: 30, OverlapThreshold: 0.9}); err != nil {
		t.Fatal(err)
	}
	close(repository.release)
	waitForRefreshes(t, service, 2, 3*time.Second)
	due, err := repository.FeaturedCategoryRefreshDue(ctx, library.ID, time.Now())
	if err != nil || due {
		t.Fatalf("still due after the rerun: %v %v", due, err)
	}
	time.Sleep(200 * time.Millisecond)
	if got := service.FeaturedCategoryRefreshes(); got != 2 {
		t.Fatalf("recalculations = %d, want exactly one rerun", got)
	}
}
