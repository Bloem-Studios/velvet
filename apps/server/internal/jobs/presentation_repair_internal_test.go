package jobs

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/generatedassets"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// completingAssetRunner finishes every generated asset job at once.
type completingAssetRunner struct{ database *storage.Database }

func (runner completingAssetRunner) Run(ctx context.Context, assetID, jobID string) (storage.GeneratedAsset, error) {
	if _, err := runner.database.ClaimGeneratedAsset(ctx, assetID, jobID); err != nil {
		return storage.GeneratedAsset{}, err
	}
	if err := runner.database.StartGeneratedAssetAttempt(ctx, assetID, jobID, "test", "test:software"); err != nil {
		return storage.GeneratedAsset{}, err
	}
	return runner.database.CompleteGeneratedAsset(ctx, assetID, jobID, assetID+".bin", strings.Repeat("a", 64), 1)
}

func (completingAssetRunner) Capabilities(context.Context) ([]generatedassets.Capability, error) {
	return []generatedassets.Capability{}, nil
}

func (completingAssetRunner) FingerprintHardwareReady(context.Context) bool { return false }

func (completingAssetRunner) SensedPlaybackEncoder(context.Context) (generatedassets.Capability, bool, error) {
	return generatedassets.Capability{}, false, nil
}

func (completingAssetRunner) RecordCapabilityResult(string, bool) {}

// presentationPageRecorder counts presentation pages and records the order
// presentation assets are requested in. With blind set, every page is empty,
// so nothing the loop requests can come from a scan.
type presentationPageRecorder struct {
	*storage.Database
	blind    bool
	mutex    sync.Mutex
	pages    []storage.PresentationAssetTargetPage
	requests []string
}

func (recorder *presentationPageRecorder) ListPresentationAssetTargetPage(ctx context.Context,
	page storage.PresentationAssetTargetPage) ([]storage.PresentationAssetRepairTarget, string, error) {
	recorder.mutex.Lock()
	recorder.pages = append(recorder.pages, page)
	recorder.mutex.Unlock()
	if recorder.blind {
		return nil, "", nil
	}
	return recorder.Database.ListPresentationAssetTargetPage(ctx, page)
}

func (recorder *presentationPageRecorder) RequestThumbnail(ctx context.Context, libraryID, blobID, key string,
	params storage.ThumbnailParameters) (storage.GeneratedAsset, storage.Job, bool, error) {
	recorder.record("thumbnail")
	return recorder.Database.RequestThumbnail(ctx, libraryID, blobID, key, params)
}

func (recorder *presentationPageRecorder) RequestSeekAsset(ctx context.Context, libraryID, blobID, key string,
	params storage.SeekAssetParameters) (storage.GeneratedAsset, storage.Job, bool, error) {
	recorder.record(string(params.Kind))
	return recorder.Database.RequestSeekAsset(ctx, libraryID, blobID, key, params)
}

func (recorder *presentationPageRecorder) record(kind string) {
	recorder.mutex.Lock()
	recorder.requests = append(recorder.requests, kind)
	recorder.mutex.Unlock()
}

func (recorder *presentationPageRecorder) cursorPages() int {
	recorder.mutex.Lock()
	defer recorder.mutex.Unlock()
	count := 0
	for _, page := range recorder.pages {
		if len(page.BlobIDs) == 0 {
			count++
		}
	}
	return count
}

func (recorder *presentationPageRecorder) lastPage() storage.PresentationAssetTargetPage {
	recorder.mutex.Lock()
	defer recorder.mutex.Unlock()
	return recorder.pages[len(recorder.pages)-1]
}

