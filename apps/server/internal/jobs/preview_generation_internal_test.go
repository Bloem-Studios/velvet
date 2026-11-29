package jobs

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/hardwarestall"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// backlogPresentation queues a scene's hover preview and sprite as the
// presentation walk does: background work no viewer has asked for.
func backlogPresentation(t *testing.T, fixture sceneOpenAssetFixture, name string, digit byte) (SceneOpenAssetRequest,
	map[storage.SeekAssetKind]storage.Job) {
	t.Helper()
	request := fixture.watched(t, name, digit)
	target := storage.PresentationAssetRepairTarget{LibraryID: request.LibraryID, RenditionID: request.RenditionID,
		BlobID: request.BlobID, DurationMS: 60_000}
	jobs := map[storage.SeekAssetKind]storage.Job{}
	for _, seek := range sceneOpenSeekRequests(target) {
		seek.parameters.SceneOpen = false
		_, job, created, err := fixture.database.RequestSeekAsset(context.Background(), request.LibraryID,
			request.BlobID, seek.key, seek.parameters)
		if err != nil || !created {
			t.Fatalf("queue %s: %+v %t %v", seek.parameters.Kind, job, created, err)
		}
		jobs[seek.parameters.Kind] = job
	}
	return request, jobs
}

func setPreviewGeneration(t *testing.T, database *storage.Database, policy storage.PreviewGenerationPolicy) {
	t.Helper()
	if _, err := database.UpdateProcessingPolicy(context.Background(),
		func(stored storage.ProcessingPolicy) storage.ProcessingPolicy {
			stored.PreviewGeneration = &policy
			return stored
		}); err != nil {
		t.Fatal(err)
	}
}

// decide is what the policy allows job as its worker would see it.
func decide(service *Service, job storage.Job) previewDecision {
	ctx := context.Background()
	return service.admitPreviewGeneration(ctx, job, service.planRun(ctx, job).lane)
}

func TestPreviewTrickleSpacesEachAssetTypesStarts(t *testing.T) {
	now := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)
	trickle := &previewTrickle{now: func() time.Time { return now }}
	if !trickle.due(storage.SeekAssetSprite, 6) || !trickle.take(storage.SeekAssetSprite, 6) {
		t.Fatal("the first start of a type is due")
	}
	if trickle.due(storage.SeekAssetSprite, 6) || trickle.take(storage.SeekAssetSprite, 6) {
		t.Fatal("a second sprite started inside the spacing")
	}
	// Each type has its own spacing.
	if !trickle.take(storage.SeekAssetPreview, 6) || !trickle.take(storage.SeekAssetStereoPreview, 6) {
		t.Fatal("a sprite start held up previews")
	}
	now = now.Add(9*time.Minute + 59*time.Second)
	if trickle.take(storage.SeekAssetSprite, 6) {
		t.Fatal("6 an hour started a sprite before 10 minutes")
	}
	now = now.Add(time.Second)
	if !trickle.take(storage.SeekAssetSprite, 6) {
		t.Fatal("6 an hour did not start a sprite after 10 minutes")
	}
	// Over an hour at 6 an hour, no more than 6 start however often it is asked.
	trickle = &previewTrickle{now: func() time.Time { return now }}
	start, started := now, 0
	for now = start; now.Before(start.Add(time.Hour)); now = now.Add(time.Second) {
		if trickle.take(storage.SeekAssetSprite, 6) {
			started++
		}
	}
	if started != 6 {
		t.Fatalf("started %d sprites in an hour at 6 an hour", started)
	}
}

