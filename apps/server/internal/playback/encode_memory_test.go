package playback

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
	"github.com/Velvet-Project/velvet-server/internal/transcode"
)

// The encoder's playlist names a segment it never wrote: the encode's own
// failure, so the viewer (through followPackage) gets one software retry.
func TestMissingProducerSegmentRetriesInSoftwareOnce(t *testing.T) {
	fixture := newEncodeFixture(t, 6)
	missing := "printf 'x' > init.mp4\n" +
		"printf '#EXTM3U\\n#EXT-X-VERSION:7\\n#EXT-X-MAP:URI=\"init.mp4\"\\n#EXTINF:2.0,\\nsegment-000000.m4s\\n' > media.m3u8\n" +
		"exec sleep 60\n"
	service, repository, _, _ := fixture.delivery(t, transcode.Plan{ExpectedDurationMS: 6000},
		fixture.hardwareWrapper(t, missing), fixture.ffprobe, 1)
	if err := service.Start(context.Background(), "viewer"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-repository.done:
	case <-time.After(60 * time.Second):
		t.Fatalf("the viewer never completed; encodes %q", fixture.log(t))
	}
	if log := fixture.log(t); log != "hardware\nsoftware\n" {
		t.Fatalf("encodes = %q, want one hardware attempt and one software retry", log)
	}
}

// One viewer's output check (up to 15 s) never holds the shared encode's
// lock: a viewer joining meanwhile is added at once.
func TestJoiningViewerNeverWaitsForAnotherViewersOutputCheck(t *testing.T) {
	fixture := newEncodeFixture(t, 8)
	marker := filepath.Join(t.TempDir(), "probing-a")
	slowProbe := filepath.Join(t.TempDir(), "ffprobe")
	script := "#!/bin/sh\ncase \"$*\" in */playback/viewer-a/.snapshot-*) : > " + shellQuote(marker) +
		"; sleep 3;; esac\nexec " + shellQuote(fixture.ffprobe) + " \"$@\"\n"
	if err := os.WriteFile(slowProbe, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	service, repository, _, _ := fixture.delivery(t, transcode.Plan{ExpectedDurationMS: 8000},
		fixture.hardwareWrapper(t, fixture.libx264Hardware("")), slowProbe, 1)
	if err := service.Start(context.Background(), "viewer-a"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		if _, err := os.Stat(marker); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("viewer A's output check never ran; encodes %q", fixture.log(t))
		}
		time.Sleep(20 * time.Millisecond)
	}
	work := repository.work
	work.Session.ID = "viewer-x"
	service.mu.Lock()
	flight := service.flights[playbackPackageKey(work)]
	service.mu.Unlock()
	if flight == nil {
		t.Fatal("no shared encode is running")
	}
	joined := time.Now()
	if joined, _ := flight.add(&packageClient{ctx: context.Background(), publisher: newPackagePublisher(service, work, ""),
		done: make(chan error, 1)}); !joined {
		t.Fatal("the shared encode refused a viewer")
	}
	waited := time.Since(joined)
	flight.remove("viewer-x")
	if waited > time.Second {
		t.Fatalf("a joining viewer waited %s for another viewer's output check", waited)
	}
}

// writeSegments appends 2 s segments of the given sizes to a stage's
// playlist, as an encoder publishes them.
func writeSegments(t *testing.T, root string, sizes ...int64) {
	t.Helper()
	entries, _ := filepath.Glob(filepath.Join(root, "segment-*.m4s"))
	playlist := "#EXTM3U\n#EXT-X-MAP:URI=\"init.mp4\"\n"
	for index := range entries {
		playlist += fmt.Sprintf("#EXTINF:2.0,\nsegment-%06d.m4s\n", index)
	}
	for offset, size := range sizes {
		name := fmt.Sprintf("segment-%06d.m4s", len(entries)+offset)
		if err := os.WriteFile(filepath.Join(root, name), make([]byte, size), 0o600); err != nil {
			t.Fatal(err)
		}
		playlist += "#EXTINF:2.0,\n" + name + "\n"
	}
	if err := os.WriteFile(filepath.Join(root, "init.mp4"), []byte("init"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "media.m3u8"), []byte(playlist), 0o600); err != nil {
		t.Fatal(err)
	}
}

// A 1 Mbit/s budget: a 2 s segment of 250 kB is on budget.
const onBudgetSegment = 250_000

