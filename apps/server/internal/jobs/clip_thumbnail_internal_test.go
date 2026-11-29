package jobs

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// A clip thumbnail is made on demand at interactive priority,
// keyed by the scene's file and the moment only, so a second person asking
// for the same moment gets the same asset; moments outside the scene and
// scenes without a readable copy are refused.
func TestClipThumbnailsAreMadeOnDemandAndShared(t *testing.T) {
	ctx := context.Background()
	fixture := newPipelineFixture(t)
	scene, _, _ := fixture.addInspectedVideo(t, "flat.mp4", 'c', flatSeekVideoSource)
	service := newPipelineService(t, fixture.database, parkedAssetRunner{})

	asset, err := service.ClipThumbnail(ctx, "account:a", scene, 42_000, false)
	if err != nil || asset.Type != "thumbnail" ||
		!strings.Contains(string(asset.Parameters), `"recipeVersion":"`+storage.ClipThumbnailRecipeVersion+`"`) ||
		!strings.Contains(string(asset.Parameters), `"timestampMs":42000`) {
		t.Fatalf("clip thumbnail = %#v, %v", asset, err)
	}
	job, err := fixture.database.GetJob(ctx, fixture.library.ID, asset.JobID)
	if err != nil || !storage.JobRequestInteractive(string(job.RequestJSON)) {
		t.Fatalf("clip thumbnail job = %#v, %v; want an interactive request", job, err)
	}
	again, err := service.ClipThumbnail(ctx, "account:b", scene, 42_000, false)
	if err != nil || again.ID != asset.ID || again.JobID != asset.JobID {
		t.Fatalf("same moment for another person = %#v, %v; want %s", again, err, asset.ID)
	}

	for _, startMS := range []int64{-1, flatSeekVideoSource.DurationMS} {
		if _, err := service.ClipThumbnail(ctx, "account:a", scene, startMS, false); !errors.Is(err, storage.ErrGeneratedAssetInvalid) {
			t.Fatalf("moment %d = %v", startMS, err)
		}
	}
	if _, err := service.ClipThumbnail(ctx, "account:a", "00000000-0000-4000-8000-000000000000", 0, false); !errors.Is(err, storage.ErrGeneratedAssetNotFound) {
		t.Fatalf("unknown scene = %v", err)
	}
}

// A scene whose duration is not known yet has no moment a start can be
// checked against, so it has no clip thumbnails (asset_not_found) rather than
// one for any start up to the largest integer; a known duration admits only
// [0, duration).
func TestClipThumbnailNeedsAKnownDuration(t *testing.T) {
	ctx := context.Background()
	fixture := newPipelineFixture(t)
	unknown := flatSeekVideoSource
	unknown.DurationMS = 0
	uninspected, _, _ := fixture.addInspectedVideo(t, "unknown.mp4", 'f', unknown)
	known, _, _ := fixture.addInspectedVideo(t, "known.mp4", '9', flatSeekVideoSource)
	service := newPipelineService(t, fixture.database, parkedAssetRunner{})

	for _, startMS := range []int64{0, 1_000, 1 << 62} {
		if _, err := service.ClipThumbnail(ctx, "account:a", uninspected, startMS, false); !errors.Is(err, storage.ErrGeneratedAssetNotFound) {
			t.Fatalf("unknown duration, moment %d = %v; want not found", startMS, err)
		}
	}
	for _, startMS := range []int64{-1, flatSeekVideoSource.DurationMS, flatSeekVideoSource.DurationMS + 1, 1 << 62} {
		if _, err := service.ClipThumbnail(ctx, "account:a", known, startMS, false); !errors.Is(err, storage.ErrGeneratedAssetInvalid) {
			t.Fatalf("moment %d of a %d ms scene = %v; want invalid", startMS, flatSeekVideoSource.DurationMS, err)
		}
	}
	for _, startMS := range []int64{0, flatSeekVideoSource.DurationMS - 1} {
		if _, err := service.ClipThumbnail(ctx, "account:a", known, startMS, false); err != nil {
			t.Fatalf("moment %d = %v", startMS, err)
		}
	}
	if got := service.clipThumbnailRequests.accountCount("account:a"); got != 2 {
		t.Fatalf("refused moments took places: %d taken, want 2", got)
	}
}

