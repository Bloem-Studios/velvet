package httpapi_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/generatedassets"
	"github.com/Velvet-Project/velvet-server/internal/httpapi"
)

// mediaDevicesJobsStub reports fixed media devices; no other job method is
// called by the device page.
type mediaDevicesJobsStub struct {
	httpapi.JobService
	devices []generatedassets.DeviceReport
}

func (stub mediaDevicesJobsStub) MediaDevices(context.Context) ([]generatedassets.DeviceReport, error) {
	return stub.devices, nil
}

// The device page reports the encoder mode a GPU encode passed
// its probe in and every mode that failed with its reason code (additive
// fields), and omits both on a graph without them.
func TestMediaDevicesReportTheProvenEncoderMode(t *testing.T) {
	jobs := mediaDevicesJobsStub{devices: []generatedassets.DeviceReport{{DeviceID: "qsv-igpu", Backend: "qsv",
		RuntimeSelector: "/dev/dri/renderD128", Allowed: true, Graphs: []generatedassets.GraphReport{
			{Operation: "playback_transcode", Decode: "gpu", Scale: "gpu", Crop: "none", Encode: "gpu",
				Encoder: "h264_qsv", Probe: "passed", EncodeMode: "low_power_on",
				EncodeModeFailures: []generatedassets.EncodeModeFailure{{Mode: "default", Reason: "encoder_open_failed"}}},
			{Operation: "sprite_tile", Decode: "gpu", Scale: "gpu", Crop: "none", Encode: "cpu", Encoder: "mjpeg",
				Probe: "passed"},
		}}}}
	handler := httpapi.NewTestHandler(t, httpapi.Dependencies{
		Identity: identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser,
			Subject: "media-admin", Roles: []string{"admin"}}},
		Audit: acceptingAuditStore{}, Jobs: jobs,
	})
	body := performJSONRequest(t, handler.Routes(), http.MethodGet, "/api/v1/system/media-devices", nil, http.StatusOK)
	graphs := body["items"].([]any)[0].(map[string]any)["graphs"].([]any)
	playback, sprite := graphs[0].(map[string]any), graphs[1].(map[string]any)
	failures, _ := playback["encodeModeFailures"].([]any)
	if playback["encodeMode"] != "low_power_on" || len(failures) != 1 ||
		failures[0].(map[string]any)["mode"] != "default" ||
		failures[0].(map[string]any)["reason"] != "encoder_open_failed" {
		t.Fatalf("playback graph = %#v", playback)
	}
	if _, present := sprite["encodeMode"]; present {
		t.Fatalf("a CPU-encoded graph reports an encoder mode: %#v", sprite)
	}
	if _, present := sprite["encodeModeFailures"]; present {
		t.Fatalf("a CPU-encoded graph reports mode failures: %#v", sprite)
	}
}
