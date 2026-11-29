package playback

import (
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/generatedassets"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

func TestResolveViewModeHonorsDevicePresentationClassAndFlatEye(t *testing.T) {
	presentation := storage.Presentation{Kind: "vr", Projection: "equirectangular_180", StereoLayout: "side_by_side"}
	capabilities := ClientCapabilities{
		DevicePresentationClass: DevicePresentationTheaterOnly,
		Projections:             []string{"equirectangular_180"},
		StereoLayouts:           []string{"side_by_side"},
		VRViewModes:             []string{"immersive", "viewport_2d"},
	}

	viewMode, flatEye, transcode, _, ok := resolveViewMode(presentation, "immersive", FlatEyeAuto, capabilities)
	if ok || viewMode != "" || flatEye != "" || transcode {
		t.Fatalf("theater-only device received immersive playback: mode=%q eye=%q transcode=%t ok=%t", viewMode, flatEye, transcode, ok)
	}

	viewMode, flatEye, transcode, _, ok = resolveViewMode(presentation, "theater", FlatEyeAuto, capabilities)
	if !ok || viewMode != ViewModeViewport2D || flatEye != FlatEyeLeft || transcode {
		t.Fatalf("unexpected theater fallback: mode=%q eye=%q transcode=%t ok=%t", viewMode, flatEye, transcode, ok)
	}

	viewMode, flatEye, _, _, ok = resolveViewMode(presentation, "theater", FlatEyeRight, capabilities)
	if !ok || viewMode != ViewModeViewport2D || flatEye != FlatEyeRight {
		t.Fatalf("server did not preserve explicit right-eye selection: mode=%q eye=%q ok=%t", viewMode, flatEye, ok)
	}
}

func TestResolveViewModeAllowsImmersiveOnlyForSpatialDevices(t *testing.T) {
	presentation := storage.Presentation{Kind: "vr", Projection: "equirectangular_360", StereoLayout: "top_bottom"}
	capabilities := ClientCapabilities{
		DevicePresentationClass: DevicePresentationSpatialVR,
		Projections:             []string{"equirectangular_360"},
		StereoLayouts:           []string{"top_bottom"},
		VRViewModes:             []string{"immersive", "viewport_2d"},
	}

	viewMode, flatEye, transcode, _, ok := resolveViewMode(presentation, "immersive", FlatEyeRight, capabilities)
	if !ok || viewMode != ViewModeImmersive || flatEye != FlatEyeFullFrame || transcode {
		t.Fatalf("unexpected spatial result: mode=%q eye=%q transcode=%t ok=%t", viewMode, flatEye, transcode, ok)
	}
}

func TestResolveViewModeOffersOneEyeForRectilinearStereo(t *testing.T) {
	presentation := storage.Presentation{Kind: "flat", Projection: "rectilinear", StereoLayout: "top_bottom"}
	capabilities := ClientCapabilities{
		DevicePresentationClass: DevicePresentationTheaterOnly,
		Projections:             []string{"rectilinear"},
		StereoLayouts:           []string{"top_bottom"},
		VRViewModes:             []string{"viewport_2d"},
	}

	viewMode, flatEye, transcode, _, ok := resolveViewMode(presentation, "theater", FlatEyeRight, capabilities)
	if !ok || viewMode != ViewModeViewport2D || flatEye != FlatEyeRight || transcode {
		t.Fatalf("rectilinear stereo did not receive local one-eye playback: mode=%q eye=%q transcode=%t ok=%t", viewMode, flatEye, transcode, ok)
	}
}

func TestExecutorPlanUsesSensedVAAPIEncoder(t *testing.T) {
	plan, _ := executorPlan(true, []generatedassets.Capability{{
		Operation: "transcode", Backend: "vaapi", Packaged: true, Visible: true, Usable: true,
		Healthy: true, Eligible: true, Key: "vaapi-device", RuntimeSelector: "/dev/dri/renderD128",
	}}, nil)
	if plan.Preferred != "vaapi" || plan.runtimeSelector != "/dev/dri/renderD128" || plan.Fallback != "software" {
		t.Fatalf("vaapi encoder was not selected: %#v", plan)
	}
}

func TestResolveViewModeKeepsEquirectangular360OutOfAFlatCrop(t *testing.T) {
	presentation := storage.Presentation{Kind: "vr", Projection: "equirectangular_360", StereoLayout: "mono",
		HorizontalFOV: 360, VerticalFOV: 180}
	capabilities := ClientCapabilities{
		DevicePresentationClass: DevicePresentationTheaterOnly,
		Projections:             []string{"rectilinear", "equirectangular_180"},
		StereoLayouts:           []string{"mono"},
		VRViewModes:             []string{"viewport_2d"},
	}

	viewMode, flatEye, transcode, reason, ok := resolveViewMode(presentation, "theater", FlatEyeAuto, capabilities)
	if !ok || viewMode != ViewModeViewport2D || flatEye != FlatEyeFullFrame || transcode || reason == "" {
		t.Fatalf("2:1 VR canvas was flattened: mode=%q eye=%q transcode=%t ok=%t", viewMode, flatEye, transcode, ok)
	}
}

func TestValidateRequestRejectsUnknownPresentationClassAndFlatEye(t *testing.T) {
	base := Request{FlatEyeMode: FlatEyeAuto, Capabilities: ClientCapabilities{
		DevicePresentationClass: DevicePresentationTheaterOnly,
		Containers:              []string{"hls"},
		VideoCodecs:             []string{"h264"},
		AudioCodecs:             []string{"aac"},
		Projections:             []string{"rectilinear"},
		StereoLayouts:           []string{"mono"},
		VRViewModes:             []string{"viewport_2d"},
		MaxWidth:                1920,
		MaxHeight:               1080,
		MaxBitrate:              20_000_000,
	}}

	invalidClass := base
	invalidClass.Capabilities.DevicePresentationClass = "headset_maybe"
	if err := validateRequest("scene", invalidClass); err == nil {
		t.Fatal("unknown device presentation class was accepted")
	}
	invalidEye := base
	invalidEye.FlatEyeMode = "both_if_possible"
	if err := validateRequest("scene", invalidEye); err == nil {
		t.Fatal("unknown flat eye mode was accepted")
	}
}
