package generatedassets

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/hardwarestall"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// TestEveryDeviceOfABackendIsSensed enumerates every usable device of a
// backend, not the first one only, so playback can move to a second NVIDIA
// GPU (or a second render node) while the first is paused after a stall.
func TestEveryDeviceOfABackendIsSensed(t *testing.T) {
	previousAccessible, previousIdentity := deviceAccessible, deviceIdentity
	t.Cleanup(func() { deviceAccessible, deviceIdentity = previousAccessible, previousIdentity })
	deviceAccessible = func(string, string) bool { return true }
	deviceIdentity = func(backend, selector string) (string, bool) {
		if strings.HasSuffix(selector, "nvidia7") {
			return "", false // no stable identity: never used
		}
		return backend + ":" + selector, true
	}
	nvidia := hardwareCandidate{backend: "nvidia", hwaccel: "cuda"}
	devices := hardwareDevicesFromSelectors(nvidia, []string{"/dev/nvidia0", "/dev/nvidia1", "/dev/nvidia7"})
	if len(devices) != 2 || devices[0].argument != "0" || devices[1].argument != "1" || devices[0].id == devices[1].id {
		t.Fatalf("devices = %#v; want NVIDIA 0 and 1", devices)
	}
	encoders := sensedEncoders(Capability{Backend: "nvidia", Packaged: true}, devices)
	if len(encoders) != 2 || encoders[0].RuntimeSelector != "0" || encoders[1].RuntimeSelector != "1" ||
		encoders[0].Key == encoders[1].Key || !encoders[1].Usable || encoders[1].Operation != "transcode" {
		t.Fatalf("encoders = %#v", encoders)
	}
	if device, ok := selectHardwareDeviceFromSelectors(nvidia, []string{"/dev/nvidia0", "/dev/nvidia1"}); !ok ||
		device.argument != "0" {
		t.Fatalf("the first device is still the default: %#v", device)
	}
}

// TestQSVIsOnlyOfferedOnIntelRenderNodes keeps an AMD render node a VAAPI
// device: QSV runs on Intel GPUs only, so a paused Intel node never sends
// work to QSV on the AMD card.
func TestQSVIsOnlyOfferedOnIntelRenderNodes(t *testing.T) {
	previousAccessible, previousIdentity, previousVendor := deviceAccessible, deviceIdentity, deviceVendor
	t.Cleanup(func() {
		deviceAccessible, deviceIdentity, deviceVendor = previousAccessible, previousIdentity, previousVendor
	})
	deviceAccessible = func(string, string) bool { return true }
	deviceIdentity = func(backend, selector string) (string, bool) { return backend + ":" + selector, true }
	deviceVendor = func(selector string) string {
		if strings.HasSuffix(selector, "renderD128") {
			return "0x8086" // Intel iGPU
		}
		return "0x1002" // AMD
	}
	nodes := []string{"/dev/dri/renderD128", "/dev/dri/renderD129"}
	qsv := hardwareDevicesFromSelectors(hardwareCandidate{backend: "qsv", hwaccel: "qsv"}, nodes)
	if len(qsv) != 1 || qsv[0].argument != "/dev/dri/renderD128" {
		t.Fatalf("QSV devices = %#v; want the Intel node only", qsv)
	}
	vaapi := hardwareDevicesFromSelectors(hardwareCandidate{backend: "vaapi", hwaccel: "vaapi"}, nodes)
	if len(vaapi) != 2 {
		t.Fatalf("VAAPI devices = %#v; want both nodes", vaapi)
	}
}

// multiVAAPIPlanner senses two VAAPI render nodes, as a host with an Intel
// iGPU and an AMD card does.
type multiVAAPIPlanner struct{ staticPlanner }

func (multiVAAPIPlanner) SensedPlaybackEncoders(context.Context) ([]Capability, error) {
	return []Capability{
		{Backend: "vaapi", DeviceID: "vaapi-intel", RuntimeSelector: "/dev/dri/renderD128"},
		{Backend: "vaapi", DeviceID: "vaapi-amd", RuntimeSelector: "/dev/dri/renderD129"},
	}, nil
}

