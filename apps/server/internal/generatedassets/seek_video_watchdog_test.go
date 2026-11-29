package generatedassets

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// fakeFFmpeg writes a shell script standing in for FFmpeg.
func fakeFFmpeg(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "ffmpeg")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// A wedged GPU seek video is killed once it writes no new
// frame for the stall timeout, trips the breaker for the device, and reports
// a stall so the attempt goes on to software; it never holds its permit for
// the job's whole deadline.
func TestSeekVideoWatchdogKillsAStalledHardwareDecodeAndTripsTheBreaker(t *testing.T) {
	breaker := &hardwareDecodeBreaker{stallTimeout: 300 * time.Millisecond}
	generator := ffmpegGenerator{path: fakeFFmpeg(t, "echo frame=1; echo progress=continue; exec sleep 30"),
		hwaccel: "vaapi", device: "/dev/dri/renderD128", decode: breaker}
	started := time.Now()
	err := generator.runSeekVideo(context.Background(), []string{"-i", "in.mp4"})
	if !errors.Is(err, errHardwareDecodeStalled) {
		t.Fatalf("stalled seek video = %v", err)
	}
	if elapsed := time.Since(started); elapsed > 10*time.Second {
		t.Fatalf("the stalled decode ran %s", elapsed)
	}
	if !breaker.open("/dev/dri/renderD128") {
		t.Fatal("the stall did not trip the breaker")
	}
	if breaker.open("/dev/dri/renderD129") {
		t.Fatal("a seek-video stall paused another GPU")
	}
	// While the breaker is open the GPU is not tried; the software executor runs.
	if err := generator.runSeekVideo(context.Background(), nil); !errors.Is(err, errHardwareDecodeStalled) {
		t.Fatalf("hardware seek video ran while paused: %v", err)
	}
}

func TestSeekVideoWatchdogLetsALongDecodeThatKeepsWritingFramesFinish(t *testing.T) {
	breaker := &hardwareDecodeBreaker{stallTimeout: 400 * time.Millisecond}
	generator := ffmpegGenerator{path: fakeFFmpeg(t,
		"for frame in 1 2 3 4 5 6 7 8; do echo frame=$frame; sleep 0.15; done; echo progress=end"),
		hwaccel: "vaapi", decode: breaker}
	if err := generator.runSeekVideo(context.Background(), nil); err != nil {
		t.Fatalf("a progressing seek video failed: %v", err)
	}
	if breaker.open("vaapi") {
		t.Fatal("a progressing decode tripped the breaker")
	}
}

func TestSeekVideoSoftwareFailureReportsFFmpegsDiagnostics(t *testing.T) {
	generator := ffmpegGenerator{path: fakeFFmpeg(t, "echo 'Invalid data found' >&2; exit 1")}
	err := generator.runSeekVideo(context.Background(), nil)
	if err == nil || errors.Is(err, errHardwareDecodeStalled) || !containsText(err.Error(), "Invalid data found") {
		t.Fatalf("software failure = %v", err)
	}
}

func containsText(value, part string) bool {
	return len(part) == 0 || (len(value) >= len(part) && (value[:len(part)] == part || containsText(value[1:], part)))
}
