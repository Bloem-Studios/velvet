package playback

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/hardwarestall"
	"github.com/Velvet-Project/velvet-server/internal/transcode"
)

// TestAGPUResetErrorEndsTheHardwareTranscodeAsHangEvidence covers
// playback: a hardware transcode that prints a GPU reset error, whether it
// then exits or limps on, is stopped at once (long before its first-output
// deadline), the same session finishes in software, and the stall is
// reported as hardware_decode_error with the session's file, so the file is
// quarantined and the device keeps running for one file.
func TestAGPUResetErrorEndsTheHardwareTranscodeAsHangEvidence(t *testing.T) {
	for name, rule := range map[string]string{
		"exits":    "echo '[AVHWFramesContext @ 0x1] Failed to sync surface 0x12: 1 (operation failed).' >&2; exit 1",
		"limps on": "echo '[hevc_qsv @ 0x1] Error during QSV decoding.: GPU Hang (-21)' >&2; exec sleep 60",
	} {
		t.Run(name, func(t *testing.T) {
			fixture := newStallFixture(t, rule)
			fixture.work.Session.BlobID = "blob-8k"
			repository := newStallRepository(fixture.work)
			breaker := hardwarestall.New(0)
			service := fixture.service(t, repository, DeliveryConfig{HardwareStall: breaker,
				FirstOutputDeadline: time.Minute})
			started := time.Now()
			if err := service.Start(context.Background(), "reset-session"); err != nil {
				t.Fatal(err)
			}
			awaitPackage(t, repository, 30*time.Second)
			if elapsed := time.Since(started); elapsed > 20*time.Second {
				t.Fatalf("software took over after %s; want it at the error", elapsed)
			}
			if hardware, software := fixture.runs(t); hardware != 1 || software != 1 {
				t.Fatalf("runs = %d hardware, %d software; want one each", hardware, software)
			}
			breaker.Wait()
			state := breaker.State()
			if stall := state.LastPlaybackStall; stall == nil || stall.Trigger != hardwarestall.TriggerHardwareDecodeError ||
				stall.Stage != hardwarestall.StageFirstOutput || stall.SessionID != "reset-session" {
				t.Fatalf("last playback stall = %+v", state.LastPlaybackStall)
			}
			if !breaker.FileExcluded("blob-8k") || breaker.Open("/dev/dri/renderD128") {
				t.Fatalf("quarantined %t, device open %t; want the file quarantined and the device running",
					breaker.FileExcluded("blob-8k"), breaker.Open("/dev/dri/renderD128"))
			}
			if _, _, executors := repository.snapshot(); !slices.Equal(executors, []string{"software"}) {
				t.Fatalf("session executors = %v; want software", executors)
			}
		})
	}
}

// TestAWeakGPUDecodeErrorOnlySendsPlaybackToSoftware: a hardware transcode
// that fails a picture (VA status 23 and the hwaccel line, which a damaged
// file prints on a healthy GPU too), or that fails to begin one and then to
// end it after the error, finishes in software, and blames nothing, though
// software then plays it: a weak error only ever sends the work to
// software. A GPU error on stdout, which carries no FFmpeg diagnostics, is
// not read at all.
func TestAWeakGPUDecodeErrorOnlySendsPlaybackToSoftware(t *testing.T) {
	for name, rule := range map[string]string{
		"status 23": "echo '[hevc @ 0x1] Failed to end picture decode issue: 23 (internal decoding error).' >&2; " +
			"echo '[hevc @ 0x1] hardware accelerator failed to decode picture' >&2; exec sleep 60",
		"end after error": "echo '[hevc @ 0x1] Failed to begin picture decode issue: 1 (operation failed).' >&2; " +
			"echo '[hevc @ 0x1] Failed to end picture decode after error: 1 (operation failed).' >&2; exit 1",
		"stdout": "echo '[AVHWFramesContext @ 0x1] Failed to sync surface 0x12: 1 (operation failed).'; exit 1",
	} {
		t.Run(name, func(t *testing.T) {
			fixture := newStallFixture(t, rule)
			fixture.work.Session.BlobID = "blob-8k"
			repository := newStallRepository(fixture.work)
			breaker := hardwarestall.New(0)
			service := fixture.service(t, repository, DeliveryConfig{HardwareStall: breaker,
				FirstOutputDeadline: time.Minute})
			if err := service.Start(context.Background(), "weak-session"); err != nil {
				t.Fatal(err)
			}
			awaitPackage(t, repository, 30*time.Second)
			if hardware, software := fixture.runs(t); hardware != 1 || software != 1 {
				t.Fatalf("runs = %d hardware, %d software; want one each", hardware, software)
			}
			breaker.Wait()
			if state := breaker.State(); state.LastPlaybackStall != nil || len(state.Open) != 0 ||
				breaker.FileExcluded("blob-8k") {
				t.Fatalf("a weak or stdout error was blamed: %+v, quarantined %t", state, breaker.FileExcluded("blob-8k"))
			}
		})
	}
}

