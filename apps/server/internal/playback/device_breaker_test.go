package playback

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/generatedassets"
	"github.com/Velvet-Project/velvet-server/internal/hardwarestall"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

const (
	intelNode  = "/dev/dri/renderD128"
	nvidiaCUDA = "0"
	// nvidiaKey is CUDA device 0's breaker key (hardwarestall.DeviceKey).
	nvidiaKey = "cuda:0"
)

// TestPausedDeviceKeepsPlaybackDeliveryOffThatGPUOnly obeys a breaker that
// opened after the session chose hardware: with the session's own device
// paused, delivery runs software only and the session row says so; with
// another device paused, it stays on its GPU.
func TestPausedDeviceKeepsPlaybackDeliveryOffThatGPUOnly(t *testing.T) {
	for _, test := range []struct {
		name, paused string
		software     bool
	}{
		{"its own device paused", intelNode, true},
		{"another device paused", nvidiaKey, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			capturePath := filepath.Join(t.TempDir(), "arguments.txt")
			ffmpegPath := filepath.Join(t.TempDir(), "ffmpeg")
			script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> " + shellQuote(capturePath) + "\n"
			if err := os.WriteFile(ffmpegPath, []byte(script), 0o700); err != nil {
				t.Fatal(err)
			}
			breaker := hardwarestall.New(0)
			breaker.Trip(hardwarestall.Stall{Source: hardwarestall.SourceGeneratedAssets, Device: test.paused})
			repository := newStallRepository(storage.PlaybackSessionWork{})
			service := &DeliveryService{repository: repository, config: DeliveryConfig{FFmpegPath: ffmpegPath,
				FFprobePath: "false", HardwareStall: breaker}}
			// The fake writes no package, so the GPU run fails validation and
			// software follows; only the first run's arguments matter here.
			_, _ = service.invokeFFmpeg(context.Background(), "input.mp4", t.TempDir(), storage.PlaybackSession{
				ID: "session-1", Intent: "transcode", Executor: "vaapi", ExecutorDevice: intelNode,
				CapabilityKey: "vaapi-tuple"})
			body, err := os.ReadFile(capturePath)
			if err != nil {
				t.Fatal(err)
			}
			first := strings.SplitN(string(body), "\n", 2)[0]
			if onGPU := strings.Contains(first, "h264_vaapi"); onGPU == test.software {
				t.Fatalf("first run on the GPU %t, want %t: %q", onGPU, !test.software, first)
			}
			if _, _, executors := repository.snapshot(); test.software && !slices.Equal(executors, []string{"software"}) {
				t.Fatalf("session executors = %v; want software", executors)
			}
		})
	}
}

