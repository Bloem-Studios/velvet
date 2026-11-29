package deployment

import (
	"os"
	"strings"
	"testing"
)

// The image build checks the extracted ffmpeg and ffprobe, not only the archive, against the lock's
// per-architecture digests, and the lock claims Stash parity only for an
// architecture whose goldens CI runs against the image's own binaries.
func TestImageChecksTheExtractedBinariesAndParityFollowsCI(t *testing.T) {
	var lock struct {
		Artifacts map[string]struct {
			Binaries struct {
				FFmpeg  string `json:"ffmpeg"`
				FFprobe string `json:"ffprobe"`
			} `json:"binaries"`
			StashParity *struct {
				Verified bool   `json:"verified"`
				By       string `json:"by"`
				Reason   string `json:"reason"`
			} `json:"stashParity"`
		} `json:"artifacts"`
	}
	readJSON(t, "../buildinfo/ffmpeg.lock.json", &lock)
	dockerfile, err := os.ReadFile("../../Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	contents := string(dockerfile)
	for architecture, artifact := range lock.Artifacts {
		for _, fragment := range []string{
			architecture + ") ffmpeg_sha=" + artifact.Binaries.FFmpeg + "; ffprobe_sha=" + artifact.Binaries.FFprobe + " ;;",
		} {
			if !strings.Contains(contents, fragment) {
				t.Errorf("Dockerfile does not check the extracted %s binaries: missing %q", architecture, fragment)
			}
		}
		if artifact.StashParity == nil {
			t.Errorf("%s: the lock does not say whether Stash parity is verified", architecture)
		}
	}
	for _, fragment := range []string{
		`printf '%s  %s\n%s  %s\n' "$ffmpeg_sha" /tmp/ffmpeg/bin/ffmpeg "$ffprobe_sha" /tmp/ffmpeg/bin/ffprobe | sha256sum -c -`,
		`*) echo "no pinned FFmpeg for $TARGETARCH" >&2; exit 1 ;;`,
	} {
		if !strings.Contains(contents, fragment) {
			t.Errorf("Dockerfile does not check the extracted binaries: missing %q", fragment)
		}
	}
	// An architecture is verified only where a CI job runs the goldens against the shipped image's
	// own binaries (parityGoldensRunOn): CI's server-parity job on amd64, and the release workflow's
	// container job on both architectures, before anything is published.
	goldensOnAMD64, goldensOnARM64 := false, false
	for _, name := range []string{"ci.yml", "release-container.yml"} {
		workflow, err := os.ReadFile("../../../../.github/workflows/" + name)
		if err != nil {
			t.Fatal(err)
		}
		amd64, arm64 := parityGoldensRunOn(string(workflow))
		goldensOnAMD64, goldensOnARM64 = goldensOnAMD64 || amd64, goldensOnARM64 || arm64
	}
	if verified := lock.Artifacts["amd64"].StashParity; verified == nil || verified.Verified != goldensOnAMD64 {
		t.Errorf("amd64 Stash parity is claimed %v, but CI runs its goldens: %t", verified, goldensOnAMD64)
	}
	if verified := lock.Artifacts["arm64"].StashParity; verified == nil || verified.Verified != goldensOnARM64 {
		t.Errorf("arm64 Stash parity is claimed %v, but CI runs its goldens: %t", verified, goldensOnARM64)
	}
}
