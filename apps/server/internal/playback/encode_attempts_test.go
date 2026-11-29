package playback

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
	"github.com/Velvet-Project/velvet-server/internal/transcode"
)

// The producer's progress belongs to the current attempt: a hardware
// attempt that wrote three segments and failed before publishing leaves
// nothing behind, and the software attempt's first segment sets a fresh
// time. Readers always see a coherent count and time.
func TestProducerProgressStartsAgainWithEachAttempt(t *testing.T) {
	root := t.TempDir()
	producer := &packagePublisher{raw: root}
	writeSegments(t, root, onBudgetSegment, onBudgetSegment, onBudgetSegment)
	producer.noteProducerProgress()
	if segments, first := producer.ProducerProgress(); segments != 3 || first.IsZero() {
		t.Fatalf("hardware attempt progress %d at %v", segments, first)
	}
	hardwareFirst := time.Now()

	// The hardware attempt fails before publishing; the stage is cleared
	// and the software attempt starts on the same publisher.
	if err := os.RemoveAll(root); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(root, 0o750); err != nil {
		t.Fatal(err)
	}
	producer.resetUnpublished()
	producer.noteProducerProgress()
	if segments, first := producer.ProducerProgress(); segments != 0 || !first.IsZero() {
		t.Fatalf("after the reset: %d segments at %v, want none", segments, first)
	}
	time.Sleep(10 * time.Millisecond)
	writeSegments(t, root, onBudgetSegment)
	producer.noteProducerProgress()
	if segments, first := producer.ProducerProgress(); segments != 1 || !first.After(hardwareFirst) {
		t.Fatalf("software attempt progress %d at %v, want a fresh first segment", segments, first)
	}

	// Concurrent readers never see a count without its time.
	stop := make(chan struct{})
	var readers sync.WaitGroup
	torn := 0
	var mu sync.Mutex
	for range 4 {
		readers.Add(1)
		go func() {
			defer readers.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				if segments, first := producer.ProducerProgress(); segments > 0 && first.IsZero() {
					mu.Lock()
					torn++
					mu.Unlock()
				}
			}
		}()
	}
	for range 1000 {
		producer.resetUnpublished()
		producer.noteProducerProgress()
	}
	close(stop)
	readers.Wait()
	if torn != 0 {
		t.Fatalf("%d reads saw a segment count without its first-segment time", torn)
	}
}

// A race, before the read: the source path is replaced after it was
// resolved. The file opened is not the one the blob was inspected as, so
// nothing is read or stored and this play tone-maps.
func TestADolbyVisionSourceReplacedBeforeTheReadIsNeverRead(t *testing.T) {
	files := newDolbyVisionFiles(t.TempDir())
	catalog := &directPlayCatalog{presentation: flatPresentation(),
		renditions: []storage.Rendition{unprobedDolbyVision(t, files.root, "dv")}}
	service := newDirectPlayService(catalog)
	reads := 0
	service.SetDolbyVisionProbe(files, func(context.Context, *os.File) (storage.DolbyVisionConfiguration, error) {
		reads++
		return storage.DolbyVisionConfiguration{Profile: 8}, nil
	})
	previous := resolveSourcePath
	resolveSourcePath = func(location storage.PlaybackLocation) (string, error) {
		path, err := previous(location)
		if err == nil {
			// Another file takes the path between resolution and the read.
			replacement := path + ".new"
			if writeErr := os.WriteFile(replacement, []byte("another, longer file"), 0o600); writeErr != nil {
				return "", writeErr
			}
			err = os.Rename(replacement, path)
		}
		return path, err
	}
	defer func() { resolveSourcePath = previous }()
	plan, err := service.Resolve(context.Background(), "scene", dolbyVisionRequest())
	if err != nil || reads != 0 || !plan.Streams.ToneMapHDR {
		t.Fatalf("reads=%d tone-map=%t err=%v, want the replaced file never read", reads, plan.Streams.ToneMapHDR, err)
	}
	if _, stored := files.storedProfile(t, "blob-dv", 100*time.Millisecond); stored {
		t.Fatal("a replaced file's profile was stored")
	}
}