func TestPreviewGenerationPolicyGatesTheBacklogByMode(t *testing.T) {
	fixture := newSceneOpenAssetFixture(t, false, true)
	_, first := backlogPresentation(t, fixture, "first.mp4", 'a')
	_, second := backlogPresentation(t, fixture, "second.mp4", 'b')
	now := time.Now()
	fixture.service.previewTrickle.now = func() time.Time { return now }

	// background: the whole backlog, devices as planned.
	setPreviewGeneration(t, fixture.database, storage.PreviewGenerationPolicy{Mode: storage.PreviewGenerationBackground})
	for _, job := range []storage.Job{first[storage.SeekAssetSprite], second[storage.SeekAssetSprite],
		first[storage.SeekAssetPreview], second[storage.SeekAssetPreview]} {
		if got := decide(fixture.service, job); got != (previewDecision{}) {
			t.Fatalf("background mode decided %+v", got)
		}
	}

	// trickle: one start per type per spacing, in software only.
	setPreviewGeneration(t, fixture.database, storage.PreviewGenerationPolicy{Mode: storage.PreviewGenerationTrickle,
		TricklePerHour: 6})
	if got := decide(fixture.service, first[storage.SeekAssetSprite]); got != (previewDecision{softwareOnly: true}) {
		t.Fatalf("first trickle sprite = %+v; want a software start", got)
	}
	if got := decide(fixture.service, second[storage.SeekAssetSprite]); got != (previewDecision{hold: true}) {
		t.Fatalf("second trickle sprite = %+v; want held", got)
	}
	if got := decide(fixture.service, first[storage.SeekAssetPreview]); got != (previewDecision{softwareOnly: true}) {
		t.Fatalf("first trickle preview = %+v; want a software start", got)
	}
	// The policy's listing leaves the held type out until its next start is due.
	sprites, err := fixture.service.listBacklogLane(context.Background(), fixture.service.previewGenerationPolicy(
		context.Background()), storage.GeneratedAssetJobLaneSprite, laneSprite, 10, false)
	if err != nil || len(sprites) != 0 {
		t.Fatalf("sprite backlog listed while held: %v, %v", sprites, err)
	}
	now = now.Add(10 * time.Minute)
	// The GPU toggle lets the trickle use devices as the walk would.
	setPreviewGeneration(t, fixture.database, storage.PreviewGenerationPolicy{Mode: storage.PreviewGenerationTrickle,
		TricklePerHour: 6, BackgroundGPU: true})
	if got := decide(fixture.service, second[storage.SeekAssetSprite]); got != (previewDecision{}) {
		t.Fatalf("trickle sprite with the GPU allowed = %+v", got)
	}

	// on_demand_only: none of it.
	setPreviewGeneration(t, fixture.database, storage.PreviewGenerationPolicy{Mode: storage.PreviewGenerationOnDemandOnly})
	now = now.Add(time.Hour)
	for _, job := range []storage.Job{first[storage.SeekAssetSprite], second[storage.SeekAssetPreview]} {
		if got := decide(fixture.service, job); got != (previewDecision{hold: true}) {
			t.Fatalf("on-demand-only backlog = %+v; want held", got)
		}
	}
	// A held job is never claimed, failed or deleted: it waits, queued.
	for _, job := range []storage.Job{first[storage.SeekAssetSprite], second[storage.SeekAssetSprite],
		first[storage.SeekAssetPreview], second[storage.SeekAssetPreview]} {
		stored, err := fixture.database.GetJob(context.Background(), fixture.library.ID, job.ID)
		if err != nil || stored.Status != storage.JobQueued || stored.Attempt != 0 {
			t.Fatalf("held job = %+v, %v", stored, err)
		}
	}
}

func TestPreviewGenerationHeldBacklogResumesInOrderWhenSwitchedBack(t *testing.T) {
	fixture := newSceneOpenAssetFixture(t, false, true)
	ctx := context.Background()
	var sprites []storage.Job
	for index := range 3 {
		_, jobs := backlogPresentation(t, fixture, fmt.Sprintf("resume-%d.mp4", index), byte('a'+index))
		sprites = append(sprites, jobs[storage.SeekAssetSprite])
		time.Sleep(2 * time.Millisecond) // distinct creation times, oldest first
	}
	list := func() []storage.Job {
		t.Helper()
		jobs, err := fixture.service.listBacklogLane(ctx, fixture.service.previewGenerationPolicy(ctx),
			storage.GeneratedAssetJobLaneSprite, laneSprite, 10, false)
		if err != nil {
			t.Fatal(err)
		}
		return jobs
	}
	setPreviewGeneration(t, fixture.database, storage.PreviewGenerationPolicy{Mode: storage.PreviewGenerationOnDemandOnly})
	if held := list(); len(held) != 0 {
		t.Fatalf("on-demand-only listed backlog sprites: %v", held)
	}
	setPreviewGeneration(t, fixture.database, storage.PreviewGenerationPolicy{Mode: storage.PreviewGenerationBackground})
	resumed := list()
	if len(resumed) != len(sprites) {
		t.Fatalf("background listed %d of %d held sprites", len(resumed), len(sprites))
	}
	for index, job := range resumed {
		if job.ID != sprites[index].ID || job.Status != storage.JobQueued {
			t.Fatalf("resumed backlog %d = %+v; want %s, queued, oldest first", index, job, sprites[index].ID)
		}
	}
}

