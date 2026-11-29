package playback

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/storage"
	"github.com/Velvet-Project/velvet-server/internal/transcode"
)

type progressiveRepository struct {
	deliveryRepositoryStub
	published chan []storage.CreatePlaybackResourceParams
	done      chan []storage.CreatePlaybackResourceParams
	failures  chan string
}

// FailPlaybackSession reports a session the service gave up on, so a wait for a publication or a
// completion ends on that event instead of on elapsed time.
func (r *progressiveRepository) FailPlaybackSession(ctx context.Context, id string) error {
	_ = r.deliveryRepositoryStub.FailPlaybackSession(ctx, id)
	select {
	case r.failures <- id:
	default:
	}
	return nil
}

func (r *progressiveRepository) ClaimPlaybackSession(_ context.Context, id string) (storage.PlaybackSessionWork, error) {
	work := r.work
	work.Session.ID = id
	return work, nil
}

func (r *progressiveRepository) PublishPlaybackResources(_ context.Context, _ string, resources []storage.CreatePlaybackResourceParams) ([]storage.PlaybackResource, error) {
	select {
	case r.published <- resources:
	default:
	}
	return nil, nil
}
func (r *progressiveRepository) CompletePlaybackSession(_ context.Context, _ string, resources []storage.CreatePlaybackResourceParams) ([]storage.PlaybackResource, error) {
	r.done <- resources
	return nil, nil
}

func TestProgressiveHLSExposesPlayableSegmentsBeforeEncoderFinishes(t *testing.T) {
	// The cases run in parallel; each encodes at real time, so together they take
	// one encode instead of three. Each case has its own persistent root, so the
	// package lock (keyed under that root) never makes one case wait for another.
	for _, cancellation := range []string{"none", "first-viewer", "all-viewers"} {
		t.Run(cancellation, func(t *testing.T) {
			t.Parallel()
			testProgressivePlayback(t, cancellation)
		})
	}
}

