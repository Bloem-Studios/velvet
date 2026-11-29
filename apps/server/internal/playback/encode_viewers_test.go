package playback

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
	"github.com/Velvet-Project/velvet-server/internal/transcode"
)

// stageDelivery is a delivery service over a real package stage, with the
// encoder memory, for publishing through a flight by hand.
func stageDelivery(t *testing.T, budget int64) (*DeliveryService, *directPlayCatalog, storage.PlaybackSessionWork,
	string) {
	t.Helper()
	plan, err := json.Marshal(transcode.Plan{Intent: transcode.IntentTranscode,
		Video:    transcode.Stream{Action: transcode.ActionTranscode, OutputCodec: "h264"},
		Audio:    transcode.Stream{Action: transcode.ActionTranscode, OutputCodec: "aac"},
		Subtitle: transcode.Stream{Action: transcode.ActionOmit}, BitrateBudget: budget, EncodeEnvelope: testEnvelope,
		ExpectedWidth: 320, ExpectedHeight: 180})
	if err != nil {
		t.Fatal(err)
	}
	repository := &progressiveRepository{published: make(chan []storage.CreatePlaybackResourceParams, 100),
		done: make(chan []storage.CreatePlaybackResourceParams, 10)}
	memory := &directPlayCatalog{}
	work := storage.PlaybackSessionWork{Session: storage.PlaybackSession{Intent: "transcode",
		StreamPlanJSON: string(plan), Executor: "nvidia", ExecutorDevice: "0"}}
	return &DeliveryService{repository: memoryRepository{repository, memory}}, memory, work, ""
}

func viewerWork(work storage.PlaybackSessionWork, id string) storage.PlaybackSessionWork {
	work.Session.ID = id
	return work
}

// flightOf is a flight with one viewer, its producer publishing root.
func flightOf(service *DeliveryService, work storage.PlaybackSessionWork, root, viewer string,
	started bool) (*packagePublisher, *packageClient) {
	client := &packageClient{ctx: context.Background(), publisher: newPackagePublisher(service, viewerWork(work, viewer), ""),
		done: make(chan error, 1)}
	flight := &packageFlight{clients: map[string]*packageClient{viewer: client}, cancel: func() {}}
	producer := newPackagePublisher(service, viewerWork(work, "producer"), root)
	producer.broadcast, producer.started = flight, started
	return producer, client
}

// A regression case: an encode already playing for one viewer has segments over
// twice its budget (scene cuts) without a confirmed overshoot. A viewer who
// joins gets the published playlist: no first-fragment rule, no failure,
// no encoder memory. Only the producer's first publication runs that rule.
func TestAJoiningViewerNeverRunsTheFirstFragmentRule(t *testing.T) {
	root, ffprobe := realHLSPackageFor(t, "3.0", 8) // about 2 Mbit/s in 2 s segments
	service, memory, work, _ := stageDelivery(t, 800_000)
	service.config = DeliveryConfig{FFprobePath: ffprobe, PersistentRoot: t.TempDir(), Startup: NewStartupTracker()}
	noteStageExecutor(root, "nvidia")
	defer forgetStage(root)

	producer, joiner := flightOf(service, work, root, "viewer-b", true)
	if err := producer.publish(context.Background(), false); err != nil {
		t.Fatalf("a joining viewer failed the published encode: %v", err)
	}
	select {
	case err := <-joiner.done:
		t.Fatalf("the joining viewer was dropped: %v", err)
	default:
	}
	if !joiner.publisher.started || len(memory.recordedAt) != 0 {
		t.Fatalf("joiner started=%t, encoder memory %#v", joiner.publisher.started, memory.failures)
	}

	// The producer's own first publication does run it.
	first, _ := flightOf(service, work, root, "viewer-c", false)
	var early *earlyOvershootError
	if err := first.publish(context.Background(), false); !errors.As(err, &early) || len(memory.recordedAt) != 1 {
		t.Fatalf("the first publication: %v, memory %d", err, len(memory.recordedAt))
	}
}

// One heavy first segment holds publication, but the producer's progress
// (for a first-output stall check) still counts the segment.
func TestProducerProgressCountsAHeldFirstSegment(t *testing.T) {
	root, ffprobe := realHLSPackageFor(t, "3.0", 2) // one 2 s segment at about 2 Mbit/s
	service, _, work, _ := stageDelivery(t, 800_000)
	service.config = DeliveryConfig{FFprobePath: ffprobe, PersistentRoot: t.TempDir(), Startup: NewStartupTracker()}
	noteStageExecutor(root, "nvidia")
	defer forgetStage(root)
	producer, viewer := flightOf(service, work, root, "viewer", false)
	if err := producer.publish(context.Background(), false); err != nil {
		t.Fatalf("a heavy first segment failed instead of waiting: %v", err)
	}
	segments, first := producer.ProducerProgress()
	if viewer.publisher.started || producer.started || segments != 1 || first.IsZero() {
		t.Fatalf("started=%t segments=%d first=%v, want a held publication with one produced segment",
			viewer.publisher.started, segments, first)
	}
}