// TestBackgroundDecodesUseTheNextHealthyDeviceBeforeSoftware: with the
// first render node paused after a stall, fingerprints, sprites and
// previews decode on the second; with both paused, in software.
func TestBackgroundDecodesUseTheNextHealthyDeviceBeforeSoftware(t *testing.T) {
	captureWarnings(t)
	shared := hardwarestall.New(0)
	service := NewWithPlanner(&generatedAssetRepositoryStub{}, Config{PersistentRoot: t.TempDir(), HardwareStall: shared},
		multiVAAPIPlanner{})
	service.clip = ffmpegGenerator{path: "ffmpeg"}
	devices := func() []string {
		var names []string
		for _, plan := range []ExecutionPlan{service.fingerprintPlan(context.Background()),
			service.hardwareDecodePlan(context.Background(), string(storage.SeekAssetSprite)),
			service.hardwareDecodePlan(context.Background(), string(storage.SeekAssetPreview))} {
			name := plan.Executors[0].Name
			if generator, ok := plan.Executors[0].Generator.(ffmpegGenerator); ok && generator.hwaccel != "" {
				name += " " + generator.device
			}
			names = append(names, name)
		}
		return names
	}
	// A fingerprint always plans software.
	if got := devices(); !slices.Equal(got, []string{"software", "vaapi /dev/dri/renderD128",
		"vaapi /dev/dri/renderD128"}) {
		t.Fatalf("healthy: %v", got)
	}
	shared.Trip(hardwarestall.Stall{Source: hardwarestall.SourcePlayback, Device: "/dev/dri/renderD128"})
	if got := devices(); !slices.Equal(got, []string{"software", "vaapi /dev/dri/renderD129",
		"vaapi /dev/dri/renderD129"}) || service.FingerprintHardwareReady(context.Background()) {
		t.Fatalf("Intel node paused: %v", got)
	}
	shared.Trip(hardwarestall.Stall{Source: hardwarestall.SourcePlayback, Device: "/dev/dri/renderD129"})
	if got := devices(); !slices.Equal(got, []string{"software", "software", "software"}) ||
		service.FingerprintHardwareReady(context.Background()) {
		t.Fatalf("both paused: %v", got)
	}
}

// TestThumbnailPlannerPassesOverAPausedDevice plans a thumbnail on the next
// visible device of the backend while the first is paused.
func TestThumbnailPlannerPassesOverAPausedDevice(t *testing.T) {
	captureWarnings(t)
	previousAccessible, previousIdentity, previousSelectors := deviceAccessible, deviceIdentity, deviceSelectors
	t.Cleanup(func() {
		deviceAccessible, deviceIdentity, deviceSelectors = previousAccessible, previousIdentity, previousSelectors
	})
	deviceAccessible = func(string, string) bool { return true }
	deviceIdentity = func(backend, selector string) (string, bool) { return backend + ":" + selector, true }
	deviceSelectors = func(string) []string { return []string{"/dev/dri/renderD128", "/dev/dri/renderD129"} }
	planner := newFFmpegPlanner("ffmpeg", "ffprobe")
	planner.decode = &hardwareDecodeBreaker{}
	vaapi := hardwareCandidate{backend: "vaapi", hwaccel: "vaapi"}
	if device, ok, _ := planner.plannedDevice(vaapi, "thumbnail", nil); !ok || device.argument != "/dev/dri/renderD128" {
		t.Fatalf("healthy: %#v", device)
	}
	planner.decode.trip(context.Background(), hardwarestall.Stall{Device: "/dev/dri/renderD128", Reason: "test"})
	if device, ok, _ := planner.plannedDevice(vaapi, "thumbnail", nil); !ok || device.argument != "/dev/dri/renderD129" {
		t.Fatalf("first paused: %#v; want the second render node", device)
	}
	if _, paused := planner.hardwareGenerator(vaapi, hardwareDevice{argument: "/dev/dri/renderD129"}, "thumbnail"); paused {
		t.Fatal("the healthy second device was reported paused")
	}
}