// TestFailedSoftwareInPlaceOfAPausedGPUAsksForARestart keeps the restart
// code on every software fallback: a session planned on a GPU that was
// paused before delivery started runs in software, and if that fails the
// client is asked to start again rather than shown a plain failure.
func TestFailedSoftwareInPlaceOfAPausedGPUAsksForARestart(t *testing.T) {
	ffmpegPath := filepath.Join(t.TempDir(), "ffmpeg")
	if err := os.WriteFile(ffmpegPath, []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	breaker := hardwarestall.New(0)
	breaker.Trip(hardwarestall.Stall{Source: hardwarestall.SourcePlayback, Device: intelNode})
	service := &DeliveryService{repository: newStallRepository(storage.PlaybackSessionWork{}),
		config: DeliveryConfig{FFmpegPath: ffmpegPath, HardwareStall: breaker}}
	fellBack, err := service.invokeFFmpeg(context.Background(), "input.mp4", t.TempDir(), storage.PlaybackSession{
		ID: "session-1", Intent: "transcode", Executor: "vaapi", ExecutorDevice: intelNode})
	if !fellBack || !errors.Is(err, ErrRestartRequired) {
		t.Fatalf("fellBack %t, err %v; want a restart-required software fallback", fellBack, err)
	}
}

type hardwareCapabilitySource struct{}

func (hardwareCapabilitySource) GeneratedAssetCapabilities(context.Context) ([]generatedassets.Capability, error) {
	return []generatedassets.Capability{
		{Operation: "transcode", Backend: "vaapi", Packaged: true, Visible: true, Usable: true, Healthy: true,
			Eligible: true, Key: "vaapi-device", RuntimeSelector: intelNode},
		{Operation: "transcode", Backend: "nvidia", Packaged: true, Visible: true, Usable: true, Healthy: true,
			Eligible: true, Key: "nvidia-device", RuntimeSelector: nvidiaCUDA},
	}, nil
}

// TestPlaybackChoosesAnotherHealthyGPUBeforeSoftware is the planner-side
// breaker acceptance with two GPUs: a new transcode session picks the first
// healthy one (VAAPI), the other (NVIDIA) while the first is paused, and
// software only once both are.
func TestPlaybackChoosesAnotherHealthyGPUBeforeSoftware(t *testing.T) {
	graph := storage.CanonicalSceneGraph{Scene: storage.Scene{ID: "scene-vr", LibraryID: "library-1"},
		Editions: []storage.EditionGraph{{Edition: storage.Edition{ID: "edition-1"},
			Presentations: []storage.PresentationGraph{{Presentation: storage.Presentation{ID: "presentation-1",
				Kind: "flat", Projection: "rectilinear", StereoLayout: "mono", EyeOrder: "not_applicable"},
				Renditions: []storage.RenditionGraph{{Rendition: storage.Rendition{ID: "rendition-1", BlobID: "blob-1",
					Container: "matroska", VideoCodec: "hevc", AudioCodec: "aac", Width: 3840, Height: 2160, Bitrate: 18_000_000},
					Availability: storage.BlobAvailability{AvailableLocations: []storage.AvailableLocation{{ID: "location-1",
						SourceID: "source-1", SourceName: "Primary", SourceKind: storage.LibrarySourceKindFilesystem,
						Available: true, SourceEnabled: true}}}}}}}}}}
	request := Request{Capabilities: ClientCapabilities{Containers: []string{"mp4"}, VideoCodecs: []string{"h264"},
		AudioCodecs: []string{"aac"}, Projections: []string{"rectilinear"}, StereoLayouts: []string{"mono"},
		MaxWidth: 3840, MaxHeight: 2160, MaxBitrate: 20_000_000, AllowRemux: true, AllowTranscode: true}}
	breaker := hardwarestall.New(0)
	resolve := func() (Plan, storage.CreatePlaybackSessionParams) {
		catalog := &sessionCatalogStub{graph: graph}
		service := New(catalog, hardwareCapabilitySource{})
		service.SetDelivery(&deliveryStarterStub{})
		service.SetHardwareStallBreaker(breaker)
		plan, err := service.Resolve(context.Background(), graph.Scene.ID, request)
		if err != nil {
			t.Fatal(err)
		}
		return plan, catalog.created
	}
	if plan, created := resolve(); plan.Executor.Preferred != "vaapi" || created.Executor != "vaapi" ||
		created.ExecutorDevice != intelNode {
		t.Fatalf("healthy GPUs: plan %#v, session executor %q", plan.Executor, created.Executor)
	}
	breaker.Trip(hardwarestall.Stall{Source: hardwarestall.SourcePlayback, Device: intelNode,
		SessionID: "earlier", SceneID: "scene-vr", Stage: hardwarestall.StageFirstOutput})
	plan, created := resolve()
	if plan.Executor.Preferred != "nvidia" || created.Executor != "nvidia" || created.ExecutorDevice != nvidiaCUDA ||
		!strings.HasPrefix(created.CapabilityKey, "nvidia-device") || !slices.Contains(plan.ReasonCodes, "hardware_stall_breaker_open") {
		t.Fatalf("Intel paused: plan %#v reasons %v, session %#v", plan.Executor, plan.ReasonCodes, created)
	}
	breaker.Trip(hardwarestall.Stall{Source: hardwarestall.SourcePlayback, Device: nvidiaKey,
		SessionID: "earlier-2", SceneID: "scene-vr", Stage: hardwarestall.StageMidStream})
	plan, created = resolve()
	if plan.Executor.Preferred != "software" || created.Executor != "software" || created.CapabilityKey != "" ||
		created.ExecutorDevice != "" || !slices.Contains(plan.ReasonCodes, "hardware_stall_breaker_open") {
		t.Fatalf("both paused: plan %#v, session %#v", plan.Executor, created)
	}
}

// twoNVIDIAGPUs lists nothing up front and senses two NVIDIA devices, as a
// host with two cards of the same vendor does.
type twoNVIDIAGPUs struct{}

func (twoNVIDIAGPUs) GeneratedAssetCapabilities(context.Context) ([]generatedassets.Capability, error) {
	return nil, nil
}

func (twoNVIDIAGPUs) SensedPlaybackEncoders(context.Context) ([]generatedassets.Capability, error) {
	encoder := func(index string) generatedassets.Capability {
		return generatedassets.Capability{Operation: "transcode", Backend: "nvidia", Packaged: true, Visible: true,
			Usable: true, Healthy: true, Eligible: true, Key: "playback-sensed:nvidia:gpu-" + index, RuntimeSelector: index}
	}
	return []generatedassets.Capability{encoder("0"), encoder("1")}, nil
}

// TestSecondGPUOfTheSameBackendIsFoundWhenTheFirstIsPaused senses every
// device, not one per backend: with NVIDIA device 0 paused, a new session
// uses NVIDIA device 1, and software only once both are paused.
func TestSecondGPUOfTheSameBackendIsFoundWhenTheFirstIsPaused(t *testing.T) {
	graph := storage.CanonicalSceneGraph{Scene: storage.Scene{ID: "scene-vr", LibraryID: "library-1"},
		Editions: []storage.EditionGraph{{Edition: storage.Edition{ID: "edition-1"},
			Presentations: []storage.PresentationGraph{{Presentation: storage.Presentation{ID: "presentation-1",
				Kind: "flat", Projection: "rectilinear", StereoLayout: "mono", EyeOrder: "not_applicable"},
				Renditions: []storage.RenditionGraph{{Rendition: storage.Rendition{ID: "rendition-1", BlobID: "blob-1",
					Container: "matroska", VideoCodec: "hevc", AudioCodec: "aac", Width: 3840, Height: 2160, Bitrate: 18_000_000},
					Availability: storage.BlobAvailability{AvailableLocations: []storage.AvailableLocation{{ID: "location-1",
						SourceID: "source-1", SourceName: "Primary", SourceKind: storage.LibrarySourceKindFilesystem,
						Available: true, SourceEnabled: true}}}}}}}}}}
	request := Request{Capabilities: ClientCapabilities{Containers: []string{"mp4"}, VideoCodecs: []string{"h264"},
		AudioCodecs: []string{"aac"}, Projections: []string{"rectilinear"}, StereoLayouts: []string{"mono"},
		MaxWidth: 3840, MaxHeight: 2160, MaxBitrate: 20_000_000, AllowRemux: true, AllowTranscode: true}}
	breaker := hardwarestall.New(0)
	resolve := func() storage.CreatePlaybackSessionParams {
		catalog := &sessionCatalogStub{graph: graph}
		service := New(catalog, twoNVIDIAGPUs{})
		service.SetDelivery(&deliveryStarterStub{})
		service.SetHardwareStallBreaker(breaker)
		if _, err := service.Resolve(context.Background(), graph.Scene.ID, request); err != nil {
			t.Fatal(err)
		}
		return catalog.created
	}
	if created := resolve(); created.Executor != "nvidia" || created.ExecutorDevice != "0" {
		t.Fatalf("healthy: %s on %q", created.Executor, created.ExecutorDevice)
	}
	breaker.Trip(hardwarestall.Stall{Source: hardwarestall.SourcePlayback, Device: hardwarestall.DeviceKey("nvidia", "0"), Stage: hardwarestall.StageFirstOutput})
	if created := resolve(); created.Executor != "nvidia" || created.ExecutorDevice != "1" {
		t.Fatalf("device 0 paused: %s on %q; want NVIDIA device 1", created.Executor, created.ExecutorDevice)
	}
	breaker.Trip(hardwarestall.Stall{Source: hardwarestall.SourcePlayback, Device: hardwarestall.DeviceKey("nvidia", "1"), Stage: hardwarestall.StageFirstOutput})
	if created := resolve(); created.Executor != "software" {
		t.Fatalf("both paused: %s on %q; want software", created.Executor, created.ExecutorDevice)
	}
}

// TestNVIDIAFirstOutputStallFallsBackToSoftware runs a non-VAAPI backend
// through the same vendor-neutral deadline, kill and software path, and
// pauses only its CUDA device.
func TestNVIDIAFirstOutputStallFallsBackToSoftware(t *testing.T) {
	fixture := newStallFixture(t, "exec sleep 60")
	fixture.work.Session.Executor, fixture.work.Session.ExecutorDevice = "nvidia", nvidiaCUDA
	fixture.work.Session.CapabilityKey = "nvidia-tuple"
	repository := newStallRepository(fixture.work)
	breaker := hardwarestall.New(0)
	recorder := &capabilityResultRecorderStub{}
	service := fixture.service(t, repository, DeliveryConfig{CapabilityResults: recorder, HardwareStall: breaker,
		FirstOutputDeadline: time.Second})
	if err := service.Start(context.Background(), "nvidia-session"); err != nil {
		t.Fatal(err)
	}
	awaitPackage(t, repository, 30*time.Second)
	if hardware, software := fixture.runs(t); hardware != 1 || software != 1 {
		t.Fatalf("runs = %d hardware, %d software; want one each", hardware, software)
	}
	invocations, _ := os.ReadFile(fixture.invocations)
	if strings.Count(string(invocations), "h264_nvenc") != 0 {
		t.Fatalf("software run used the NVIDIA encoder: %s", invocations)
	}
	if !breaker.Open(nvidiaKey) || breaker.Open(intelNode) {
		t.Fatalf("breaker: NVIDIA open %t, Intel open %t; want only NVIDIA", breaker.Open(nvidiaKey), breaker.Open(intelNode))
	}
	if stall := breaker.State().LastPlaybackStall; stall == nil || stall.Device != nvidiaKey ||
		stall.Stage != hardwarestall.StageFirstOutput {
		t.Fatalf("last playback stall = %+v", stall)
	}
	if !slices.Equal(recorder.keys, []string{"nvidia-tuple"}) || recorder.succeeded[0] {
		t.Fatalf("capability results = %v %v", recorder.keys, recorder.succeeded)
	}
}
