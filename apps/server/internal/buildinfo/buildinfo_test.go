package buildinfo

import (
	"encoding/json"
	"runtime"
	"testing"
)

func TestSourceBuildDoesNotClaimBundledMediaEvidence(t *testing.T) {
	previousPackageType, previousSBOM := PackageType, SBOMEvidence
	PackageType, SBOMEvidence = "source", "unavailable"
	t.Cleanup(func() { PackageType, SBOMEvidence = previousPackageType, previousSBOM })

	got := MediaRuntime()
	if got.Available || got.Provider != "" || got.Version != "" || got.SoftwareFallback != nil {
		t.Fatalf("source build claimed an unverified packaged runtime: %#v", got)
	}
}

func TestPackagedBuildUsesEmbeddedMediaManifest(t *testing.T) {
	previousPackageType := PackageType
	PackageType = "container"
	t.Cleanup(func() { PackageType = previousPackageType })

	got := MediaRuntime()
	// The packaged runtime is BtbN's static build of FFmpeg release/8.1, pinned per
	// architecture. It keeps FFmpeg's network protocols, so the diagnostics say so.
	if !got.Available || got.Provider != "ffmpeg" || got.Version != "n8.1.3-27-g8dca1586f4" ||
		got.SourceSHA256 != mediaArtifactSHA256(runtime.GOARCH) ||
		got.Nonfree == nil || *got.Nonfree || got.NetworkProtocolsEnabled == nil || !*got.NetworkProtocolsEnabled ||
		got.SoftwareFallback == nil || !*got.SoftwareFallback {
		t.Fatalf("packaged runtime did not use its embedded manifest: %#v", got)
	}
	payload, err := json.Marshal(got)
	if err != nil {
		t.Fatalf("marshal packaged runtime: %v", err)
	}
	var response map[string]any
	if err := json.Unmarshal(payload, &response); err != nil {
		t.Fatalf("decode packaged runtime: %v", err)
	}
	if response["nonfree"] != false || response["networkProtocolsEnabled"] != true ||
		response["softwareFallback"] != true {
		t.Fatalf("packaged safety flags were not explicit: %s", payload)
	}
}

func TestPackagedRuntimeDigestIsTheArtifactForEachArchitecture(t *testing.T) {
	for architecture, want := range map[string]string{
		"amd64":   "41e9c565594c390622cf968d82fa4135d9e9a11d06c1515644288cbc844e3380",
		"arm64":   "a08c0ee6e1c4e02139344b303002dcc7c37cf125d639f1fbd15dabee40fcb525",
		"riscv64": "",
	} {
		if got := mediaArtifactSHA256(architecture); got != want {
			t.Errorf("artifact digest for %s = %q, want %q", architecture, got, want)
		}
	}
}

// The server tells the packaged FFmpeg from an operator-supplied one by these digests.
func TestPinnedMediaBinariesAreTheLockedOnesForEachArchitecture(t *testing.T) {
	amd64 := PinnedMediaBinaries("amd64")
	if amd64.FFmpegSHA256 != "6ad8e7b802374502e927fdcf6de8019f4f24cac3c80fbfe3b41eda6f08648b55" ||
		amd64.FFprobeSHA256 != "8c638116ac7d084ad516656e8e2541c888339a93538b8759ddcd4d766aad1601" {
		t.Errorf("amd64 pinned binaries = %#v", amd64)
	}
	if arm64 := PinnedMediaBinaries("arm64"); arm64.FFmpegSHA256 == "" || arm64.FFprobeSHA256 == "" {
		t.Errorf("arm64 pinned binaries = %#v", arm64)
	}
	// Stash parity is verified only where the goldens run in CI against the image's binaries: CI on
	// amd64, and the release workflow on both architectures before it publishes.
	if !amd64.ParityVerified || !PinnedMediaBinaries("arm64").ParityVerified {
		t.Fatalf("parity verified: amd64 %t, arm64 %t; both run the goldens", amd64.ParityVerified,
			PinnedMediaBinaries("arm64").ParityVerified)
	}
	if none := PinnedMediaBinaries("riscv64"); none.FFmpegSHA256 != "" || none.FFprobeSHA256 != "" {
		t.Errorf("riscv64 pinned binaries = %#v, want none", none)
	}
}