// An account makes at most ClipThumbnailAccountLimit new thumbnails per
// window, whichever credential asks (the HTTP layer names the account); an
// existing one is still served to it, and another account is unaffected.
func TestClipThumbnailRequestsAreBoundedPerAccount(t *testing.T) {
	ctx := context.Background()
	fixture := newPipelineFixture(t)
	scene, _, _ := fixture.addInspectedVideo(t, "flat.mp4", 'd', flatSeekVideoSource)
	service := newPipelineService(t, fixture.database, parkedAssetRunner{})
	existing, err := service.ClipThumbnail(ctx, "account:other", scene, 1_000, false)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for range ClipThumbnailAccountLimit {
		if _, _, ok := service.clipThumbnailRequests.reserve("account:busy", now); !ok {
			t.Fatal("the account's window filled early")
		}
	}
	_, err = service.ClipThumbnail(ctx, "account:busy", scene, 2_000, false)
	var quota *ClipThumbnailQuotaError
	if !errors.Is(err, ErrClipThumbnailQuota) || !errors.As(err, &quota) || quota.RetryAfter <= 0 ||
		quota.RetryAfter > ClipThumbnailWindow {
		t.Fatalf("request beyond the account bound = %v", err)
	}
	source, err := fixture.database.ResolveClipThumbnailSource(ctx, scene)
	if err != nil {
		t.Fatal(err)
	}
	if _, found, _ := fixture.database.FindClipThumbnail(ctx, source, 2_000); found {
		t.Fatal("a refused request queued a clip thumbnail")
	}
	if served, err := service.ClipThumbnail(ctx, "account:busy", scene, 1_000, false); err != nil || served.ID != existing.ID {
		t.Fatalf("an existing clip thumbnail was refused: %#v, %v", served, err)
	}
	if _, err := service.ClipThumbnail(ctx, "account:quiet", scene, 2_000, false); err != nil {
		t.Fatalf("another account was refused: %v", err)
	}
}

// The server makes at most ClipThumbnailServerLimit new thumbnails per window
// across all accounts, however many there are.
func TestClipThumbnailRequestsAreBoundedPerServer(t *testing.T) {
	ctx := context.Background()
	fixture := newPipelineFixture(t)
	scene, _, _ := fixture.addInspectedVideo(t, "flat.mp4", 'b', flatSeekVideoSource)
	service := newPipelineService(t, fixture.database, parkedAssetRunner{})
	now := time.Now()
	for index := range ClipThumbnailServerLimit {
		if _, _, ok := service.clipThumbnailRequests.reserve(fmt.Sprintf("account:%d", index), now); !ok {
			t.Fatalf("the server's window filled early, at %d", index)
		}
	}
	if _, err := service.ClipThumbnail(ctx, "account:fresh", scene, 3_000, false); !errors.Is(err, ErrClipThumbnailQuota) {
		t.Fatalf("request beyond the server bound = %v", err)
	}
}

// Only work that is queued takes a place: serving a ready, queued or running
// thumbnail takes none, and of a burst of requests for one new moment only
// the one that queued it keeps its place, so the bound counts frames made.
func TestClipThumbnailQuotaCountsOnlyNewWork(t *testing.T) {
	ctx := context.Background()
	fixture := newPipelineFixture(t)
	scene, _, _ := fixture.addInspectedVideo(t, "flat.mp4", '8', flatSeekVideoSource)
	service := newPipelineService(t, fixture.database, parkedAssetRunner{})

	const burst = 16
	var group sync.WaitGroup
	ids := make([]string, burst)
	failures := make([]error, burst)
	for index := range burst {
		group.Go(func() {
			asset, err := service.ClipThumbnail(ctx, "account:a", scene, 4_000, false)
			ids[index], failures[index] = asset.ID, err
		})
	}
	group.Wait()
	for index := range burst {
		if failures[index] != nil || ids[index] != ids[0] {
			t.Fatalf("burst request %d = %s, %v; want %s", index, ids[index], failures[index], ids[0])
		}
	}
	if got := service.clipThumbnailRequests.accountCount("account:a"); got != 1 {
		t.Fatalf("a burst for one moment took %d places, want 1", got)
	}
	for range 3 * ClipThumbnailAccountLimit {
		if _, err := service.ClipThumbnail(ctx, "account:a", scene, 4_000, false); err != nil {
			t.Fatalf("serving the queued thumbnail again = %v", err)
		}
	}
	if got := service.clipThumbnailRequests.accountCount("account:a"); got != 1 {
		t.Fatalf("serving an existing thumbnail took places: %d, want 1", got)
	}
}

