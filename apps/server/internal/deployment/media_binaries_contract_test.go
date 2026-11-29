package deployment

import (
	"encoding/json"
	"os"
	"testing"
)

// The lock claims Stash parity only for an architecture whose goldens CI runs against the server
// image's own binaries; velvet-base checks the extracted binaries against the same digests.
func TestStashParityClaimsFollowCI(t *testing.T) {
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
	for architecture, artifact := range lock.Artifacts {
		if len(artifact.Binaries.FFmpeg) != 64 || len(artifact.Binaries.FFprobe) != 64 {
			t.Errorf("%s: the lock does not pin the extracted ffmpeg and ffprobe", architecture)
		}
		if artifact.StashParity == nil {
			t.Errorf("%s: the lock does not say whether Stash parity is verified", architecture)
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

func readJSON(t *testing.T, path string, value any) {
	t.Helper()
	payload, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(payload, value); err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
}