// eightKSession makes fixture's session an 8K HEVC source, a class an Intel
// GPU decodes one of at a time; the fixture's media stays small.
func eightKSession(t *testing.T, fixture *stallFixture) {
	t.Helper()
	var plan transcode.Plan
	if err := json.Unmarshal([]byte(fixture.work.Session.StreamPlanJSON), &plan); err != nil {
		t.Fatal(err)
	}
	plan.Video.SourceCodec = "hevc"
	encoded, _ := json.Marshal(plan)
	fixture.work.Session.StreamPlanJSON = string(encoded)
	fixture.work.Session.RenditionWidth, fixture.work.Session.RenditionHeight = 7680, 3840
}

// intelBreaker is a process breaker whose decode slots read every render
// node as an Intel GPU.
func intelBreaker() *hardwarestall.Breaker {
	breaker := hardwarestall.New(0)
	breaker.DecodeSlots().SetVendorResolver(func(string) hardwarestall.Vendor { return hardwarestall.VendorIntel })
	return breaker
}

// TestASecondBeyondUHDPlaybackOnOneIntelGPUPlaysInSoftware checks that
// while one playback holds an Intel GPU's one slot for
// beyond-UHD HEVC, another such session on it never starts its hardware run;
// it plays in software at once, as on a paused device, and blames nothing.
func TestASecondBeyondUHDPlaybackOnOneIntelGPUPlaysInSoftware(t *testing.T) {
	fixture := newStallFixture(t, "exit 1")
	eightKSession(t, &fixture)
	repository := newStallRepository(fixture.work)
	breaker := intelBreaker()
	hold, err := breaker.DecodeSlots().AcquireInteractive(context.Background(), "/dev/dri/renderD128",
		hardwarestall.DecodeClassHEVCBeyondUHD, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer hold()
	service := fixture.service(t, repository, DeliveryConfig{HardwareStall: breaker, FirstOutputDeadline: time.Minute})
	if err := service.Start(context.Background(), "second-session"); err != nil {
		t.Fatal(err)
	}
	awaitPackage(t, repository, 30*time.Second)
	if hardware, software := fixture.runs(t); hardware != 0 || software != 1 {
		t.Fatalf("runs = %d hardware, %d software; want software only", hardware, software)
	}
	breaker.Wait()
	if state := breaker.State(); len(state.Open) != 0 || state.LastPlaybackStall != nil {
		t.Fatalf("a busy slot was blamed: %+v", state)
	}
	if _, _, executors := repository.snapshot(); !slices.Equal(executors, []string{"software"}) {
		t.Fatalf("session executors = %v; want software", executors)
	}
}

// TestPlaybackDoesNotWaitBehindGeneratedWorkForItsSlot: a generated decode
// holding the slot is asked to yield and playback runs on the GPU right
// after; it never waits for the generated work to finish.
func TestPlaybackDoesNotWaitBehindGeneratedWorkForItsSlot(t *testing.T) {
	fixture := newStallFixture(t, "exit 1")
	eightKSession(t, &fixture)
	repository := newStallRepository(fixture.work)
	breaker := intelBreaker()
	yielded := make(chan struct{})
	var release func()
	release, err := breaker.DecodeSlots().Acquire(context.Background(), "/dev/dri/renderD128",
		hardwarestall.DecodeClassHEVCBeyondUHD, 0, func() {
			close(yielded)
			release()
		})
	if err != nil {
		t.Fatal(err)
	}
	service := fixture.service(t, repository, DeliveryConfig{HardwareStall: breaker, FirstOutputDeadline: time.Minute})
	if err := service.Start(context.Background(), "playback-session"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-yielded:
	case <-time.After(10 * time.Second):
		t.Fatal("playback never asked the generated decode to yield")
	}
	awaitPackage(t, repository, 30*time.Second)
	if hardware, _ := fixture.runs(t); hardware != 1 {
		t.Fatalf("hardware runs = %d; want playback on the GPU after the yield", hardware)
	}
}