func publishedStage(t *testing.T) (*DeliveryService, *directPlayCatalog, storage.PlaybackSession, string) {
	t.Helper()
	root := t.TempDir()
	catalog := &directPlayCatalog{}
	delivery := &DeliveryService{repository: overshootRepository{&deliveryRepositoryStub{}, catalog}}
	session := conversionSession(t, transcode.Plan{BitrateBudget: 1_000_000, EncodeEnvelope: testEnvelope})
	session.Executor, session.ExecutorDevice = "nvidia", "0"
	noteStageExecutor(root, "nvidia")
	markStagePublished(root)
	t.Cleanup(func() { forgetStage(root) })
	return delivery, catalog, session, root
}

// One burst (a first 20 s window at about 1.3x) that the next window
// averages out is not remembered; the package is still never cached.
func TestOneBurstIsNotRememberedButASustainedOvershootIs(t *testing.T) {
	delivery, catalog, session, root := publishedStage(t)
	for segment := range 20 {
		size := int64(onBudgetSegment)
		if segment == 1 {
			size = onBudgetSegment * 4 // one large segment: the window runs at 1.3x
		}
		writeSegments(t, root, size)
		delivery.checkRunningBitrate(context.Background(), root, session)
	}
	if len(catalog.recordedAt) != 0 {
		t.Fatalf("one burst was remembered: %#v", catalog.failures)
	}
	if !takeStageUncacheable(root) {
		t.Fatal("a package with a window over budget was left cacheable")
	}

	delivery, catalog, session, root = publishedStage(t)
	for range 20 {
		writeSegments(t, root, onBudgetSegment*14/10)
		delivery.checkRunningBitrate(context.Background(), root, session)
		// Polls with nothing new never count as a window.
		delivery.checkRunningBitrate(context.Background(), root, session)
	}
	if len(catalog.recordedAt) != 1 {
		t.Fatalf("a sustained 1.4x overshoot was remembered %d times, want once", len(catalog.recordedAt))
	}
	if len(remembered(catalog)) != 1 {
		t.Fatalf("remembered under %#v", catalog.failures)
	}
}

// The first fragments fail only on two segments at twice the budget; one
// heavy keyframe segment waits for the next one, which decides.
func TestEarlyCheckNeedsTwoSegmentsAtTwiceTheBudget(t *testing.T) {
	delivery := &DeliveryService{}
	session := conversionSession(t, transcode.Plan{BitrateBudget: 1_000_000})
	check := func(sizes ...int64) error {
		root := t.TempDir()
		writeSegments(t, root, sizes...)
		return delivery.validateDeliveredMedia(context.Background(), root, session, 2*time.Second)
	}
	if err := check(onBudgetSegment * 5); !errors.Is(err, errEarlyBitrateUndecided) {
		t.Fatalf("one heavy first segment: %v, want to wait for the next", err)
	}
	if err := check(onBudgetSegment*5, onBudgetSegment); err != nil {
		t.Fatalf("a heavy keyframe followed by an on-budget segment failed: %v", err)
	}
	var early *earlyOvershootError
	if err := check(onBudgetSegment*5, onBudgetSegment*5); !errors.As(err, &early) {
		t.Fatalf("two segments at five times the budget: %v", err)
	}
}