// When a sprite becomes ready its seek manifest is requested at once, not on
// a later pass that discovers it.
func TestReadySpriteRequestsItsSeekManifestWithoutAScan(t *testing.T) {
	ctx := context.Background()
	fixture := newPipelineFixture(t)
	blob, rendition := fixture.addNamedVideo(t, "sprite.mp4")
	recorder := &presentationPageRecorder{Database: fixture.database, blind: true}
	service := newPipelineService(t, recorder, completingAssetRunner{database: fixture.database})
	sprite, _, created, err := fixture.database.RequestSeekAsset(ctx, fixture.library.ID, blob,
		"presentation-sprite-"+rendition, storage.SeekAssetParameters{Kind: storage.SeekAssetSprite,
			RenditionID: rendition, Width: 160, Height: 90, IntervalMS: 10_000, Columns: 6, Rows: 1})
	if err != nil || !created {
		t.Fatalf("queue sprite: created=%t err=%v", created, err)
	}
	// Recover launches the queued sprite; its presentation pass sees
	// nothing, so only the sprite's completion can ask for the manifest.
	if err := service.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 5*time.Second, "the seek manifest to be ready", func() bool {
		assets, err := fixture.database.ListRenditionSeekAssets(ctx, fixture.library.ID, rendition)
		if err != nil {
			t.Fatal(err)
		}
		for _, asset := range assets {
			if asset.Type == string(storage.SeekAssetVTT) && asset.Status == string(storage.GeneratedAssetReady) {
				return true
			}
		}
		return false
	})
	vtt, _, created, err := fixture.database.RequestSeekAsset(ctx, fixture.library.ID, blob,
		"presentation-vtt-"+rendition, storage.SeekAssetParameters{Kind: storage.SeekAssetVTT,
			RenditionID: rendition, SpriteAssetID: sprite.ID})
	if err != nil || created || vtt.Status != string(storage.GeneratedAssetReady) {
		t.Fatalf("the manifest was not requested under the repair pass's identity: %#v created=%t err=%v",
			vtt, created, err)
	}
	if pages := recorder.cursorPages(); pages != 1 {
		t.Fatalf("the manifest needed %d presentation passes, want only Recover's", pages)
	}
}

// queuedOnlyRepository lists one rendition whose every asset is already
// queued: requesting them creates nothing.
type queuedOnlyRepository struct {
	Repository
	listings int
}

func (repository *queuedOnlyRepository) ListPresentationAssetTargetPage(context.Context,
	storage.PresentationAssetTargetPage) ([]storage.PresentationAssetRepairTarget, string, error) {
	repository.listings++
	return []storage.PresentationAssetRepairTarget{{LibraryID: "library", SceneID: "scene",
		RenditionID: "rendition", BlobID: "blob", DurationMS: 60_000, ReadySpriteAssetID: "sprite"}}, "", nil
}

func (repository *queuedOnlyRepository) RequestSeekAsset(_ context.Context, libraryID, blobID, _ string,
	params storage.SeekAssetParameters) (storage.GeneratedAsset, storage.Job, bool, error) {
	return storage.GeneratedAsset{ID: string(params.Kind), LibraryID: libraryID, BlobID: blobID, Type: string(params.Kind),
		Status: string(storage.GeneratedAssetPending)}, storage.Job{ID: "job-" + string(params.Kind)}, false, nil
}

func TestPresentationPassThatFindsOnlyQueuedWorkIdles(t *testing.T) {
	repository := &queuedOnlyRepository{}
	service := &Service{repository: repository, generatedAssets: idleAssetRunner{}, presentationWindow: 10}
	ctx := context.Background()
	for range 3 {
		if err := service.scheduleMissingPresentationAssets(ctx, true); err != nil {
			t.Fatal(err)
		}
	}
	if repository.listings != 1 {
		t.Fatalf("a pass that created nothing let the loop look %d times, want once", repository.listings)
	}
	service.WakePresentationAssets()
	if err := service.scheduleMissingPresentationAssets(ctx, true); err != nil || repository.listings != 2 {
		t.Fatalf("a wake did not end the idle: %d listings, %v", repository.listings, err)
	}
	if err := service.scheduleMissingPresentationAssets(ctx, false); err != nil || repository.listings != 3 {
		t.Fatalf("an explicit recovery did not look: %d listings, %v", repository.listings, err)
	}
}

