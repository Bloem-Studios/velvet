package playback

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/hardwarestall"
	"github.com/Velvet-Project/velvet-server/internal/storage"
	"github.com/Velvet-Project/velvet-server/internal/transcode"
)

// heldWatch is a hardware run's stall watch whose publisher has published
// nothing, started at t0 with a 20 s first-output deadline.
func heldWatch(t *testing.T, t0 time.Time) (*stallWatch, *packagePublisher) {
	t.Helper()
	publisher := &packagePublisher{raw: t.TempDir()}
	watch := &stallWatch{ffmpegWatch: ffmpegWatch{hardware: true, outputRoot: publisher.raw, publisher: publisher},
		firstOutput: 20 * time.Second, window: 20 * time.Second, started: t0}
	watch.progressAt = t0
	return watch, publisher
}

func produced(publisher *packagePublisher, segments int64, first, last time.Time) {
	publisher.progressMu.Lock()
	publisher.progress = producerProgress{segments: segments, first: first, last: last}
	publisher.progressMu.Unlock()
}

// A regression case: the first segment exists at 18 s but is held (one heavy
// segment waits for the next), the deadline is 20 s, the second segment
// comes at 22 s. Producing is progress: no first-output trip.
func TestAHeldFirstSegmentIsProgressForTheFirstOutputDeadline(t *testing.T) {
	t0 := time.Now()
	watch, publisher := heldWatch(t, t0)
	produced(publisher, 1, t0.Add(18*time.Second), t0.Add(18*time.Second))
	if stall := watch.check(t0.Add(20 * time.Second)); stall != nil {
		t.Fatalf("a held first segment at 18 s tripped the 20 s deadline: %v", stall)
	}
	produced(publisher, 2, t0.Add(18*time.Second), t0.Add(22*time.Second))
	// The deadline runs from the last produced segment (22 s), not the first.
	if stall := watch.check(t0.Add(39 * time.Second)); stall != nil {
		t.Fatalf("a second segment at 22 s did not count: %v", stall)
	}
	if stall := watch.check(t0.Add(42 * time.Second)); stall == nil {
		t.Fatal("no segment for 20 s after the last one was not a stall")
	}
}

// A held first segment followed by a GPU that stops producing is a stall:
// the deadline runs from the last produced segment.
func TestAHeldSegmentFollowedByAStoppedGPUIsAStall(t *testing.T) {
	t0 := time.Now()
	watch, publisher := heldWatch(t, t0)
	produced(publisher, 1, t0.Add(5*time.Second), t0.Add(5*time.Second))
	if stall := watch.check(t0.Add(24 * time.Second)); stall != nil {
		t.Fatalf("tripped before the deadline from the last segment: %v", stall)
	}
	stall := watch.check(t0.Add(25 * time.Second))
	if stall == nil || stall.stage != hardwarestall.StageFirstOutput {
		t.Fatalf("a GPU that stopped after a held segment was not detected: %v", stall)
	}
}

// Progress from before this attempt (another attempt on the same publisher)
// never counts: the attempt gets its own deadline from its start.
func TestANewAttemptGetsAFreshFirstOutputDeadline(t *testing.T) {
	t0 := time.Now()
	watch, publisher := heldWatch(t, t0)
	produced(publisher, 3, t0.Add(-40*time.Second), t0.Add(-30*time.Second))
	if stall := watch.check(t0.Add(19 * time.Second)); stall != nil {
		t.Fatalf("a previous attempt's segments cut this attempt's deadline: %v", stall)
	}
	if stall := watch.check(t0.Add(20 * time.Second)); stall == nil {
		t.Fatal("a previous attempt's segments extended this attempt's deadline")
	}
}

