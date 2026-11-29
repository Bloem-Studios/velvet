package generatedassets

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/hwgraph"
)

// A pHash is always computed on the CPU. A
// matching hash does not prove the sampled pixels were identical, so no
// fingerprint frame grab ever uses a hardware decoder. With a GPU sensed and
// healthy, fingerprint planning is software only and never offers the GPU,
// and even a generator configured for a GPU decodes its pHash frames with no
// -hwaccel. The value is the software one.
func TestFingerprintsAlwaysDecodeOnTheCPU(t *testing.T) {
	captureWarnings(t)
	service, planner := newTwoDeviceService(t, Config{})
	planner.devices = []Capability{fakeNVIDIA, fakeIntel}
	(&fakeProber{}).install(t, service)
	if plan := service.fingerprintPlan(context.Background()); len(plan.Executors) != 1 || planDevice(plan) != "software" {
		t.Fatalf("fingerprint plan with GPUs sensed = %+v; want software only", plan.Executors)
	}
	if service.FingerprintHardwareReady(context.Background()) {
		t.Fatal("fingerprint generation reports a GPU ready")
	}
	for _, backend := range hwgraph.Backends {
		if graph := hwgraph.Plan(backend, "0", hwgraph.PHashFrame, hwgraph.AnyBuild,
			hwgraph.Source{Codec: "h264", PixelFormat: "yuv420p"}); graph.Decode != hwgraph.CPU {
			t.Errorf("%s pHash graph decodes on %s; want the CPU", backend, graph.Decode)
		}
	}

	ffmpeg, _ := fakeFrameFFmpeg(t, logArgsRule)
	gpu := ffmpegGenerator{path: ffmpeg, probePath: fakeProbe(t, flatH264Probe), hwaccel: "cuda", device: "0",
		decode: &service.hardwareDecode}
	// 1080p: below the VR-size one-thread damage check, so exactly Stash's 25.
	source := stashSourceOf("h264", "yuv420p", "High", 1920, 1080)
	source.duration = 10
	output := filepath.Join(t.TempDir(), "phash.json")
	if err := gpu.generateFingerprint(context.Background(), filepath.Join(t.TempDir(), "in.mp4"), output,
		GenerateThumbnailParams{AssetType: "perceptual_fingerprint", DurationMS: 10_000, stashSource: source}); err != nil {
		t.Fatalf("fingerprint with a GPU-configured generator: %v", err)
	}
	payload, err := os.ReadFile(filepath.Join(filepath.Dir(ffmpeg), "args.log"))
	if err != nil {
		t.Fatal(err)
	}
	calls := strings.Split(strings.TrimSpace(string(payload)), "\n")
	if len(calls) != 25 {
		t.Fatalf("pHash ran %d grabs; want Stash's 25 (no second, confirming pass)", len(calls))
	}
	for _, call := range calls {
		if strings.Contains(call, "-hwaccel") {
			t.Fatalf("a pHash frame grab used a hardware decoder: %s", call)
		}
	}
}
