package generatedassets

import (
	"context"
	"slices"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/hardwarestall"
	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// TestPlaybackStallOnTheSharedBreakerSendsBackgroundDecodesToSoftware is
// the breaker acceptance from the generated-asset side: a playback
// transcode that stalls on the sensed render node trips the process's
// breaker for that device, and fingerprints, sprites and previews then plan
// software, as after a stall of their own. A playback stall on another
// device (a second GPU) leaves them on this one.
func TestPlaybackStallOnTheSharedBreakerSendsBackgroundDecodesToSoftware(t *testing.T) {
	captureWarnings(t)
	shared := hardwarestall.New(0)
	service := NewWithPlanner(&generatedAssetRepositoryStub{}, Config{PersistentRoot: t.TempDir(), HardwareStall: shared},
		sensingPlanner{capability: Capability{Backend: "vaapi", DeviceID: "vaapi-abc",
			RuntimeSelector: "/dev/dri/renderD128"}, found: true})
	service.clip = ffmpegGenerator{path: "ffmpeg"}
	executors := func() []string {
		var names []string
		for _, plan := range []ExecutionPlan{service.fingerprintPlan(context.Background()),
			service.hardwareDecodePlan(context.Background(), string(storage.SeekAssetSprite)),
			service.hardwareDecodePlan(context.Background(), string(storage.SeekAssetPreview))} {
			names = append(names, plan.Executors[0].Name)
		}
		return names
	}
	// A fingerprint always plans software.
	if got := executors(); !slices.Equal(got, []string{"software", "vaapi", "vaapi"}) {
		t.Fatalf("before the playback stall: %v", got)
	}
	shared.Trip(hardwarestall.Stall{Source: hardwarestall.SourcePlayback, Device: hardwarestall.DeviceKey("nvidia", "0"),
		SessionID: "session-0", SceneID: "scene-0", Stage: hardwarestall.StageFirstOutput})
	if got := executors(); !slices.Equal(got, []string{"software", "vaapi", "vaapi"}) ||
		service.FingerprintHardwareReady(context.Background()) {
		t.Fatalf("a stall on another GPU moved this one's work: %v", got)
	}
	shared.Trip(hardwarestall.Stall{Source: hardwarestall.SourcePlayback,
		Device: hardwarestall.DeviceKey("vaapi", "/dev/dri/renderD128"), SessionID: "session-1", SceneID: "scene-1",
		Stage: hardwarestall.StageFirstOutput})
	if got := executors(); !slices.Equal(got, []string{"software", "software", "software"}) ||
		service.FingerprintHardwareReady(context.Background()) {
		t.Fatalf("after the playback stall: %v", got)
	}
	if service.HardwareDecodeStatus() == "" {
		t.Fatal("the operator status does not show the paused GPU")
	}
}