func testProgressivePlayback(t *testing.T, cancellation string) {
	t.Helper()
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg unavailable")
	}
	ffprobe, err := exec.LookPath("ffprobe")
	if err != nil {
		t.Skip("ffprobe unavailable")
	}
	source := t.TempDir()
	input := filepath.Join(source, "fixture.mp4")
	captionInput := filepath.Join(source, "fixture.srt")
	if err := os.WriteFile(captionInput, []byte("1\n00:00:00,000 --> 00:00:08,000\nFixture caption\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	command := exec.Command(ffmpeg, "-v", "error", "-f", "lavfi", "-i", "testsrc2=size=320x180:rate=12",
		"-i", captionInput, "-t", "8", "-c:v", "libx264", "-g", "24", "-pix_fmt", "yuv420p", "-c:s", "mov_text", input)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("create fixture: %v %s", err, output)
	}
	bytes, err := os.ReadFile(input)
	if err != nil {
		t.Fatal(err)
	}
	wrapper := filepath.Join(t.TempDir(), "ffmpeg-slow")
	invocations := filepath.Join(t.TempDir(), "invocations")
	if err := os.WriteFile(wrapper, []byte("#!/bin/sh\ncase \"$*\" in *'-c:s'*) printf 'caption\\n' >> "+shellQuote(invocations)+"; exec "+shellQuote(ffmpeg)+" \"$@\";; esac\nprintf 'encode\\n' >> "+shellQuote(invocations)+"\nexec "+shellQuote(ffmpeg)+" -re \"$@\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	plan, _ := json.Marshal(transcode.Plan{Intent: transcode.IntentTranscode,
		Video: transcode.Stream{Action: transcode.ActionTranscode, OutputCodec: "h264"},
		Audio: transcode.Stream{Action: transcode.ActionOmit}, Subtitle: transcode.Stream{Action: transcode.ActionTranscode, OutputCodec: "webvtt"}, ExpectedDurationMS: 8000})
	repository := &progressiveRepository{
		deliveryRepositoryStub: deliveryRepositoryStub{work: storage.PlaybackSessionWork{
			Session:      storage.PlaybackSession{ID: "progressive", Intent: "transcode", StreamPlanJSON: string(plan)},
			SourceSHA256: fmt.Sprintf("%x", sha256.Sum256(bytes)),
			Locations:    []storage.PlaybackLocation{{SourceRoot: source, RelativePath: "fixture.mp4"}},
		}}, published: make(chan []storage.CreatePlaybackResourceParams, 20), done: make(chan []storage.CreatePlaybackResourceParams, 1),
		failures: make(chan string, 4),
	}
	root := t.TempDir()
	startup := NewStartupTracker()
	startup.SessionCreated("progressive")
	// The repository sees a publication before the service records its startup mark (just after
	// the repository returns); the timeline is read once the mark is in.
	marked := make(chan struct{})
	startup.firstPublished = func(sessionID string) {
		if sessionID == "progressive" {
			close(marked)
		}
	}
	service, err := NewDeliveryService(repository, DeliveryConfig{FFmpegPath: wrapper, FFprobePath: ffprobe,
		RuntimeRoot: t.TempDir(), PersistentRoot: root, Timeout: time.Minute, Concurrency: 1, Startup: startup})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	started := time.Now()
	if err := service.Start(context.Background(), "progressive"); err != nil {
		t.Fatal(err)
	}
	var first []storage.CreatePlaybackResourceParams
	select {
	case first = <-repository.published:
		t.Logf("first decodable HLS publication after %s", time.Since(started).Round(time.Millisecond))
	case <-repository.done:
		t.Fatal("encoder finished before any progressive publication")
	case id := <-repository.failures:
		t.Fatalf("playback %s failed before any progressive publication", id)
	}
	var mediaID string
	var caption storage.CreatePlaybackResourceParams
	for _, resource := range first {
		if resource.Kind == "caption" {
			caption = resource
		}
		if resource.Kind == "media" {
			body, err := os.ReadFile(filepath.Join(root, resource.StorageKey))
			if err != nil || !strings.Contains(string(body), "#EXT-X-PLAYLIST-TYPE:EVENT") || strings.Contains(string(body), "#EXT-X-ENDLIST") ||
				!strings.Contains(string(body), "#EXT-X-START:TIME-OFFSET=0,PRECISE=YES") {
				t.Fatalf("not a growing EVENT playlist: %s %v", body, err)
			}
			mediaID = resource.ID
		}
	}
	if mediaID == "" {
		t.Fatal("first publication has no media playlist")
	}
	<-marked
	startup.mu.Lock()
	timeline := *startup.pending["progressive"]
	startup.mu.Unlock()
	if timeline.mode != "transcode" || timeline.pipeline.IsZero() || timeline.published.IsZero() ||
		timeline.published.Before(timeline.pipeline) {
		t.Fatalf("startup marks were not recorded in pipeline order: %+v", timeline)
	}
	if caption.ID == "" {
		t.Fatal("caption was absent at first playback")
	}
	mediaIDs := map[string]string{"progressive": mediaID}
	if err := service.Start(context.Background(), "concurrent-session"); err != nil {
		t.Fatal(err)
	}
	// A second authorized index must follow the growing package, even with only
	// one encoder slot. Waiting for ENDLIST would restore the full-movie delay: the
	// encoder finishing first (done) is the failure, whatever the time it takes.
	concurrentReady := false
	for !concurrentReady {
		select {
		case resources := <-repository.published:
			for _, resource := range resources {
				if resource.Kind == "media" && strings.Contains(resource.StorageKey, "concurrent-session") {
					concurrentReady = true
					mediaIDs["concurrent-session"] = resource.ID
				}
			}
		case <-repository.done:
			t.Fatal("concurrent viewer waited for the full encode")
		case id := <-repository.failures:
			t.Fatalf("playback %s failed before the concurrent viewer received growing HLS", id)
		}
	}
	finalCount := 2
	if cancellation != "none" {
		service.Cancel("progressive")
		finalCount = 1
	}
	if cancellation == "all-viewers" {
		service.Cancel("concurrent-session")
		if err := service.Close(); err != nil {
			t.Fatal(err)
		}
		if service.cachedPackageRoot(playbackPackageKey(repository.work)) != "" {
			t.Fatal("interrupted package entered the completed cache")
		}
		select {
		case <-repository.done:
			t.Fatal("canceled playback completed")
		default:
		}
		return
	}
	// Decode the published init + first completed segment, not merely a file marker.
	var init, segment string
	for _, resource := range first {
		if resource.Kind == "init" {
			init = resource.StorageKey
		}
		if resource.Kind == "segment" && segment == "" {
			segment = resource.StorageKey
		}
	}
	combined := filepath.Join(t.TempDir(), "playable.mp4")
	a, _ := os.ReadFile(filepath.Join(root, init))
	b, _ := os.ReadFile(filepath.Join(root, segment))
	if err := os.WriteFile(combined, append(a, b...), 0o600); err != nil {
		t.Fatal(err)
	}
	if output, err := exec.Command(ffmpeg, "-v", "error", "-i", combined, "-f", "null", "-").CombinedOutput(); err != nil {
		t.Fatalf("first segment not playable: %v %s", err, output)
	}
	for range finalCount {
		select {
		case final := <-repository.done:
			for _, resource := range final {
				if resource.Kind == "media" {
					body, err := os.ReadFile(filepath.Join(root, resource.StorageKey))
					owner := strings.Split(resource.StorageKey, "/")[1]
					if err != nil || resource.ID != mediaIDs[owner] || !strings.Contains(string(body), "#EXT-X-ENDLIST") ||
						!strings.Contains(string(body), "#EXT-X-PLAYLIST-TYPE:VOD") ||
						strings.Contains(string(body), "#EXT-X-PLAYLIST-TYPE:EVENT") {
						t.Fatalf("finalization replaced playlist identity: %s %v", body, err)
					}
				}
			}
		case id := <-repository.failures:
			t.Fatalf("progressive package never finalized: playback %s failed", id)
		}
	}
	runs, err := os.ReadFile(invocations)
	if err != nil || strings.Count(string(runs), "encode") != 1 || strings.Count(string(runs), "caption") != 1 {
		t.Fatalf("duplicate concurrent encoding: %s %v", runs, err)
	}
	captionBytes, err := os.ReadFile(filepath.Join(root, caption.StorageKey))
	if err != nil || fmt.Sprintf("%x", sha256.Sum256(captionBytes)) != caption.ChecksumSHA256 {
		t.Fatal("published caption bytes changed after first playback")
	}
	if err := service.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(wrapper); err != nil {
		t.Fatal(err)
	}
	restarted, err := NewDeliveryService(repository, service.config)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	if err := restarted.Start(context.Background(), "after-restart"); err != nil {
		t.Fatal(err)
	}
	select {
	case resources := <-repository.done:
		for _, resource := range resources {
			body, err := os.ReadFile(filepath.Join(root, resource.StorageKey))
			if err != nil || fmt.Sprintf("%x", sha256.Sum256(body)) != resource.ChecksumSHA256 {
				t.Fatalf("cached resource checksum describes different bytes: %s %v", resource.Kind, err)
			}
			if !strings.Contains(resource.StorageKey, "after-restart") {
				t.Fatalf("reused another session's index: %#v", resource)
			}
		}
	case id := <-repository.failures:
		// The wrapper is gone, so a restart that encoded again instead of reusing fails.
		t.Fatalf("restart did not reuse the completed package: playback %s failed", id)
	}
}