// A ready clip thumbnail is served as it is; one whose file is lost is made
// again, interactively, as a new job on the same asset.
func TestLostClipThumbnailIsMadeAgain(t *testing.T) {
	ctx := context.Background()
	fixture := newPipelineFixture(t)
	scene, _, _ := fixture.addInspectedVideo(t, "flat.mp4", 'e', flatSeekVideoSource)
	source, err := fixture.database.ResolveClipThumbnailSource(ctx, scene)
	if err != nil {
		t.Fatal(err)
	}
	asset, job, _, err := fixture.database.RequestThumbnail(ctx, source.LibraryID, source.BlobID, "earlier",
		storage.ClipThumbnailParameters(7_500))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.database.ClaimGeneratedAsset(ctx, asset.ID, job.ID); err != nil {
		t.Fatal(err)
	}
	if err := fixture.database.StartGeneratedAssetAttempt(ctx, asset.ID, job.ID, "software",
		"software:default:thumbnail:unprobed"); err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.database.CompleteGeneratedAsset(ctx, asset.ID, job.ID, asset.ID+".jpg",
		strings.Repeat("a", 64), 10); err != nil {
		t.Fatal(err)
	}
	service := newPipelineService(t, fixture.database, parkedAssetRunner{})

	ready, err := service.ClipThumbnail(ctx, "account:a", scene, 7_500, false)
	if err != nil || ready.ID != asset.ID || ready.Status != string(storage.GeneratedAssetReady) || ready.JobID != job.ID {
		t.Fatalf("ready clip thumbnail = %#v, %v", ready, err)
	}
	repaired, err := service.ClipThumbnail(ctx, "account:a", scene, 7_500, true)
	if err != nil || repaired.ID != asset.ID || repaired.Status != string(storage.GeneratedAssetPending) ||
		repaired.JobID == job.ID {
		t.Fatalf("lost clip thumbnail = %#v, %v", repaired, err)
	}
	repair, err := fixture.database.GetJob(ctx, fixture.library.ID, repaired.JobID)
	if err != nil || !storage.JobRequestInteractive(string(repair.RequestJSON)) {
		t.Fatalf("repair job = %#v, %v; want an interactive request", repair, err)
	}
}

// panickingThumbnails is the database with a thumbnail request that panics.
type panickingThumbnails struct{ *storage.Database }

func (panickingThumbnails) RequestThumbnail(context.Context, string, string, string,
	storage.ThumbnailParameters) (storage.GeneratedAsset, storage.Job, bool, error) {
	panic("thumbnail request failed")
}

// A request that panics while it is admitted
// gives its place back, so it does not hold the account's or the server's
// window for the rest of it.
func TestClipThumbnailPanicGivesItsPlaceBack(t *testing.T) {
	ctx := context.Background()
	fixture := newPipelineFixture(t)
	scene, _, _ := fixture.addInspectedVideo(t, "flat.mp4", '7', flatSeekVideoSource)
	service := newPipelineService(t, panickingThumbnails{fixture.database}, parkedAssetRunner{})
	func() {
		defer func() {
			if recovered := recover(); recovered == nil {
				t.Fatal("the thumbnail request did not panic")
			}
		}()
		_, _ = service.ClipThumbnail(ctx, "account:a", scene, 5_000, false)
	}()
	if got := service.clipThumbnailRequests.accountCount("account:a"); got != 0 {
		t.Fatalf("a panicking request kept %d places, want 0", got)
	}
	service.clipThumbnailRequests.mu.Lock()
	server := len(service.clipThumbnailRequests.server)
	service.clipThumbnailRequests.mu.Unlock()
	if server != 0 {
		t.Fatalf("a panicking request kept %d server places, want 0", server)
	}
}