// Marked (on-demand) jobs skip the policy, so they may use the GPU, but run
// within the lane's own limit: the policy never adds workers or launches.
func TestPreviewGenerationMarkedJobsBypassThePolicyWithinTheLanesLimit(t *testing.T) {
	fixture := newSceneOpenAssetFixture(t, false, true)
	fixture.service.SetSpriteWorkers(1)
	ctx := context.Background()
	setPreviewGeneration(t, fixture.database, storage.PreviewGenerationPolicy{Mode: storage.PreviewGenerationOnDemandOnly})
	var scenes []SceneOpenAssetRequest
	var sprites []storage.Job
	for index := range 4 {
		request, jobs := backlogPresentation(t, fixture, fmt.Sprintf("marked-%d.mp4", index), byte('a'+index))
		scenes = append(scenes, request)
		sprites = append(sprites, jobs[storage.SeekAssetSprite])
	}
	asked := scenes[1:]
	sceneIDs := make([]string, 0, len(asked))
	for _, scene := range asked {
		sceneIDs = append(sceneIDs, scene.SceneID)
	}
	if marked, err := fixture.database.PrioritizeSceneScrubbers(ctx, fixture.library.ID, sceneIDs,
		time.Now()); err != nil || marked != 2*len(asked) {
		t.Fatalf("marked = %d, %v; want each asked scene's preview and sprite", marked, err)
	}
	for _, job := range sprites[1:] {
		if got := decide(fixture.service, job); got != (previewDecision{}) {
			t.Fatalf("marked sprite decided %+v; want it to run on any device", got)
		}
	}
	if got := decide(fixture.service, sprites[0]); got != (previewDecision{hold: true}) {
		t.Fatalf("unasked sprite = %+v; want held", got)
	}
	if err := fixture.service.launchRunnable(ctx, map[workerLane]bool{laneSprite: true}); err != nil {
		t.Fatal(err)
	}
	fixture.service.mutex.Lock()
	launched := map[string]bool{}
	for id, lane := range fixture.service.launchLanes {
		if lane == laneSprite {
			launched[id] = true
		}
	}
	fixture.service.mutex.Unlock()
	limit := 2 * fixture.service.laneWaitingLimit(laneSprite)
	if len(launched) != limit || launched[sprites[0].ID] {
		t.Fatalf("launched %v; want %d marked sprites (the lane's limit) and never the unasked one", launched, limit)
	}
}

// The policy governs hover previews and scrubbers only: perceptual
// fingerprints and every other lane are left as they were.
func TestPreviewGenerationNeverGovernsFingerprintsOrOtherLanes(t *testing.T) {
	service := &Service{}
	policy := storage.PreviewGenerationPolicy{Mode: storage.PreviewGenerationOnDemandOnly}
	for _, lane := range []workerLane{laneFingerprint, lanePHashBackfill, laneSeekVideo, laneSceneOpenAsset,
		laneViewedPreview, laneInteractiveAsset, laneMetadata, laneGeneral} {
		if held := service.heldPreviewKinds(policy, lane); len(held) != 0 {
			t.Fatalf("lane %d holds %v", lane, held)
		}
		job := storage.Job{ID: "job", Type: storage.JobTypeGeneratedAsset, RequestJSON: []byte(`{"assetId":"asset"}`)}
		if kind, _ := service.governedPreviewKind(context.Background(), job, lane); kind != "" {
			t.Fatalf("lane %d governs %s", lane, kind)
		}
	}
	for _, kind := range storage.PreviewGenerationAssetTypes {
		if kind == storage.SeekAssetFingerprint || kind == storage.SeekAssetVTT || kind == storage.SeekAssetVideo {
			t.Fatalf("the policy governs %s", kind)
		}
	}
}

