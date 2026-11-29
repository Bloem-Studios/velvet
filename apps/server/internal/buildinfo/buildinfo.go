package buildinfo

import (
	_ "embed"
	"encoding/json"
	"runtime"
)

// Values are replaced with -ldflags in release builds.
var (
	Version      = "dev"
	Commit       = "unknown"
	BuiltAt      = "unknown"
	PackageType  = "source"
	SBOMEvidence = "unavailable"
)

type Info struct {
	Version string `json:"version"`
	Commit  string `json:"commit"`
	BuiltAt string `json:"builtAt"`
}

// MediaRuntimeInfo is the reproducible media toolchain shipped in official
// packages. Accelerator visibility and health remain runtime probes;
// this describes only the packaged build and its safe fallback contract.
type MediaRuntimeInfo struct {
	Available               bool   `json:"available"`
	PackageType             string `json:"packageType"`
	SBOMEvidence            string `json:"sbomEvidence"`
	Provider                string `json:"provider,omitempty"`
	Version                 string `json:"version,omitempty"`
	SourceSHA256            string `json:"sourceSha256,omitempty"`
	LicenseProfile          string `json:"licenseProfile,omitempty"`
	Nonfree                 *bool  `json:"nonfree,omitempty"`
	NetworkProtocolsEnabled *bool  `json:"networkProtocolsEnabled,omitempty"`
	SoftwareFallback        *bool  `json:"softwareFallback,omitempty"`
}

//go:embed ffmpeg.lock.json
var mediaManifestJSON []byte

// mediaManifest is the part of ffmpeg.lock.json the diagnostics report: the pinned build, its
// per-architecture artifact digests, its license profile and whether it keeps
// FFmpeg's network protocols.
type mediaManifest struct {
	Version   string `json:"version"`
	Artifacts map[string]struct {
		SHA256   string `json:"sha256"`
		Binaries struct {
			FFmpeg  string `json:"ffmpeg"`
			FFprobe string `json:"ffprobe"`
		} `json:"binaries"`
		StashParity struct {
			Verified bool `json:"verified"`
		} `json:"stashParity"`
	} `json:"artifacts"`
	LicenseProfile   string `json:"licenseProfile"`
	Nonfree          bool   `json:"nonfree"`
	NetworkProtocols bool   `json:"networkProtocols"`
}

func readMediaManifest() (mediaManifest, bool) {
	var manifest mediaManifest
	if err := json.Unmarshal(mediaManifestJSON, &manifest); err != nil {
		return mediaManifest{}, false
	}
	return manifest, true
}

// PinnedBinaries is the SHA-256 of the packaged ffmpeg and ffprobe for one architecture, and
// whether that architecture's Stash parity goldens run in CI against them.
type PinnedBinaries struct {
	FFmpegSHA256, FFprobeSHA256 string
	ParityVerified              bool
}

// PinnedMediaBinaries is the packaged ffmpeg's and ffprobe's SHA-256 for an architecture, so the
// server can tell the packaged FFmpeg from one the operator supplied; empty when none is packaged.
func PinnedMediaBinaries(architecture string) PinnedBinaries {
	manifest, ok := readMediaManifest()
	if !ok {
		return PinnedBinaries{}
	}
	artifact := manifest.Artifacts[architecture]
	return PinnedBinaries{FFmpegSHA256: artifact.Binaries.FFmpeg, FFprobeSHA256: artifact.Binaries.FFprobe,
		ParityVerified: artifact.StashParity.Verified}
}

// mediaArtifactSHA256 is the pinned media runtime artifact's SHA-256 for an architecture, or ""
// when none is packaged for it.
func mediaArtifactSHA256(architecture string) string {
	manifest, ok := readMediaManifest()
	if !ok {
		return ""
	}
	return manifest.Artifacts[architecture].SHA256
}

func Current() Info {
	return Info{
		Version: Version,
		Commit:  Commit,
		BuiltAt: BuiltAt,
	}
}

func MediaRuntime() MediaRuntimeInfo {
	result := MediaRuntimeInfo{PackageType: PackageType, SBOMEvidence: SBOMEvidence}
	if PackageType == "source" {
		return result
	}
	manifest, ok := readMediaManifest()
	if !ok {
		return result
	}
	nonfree := manifest.Nonfree
	networkProtocolsEnabled := manifest.NetworkProtocols
	softwareFallback := true
	return MediaRuntimeInfo{
		Available:               true,
		PackageType:             PackageType,
		SBOMEvidence:            SBOMEvidence,
		Provider:                "ffmpeg",
		Version:                 manifest.Version,
		SourceSHA256:            mediaArtifactSHA256(runtime.GOARCH),
		LicenseProfile:          manifest.LicenseProfile,
		Nonfree:                 &nonfree,
		NetworkProtocolsEnabled: &networkProtocolsEnabled,
		SoftwareFallback:        &softwareFallback,
	}
}