// An attempt reset clears a held playlist, so a retry's identical first
// playlist is checked again.
func TestAttemptResetClearsTheHeldPlaylist(t *testing.T) {
	publisher := &packagePublisher{held: "#EXTM3U\n#EXTINF:2.0,\nsegment-000000.m4s\n"}
	publisher.resetUnpublished()
	if publisher.held != "" {
		t.Fatal("the held playlist survived the attempt reset")
	}
}

// finalBlockingRepository holds viewer A's completion until released.
type finalBlockingRepository struct {
	*progressiveRepository
	entered, release chan struct{}
	once             sync.Once
}

func (repository *finalBlockingRepository) CompletePlaybackSession(ctx context.Context, id string,
	resources []storage.CreatePlaybackResourceParams) ([]storage.PlaybackResource, error) {
	if id == "viewer-a" {
		repository.once.Do(func() { close(repository.entered) })
		<-repository.release
	}
	return repository.progressiveRepository.CompletePlaybackSession(ctx, id, resources)
}

// A regression case: viewer B joins while viewer A's final publication is being
// written. B must not be woken with success and no resources: it is refused
// by the finishing encode and gets the package (cached) by a new one.
func TestAViewerJoiningDuringTheFinalPublicationGetsThePackage(t *testing.T) {
	fixture := newEncodeFixture(t, 4)
	plan, _ := json.Marshal(transcode.Plan{Intent: transcode.IntentTranscode,
		Video:    transcode.Stream{Action: transcode.ActionTranscode, OutputCodec: "h264"},
		Audio:    transcode.Stream{Action: transcode.ActionOmit},
		Subtitle: transcode.Stream{Action: transcode.ActionOmit}, ExpectedDurationMS: 4000,
		ExpectedWidth: 320, ExpectedHeight: 180})
	inner := &progressiveRepository{
		deliveryRepositoryStub: deliveryRepositoryStub{work: storage.PlaybackSessionWork{
			Session:      storage.PlaybackSession{Intent: "transcode", StreamPlanJSON: string(plan), Executor: "software"},
			SourceSHA256: fixture.sourceSHA,
			Locations:    []storage.PlaybackLocation{{SourceRoot: fixture.source, RelativePath: "fixture.mp4"}},
		}}, published: make(chan []storage.CreatePlaybackResourceParams, 100),
		done: make(chan []storage.CreatePlaybackResourceParams, 2),
	}
	repository := &finalBlockingRepository{progressiveRepository: inner, entered: make(chan struct{}),
		release: make(chan struct{})}
	service, err := NewDeliveryService(repository, DeliveryConfig{FFmpegPath: fixture.ffmpeg, FFprobePath: fixture.ffprobe,
		RuntimeRoot: t.TempDir(), PersistentRoot: t.TempDir(), Timeout: time.Minute, Concurrency: 2,
		Startup: NewStartupTracker()})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	if err := service.Start(context.Background(), "viewer-a"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-repository.entered:
	case <-time.After(45 * time.Second):
		t.Fatal("viewer A's final publication never ran")
	}
	if err := service.Start(context.Background(), "viewer-b"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(500 * time.Millisecond) // B reaches the finishing encode
	close(repository.release)
	for completed := 0; completed < 2; completed++ {
		select {
		case <-inner.done:
		case <-time.After(45 * time.Second):
			t.Fatalf("%d of 2 viewers completed: the late viewer got no package", completed)
		}
	}
}

// A regression case: a playable 4K Dolby Vision file (profile 8, not read yet)
// and a 1080p SDR file. The SDR one ranks first only while the profile is
// unknown; the Dolby Vision one is read and wins.
func TestAPlayableDolbyVisionCandidateIsReadBeforeALesserSDRWins(t *testing.T) {
	files := newDolbyVisionFiles(t.TempDir())
	sdr := unprobedDolbyVision(t, files.root, "sdr")
	sdr.HDRFormat, sdr.BitDepth, sdr.VideoProfile, sdr.VideoCodec = "", 8, "High", "h264"
	sdr.Width, sdr.Height = 1920, 1080
	catalog := &directPlayCatalog{presentation: flatPresentation(),
		renditions: []storage.Rendition{sdr, unprobedDolbyVision(t, files.root, "dv")}}
	service := newDirectPlayService(catalog)
	reads := 0
	service.SetDolbyVisionProbe(files, func(context.Context, *os.File) (storage.DolbyVisionConfiguration, error) {
		reads++
		return storage.DolbyVisionConfiguration{Profile: 8, Level: 6, Compatibility: 1}, nil
	})
	plan, err := service.Resolve(context.Background(), "scene", dolbyVisionRequest())
	if err != nil || reads != 1 || plan.Intent != IntentDirect || plan.Rendition.ID != "dv" {
		t.Fatalf("plan %s of %s after %d reads (err=%v), want the 4K Dolby Vision file direct", plan.Intent,
			plan.Rendition.ID, reads, err)
	}
}

// replacedFiles resolves a rendition to another blob than the plan saw.
type replacedFiles struct{ *dolbyVisionFiles }

func (files replacedFiles) ResolveRenditionOriginal(ctx context.Context, sceneID,
	renditionID string) (storage.OriginalMediaLocation, error) {
	original, err := files.dolbyVisionFiles.ResolveRenditionOriginal(ctx, sceneID, renditionID)
	original.BlobID = "blob-replacement"
	return original, err
}

// A race: the rendition was replaced between the plan and the read.
// The profile read from the replacement is never kept, nor stored, under
// the blob the plan saw; this play tone-maps.
func TestAReplacedRenditionNeverPoisonsAnotherBlobsProfile(t *testing.T) {
	files := newDolbyVisionFiles(t.TempDir())
	catalog := &directPlayCatalog{presentation: flatPresentation(),
		renditions: []storage.Rendition{unprobedDolbyVision(t, files.root, "dv")}}
	service := newDirectPlayService(catalog)
	service.SetDolbyVisionProbe(replacedFiles{files}, func(context.Context, *os.File) (storage.DolbyVisionConfiguration, error) {
		return storage.DolbyVisionConfiguration{Profile: 8, Level: 6, Compatibility: 1}, nil
	})
	plan, err := service.Resolve(context.Background(), "scene", dolbyVisionRequest())
	if err != nil || !plan.Streams.ToneMapHDR {
		t.Fatalf("plan tone-map %t err=%v, want the unknown profile tone-mapped", plan.Streams.ToneMapHDR, err)
	}
	if _, stored := files.storedProfile(t, "blob-dv", 100*time.Millisecond); stored {
		t.Fatal("the replacement's profile was stored under the original blob")
	}
	service.dolbyVision.mu.Lock()
	_, cached := service.dolbyVision.known["blob-dv"]
	service.dolbyVision.mu.Unlock()
	if cached {
		t.Fatal("the replacement's profile was cached under the original blob")
	}
}

// Copied audio of unknown bitrate shares the measured total, so a
// conversion with it is never remembered (its package still never cached).
func TestCopiedAudioOfUnknownBitrateIsNeverRemembered(t *testing.T) {
	unknownAudio := vp94K()
	unknownAudio.AudioBitrate = 0
	service, _ := envelopeCatalog(unknownAudio)
	capabilities := webCapabilities(3840, 2160, "h264")
	capabilities.MaxBitrate = 16_000_000
	request := Request{ClientXRMode: "theater", Capabilities: capabilities}
	plan, err := service.Resolve(context.Background(), "scene", request)
	if err != nil || plan.Streams.Audio.Action != transcode.ActionCopy || plan.Streams.EncodeEnvelope != "" {
		t.Fatalf("audio %s envelope %q err=%v, want no envelope", plan.Streams.Audio.Action,
			plan.Streams.EncodeEnvelope, err)
	}
	known, _ := envelopeCatalog(vp94K())
	if plan, err := known.Resolve(context.Background(), "scene", request); err != nil ||
		plan.Streams.EncodeEnvelope == "" {
		t.Fatalf("known copied audio lost the envelope: %q err=%v", plan.Streams.EncodeEnvelope, err)
	}
}

// An encode that finished before its first publication (held, or it outran
// it) is judged by the first-fragment rule as a whole: two segments at twice
// the budget remember the encoder; a smaller overshoot fails the attempt
// without remembering it.
func TestAnUnpublishedPackageIsJudgedByTheFirstFragmentRule(t *testing.T) {
	for _, test := range []struct {
		name     string
		size     int64
		remember bool
	}{
		{"twice the budget", onBudgetSegment * 3, true},
		{"over the tolerance only", onBudgetSegment * 3 / 2, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			catalog := &directPlayCatalog{}
			delivery := &DeliveryService{repository: overshootRepository{&deliveryRepositoryStub{}, catalog}}
			session := conversionSession(t, transcode.Plan{BitrateBudget: 1_000_000, EncodeEnvelope: testEnvelope})
			session.Executor, session.ExecutorDevice = "nvidia", "0"
			noteStageExecutor(root, "nvidia")
			defer forgetStage(root)
			writeSegments(t, root, test.size, test.size, test.size)
			if err := delivery.validateDeliveredMedia(context.Background(), root, session, 0); err == nil {
				t.Fatal("an unpublished package over its budget passed")
			}
			if remembered := len(catalog.recordedAt) == 1; remembered != test.remember {
				t.Fatalf("remembered=%t, want %t", remembered, test.remember)
			}
		})
	}
}
