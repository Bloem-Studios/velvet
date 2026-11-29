package main

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/Velvet-Project/velvet-server/internal/testsupport/pgtest"
)

// TestHarnessSmoke runs the whole harness on a tiny fixture library. It
// takes about a minute, mostly fixed quiet windows, so it runs only when
// VELVET_SCAN_BASELINE_SMOKE=1, on the PostgreSQL server
// VELVET_TEST_POSTGRES_ADMIN_DSN names, with VELVET_FFMPEG_PATH and
// VELVET_FFPROBE_PATH or else the ffmpeg and ffprobe on PATH. make check and
// CI run it (make scan-baseline-smoke).
func TestHarnessSmoke(t *testing.T) {
	if os.Getenv("VELVET_SCAN_BASELINE_SMOKE") != "1" {
		t.Skip("set VELVET_SCAN_BASELINE_SMOKE=1 to run the scan baseline harness end to end")
	}
	// The 25 launches per pHash below is the pHash recipe's cost,
	// the same on every host. A pHash never decodes on a GPU, and
	// background decoding is pinned to software here, as on the GPU-less CI
	// hosts, so no graph probe shares the count; full harness runs keep the
	// server's production choice.
	t.Setenv("VELVET_BACKGROUND_HARDWARE_DEVICE", "software")
	result, err := run(context.Background(), runOptions{drivers: "postgres", postgresAdmin: pgtest.AdminDSN(t),
		repetitions: 1, spec: fixtureSpec{Files: 3, NewFiles: 1, ChangedFiles: 1, Images: 2, DurationSeconds: 4,
			Width: 320, Height: 180, FPS: 25, BitrateKbps: 800, GOPFrames: 50},
		cache: "warm", fixtureCache: t.TempDir(), workDir: t.TempDir(), countLaunches: true,
		ffmpeg: smokeTool("VELVET_FFMPEG_PATH", "ffmpeg"), ffprobe: smokeTool("VELVET_FFPROBE_PATH", "ffprobe")},
		t.Logf)
	if err != nil {
		t.Fatal(err)
	}
	digests := map[string]bool{}
	for _, database := range result.Databases {
		if database.Status != "ok" {
			t.Fatalf("%s: %s %s", database.Driver, database.Status, database.SkipReason)
		}
		for _, name := range []string{"full_scan.wall_ms", "unchanged_scan.db_row_writes", "changed_scan.db_write_txns",
			"inspection.per_file_ms", "phash.software.per_file_ms", "new_file.to_phash_ms", "hash.bytes_read_per_new_file",
			"phash.ffmpeg_launches_per_file", "idle_hash.files_per_s", "backlog_hash.files_per_s"} {
			if _, ok := database.Summary[name]; !ok {
				t.Errorf("%s: %s missing", database.Driver, name)
			}
		}
		if launches := database.Summary["phash.ffmpeg_launches_per_file"].Median; launches != 25 {
			t.Errorf("%s: %v launches per pHash, want 25", database.Driver, launches)
		}
		digests[database.Parity.Digest] = true
	}
	if len(digests) != 1 {
		t.Fatalf("stored fingerprints differ between repetitions: %v", digests)
	}
	if outcome := compareResults(result, result, "self"); !outcome.Agree {
		t.Fatalf("a result must agree with itself: %+v", outcome)
	}
	if !strings.Contains(result.FFmpeg.FFmpegVersion, "ffmpeg") {
		t.Fatalf("FFmpeg version not recorded: %q", result.FFmpeg.FFmpegVersion)
	}
}

// smokeTool is the media tool environment names, or fallback on PATH.
func smokeTool(environment, fallback string) string {
	if value := os.Getenv(environment); value != "" {
		return value
	}
	return fallback
}