// End to end, with a stage-level fake encoder (real-time x264 output lands
// too late for a tight, reliable window): the "hardware" run writes real
// segments of one x264 encode whose first 2 s are lossless (a zone), so the
// first segment runs at twice the budget alone and its publication is held.
// It appears at 3 s; the second, which decides the hold, at 7.5 s; the
// first-output deadline is 6 s. Nothing is published before 7.5 s, but the
// held segment is progress: the run is never killed, the breaker never
// trips, and the session completes on the one hardware run.
func TestTheEarlyCheckHoldNeverTripsTheStallBreaker(t *testing.T) {
	fixture := newEncodeFixture(t, 8)
	encoded := t.TempDir()
	command := exec.Command(fixture.ffmpeg, "-v", "error", "-i", filepath.Join(fixture.source, "fixture.mp4"),
		"-map", "0:v:0", "-c:v", "libx264", "-preset", "ultrafast", "-b:v", "300k", "-maxrate", "300k",
		"-bufsize", "600k", "-x264-params", "zones=0,23,q=0", "-force_key_frames", "expr:gte(t,n_forced*2)",
		"-pix_fmt", "yuv420p", "-f", "hls", "-hls_time", "2", "-hls_playlist_type", "event", "-hls_segment_type",
		"fmp4", "-hls_flags", "independent_segments", "-hls_fmp4_init_filename", "init.mp4",
		"-hls_segment_filename", filepath.Join(encoded, "segment-%06d.m4s"), filepath.Join(encoded, "media.m3u8"))
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("encode: %v %s", err, output)
	}
	segments, err := measureHLSSegments(encoded)
	if err != nil || len(segments) != 4 {
		t.Fatalf("encoded %d segments: %v", len(segments), err)
	}
	const budget = 200_000
	if first, second := float64(segments[0].bytes*8)/segments[0].seconds,
		float64(segments[1].bytes*8)/segments[1].seconds; first <= 2*budget || second > 2*budget {
		t.Fatalf("segments at %.0f and %.0f bit/s; want only the first over twice %d", first, second, budget)
	}
	playlist := func(count int, end bool) string {
		text := "#EXTM3U\n#EXT-X-VERSION:7\n#EXT-X-TARGETDURATION:2\n#EXT-X-MEDIA-SEQUENCE:0\n" +
			"#EXT-X-PLAYLIST-TYPE:EVENT\n#EXT-X-INDEPENDENT-SEGMENTS\n#EXT-X-MAP:URI=\"init.mp4\"\n"
		for index := range count {
			text += fmt.Sprintf("#EXTINF:%.6f,\nsegment-%06d.m4s\n", segments[index].seconds, index)
		}
		if end {
			text += "#EXT-X-ENDLIST\n"
		}
		return text
	}
	step := func(delay string, count int, end bool) string {
		return "sleep " + delay + "\ncp " + shellQuote(filepath.Join(encoded, fmt.Sprintf("segment-%06d.m4s", count-1))) +
			" .\nprintf '%s' '" + playlist(count, end) + "' > media.m3u8.tmp && mv media.m3u8.tmp media.m3u8\n"
	}
	fake := "cp " + shellQuote(filepath.Join(encoded, "init.mp4")) + " .\n" + step("3", 1, false) +
		step("4.5", 2, false) + step("0.5", 3, false) + step("0.5", 4, true) + "exit 0\n"
	service, repository, _, _ := fixture.delivery(t, transcode.Plan{ExpectedDurationMS: 8000, BitrateBudget: budget},
		fixture.hardwareWrapper(t, fake), fixture.ffprobe, 1)
	breaker := hardwarestall.New(0)
	service.config.HardwareStall = breaker
	service.config.FirstOutputDeadline = 6 * time.Second
	if err := service.Start(context.Background(), "viewer"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-repository.done:
	case <-time.After(60 * time.Second):
		t.Fatalf("the session never completed; encodes %q", fixture.log(t))
	}
	if log := fixture.log(t); log != "hardware\n" {
		t.Fatalf("encodes = %q, want the one hardware run (no stall fallback)", log)
	}
	if breaker.Open(hardwarestall.DeviceKey("nvidia", "0")) {
		t.Fatalf("the hold tripped the stall breaker: %s", breaker.Status())
	}
}

// The restart path (a hardware run that fails after viewers received it)
// ends the session for a restart and leaves the publisher started: its
// joiners stay joiners, never re-run the first-fragment rule.
func TestTheRestartPathKeepsTheEncodeStarted(t *testing.T) {
	script := filepath.Join(t.TempDir(), "ffmpeg")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	service := &DeliveryService{config: DeliveryConfig{FFmpegPath: script, HardwareStall: hardwarestall.New(0)}}
	session := conversionSession(t, transcode.Plan{})
	session.Executor, session.ExecutorDevice = "nvidia", "0"
	publisher := &packagePublisher{service: service, session: session, raw: t.TempDir(), started: true}
	softwareFallback, err := service.invokeFFmpeg(context.Background(), "input.mp4", publisher.raw, session, publisher)
	if !errors.Is(err, ErrRestartRequired) || softwareFallback {
		t.Fatalf("restart path: fallback=%t err=%v", softwareFallback, err)
	}
	if !publisher.started {
		t.Fatal("the restart path reset started for an encode viewers already received")
	}
}

// A hardware encode found over its budget once published (about 1.4x) keeps
// playing: the session completes, never ending as ErrRestartRequired, and
// the package is never cached.
func TestAPublishedOvershootNeverBecomesARestart(t *testing.T) {
	fixture := newEncodeFixture(t, 8)
	plan := transcode.Plan{ExpectedDurationMS: 8000, BitrateBudget: 1_500_000, EncodeEnvelope: testEnvelope}
	service, repository, _, persistent := fixture.delivery(t, plan, fixture.hardwareWrapper(t,
		fixture.libx264Hardware("-b:v 2000k -maxrate 2000k -bufsize 4000k -x264-params nal-hrd=cbr")),
		fixture.ffprobe, 1)
	service.config.HardwareStall = hardwarestall.New(0)
	if err := service.Start(context.Background(), "viewer"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-repository.done:
	case <-time.After(60 * time.Second):
		t.Fatalf("the session never completed (restart required?); encodes %q, failed=%t", fixture.log(t),
			repository.failed)
	}
	if log := fixture.log(t); log != "hardware\n" {
		t.Fatalf("encodes = %q, want the one hardware encode", log)
	}
	if entries, _ := os.ReadDir(filepath.Join(persistent, "playback-packages")); len(entries) != 0 {
		t.Fatal("an overshooting package was cached")
	}
}