// The background loop walks renditions a window at a time from where the
// last pass stopped. A pass that created work never idles; a whole walk that
// created nothing does.
func TestPresentationPassesResumeFromTheirCursorAndIdleOnlyAfterAQuietWrap(t *testing.T) {
	ctx := context.Background()
	fixture := newPipelineFixture(t)
	for _, name := range []string{"one.mp4", "two.mp4", "three.mp4"} {
		fixture.addNamedVideo(t, name)
	}
	recorder := &presentationPageRecorder{Database: fixture.database}
	service := newPipelineService(t, recorder, parkedAssetRunner{})
	service.presentationWindow = 2
	pass := func() {
		t.Helper()
		if err := service.scheduleMissingPresentationAssets(ctx, true); err != nil {
			t.Fatal(err)
		}
	}
	// First walk: two pages that create work.
	pass()
	first := recorder.lastPage()
	if first.AfterRenditionID != "" || first.Limit != 2 {
		t.Fatalf("the first pass did not start at the beginning: %+v", first)
	}
	pass()
	if recorder.lastPage().AfterRenditionID == "" {
		t.Fatal("the second pass did not resume after the first window")
	}
	// Second walk wraps to the start; everything is queued, but the
	// walk is not over after its first page.
	pass()
	if page := recorder.lastPage(); page.AfterRenditionID != "" {
		t.Fatalf("the walk did not wrap to the start: %+v", page)
	}
	pass()
	if recorder.lastPage().AfterRenditionID == "" {
		t.Fatal("a quiet page in the middle of a walk idled the loop")
	}
	// The whole second walk created nothing, so the loop now idles.
	pages := recorder.cursorPages()
	pass()
	pass()
	if recorder.cursorPages() != pages {
		t.Fatalf("the loop kept looking after a quiet walk: %d pages, want %d", recorder.cursorPages(), pages)
	}
	// An inspection wakes it, and the new rendition is examined by
	// its blob before the next window.
	blob, _ := fixture.addNamedVideo(t, "four.mp4")
	service.InspectionStored(blob)
	pass()
	if recorder.cursorPages() != pages+1 {
		t.Fatal("an inspection did not wake the loop")
	}
	named := false
	recorder.mutex.Lock()
	for _, page := range recorder.pages {
		if len(page.BlobIDs) == 1 && page.BlobIDs[0] == blob {
			named = true
		}
	}
	recorder.mutex.Unlock()
	if !named {
		t.Fatal("the inspected blob was not examined directly")
	}
}

// Within a pass every missing cover is requested before any preview or
// scrubber sprite.
func TestPresentationPassRequestsCoversBeforeSprites(t *testing.T) {
	ctx := context.Background()
	fixture := newPipelineFixture(t)
	for _, name := range []string{"one.mp4", "two.mp4", "three.mp4"} {
		fixture.addNamedVideo(t, name)
	}
	recorder := &presentationPageRecorder{Database: fixture.database}
	service := newPipelineService(t, recorder, parkedAssetRunner{})
	if err := service.scheduleMissingPresentationAssets(ctx, false); err != nil {
		t.Fatal(err)
	}
	recorder.mutex.Lock()
	requests := append([]string(nil), recorder.requests...)
	recorder.mutex.Unlock()
	if len(requests) != 9 {
		t.Fatalf("requests = %v, want a cover, preview and sprite for each of three renditions", requests)
	}
	for index, kind := range requests {
		if (index < 3) != (kind == "thumbnail") {
			t.Fatalf("covers were not requested first: %v", requests)
		}
	}
}

// scriptedAssetRunner finishes generated asset jobs, except that it fails
// the first failManifests seek manifest runs.
type scriptedAssetRunner struct {
	completingAssetRunner
	libraryID     string
	failManifests *atomic.Int32
}

