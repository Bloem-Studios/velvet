package deployment

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// jellyfin-ffmpeg is allowed only as an FFmpeg the operator supplies: its GPL
// build links fdk-aac, so Velvet never downloads, copies or redistributes it.
// No tracked image, CI, deployment or script file may fetch or install it; docs may link
// Jellyfin's releases page.
func TestNothingTrackedFetchesJellyfinFFmpeg(t *testing.T) {
	forbidden := []*regexp.Regexp{
		regexp.MustCompile(`repo\.jellyfin\.org`),
		regexp.MustCompile(`jellyfin_team\.gpg`),
		regexp.MustCompile(`jellyfin/jellyfin-ffmpeg/releases/download`),
		regexp.MustCompile(`jellyfin-ffmpeg[0-9]*_[0-9]`),
		regexp.MustCompile(`(apt-get|apt|dpkg)[^\n]*install[^\n]*jellyfin-ffmpeg`),
		regexp.MustCompile(`git clone[^\n]*jellyfin`),
		regexp.MustCompile(`jellyfin/jellyfin-ffmpeg`),
	}
	root := "../../../.."
	var checked int
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := entry.Name()
		if entry.IsDir() {
			// Hidden directories hold local tool state and version-control data; .github ships CI.
			if strings.HasPrefix(name, ".") && name != ".github" && path != root {
				return filepath.SkipDir
			}
			switch name {
			case "node_modules", "refs", "dist", "docs", "testdata":
				return filepath.SkipDir
			}
			return nil
		}
		shipping := strings.HasPrefix(name, "Dockerfile") || name == "Makefile" ||
			strings.HasSuffix(name, ".sh") || strings.HasSuffix(name, ".yml") || strings.HasSuffix(name, ".yaml") ||
			strings.HasSuffix(name, ".env.example") || strings.HasSuffix(name, ".mjs") || strings.HasSuffix(name, ".go")
		// This test names the patterns it forbids.
		if !shipping || name == "operator_ffmpeg_contract_test.go" {
			return nil
		}
		payload, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		checked++
		for _, pattern := range forbidden {
			if location := pattern.FindIndex(payload); location != nil {
				t.Errorf("%s fetches or installs jellyfin-ffmpeg (%q); it may only be supplied by the operator",
					path, payload[location[0]:location[1]])
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if checked < 20 {
		t.Fatalf("checked only %d image, CI and deployment files", checked)
	}
}

// The operator-FFmpeg overlay only mounts a host directory the operator names, read-only, and
// points the existing path variables into it: it pulls, builds and names no build.
func TestOperatorFFmpegExampleOnlyMountsAHostPath(t *testing.T) {
	payload, err := os.ReadFile("../../deploy/compose/operator-ffmpeg.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	contents := string(payload)
	for _, required := range []string{
		"VELVET_FFMPEG_PATH: /opt/operator-ffmpeg/ffmpeg",
		"VELVET_FFPROBE_PATH: /opt/operator-ffmpeg/ffprobe",
		"type: bind",
		`source: "${VELVET_OPERATOR_FFMPEG_DIR:?`,
		"target: /opt/operator-ffmpeg",
		"read_only: true",
	} {
		if !strings.Contains(contents, required) {
			t.Errorf("operator FFmpeg overlay is missing %q", required)
		}
	}
	if key := regexp.MustCompile(`(?m)^\s*-?\s*(image|build|command|entrypoint|configs|secrets):`).FindString(contents); key != "" {
		t.Errorf("operator FFmpeg overlay sets %q; it may only mount a host path", strings.TrimSpace(key))
	}
	lower := strings.ToLower(contents)
	for _, forbidden := range []string{"http://", "https://", "jellyfin"} {
		if strings.Contains(lower, forbidden) {
			t.Errorf("operator FFmpeg overlay contains %q; it may only mount a host path", forbidden)
		}
	}
}