// A race, during the read: the path is replaced while the probe
// runs. The probe reads the file that was opened and checked, never the
// replacement, so the inspected file's own profile is stored.
func TestADolbyVisionSourceReplacedDuringTheReadIsNotWhatIsRead(t *testing.T) {
	files := newDolbyVisionFiles(t.TempDir())
	rendition := unprobedDolbyVision(t, files.root, "dv")
	path := filepath.Join(files.root, "dv.mp4")
	if err := os.WriteFile(path, []byte("profile 8"), 0o600); err != nil {
		t.Fatal(err)
	}
	catalog := &directPlayCatalog{presentation: flatPresentation(), renditions: []storage.Rendition{rendition}}
	service := newDirectPlayService(catalog)
	service.SetDolbyVisionProbe(files, func(_ context.Context, file *os.File) (storage.DolbyVisionConfiguration, error) {
		replacement := path + ".new"
		if err := os.WriteFile(replacement, []byte("profile 7 from elsewhere"), 0o600); err != nil {
			return storage.DolbyVisionConfiguration{}, err
		}
		if err := os.Rename(replacement, path); err != nil {
			return storage.DolbyVisionConfiguration{}, err
		}
		content := make([]byte, 64)
		count, _ := file.ReadAt(content, 0)
		if strings.HasPrefix(string(content[:count]), "profile 7") {
			return storage.DolbyVisionConfiguration{Profile: 7}, nil
		}
		return storage.DolbyVisionConfiguration{Profile: 8, Level: 6, Compatibility: 1}, nil
	})
	plan, err := service.Resolve(context.Background(), "scene", dolbyVisionRequest())
	if err != nil || plan.Intent != IntentDirect {
		t.Fatalf("plan %s err=%v, want the inspected profile 8 copied", plan.Intent, err)
	}
	if profile, stored := files.storedProfile(t, "blob-dv", 2*time.Second); !stored || profile != 8 {
		t.Fatalf("stored profile %d (stored=%t), want the inspected file's 8", profile, stored)
	}
}

// Cases with no conversion allowed: an unknown Dolby Vision file
// that only a profile read could make playable (a copy) is read, alone or
// next to a lesser SDR file.
func TestDolbyVisionIsReadWhenOnlyACopyCouldPlayIt(t *testing.T) {
	for _, withSDR := range []bool{true, false} {
		t.Run(map[bool]string{true: "next to 1080p SDR", false: "alone"}[withSDR], func(t *testing.T) {
			files := newDolbyVisionFiles(t.TempDir())
			renditions := []storage.Rendition{unprobedDolbyVision(t, files.root, "dv")}
			if withSDR {
				sdr := unprobedDolbyVision(t, files.root, "sdr")
				sdr.HDRFormat, sdr.BitDepth, sdr.VideoProfile, sdr.VideoCodec = "", 8, "High", "h264"
				sdr.Width, sdr.Height = 1920, 1080
				renditions = append(renditions, sdr)
			}
			service := newDirectPlayService(&directPlayCatalog{presentation: flatPresentation(), renditions: renditions})
			reads := 0
			service.SetDolbyVisionProbe(files, func(context.Context, *os.File) (storage.DolbyVisionConfiguration, error) {
				reads++
				return storage.DolbyVisionConfiguration{Profile: 8, Level: 6, Compatibility: 1}, nil
			})
			request := dolbyVisionRequest()
			request.Capabilities.AllowTranscode = false
			plan, err := service.Resolve(context.Background(), "scene", request)
			if err != nil || reads != 1 || plan.Intent != IntentDirect || plan.Rendition.ID != "dv" {
				t.Fatalf("plan %s of %s after %d reads (err=%v), want the Dolby Vision file direct", plan.Intent,
					plan.Rendition.ID, reads, err)
			}
		})
	}
}

// A clip: never published, first two segments at three times the
// budget, the rest nearly empty (the average passes). The first-fragment
// rule still fails the attempt and remembers the encoder.
func TestAnUnpublishedClipWithTwoHotFirstSegmentsIsRemembered(t *testing.T) {
	root := t.TempDir()
	catalog := &directPlayCatalog{}
	delivery := &DeliveryService{repository: overshootRepository{&deliveryRepositoryStub{}, catalog}}
	session := conversionSession(t, transcode.Plan{BitrateBudget: 1_000_000, EncodeEnvelope: testEnvelope})
	session.Executor, session.ExecutorDevice = "nvidia", "0"
	noteStageExecutor(root, "nvidia")
	defer forgetStage(root)
	hot, cold := int64(onBudgetSegment*3), int64(onBudgetSegment/10)
	writeSegments(t, root, hot, hot, cold, cold, cold, cold)
	var early *earlyOvershootError
	if err := delivery.validateDeliveredMedia(context.Background(), root, session, 0); !errors.As(err, &early) {
		t.Fatalf("the clip: %v, want the first-fragment rule to fail it", err)
	}
	if len(catalog.recordedAt) != 1 {
		t.Fatalf("the clip was remembered %d times, want once", len(catalog.recordedAt))
	}
}