func (runner scriptedAssetRunner) Run(ctx context.Context, assetID, jobID string) (storage.GeneratedAsset, error) {
	asset, err := runner.database.GetGeneratedAsset(ctx, runner.libraryID, assetID)
	if err == nil && asset.Type == string(storage.SeekAssetVTT) && runner.failManifests.Add(-1) >= 0 {
		if _, err := runner.database.ClaimGeneratedAsset(ctx, assetID, jobID); err != nil {
			return storage.GeneratedAsset{}, err
		}
		if err := runner.database.StartGeneratedAssetAttempt(ctx, assetID, jobID, "test", "test:software"); err != nil {
			return storage.GeneratedAsset{}, err
		}
		return storage.GeneratedAsset{}, errors.New("manifest fixture failure")
	}
	return runner.completingAssetRunner.Run(ctx, assetID, jobID)
}

// A regenerated sprite leaves its ready manifest stale, and a manifest can
// fail under the automatic attempt limit. When the sprite finishes, its
// manifest is repaired at once rather than when the walk comes back.
func TestFinishedSpriteRepairsItsStaleOrFailedSeekManifestWithoutAScan(t *testing.T) {
	for _, manifest := range []string{"stale", "failed"} {
		t.Run(manifest, func(t *testing.T) {
			ctx := context.Background()
			fixture := newPipelineFixture(t)
			// Both sprites are backlog work: run the whole backlog, not the
			// preview generation policy's trickle.
			if err := fixture.database.SetProcessingPolicy(ctx, storage.ProcessingPolicy{Mode: "standard",
				PreviewGeneration: &storage.PreviewGenerationPolicy{Mode: storage.PreviewGenerationBackground}}); err != nil {
				t.Fatal(err)
			}
			blob, rendition := fixture.addNamedVideo(t, "sprite.mp4")
			failures := &atomic.Int32{}
			if manifest == "failed" {
				failures.Store(1)
			}
			recorder := &presentationPageRecorder{Database: fixture.database, blind: true}
			service := newPipelineService(t, recorder, scriptedAssetRunner{
				completingAssetRunner: completingAssetRunner{database: fixture.database},
				libraryID:             fixture.library.ID, failManifests: failures})
			sprite, _, _, err := fixture.database.RequestSeekAsset(ctx, fixture.library.ID, blob,
				"presentation-sprite-"+rendition, storage.SeekAssetParameters{Kind: storage.SeekAssetSprite,
					RenditionID: rendition, Width: 160, Height: 90, IntervalMS: 10_000, Columns: 6, Rows: 1})
			if err != nil {
				t.Fatal(err)
			}
			if err := service.Recover(ctx); err != nil {
				t.Fatal(err)
			}
			firstStatus := string(storage.GeneratedAssetReady)
			if manifest == "failed" {
				firstStatus = string(storage.GeneratedAssetFailed)
			}
			vtt := waitForManifest(t, fixture, rendition, firstStatus)
			if _, _, _, err := fixture.database.RegenerateThumbnail(ctx, fixture.library.ID, sprite.ID,
				"regenerate-sprite", false); err != nil {
				t.Fatalf("regenerate sprite: %v", err)
			}
			if manifest == "stale" {
				if current, err := fixture.database.GetGeneratedAsset(ctx, fixture.library.ID, vtt.ID); err != nil ||
					current.Status != string(storage.GeneratedAssetStale) {
					t.Fatalf("regenerating the sprite did not leave its manifest stale: %#v, %v", current, err)
				}
			}
			// Recover launches the regenerated sprite; the blind pages
			// cannot ask for the manifest.
			if err := service.Recover(ctx); err != nil {
				t.Fatal(err)
			}
			repaired := waitForManifest(t, fixture, rendition, string(storage.GeneratedAssetReady))
			if repaired.ID != vtt.ID {
				t.Fatalf("a new manifest %s replaced %s instead of a repair", repaired.ID, vtt.ID)
			}
			attempts, err := fixture.database.ListGeneratedAssetAttempts(ctx, fixture.library.ID, vtt.ID)
			if err != nil || len(attempts) != 2 {
				t.Fatalf("manifest attempts = %d, %v; want the first run and its repair", len(attempts), err)
			}
			if pages := recorder.cursorPages(); pages != 2 {
				t.Fatalf("the repair took %d presentation passes, want only the two Recovers", pages)
			}
		})
	}
}

