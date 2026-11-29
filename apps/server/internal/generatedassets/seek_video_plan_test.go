package generatedassets

import (
	"context"
	"strings"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/hardwarestall"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// A seek video decodes on whatever GPU was
// sensed, not only VAAPI, and falls back to software. Every
// backend with a GPU scaler keeps the frames on the GPU until its own scaler
// has shrunk them (the exact graphs are in gpu_graph_table_test.go).
func TestSeekVideoPlanDecodesOnEveryGPUVendor(t *testing.T) {
	params := GenerateThumbnailParams{Width: 320, Height: 180, DurationMS: 60000, Eye: storage.SeekVideoEyeLeftHalf}
	for _, test := range []struct {
		name       string
		capability Capability
		hwaccel    string
		device     string
		flag       string
		scaler     string
	}{
		{"cuda only", Capability{Backend: "nvidia", DeviceID: "nvidia-0", RuntimeSelector: "0"}, "cuda", "0",
			"-hwaccel_device 0", "scale_cuda="},
		{"videotoolbox only", Capability{Backend: "videotoolbox", DeviceID: "videotoolbox-default"}, "videotoolbox", "",
			"", "scale_vt="},
		{"qsv only", Capability{Backend: "qsv", DeviceID: "qsv-abc", RuntimeSelector: "/dev/dri/renderD128"}, "qsv",
			"/dev/dri/renderD128", "-qsv_device /dev/dri/renderD128", "vpp_qsv="},
	} {
		t.Run(test.name, func(t *testing.T) {
			service := &Service{config: Config{FFmpegPath: "ffmpeg"}, clip: ffmpegGenerator{path: "ffmpeg"},
				planner: sensingPlanner{capability: test.capability, found: true}}
			plan := service.seekVideoDecodePlan(context.Background())
			if len(plan.Executors) != 2 || plan.Executors[0].Name != test.capability.Backend ||
				plan.Executors[1].Name != "software" {
				t.Fatalf("executors = %+v, want %s then software", plan.Executors, test.capability.Backend)
			}
			wantKey := test.capability.Backend + ":" + test.capability.DeviceID + ":seek_video:ffmpeg"
			if plan.Executors[0].CapabilityKey != wantKey {
				t.Fatalf("capability key = %q, want %q", plan.Executors[0].CapabilityKey, wantKey)
			}
			hardware, ok := plan.Executors[0].Generator.(ffmpegGenerator)
			if !ok || hardware.hwaccel != test.hwaccel || hardware.device != test.device || hardware.decode == nil {
				t.Fatalf("hardware generator = %+v", plan.Executors[0].Generator)
			}
			arguments := strings.Join(seekVideoArgs(hardware, "in.mp4", "out.mp4", params), " ")
			if !strings.Contains(arguments, "-hwaccel "+test.hwaccel) || strings.Contains(arguments, "scale_vaapi") ||
				!strings.Contains(arguments, "-hwaccel_output_format") || !strings.Contains(arguments, test.scaler) ||
				!strings.Contains(arguments, "hwdownload,format=nv12,crop=trunc(iw/4)*2:ih:0:0,fps=2") ||
				strings.Contains(arguments, "scale=320:180") {
				t.Fatalf("%s seek video arguments = %s", test.name, arguments)
			}
			if test.flag != "" && !strings.Contains(arguments, test.flag) {
				t.Fatalf("the sensed device was not passed: %s", arguments)
			}

			quarantined := &Service{config: service.config, clip: service.clip, planner: sensingPlanner{
				capability: test.capability, found: true, quarantined: map[string]bool{wantKey: true}}}
			if plan := quarantined.seekVideoDecodePlan(context.Background()); len(plan.Executors) != 1 ||
				plan.Executors[0].Name != "software" {
				t.Fatalf("a quarantined GPU was planned: %+v", plan.Executors)
			}
		})
	}

	none := &Service{config: Config{FFmpegPath: "ffmpeg"}, clip: ffmpegGenerator{path: "ffmpeg"},
		planner: sensingPlanner{}}
	if plan := none.seekVideoDecodePlan(context.Background()); len(plan.Executors) != 1 ||
		plan.Executors[0].Name != "software" {
		t.Fatalf("no GPU: executors = %+v", plan.Executors)
	}
	paused := &Service{config: Config{FFmpegPath: "ffmpeg"}, clip: ffmpegGenerator{path: "ffmpeg"},
		planner: sensingPlanner{capability: Capability{Backend: "nvidia", DeviceID: "nvidia-0", RuntimeSelector: "0"},
			found: true}}
	paused.hardwareDecode.trip(context.Background(), hardwarestall.Stall{Device: hardwarestall.DeviceKey("nvidia", "0"), Reason: "test stall"})
	if plan := paused.seekVideoDecodePlan(context.Background()); len(plan.Executors) != 1 ||
		plan.Executors[0].Name != "software" {
		t.Fatalf("paused hardware decode: executors = %+v", plan.Executors)
	}
}