// The envelope separates inputs and budgets the encoder treats differently,
// and matches the same input in the same band.
func TestEnvelopeSeparatesInputsAndFineBudgets(t *testing.T) {
	source := vp94K()
	plan := func(budget int64) transcode.Plan {
		return transcode.Plan{Video: transcode.Stream{Action: transcode.ActionTranscode, OutputCodec: "h264"},
			ExpectedWidth: 3840, ExpectedHeight: 2160, BitrateBudget: budget}
	}
	tenBit := source
	tenBit.VideoProfile, tenBit.BitDepth = "Profile 2", 10
	hdr := tenBit
	hdr.HDRFormat = "hdr10"
	chroma := source
	chroma.ChromaSubsampling = "444"
	base := encodeEnvelope(plan(16_000_000), source)
	for name, other := range map[string]string{
		"10-bit":         encodeEnvelope(plan(16_000_000), tenBit),
		"HDR10":          encodeEnvelope(plan(16_000_000), hdr),
		"4:4:4":          encodeEnvelope(plan(16_000_000), chroma),
		"30 Mbit/s":      encodeEnvelope(plan(30_000_000), source),
		"20 Mbit/s":      encodeEnvelope(plan(20_000_000), source),
		"another codec":  encodeEnvelope(plan(16_000_000), hevc8K("h")),
		"another output": encodeEnvelope(transcode.Plan{Video: transcode.Stream{OutputCodec: "hevc"}}, source),
		"another frame rate": encodeEnvelope(transcode.Plan{Video: transcode.Stream{OutputCodec: "h264"},
			ExpectedWidth: 3840, ExpectedHeight: 2160, BitrateBudget: 16_000_000, ExpectedFrameRate: 60}, source),
	} {
		if other == base {
			t.Errorf("%s shares the envelope %q", name, base)
		}
	}
	if same := encodeEnvelope(plan(17_000_000), source); same != base {
		t.Fatalf("the same input in the same band differs: %q vs %q", same, base)
	}
	if _, ok := parseEncodeEnvelope(base); !ok || strings.Count(base, ";") != 2 {
		t.Fatalf("envelope %q is not a memory key", base)
	}
}

// A remembered 10-bit conversion never benches an 8-bit one on the encoder.
func TestTenBitOvershootDoesNotBenchAnEightBitConversion(t *testing.T) {
	tenBit := vp94K()
	tenBit.VideoProfile, tenBit.BitDepth = "Profile 2", 10
	service, catalog := envelopeCatalog(tenBit)
	capabilities := webCapabilities(3840, 2160, "h264")
	capabilities.MaxBitrate = 30_000_000
	request := Request{ClientXRMode: "theater", Capabilities: capabilities}
	plan, err := service.Resolve(context.Background(), "scene", request)
	if err != nil || plan.Streams.EncodeEnvelope == "" {
		t.Fatalf("10-bit plan envelope %q err=%v", plan.Streams.EncodeEnvelope, err)
	}
	delivery := &DeliveryService{repository: overshootRepository{&deliveryRepositoryStub{}, catalog}}
	delivery.rememberOvershoot(context.Background(), storage.PlaybackSession{Executor: "nvidia",
		ExecutorDevice: "0"}, plan.Streams, "nvidia")
	if again, err := service.Resolve(context.Background(), "scene", request); err != nil ||
		again.Executor.Preferred != "software" {
		t.Fatalf("the 10-bit conversion kept the encoder: %s err=%v", again.Executor.Preferred, err)
	}
	catalog.renditions = []storage.Rendition{vp94K()}
	if eight, err := service.Resolve(context.Background(), "scene", request); err != nil ||
		eight.Executor.Preferred != "nvidia" {
		t.Fatalf("an 8-bit conversion was benched: %s err=%v", eight.Executor.Preferred, err)
	}
}

// countingStore counts stores per blob and the most at once.
type countingStore struct {
	*dolbyVisionFiles
	mu            sync.Mutex
	active, most  int
	perBlob       map[string]int
	delay         time.Duration
	storesSettled sync.WaitGroup
}

func (store *countingStore) SetInspectionDolbyVision(ctx context.Context, blobID string,
	configuration storage.DolbyVisionConfiguration) error {
	store.mu.Lock()
	store.active++
	store.most = max(store.most, store.active)
	store.perBlob[blobID]++
	store.mu.Unlock()
	time.Sleep(store.delay)
	store.mu.Lock()
	store.active--
	store.mu.Unlock()
	store.storesSettled.Done()
	return nil
}