// waitForManifest waits until the rendition's seek manifest has the status
// and returns it.
func waitForManifest(t *testing.T, fixture backfillFixture, rendition, status string) storage.GeneratedAsset {
	t.Helper()
	var found storage.GeneratedAsset
	waitFor(t, 5*time.Second, "the seek manifest to be "+status, func() bool {
		assets, err := fixture.database.ListRenditionSeekAssets(context.Background(), fixture.library.ID, rendition)
		if err != nil {
			t.Fatal(err)
		}
		for _, asset := range assets {
			if asset.Type == string(storage.SeekAssetVTT) && asset.Status == status {
				found = asset
				return true
			}
		}
		return false
	})
	return found
}

// gatedPageRepository holds its first page until released and returns the
// cursors in nexts in turn, with no targets.
type gatedPageRepository struct {
	Repository
	entered chan struct{}
	release chan struct{}
	nexts   []string
	mutex   sync.Mutex
	calls   int
}

func (repository *gatedPageRepository) ListPresentationAssetTargetPage(context.Context,
	storage.PresentationAssetTargetPage) ([]storage.PresentationAssetRepairTarget, string, error) {
	repository.mutex.Lock()
	repository.calls++
	call := repository.calls
	repository.mutex.Unlock()
	if call == 1 {
		close(repository.entered)
		<-repository.release
	}
	return nil, repository.nexts[(call-1)%len(repository.nexts)], nil
}

func (repository *gatedPageRepository) listings() int {
	repository.mutex.Lock()
	defer repository.mutex.Unlock()
	return repository.calls
}

// A wake that arrives while the first page of a walk is being read is not
// lost when that walk ends quietly, whether the walk is one page long or
// longer.
func TestWakeDuringTheFirstPageOfAWalkKeepsTheLoopAwake(t *testing.T) {
	for _, nexts := range [][]string{{""}, {"rendition", ""}} {
		t.Run(fmt.Sprintf("%d pages", len(nexts)), func(t *testing.T) {
			repository := &gatedPageRepository{entered: make(chan struct{}), release: make(chan struct{}), nexts: nexts}
			service := &Service{repository: repository, generatedAssets: idleAssetRunner{}, presentationWindow: 10}
			ctx := context.Background()
			done := make(chan error, 1)
			go func() { done <- service.scheduleMissingPresentationAssets(ctx, true) }()
			<-repository.entered
			service.WakePresentationAssets()
			close(repository.release)
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			// Finish the woken walk.
			for range len(nexts) - 1 {
				if err := service.scheduleMissingPresentationAssets(ctx, true); err != nil {
					t.Fatal(err)
				}
			}
			before := repository.listings()
			if err := service.scheduleMissingPresentationAssets(ctx, true); err != nil {
				t.Fatal(err)
			}
			if repository.listings() != before+1 {
				t.Fatal("a wake during the first page was lost: the loop idled after the walk")
			}
			// The next walk has no wake, so it ends in an idle.
			for range len(nexts) - 1 {
				if err := service.scheduleMissingPresentationAssets(ctx, true); err != nil {
					t.Fatal(err)
				}
			}
			quiet := repository.listings()
			if err := service.scheduleMissingPresentationAssets(ctx, true); err != nil {
				t.Fatal(err)
			}
			if repository.listings() != quiet {
				t.Fatal("a quiet walk without a wake did not idle")
			}
		})
	}
}

