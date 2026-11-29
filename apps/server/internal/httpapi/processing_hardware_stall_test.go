package httpapi_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/hardwarestall"
	"github.com/Velvet-Project/velvet-server/internal/httpapi"
	jobservice "github.com/Velvet-Project/velvet-server/internal/jobs"
)

// TestProcessingMonitorShowsPausedGPUsAndTheLastPlaybackStall is the
// visibility acceptance: the administrator's processing status names each
// GPU device paused after a stall, until when, and the last playback stall
// with its session, scene and stage.
func TestProcessingMonitorShowsPausedGPUsAndTheLastPlaybackStall(t *testing.T) {
	db, _, _ := createHTTPCatalogFixture(t)
	service, err := jobservice.New(db)
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	now := time.Date(2026, 11, 13, 6, 4, 0, 0, time.UTC)
	breaker := hardwarestall.New(0)
	breaker.SetClock(func() time.Time { return now })
	principal := identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser, Subject: "processing-admin", Roles: []string{"admin"}}}
	admin := httpapi.NewTestHandler(t, httpapi.Dependencies{Identity: principal, Audit: db, Jobs: service, JobRecords: db,
		HardwareStall: breaker})
	quiet := performJSONRequest(t, admin.Routes(), http.MethodGet, "/api/v1/processing", nil, http.StatusOK)
	if stall, ok := quiet["hardwareStall"].(map[string]any); !ok || len(stall["pausedDevices"].([]any)) != 0 ||
		stall["lastPlaybackStall"] != nil {
		t.Fatalf("hardware stall before any stall = %#v", quiet["hardwareStall"])
	}
	breaker.Trip(hardwarestall.Stall{Source: hardwarestall.SourcePlayback, Device: "/dev/dri/renderD128",
		Reason: "no segment within 20s", SessionID: "session-1", SceneID: "scene-1", Stage: hardwarestall.StageFirstOutput})
	body := performJSONRequest(t, admin.Routes(), http.MethodGet, "/api/v1/processing", nil, http.StatusOK)
	stall := body["hardwareStall"].(map[string]any)
	paused := stall["pausedDevices"].([]any)
	if len(paused) != 1 {
		t.Fatalf("paused devices = %#v", paused)
	}
	device := paused[0].(map[string]any)
	if device["device"] != "/dev/dri/renderD128" || device["trippedAt"] != "2026-11-13T06:04:00Z" ||
		device["softwareUntil"] != "2026-11-13T06:34:00Z" {
		t.Fatalf("paused device = %#v", device)
	}
	last := stall["lastPlaybackStall"].(map[string]any)
	if last["sessionId"] != "session-1" || last["sceneId"] != "scene-1" || last["stage"] != "first_output" ||
		last["device"] != "/dev/dri/renderD128" || last["source"] != "playback" || last["at"] != "2026-11-13T06:04:00Z" {
		t.Fatalf("last playback stall = %#v", last)
	}
	if stall["lastStall"].(map[string]any)["source"] != "playback" {
		t.Fatalf("last stall = %#v", stall["lastStall"])
	}
}

// TestProcessingMonitorSaysWhyAGPUIsPaused checks that each
// paused device carries the stall that paused it, with what tripped it, the
// work and source it was decoding and how long it went without output, so
// the administrator reads why, not only until when.
func TestProcessingMonitorSaysWhyAGPUIsPaused(t *testing.T) {
	db, _, _ := createHTTPCatalogFixture(t)
	service, err := jobservice.New(db)
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	now := time.Date(2026, 11, 19, 10, 47, 0, 0, time.UTC)
	breaker := hardwarestall.New(0)
	breaker.SetClock(func() time.Time { return now })
	principal := identityResolverStub{principal: httpapi.Principal{Kind: httpapi.PrincipalOIDCUser, Subject: "processing-admin", Roles: []string{"admin"}}}
	admin := httpapi.NewTestHandler(t, httpapi.Dependencies{Identity: principal, Audit: db, Jobs: service, JobRecords: db,
		HardwareStall: breaker})
	breaker.Trip(hardwarestall.Stall{Source: hardwarestall.SourceGeneratedAssets, Device: "/dev/dri/renderD128",
		Reason:  "stereo preview decode still running after the stall timeout (stall timeout 1m30s)",
		Trigger: hardwarestall.TriggerStallTimeout, Operation: hardwarestall.OperationStereoPreview,
		Media: hardwarestall.Media{Codec: "hevc", Width: 7680, Height: 3840, VR: true}, Timeout: 90 * time.Second})
	body := performJSONRequest(t, admin.Routes(), http.MethodGet, "/api/v1/processing", nil, http.StatusOK)
	device := body["hardwareStall"].(map[string]any)["pausedDevices"].([]any)[0].(map[string]any)
	cause, ok := device["cause"].(map[string]any)
	if !ok {
		t.Fatalf("paused device has no cause: %#v", device)
	}
	if cause["trigger"] != "stall_timeout" || cause["operation"] != "stereo_preview" ||
		cause["source"] != "generated_assets" || cause["at"] != "2026-11-19T10:47:00Z" ||
		cause["stallTimeoutSeconds"] != float64(90) || cause["device"] != "/dev/dri/renderD128" {
		t.Fatalf("cause = %#v", cause)
	}
	media := cause["media"].(map[string]any)
	if media["codec"] != "hevc" || media["width"] != float64(7680) || media["height"] != float64(3840) || media["vr"] != true {
		t.Fatalf("media = %#v", media)
	}
	if device["softwareUntil"] != "2026-11-19T11:17:00Z" {
		t.Fatalf("software until = %#v", device["softwareUntil"])
	}
	if _, ok := body["rateLimited"].(float64); !ok {
		t.Fatalf("rateLimited = %#v", body["rateLimited"])
	}
	if reasons, ok := body["failedReasons"].([]any); !ok || len(reasons) != 0 {
		t.Fatalf("failedReasons = %#v", body["failedReasons"])
	}
}