// A background-lane job whose asset cannot be read may be a hover preview: it
// is unmarked backlog under the policy, in software only, never exempt and
// never on a GPU, even when its scene was asked for.
func TestPreviewGenerationAssetReadFailureFailsClosed(t *testing.T) {
	fixture := newSceneOpenAssetFixture(t, false, true)
	ctx := context.Background()
	request, jobs := backlogPresentation(t, fixture, "unreadable.mp4", 'a')
	preview := jobs[storage.SeekAssetPreview]
	if lane := fixture.service.planRun(ctx, preview).lane; lane != laneGeneratedAsset {
		t.Fatalf("preview lane = %d; want the background lane", lane)
	}
	if marked, err := fixture.database.PrioritizeSceneScrubbers(ctx, fixture.library.ID,
		[]string{request.SceneID}, time.Now()); err != nil || marked == 0 {
		t.Fatalf("marked = %d, %v", marked, err)
	}
	now := time.Now()
	fixture.service.previewTrickle.now = func() time.Time { return now }
	// Every asset read fails, as a timeout or a dropped connection would.
	fixture.service.repository = failingAssetReads{Database: fixture.database, err: errors.New("connection reset")}

	setPreviewGeneration(t, fixture.database, storage.PreviewGenerationPolicy{Mode: storage.PreviewGenerationOnDemandOnly})
	if got := decide(fixture.service, preview); got != (previewDecision{hold: true}) {
		t.Fatalf("on demand only, unreadable asset = %+v; want held", got)
	}
	setPreviewGeneration(t, fixture.database, storage.PreviewGenerationPolicy{Mode: storage.PreviewGenerationTrickle,
		TricklePerHour: 6, BackgroundGPU: true})
	if got := decide(fixture.service, preview); got != (previewDecision{softwareOnly: true}) {
		t.Fatalf("trickle, unreadable asset = %+v; want a software start", got)
	}
	if got := decide(fixture.service, preview); got != (previewDecision{hold: true}) {
		t.Fatalf("trickle, unreadable asset inside the spacing = %+v; want held", got)
	}
	setPreviewGeneration(t, fixture.database, storage.PreviewGenerationPolicy{Mode: storage.PreviewGenerationBackground})
	if got := decide(fixture.service, preview); got != (previewDecision{softwareOnly: true}) {
		t.Fatalf("background, unreadable asset = %+v; want software only", got)
	}
}

// A file kept off the GPU is marked when a viewer asks, so in on demand only
// its preview and scrubber still run while viewed, in software.
func TestPreviewGenerationOnDemandRunsAQuarantinedFileInSoftware(t *testing.T) {
	fixture := newSceneOpenAssetFixture(t, false, true)
	ctx := context.Background()
	setPreviewGeneration(t, fixture.database, storage.PreviewGenerationPolicy{Mode: storage.PreviewGenerationOnDemandOnly})
	request, jobs := backlogPresentation(t, fixture, "kept-off-gpu.mp4", 'a')
	if _, err := fixture.database.RecordGPUFileStall(ctx, hardwarestall.FileStall{BlobID: request.BlobID,
		Operation: "sprite", Device: "test-gpu", Trigger: "watchdog", Source: "test"}); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []storage.SeekAssetKind{storage.SeekAssetSprite, storage.SeekAssetPreview} {
		if got := decide(fixture.service, jobs[kind]); got != (previewDecision{hold: true}) {
			t.Fatalf("unviewed %s = %+v; want held", kind, got)
		}
	}
	if marked, err := fixture.database.PrioritizeSceneScrubbers(ctx, fixture.library.ID,
		[]string{request.SceneID}, time.Now()); err != nil || marked != 2 {
		t.Fatalf("marked = %d, %v; want the quarantined file's preview and sprite", marked, err)
	}
	for _, kind := range []storage.SeekAssetKind{storage.SeekAssetSprite, storage.SeekAssetPreview} {
		if got := decide(fixture.service, jobs[kind]); got != (previewDecision{softwareOnly: true}) {
			t.Fatalf("viewed %s of a file kept off the GPU = %+v; want a software start", kind, got)
		}
	}
}