// 128 concurrent plans of one Dolby Vision file read it once and store it
// once; many files are stored one at a time.
func TestConcurrentPlansReadAndStoreADolbyVisionProfileOnce(t *testing.T) {
	files := newDolbyVisionFiles(t.TempDir())
	store := &countingStore{dolbyVisionFiles: files, perBlob: map[string]int{}, delay: 20 * time.Millisecond}
	store.storesSettled.Add(1)
	catalog := &directPlayCatalog{presentation: flatPresentation(),
		renditions: []storage.Rendition{unprobedDolbyVision(t, files.root, "dv")}}
	service := newDirectPlayService(catalog)
	var probes atomic.Int32
	service.SetDolbyVisionProbe(store, func(context.Context, *os.File) (storage.DolbyVisionConfiguration, error) {
		probes.Add(1)
		time.Sleep(50 * time.Millisecond)
		return storage.DolbyVisionConfiguration{Profile: 8, Level: 6, Compatibility: 1}, nil
	})
	var plans sync.WaitGroup
	for range 128 {
		plans.Add(1)
		go func() {
			defer plans.Done()
			if plan, err := service.Resolve(context.Background(), "scene", dolbyVisionRequest()); err != nil ||
				plan.Intent != IntentDirect {
				t.Errorf("plan %s err=%v", plan.Intent, err)
			}
		}()
	}
	plans.Wait()
	store.storesSettled.Wait()
	time.Sleep(50 * time.Millisecond)
	store.mu.Lock()
	stores, most := store.perBlob["blob-dv"], store.most
	store.mu.Unlock()
	if probes.Load() != 1 || stores != 1 || most != 1 {
		t.Fatalf("probes=%d stores=%d most at once=%d, want one read and one store", probes.Load(), stores, most)
	}

	// Many files: one write at a time, each blob written once.
	writer := newDolbyVisionWriter(store)
	store.storesSettled.Add(20)
	for blob := range 20 {
		writer.enqueue(fmt.Sprintf("blob-%02d", blob), storage.DolbyVisionConfiguration{Profile: 8})
		writer.enqueue(fmt.Sprintf("blob-%02d", blob), storage.DolbyVisionConfiguration{Profile: 8})
	}
	store.storesSettled.Wait()
	store.mu.Lock()
	defer store.mu.Unlock()
	if store.most != 1 || store.perBlob["blob-07"] != 1 {
		t.Fatalf("most stores at once=%d, blob-07 stored %d times", store.most, store.perBlob["blob-07"])
	}
}

// A source path that never resolves (a sleeping disk) is abandoned at the
// deadline, and abandoned resolutions never pile up.
func TestStuckSourceResolutionsDoNotPileUp(t *testing.T) {
	release := make(chan struct{})
	var active, most atomic.Int32
	previous := resolveSourcePath
	resolveSourcePath = func(storage.PlaybackLocation) (string, error) {
		now := active.Add(1)
		for {
			seen := most.Load()
			if now <= seen || most.CompareAndSwap(seen, now) {
				break
			}
		}
		<-release
		active.Add(-1)
		return "", errors.New("released")
	}
	defer func() {
		close(release)
		for active.Load() > 0 {
			time.Sleep(5 * time.Millisecond)
		}
		resolveSourcePath = previous
	}()
	var calls sync.WaitGroup
	for range 50 {
		calls.Add(1)
		go func() {
			defer calls.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
			defer cancel()
			if _, err := openInspectedWithin(ctx, storage.PlaybackLocation{}, 0, time.Time{}); !errors.Is(err,
				context.DeadlineExceeded) {
				t.Errorf("a stuck resolution returned %v", err)
			}
		}()
	}
	calls.Wait()
	if most.Load() > int32(cap(resolveSlots)) {
		t.Fatalf("%d stuck resolutions ran at once, want at most %d", most.Load(), cap(resolveSlots))
	}
}

// A winning SDR choice never waits on a losing Dolby Vision candidate.
func TestWinningSDRNeverWaitsOnALosingDolbyVisionCandidate(t *testing.T) {
	files := newDolbyVisionFiles(t.TempDir())
	sdr := unprobedDolbyVision(t, files.root, "sdr")
	sdr.HDRFormat, sdr.BitDepth, sdr.VideoProfile, sdr.VideoCodec = "", 8, "High", "h264"
	dv := unprobedDolbyVision(t, files.root, "dv")
	dv.Width, dv.Height = 1920, 1080
	catalog := &directPlayCatalog{presentation: flatPresentation(), renditions: []storage.Rendition{sdr, dv}}
	service := newDirectPlayService(catalog)
	service.SetDolbyVisionProbe(files, func(context.Context, *os.File) (storage.DolbyVisionConfiguration, error) {
		t.Error("a losing Dolby Vision candidate was read")
		time.Sleep(3 * time.Second)
		return storage.DolbyVisionConfiguration{}, errors.New("unexpected")
	})
	started := time.Now()
	plan, err := service.Resolve(context.Background(), "scene", dolbyVisionRequest())
	if err != nil || plan.Intent != IntentDirect || time.Since(started) > time.Second {
		t.Fatalf("plan %s in %s err=%v", plan.Intent, time.Since(started), err)
	}
}
