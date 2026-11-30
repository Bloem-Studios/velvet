package mediaruntime

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeFFmpeg writes an executable that prints FFmpeg's -version and -buildconf output.
func fakeFFmpeg(t *testing.T, dir, name, version, configuration, encoders string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	script := "#!/bin/sh\n" +
		"for a in \"$@\"; do case \"$a\" in\n" +
		"-version) echo '" + name + " version " + version + " Copyright (c) 2000-2026 the FFmpeg developers'; echo 'configuration: " + configuration + "'; exit 0;;\n" +
		"-buildconf) echo '  configuration:'; for f in " + configuration + "; do echo \"    $f\"; done; exit 0;;\n" +
		"-encoders|-decoders) echo ' A..... " + encoders + "  test codec'; exit 0;;\n" +
		"esac; done\nexit 1\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func fileDigest(t *testing.T, path string) string {
	t.Helper()
	payload, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:])
}

func TestIdentifiesThePinnedBuildByItsBinaries(t *testing.T) {
	dir := t.TempDir()
	ffmpeg := fakeFFmpeg(t, dir, "ffmpeg", "n8.1.3-27-g8dca1586f4-20261031",
		"--enable-gpl --enable-version3 --disable-libfdk-aac", "libx264")
	ffprobe := fakeFFmpeg(t, dir, "ffprobe", "n8.1.3-27-g8dca1586f4-20261031",
		"--enable-gpl --enable-version3 --disable-libfdk-aac", "libx264")
	pinned := Pinned{FFmpegSHA256: fileDigest(t, ffmpeg), FFprobeSHA256: fileDigest(t, ffprobe), ParityVerified: true}
	identity := Identify(context.Background(), ffmpeg, ffprobe, pinned)
	if !identity.Packaged || identity.SuppliedByOperator || identity.StashParity != StashParityVerified {
		t.Fatalf("pinned build not recognized: %#v", identity)
	}
	if identity.Version != "n8.1.3-27-g8dca1586f4-20261031" || is(identity.Nonfree, true) || is(identity.FDKAAC, true) || identity.Nonfree == nil || identity.FDKAAC == nil {
		t.Fatalf("pinned build misread: %#v", identity)
	}
	if !strings.Contains(identity.BuildConfiguration, "--disable-libfdk-aac") {
		t.Fatalf("build configuration not reported: %q", identity.BuildConfiguration)
	}
}

// jellyfin-ffmpeg is allowed when the operator supplies it.
func TestAcceptsAnOperatorSuppliedJellyfinFFmpegAndSaysSo(t *testing.T) {
	dir := t.TempDir()
	configuration := "--enable-gpl --enable-version3 --enable-libfdk-aac --enable-vaapi"
	ffmpeg := fakeFFmpeg(t, dir, "ffmpeg", "8.1.3-Jellyfin", configuration, "libfdk_aac")
	ffprobe := fakeFFmpeg(t, dir, "ffprobe", "8.1.3-Jellyfin", configuration, "libfdk_aac")
	identity := Identify(context.Background(), ffmpeg, ffprobe, Pinned{FFmpegSHA256: strings.Repeat("0", 64),
		FFprobeSHA256: strings.Repeat("1", 64)})
	if identity.Packaged || !identity.SuppliedByOperator || identity.Error != "" {
		t.Fatalf("operator FFmpeg not accepted as operator-supplied: %#v", identity)
	}
	if identity.Version != "8.1.3-Jellyfin" || !is(identity.FDKAAC, true) || !is(identity.Nonfree, false) {
		t.Fatalf("operator FFmpeg misread: %#v", identity)
	}
	if identity.StashParity != StashParityUnverified {
		t.Fatalf("operator FFmpeg parity = %q, want unverified", identity.StashParity)
	}
	if identity.FFmpegPath != ffmpeg || identity.FFprobePath != ffprobe {
		t.Fatalf("paths not reported: %#v", identity)
	}
}

func TestDetectsANonfreeBuild(t *testing.T) {
	dir := t.TempDir()
	ffmpeg := fakeFFmpeg(t, dir, "ffmpeg", "7.1", "--enable-gpl --enable-nonfree --enable-libnpp", "h264")
	ffprobe := fakeFFmpeg(t, dir, "ffprobe", "7.1", "--enable-gpl --enable-nonfree --enable-libnpp", "h264")
	identity := Identify(context.Background(), ffmpeg, ffprobe, Pinned{})
	if !is(identity.Nonfree, true) || !is(identity.FDKAAC, false) || !identity.SuppliedByOperator {
		t.Fatalf("nonfree build misread: %#v", identity)
	}
}

func TestReportsAnFFmpegThatCannotRun(t *testing.T) {
	identity := Identify(context.Background(), filepath.Join(t.TempDir(), "missing-ffmpeg"), "missing-ffprobe", Pinned{})
	if identity.Error == "" || identity.Packaged {
		t.Fatalf("missing FFmpeg not reported: %#v", identity)
	}
}

func TestSummaryNamesTheBuildWithoutItsConfiguration(t *testing.T) {
	identity := Identity{FFmpegPath: "/usr/lib/jellyfin-ffmpeg/ffmpeg", Version: "8.1.3-Jellyfin",
		SuppliedByOperator: true, FDKAAC: flag(true), StashParity: StashParityUnverified,
		BuildConfiguration: "--enable-libfdk-aac --prefix=/secret"}
	summary := identity.Summary()
	for _, want := range []string{"operator-supplied", "8.1.3-Jellyfin", "/usr/lib/jellyfin-ffmpeg/ffmpeg", "fdk-aac", "Stash"} {
		if !strings.Contains(summary, want) {
			t.Errorf("summary %q is missing %q", summary, want)
		}
	}
	if strings.Contains(summary, "/secret") {
		t.Errorf("summary leaks the build configuration: %q", summary)
	}
}

// is reports whether a known flag has value.
func is(flag *bool, value bool) bool { return flag != nil && *flag == value }
