package mediaruntime

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Identifying an operator-supplied FFmpeg is bounded: whatever the paths name,
// it finishes within the overall deadline, reads at most a capped amount, and reports an error
// instead of hanging startup or the administrator's device page.

func withLimits(t *testing.T, overall, wait time.Duration, binaryBytes int64) {
	t.Helper()
	previousOverall, previousWait, previousBytes := identifyTimeout, commandWaitDelay, maxBinaryBytes
	identifyTimeout, commandWaitDelay, maxBinaryBytes = overall, wait, binaryBytes
	t.Cleanup(func() {
		identifyTimeout, commandWaitDelay, maxBinaryBytes = previousOverall, previousWait, previousBytes
	})
}

func identifyWithin(t *testing.T, limit time.Duration, ffmpeg, ffprobe string) Identity {
	t.Helper()
	started := time.Now()
	identity := Identify(context.Background(), ffmpeg, ffprobe, Pinned{})
	if elapsed := time.Since(started); elapsed > limit {
		t.Fatalf("identification took %s, want under %s (error %q)", elapsed, limit, identity.Error)
	}
	return identity
}

func script(t *testing.T, dir, name, body string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestRefusesABinaryThatIsNotARegularFile(t *testing.T) {
	withLimits(t, 5*time.Second, 200*time.Millisecond, 256<<20)
	dir := t.TempDir()
	fifo := filepath.Join(dir, "ffmpeg-fifo")
	if err := syscall.Mkfifo(fifo, 0o755); err != nil {
		t.Fatal(err)
	}
	ffprobe := fakeFFmpeg(t, dir, "ffprobe", "8.1", "--enable-gpl", "")
	for _, path := range []string{fifo, "/dev/zero", dir} {
		identity := identifyWithin(t, 3*time.Second, path, ffprobe)
		if !strings.Contains(identity.Error, "not a regular file") {
			t.Fatalf("%s: error %q, want not a regular file", path, identity.Error)
		}
	}
	// A symlink to a regular file is followed deliberately; one to a device is refused.
	link := filepath.Join(dir, "ffmpeg-link")
	if err := os.Symlink("/dev/zero", link); err != nil {
		t.Fatal(err)
	}
	if identity := identifyWithin(t, 3*time.Second, link, ffprobe); !strings.Contains(identity.Error, "not a regular file") {
		t.Fatalf("symlink to a device: error %q", identity.Error)
	}
}

func TestCapsTheHashReadOfAnOversizedBinary(t *testing.T) {
	withLimits(t, 5*time.Second, 200*time.Millisecond, 64)
	dir := t.TempDir()
	ffmpeg := fakeFFmpeg(t, dir, "ffmpeg", "8.1", "--enable-gpl", "")
	ffprobe := fakeFFmpeg(t, dir, "ffprobe", "8.1", "--enable-gpl", "")
	if identity := identifyWithin(t, 3*time.Second, ffmpeg, ffprobe); !strings.Contains(identity.Error, "larger than") {
		t.Fatalf("error %q, want larger than the cap", identity.Error)
	}
}

func TestStopsAnFFmpegThatWritesWithoutEnd(t *testing.T) {
	withLimits(t, 10*time.Second, 200*time.Millisecond, 256<<20)
	dir := t.TempDir()
	ffmpeg := script(t, dir, "ffmpeg", "yes 'ffmpeg version 8.1 endless'")
	ffprobe := fakeFFmpeg(t, dir, "ffprobe", "8.1", "--enable-gpl", "")
	if identity := identifyWithin(t, 5*time.Second, ffmpeg, ffprobe); !strings.Contains(identity.Error, "more than") {
		t.Fatalf("error %q, want the output cap", identity.Error)
	}
}

func TestDoesNotWaitForAChildHoldingThePipes(t *testing.T) {
	withLimits(t, 10*time.Second, 200*time.Millisecond, 256<<20)
	dir := t.TempDir()
	// Prints a version and exits at once, but leaves a child holding stdout for 30 s.
	ffmpeg := script(t, dir, "ffmpeg", "echo 'ffmpeg version 8.1'; sleep 30 & exit 0")
	ffprobe := fakeFFmpeg(t, dir, "ffprobe", "8.1", "--enable-gpl", "")
	if identity := identifyWithin(t, 4*time.Second, ffmpeg, ffprobe); identity.Error == "" {
		t.Fatal("a child holding the output pipes was not reported")
	}
}

func TestOneDeadlineBoundsTheWholeIdentification(t *testing.T) {
	withLimits(t, 500*time.Millisecond, 100*time.Millisecond, 256<<20)
	dir := t.TempDir()
	ffmpeg := script(t, dir, "ffmpeg", "exec sleep 30")
	ffprobe := fakeFFmpeg(t, dir, "ffprobe", "8.1", "--enable-gpl", "")
	if identity := identifyWithin(t, 3*time.Second, ffmpeg, ffprobe); identity.Error == "" {
		t.Fatal("an FFmpeg that never answers was not reported")
	}
}

func TestRunsFFprobeAndReportsItMissingOrBroken(t *testing.T) {
	withLimits(t, 5*time.Second, 200*time.Millisecond, 256<<20)
	dir := t.TempDir()
	ffmpeg := fakeFFmpeg(t, dir, "ffmpeg", "8.1", "--enable-gpl", "")
	if identity := identifyWithin(t, 3*time.Second, ffmpeg, filepath.Join(dir, "missing-ffprobe")); !strings.Contains(identity.Error, "ffprobe") {
		t.Fatalf("missing ffprobe: error %q", identity.Error)
	}
	broken := script(t, dir, "ffprobe", "exit 3")
	if identity := identifyWithin(t, 3*time.Second, ffmpeg, broken); !strings.Contains(identity.Error, "ffprobe -version") {
		t.Fatalf("broken ffprobe: error %q", identity.Error)
	}
}

func TestTheReportSaysIdentifyingInsteadOfWaiting(t *testing.T) {
	withLimits(t, 5*time.Second, 200*time.Millisecond, 256<<20)
	dir := t.TempDir()
	ffmpeg := script(t, dir, "ffmpeg", "sleep 2; echo 'ffmpeg version 8.1'")
	ffprobe := fakeFFmpeg(t, dir, "ffprobe", "8.1", "--enable-gpl", "")
	identifier := NewIdentifier(ffmpeg, ffprobe, Pinned{})
	done := make(chan Identity, 1)
	go func() { done <- identifier.Run(context.Background()) }()
	started := time.Now()
	current := identifier.Current()
	if time.Since(started) > 100*time.Millisecond || current.State != StateIdentifying || current.FFmpegPath != ffmpeg {
		t.Fatalf("while identifying: %+v after %s", current, time.Since(started))
	}
	final := <-done
	if got := identifier.Current(); got.State == StateIdentifying || got != final {
		t.Fatalf("after identifying: %+v, want %+v", got, final)
	}
}

func TestBuildConfigurationStaysWithinItsDocumentedLength(t *testing.T) {
	output := "  configuration:\n"
	for index := range 10000 {
		output += fmt.Sprintf("    --enable-feature-number-%05d\n", index)
	}
	configuration := parseBuildConfiguration(output)
	if len(configuration) > maxBuildConfiguration || len(configuration) < maxBuildConfiguration/2 {
		t.Fatalf("configuration of %d bytes, want whole flags up to %d", len(configuration), maxBuildConfiguration)
	}
	for _, flag := range strings.Fields(configuration) {
		if !strings.HasPrefix(flag, "--enable-feature-number-") || len(flag) != len("--enable-feature-number-00000") {
			t.Fatalf("a flag was cut: %q", flag)
		}
	}
}

// Stash parity is "verified" only where the goldens run in CI against the image's own binaries:
// the packaged binaries on another architecture report unverified.
func TestThePackagedBuildIsVerifiedOnlyWhereTheGoldensRun(t *testing.T) {
	dir := t.TempDir()
	ffmpeg := fakeFFmpeg(t, dir, "ffmpeg", "n8.1.3-27-g8dca1586f4-20261031", "--enable-gpl", "")
	ffprobe := fakeFFmpeg(t, dir, "ffprobe", "n8.1.3-27-g8dca1586f4-20261031", "--enable-gpl", "")
	pinned := Pinned{FFmpegSHA256: fileDigest(t, ffmpeg), FFprobeSHA256: fileDigest(t, ffprobe)}
	identity := Identify(context.Background(), ffmpeg, ffprobe, pinned)
	if !identity.Packaged || identity.StashParity != StashParityUnverified {
		t.Fatalf("packaged without a golden run: %+v", identity)
	}
	if !strings.Contains(identity.Summary(), "not verified on this architecture") {
		t.Fatalf("summary %q", identity.Summary())
	}
	pinned.ParityVerified = true
	if identity := Identify(context.Background(), ffmpeg, ffprobe, pinned); identity.StashParity != StashParityVerified {
		t.Fatalf("packaged where the goldens run: %+v", identity)
	}
}
