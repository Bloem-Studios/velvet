package httpapi_test

import (
	"strings"
	"testing"
)

// deovrPlanRequest is the plan the DeoVR adapter asks for on an HLS rung: the
// presentation's own projection named in the capabilities, immersive mode.
func deovrPlanRequest(projection, xrMode string) string {
	return `{"presentationId":"presentation-vr","xrMode":"` + xrMode + `","capabilities":{"containers":["mp4","mkv","webm"],
		"videoCodecs":["h264","hevc","vp9","av1"],"audioCodecs":["aac","opus","ac3","eac3"],"subtitleFormats":["webvtt","vtt"],
		"hdrFormats":["sdr","hdr10","hlg"],"maxWidth":8192,"maxHeight":4096,"maxBitrate":80000000,
		"projections":["rectilinear","equirectangular","fisheye","` + projection + `"],
		"stereoLayouts":["mono","side_by_side","top_bottom"],"vrViewModes":["immersive","viewport_2d","derived_2d"],
		"devicePresentationClass":"spatial_vr","preferredSourceIds":[],"allowRemux":true,"allowTranscode":true}}`
}

// A fisheye scene's HLS fallback passes its
// projection through for DeoVR instead of deriving 2D, which Core cannot do
// for fisheye.
func TestDeoVRPlanPassesAFisheyeProjectionThroughInImmersiveMode(t *testing.T) {
	graph := playbackSceneGraphFixture()
	graph.Editions[0].Presentations[1].Presentation.Projection = "fisheye_200"
	graph.Editions[0].Presentations[1].Presentation.LensProfile = "mkx200"
	response := planPlayback(t, graph, playbackCapabilityStub{}, deovrPlanRequest("fisheye_200", "immersive"))
	expectPlan(t, response, "fisheye HLS for DeoVR", []string{`"projection":"fisheye_200"`, `"viewMode":"immersive"`},
		[]string{`"derived_2d"`})

	// Without its projection named, the plan needs a 2D conversion Core cannot make for fisheye.
	unnamed := planPlayback(t, graph, playbackCapabilityStub{}, deovrPlanRequest("equirectangular_180", "theater"))
	if unnamed.Code == 200 && !strings.Contains(unnamed.Body.String(), "derived") {
		t.Fatalf("an unnamed fisheye projection passed through: %s", unnamed.Body.String())
	}
}

// A DeoVR one-eye request (right-eye-first) is a
// derived 2D plan whose picture is delivered whole, so the plan reports
// full_frame and no client crops it again; the eye is chosen at packaging.
func TestDeoVROneEyePlanIsDerived2DDeliveredWhole(t *testing.T) {
	graph := playbackSceneGraphFixture()
	graph.Editions[0].Presentations[1].Presentation.EyeOrder = "right_first"
	body := strings.Replace(deovrPlanRequest("equirectangular_180", "theater"),
		`"vrViewModes":["immersive","viewport_2d","derived_2d"]`, `"vrViewModes":["derived_2d"]`, 1)
	body = strings.Replace(body, `"presentationId":"presentation-vr",`, `"presentationId":"presentation-vr","flatEyeMode":"left",`, 1)
	response := planPlayback(t, graph, playbackCapabilityStub{}, body)
	expectPlan(t, response, "one-eye DeoVR plan", []string{`"viewMode":"derived_2d"`, `"flatEyeMode":"full_frame"`}, nil)
}