// A failed or stale asset the walk repairs is created work: the walk that
// repaired it does not end in an idle.
func TestPresentationRepairTheWalkCreatesKeepsTheLoopAwake(t *testing.T) {
	for _, kind := range []string{"failed preview", "stale manifest"} {
		t.Run(kind, func(t *testing.T) {
			ctx := context.Background()
			fixture := newPipelineFixture(t)
			blob, rendition := fixture.addNamedVideo(t, "repair.mp4")
			complete := completingAssetRunner{database: fixture.database}
			request := func(params storage.SeekAssetParameters) (storage.GeneratedAsset, storage.Job) {
				t.Helper()
				asset, job, _, err := fixture.database.RequestSeekAsset(ctx, fixture.library.ID, blob,
					"presentation-"+string(params.Kind)+"-"+rendition, params)
				if err != nil {
					t.Fatal(err)
				}
				return asset, job
			}
			targets, _, err := fixture.database.ListPresentationAssetTargetPage(ctx,
				storage.PresentationAssetTargetPage{Limit: 10, MaxTargets: 10})
			if err != nil || len(targets) != 1 {
				t.Fatalf("fixture target = %#v, %v", targets, err)
			}
			recipe, err := fixture.database.ResolveArtworkRecipe(ctx, fixture.library.ID, storage.ArtworkTargetScene,
				targets[0].SceneID, string(storage.ArtworkRoleCover))
			if err != nil {
				t.Fatal(err)
			}
			cover, _, _, err := fixture.database.RequestThumbnail(ctx, fixture.library.ID, recipe.BlobID,
				"presentation-artwork-"+targets[0].SceneID, storage.ThumbnailParameters{Width: recipe.Width,
					Height: recipe.Height, TimestampMS: recipe.TimestampMS, RecipeVersion: recipe.Version})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := fixture.database.BindArtwork(ctx, recipe, cover.ID, "automatic"); err != nil {
				t.Fatal(err)
			}
			preview, previewJob := request(storage.SeekAssetParameters{Kind: storage.SeekAssetPreview,
				RenditionID: rendition, Width: 320, Height: 180, DurationMS: 10_000})
			sprite, spriteJob := request(storage.SeekAssetParameters{Kind: storage.SeekAssetSprite,
				RenditionID: rendition, Width: 160, Height: 90, IntervalMS: 10_000, Columns: 6, Rows: 1})
			if kind == "failed preview" {
				if _, err := fixture.database.ClaimGeneratedAsset(ctx, preview.ID, previewJob.ID); err != nil {
					t.Fatal(err)
				}
				if err := fixture.database.StartGeneratedAssetAttempt(ctx, preview.ID, previewJob.ID,
					"test", "test:software"); err != nil {
					t.Fatal(err)
				}
				if err := fixture.database.FailGeneratedAsset(ctx, preview.ID, previewJob.ID,
					"generation_failed", "fixture failure"); err != nil {
					t.Fatal(err)
				}
			} else {
				if _, err := complete.Run(ctx, sprite.ID, spriteJob.ID); err != nil {
					t.Fatal(err)
				}
				vtt, vttJob := request(storage.SeekAssetParameters{Kind: storage.SeekAssetVTT,
					RenditionID: rendition, SpriteAssetID: sprite.ID})
				if _, err := complete.Run(ctx, vtt.ID, vttJob.ID); err != nil {
					t.Fatal(err)
				}
				// Regenerating the sprite leaves the manifest stale; once
				// the sprite is ready again the manifest is due a repair.
				_, regenerated, _, err := fixture.database.RegenerateThumbnail(ctx, fixture.library.ID,
					sprite.ID, "regenerate-sprite", false)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := complete.Run(ctx, sprite.ID, regenerated.ID); err != nil {
					t.Fatal(err)
				}
			}
			recorder := &presentationPageRecorder{Database: fixture.database}
			service := newPipelineService(t, recorder, parkedAssetRunner{})
			pass := func() {
				t.Helper()
				if err := service.scheduleMissingPresentationAssets(ctx, true); err != nil {
					t.Fatal(err)
				}
			}
			pass()
			if recorder.cursorPages() != 1 {
				t.Fatalf("the first pass read %d pages", recorder.cursorPages())
			}
			pass()
			if recorder.cursorPages() != 2 {
				t.Fatal("a walk that created a repair idled the loop")
			}
			pass()
			if recorder.cursorPages() != 2 {
				t.Fatal("the quiet walk after the repair did not idle")
			}
		})
	}
}