// A reproduction, delivered: a client allowing 10 Mbit/s under a
// 1 Mbit/s policy plays a 7.1 source (inspected as E-AC-3) from an offset.
// The offset plan converts the audio to AAC 7.1 within a quarter of the
// policy limit and the video gets the rest; the delivered package measures
// within the limit.
func TestOffsetSurroundStaysWithinThePolicyLimitWhenDelivered(t *testing.T) {
	fixture := newStallFixture(t, "exit 1")
	name := "surround.mkv"
	source := filepath.Join(fixture.source, name)
	// FFmpeg has no 7.1 E-AC-3 encoder; the delivered conversion decodes any
	// 7.1 source the same way, so the file carries 7.1 PCM.
	tones := make([]string, 8)
	inputs := ""
	for index := range tones {
		tones[index] = fmt.Sprintf("sine=f=%d:sample_rate=48000:d=10[a%d]", 200+100*index, index)
		inputs += fmt.Sprintf("[a%d]", index)
	}
	audio := strings.Join(tones, ";") + ";" + inputs + "join=inputs=8:channel_layout=7.1[out0]"
	if output, err := exec.Command(fixture.ffmpeg, "-v", "error", "-f", "lavfi", "-i", "testsrc2=size=320x180:rate=24",
		"-f", "lavfi", "-i", audio, "-t", "10", "-map", "0:v", "-map", "1:a", "-c:v", "libx264", "-g", "48",
		"-pix_fmt", "yuv420p", "-c:a", "pcm_s16le", source).CombinedOutput(); err != nil {
		t.Fatalf("create fixture: %v %s", err, output)
	}
	bytes, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	graph := startOffsetGraph("hevc", 10_000)
	rendition := &graph.Editions[0].Presentations[0].Renditions[0]
	rendition.Rendition.AudioCodec, rendition.Rendition.Container = "eac3", "mkv"
	rendition.Rendition.Width, rendition.Rendition.Height = 320, 180
	rendition.Availability.SHA256 = fmt.Sprintf("%x", sha256.Sum256(bytes))
	catalog := audioCatalog{countingCatalog: &countingCatalog{graph: graph}, known: true,
		audio: []storage.AudioStream{{Codec: "eac3", Channels: 8, ChannelLayout: "7.1"}}}
	work := fixture.work
	work.SourceSHA256 = rendition.Availability.SHA256
	work.Locations = []storage.PlaybackLocation{{SourceRoot: fixture.source, RelativePath: name}}
	repository := &resolvedRepository{stallRepository: newStallRepository(work), catalog: catalog.countingCatalog,
		work: work}
	delivery := fixture.service(t, repository, DeliveryConfig{})
	planner := New(catalog, playbackCapabilitySourceStub{})
	planner.SetDelivery(delivery)
	const policyLimit = 1_000_000
	plan, err := planner.Resolve(context.Background(), "scene-1", Request{StartPositionMS: 4_000,
		OwnerSubjectDigest: strings.Repeat("d", 64),
		Capabilities: ClientCapabilities{Containers: []string{"mp4", "hls"}, VideoCodecs: []string{"h264"},
			AudioCodecs: []string{"aac", "eac3"}, Projections: []string{"rectilinear"},
			StereoLayouts: []string{"mono"}, MaxWidth: 1920, MaxHeight: 1080, MaxBitrate: 10_000_000,
			PolicyMaxBitrate: policyLimit, AllowRemux: true, AllowTranscode: true}})
	if err != nil {
		t.Fatal(err)
	}
	streams := plan.Streams
	if plan.StartPositionMS != 4_000 || streams.ExpectedAudioChannels != 8 || streams.BitrateBudget != policyLimit ||
		streams.ExpectedBitrate+streams.ExpectedAudioBitrate > policyLimit {
		t.Fatalf("plan start %d, %d channels, budget %d, video %d + audio %d; want a 7.1 offset within %d",
			plan.StartPositionMS, streams.ExpectedAudioChannels, streams.BitrateBudget, streams.ExpectedBitrate,
			streams.ExpectedAudioBitrate, policyLimit)
	}
	final := awaitPackage(t, repository.stallRepository, 90*time.Second)
	var media int64
	for _, resource := range final {
		if resource.Kind == "segment" {
			media += resource.SizeBytes
		}
	}
	// The package carries the scene from the 4 s start to its 10 s end.
	delivered := float64(media*8) / 6
	t.Logf("delivered %.0f bit/s (video %d + audio %d planned) against %d", delivered, streams.ExpectedBitrate,
		streams.ExpectedAudioBitrate, policyLimit)
	if delivered <= 0 || delivered > policyLimit*overshootTolerance {
		t.Fatalf("delivered %.0f bit/s against the %d bit/s policy limit", delivered, policyLimit)
	}
}
