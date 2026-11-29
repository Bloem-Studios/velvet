package stashparity

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Pinned Stash release. Regenerate the goldens and update these together when
// Stash releases; see docs/media-fingerprints.md.
const (
	StashRelease     = "v0.32.0"
	StashImageIndex  = "stashapp/stash@sha256:1099ffd7cc53f165916a07644874448011308a46eadbcd4edd328786e59b5eb9"
	StashImage       = "stashapp/stash"
	stashMediaRoot   = "/data"
	stashGraphQLPath = "http://127.0.0.1:9999/graphql"
)

// StashPlatformDigests are the per-platform manifests of StashImageIndex.
var StashPlatformDigests = map[string]string{
	"linux/amd64": "sha256:989f4aaf71b91a45cae75c502e52104739cd9a503db17b185d6cdeff30cc321a",
	"linux/arm64": "sha256:5e1cfea3ba98a47c6a331bbf33e8975fe57af1d0687c4177ca365c91a8e286f9",
}

// stashConfig makes Stash scan only /data, with MD5 enabled and no writes
// outside the container. The scan input below generates only pHashes.
const stashConfig = `stash:
  - path: /data
    excludevideo: false
    excludeimage: true
database: /root/.stash/stash-go.sqlite
generated: /root/.stash/generated
cache: /root/.stash/cache
blobs_path: /root/.stash/blobs
blobs_storage: FILESYSTEM
calculate_md5: true
video_file_naming_algorithm: OSHASH
loglevel: Info
host: 0.0.0.0
port: 9999
`

// StashScanMutation is the exact GraphQL scan the goldens are produced with.
const StashScanMutation = `mutation { metadataScan(input: {scanGenerateCovers: false, scanGeneratePreviews: false, ` +
	`scanGenerateImagePreviews: false, scanGenerateSprites: false, scanGeneratePhashes: true, ` +
	`scanGenerateThumbnails: false, scanGenerateClipPreviews: false}) }`

const stashScenesQuery = `{ findScenes(filter: {per_page: -1}) { scenes { files { path size duration ` +
	`fingerprints { type value } } } } }`

// StashImageRef names one Stash release image by digest: its multi-platform
// index and the manifest of each platform the goldens are produced on.
type StashImageRef struct {
	Release         string            `json:"release"`
	ImageIndex      string            `json:"imageIndex"`
	PlatformDigests map[string]string `json:"platformDigests"`
}

// PinnedStashImage is the Stash image the committed goldens came from.
func PinnedStashImage() StashImageRef {
	return StashImageRef{Release: StashRelease, ImageIndex: StashImageIndex,
		PlatformDigests: maps.Clone(StashPlatformDigests)}
}

// StashConfig selects how the Stash container runs.
type StashConfig struct {
	// Image is the Stash image to run. The zero value is PinnedStashImage.
	Image StashImageRef
	// Platform is a key of Image.PlatformDigests. Empty uses the Docker host's.
	Platform string
	Timeout  time.Duration
}

// StashFile is what Stash recorded for one media file. PHash is Stash's own
// string; PHashHex16 is the same uint64 written as Velvet stores it (%016x).
type StashFile struct {
	RelativePath    string  `json:"relativePath"`
	Size            int64   `json:"size"`
	DurationSeconds float64 `json:"durationSeconds"`
	OSHash          string  `json:"oshash"`
	MD5             string  `json:"md5"`
	PHash           string  `json:"phash,omitempty"`
	PHashHex16      string  `json:"phashHex16,omitempty"`
}

// StashRejection is a file Stash refused, with the error from its log.
type StashRejection struct {
	RelativePath string `json:"relativePath"`
	Error        string `json:"error"`
}

// StashProvenance identifies exactly which Stash produced a run.
type StashProvenance struct {
	Release        string `json:"release"`
	Commit         string `json:"commit"`
	BuildTime      string `json:"buildTime"`
	ImageIndex     string `json:"imageIndex"`
	Platform       string `json:"platform"`
	PlatformDigest string `json:"platformDigest"`
	// DockerHost is the Docker server's own platform; a different Platform
	// ran under emulation.
	DockerHost    string `json:"dockerHost"`
	FFmpegVersion string `json:"ffmpegVersion"`
	// Decoder is the decode configuration the container ran with.
	Decoder      string `json:"decoder"`
	Network      string `json:"network"`
	ScanMutation string `json:"scanMutation"`
}

// StashRun is the outcome of one Stash scan over a media root.
type StashRun struct {
	Provenance StashProvenance  `json:"provenance"`
	Files      []StashFile      `json:"files"`
	Rejected   []StashRejection `json:"rejected"`
}

// RunStash hashes every file under mediaRoot with the Stash container, the
// pinned one unless config.Image names another release.
// The media is mounted read-only, the container has no network, and all Stash
// state lives inside the container, which is removed afterwards.
func RunStash(ctx context.Context, mediaRoot string, config StashConfig) (StashRun, error) {
	mediaRoot, err := filepath.Abs(mediaRoot)
	if err != nil {
		return StashRun{}, err
	}
	if config.Timeout <= 0 {
		config.Timeout = 6 * time.Hour
	}
	if config.Image.Release == "" {
		config.Image = PinnedStashImage()
	}
	ctx, cancel := context.WithTimeout(ctx, config.Timeout)
	defer cancel()
	output, err := docker(ctx, "version", "--format", "{{.Server.Os}}/{{.Server.Arch}}")
	if err != nil {
		return StashRun{}, fmt.Errorf("docker is required for the Stash side: %w", err)
	}
	dockerHost := strings.TrimSpace(output)
	platform := config.Platform
	if platform == "" {
		platform = dockerHost
	}
	digest, ok := config.Image.PlatformDigests[platform]
	if !ok {
		return StashRun{}, fmt.Errorf("no Stash %s image for platform %q", config.Image.Release, platform)
	}
	image := StashImage + "@" + digest
	if _, err := docker(ctx, "image", "inspect", image); err != nil {
		if _, err := docker(ctx, "pull", "--platform", platform, image); err != nil {
			return StashRun{}, fmt.Errorf("pull pinned Stash image: %w", err)
		}
	}
	configDir, err := os.MkdirTemp("", "velvet-stash-config-*")
	if err != nil {
		return StashRun{}, err
	}
	defer os.RemoveAll(configDir)
	configPath := filepath.Join(configDir, "config.yml")
	if err := os.WriteFile(configPath, []byte(stashConfig), 0o600); err != nil {
		return StashRun{}, err
	}
	name := fmt.Sprintf("velvet-stash-parity-%d", time.Now().UnixNano())
	if _, err := docker(ctx, "create", "--name", name, "--platform", platform, "--network", "none",
		"--mount", "type=bind,source="+mediaRoot+",target="+stashMediaRoot+",readonly", image); err != nil {
		return StashRun{}, fmt.Errorf("create Stash container: %w", err)
	}
	defer func() { _, _ = docker(context.WithoutCancel(ctx), "rm", "--force", "--volumes", name) }()
	if _, err := docker(ctx, "cp", configDir, name+":/root/.stash"); err != nil {
		return StashRun{}, fmt.Errorf("configure Stash container: %w", err)
	}
	if _, err := docker(ctx, "start", name); err != nil {
		return StashRun{}, fmt.Errorf("start Stash container: %w", err)
	}

	var version struct {
		Version struct {
			Version   string `json:"version"`
			Hash      string `json:"hash"`
			BuildTime string `json:"build_time"`
		} `json:"version"`
	}
	if err := waitFor(ctx, func() error {
		return stashQuery(ctx, name, `{ version { version hash build_time } }`, &version)
	}); err != nil {
		return StashRun{}, fmt.Errorf("Stash did not become ready: %w", err)
	}
	if version.Version.Version != config.Image.Release {
		return StashRun{}, fmt.Errorf("Stash image reports %s, want %s", version.Version.Version, config.Image.Release)
	}
	ffmpegVersion, err := docker(ctx, "exec", name, "ffmpeg", "-hide_banner", "-version")
	if err != nil {
		return StashRun{}, fmt.Errorf("read Stash FFmpeg version: %w", err)
	}
	var scan struct {
		MetadataScan string `json:"metadataScan"`
	}
	if err := stashQuery(ctx, name, StashScanMutation, &scan); err != nil {
		return StashRun{}, fmt.Errorf("start Stash scan: %w", err)
	}
	if err := waitFor(ctx, func() error {
		var job struct {
			FindJob *struct {
				Status string `json:"status"`
				Error  string `json:"error"`
			} `json:"findJob"`
		}
		if err := stashQuery(ctx, name, `{ findJob(input: {id: "`+scan.MetadataScan+`"}) { status error } }`, &job); err != nil {
			return err
		}
		if job.FindJob == nil {
			return errors.New("scan job is not visible yet")
		}
		switch job.FindJob.Status {
		case "FINISHED":
			return nil
		case "FAILED", "CANCELLED":
			return backoffStop{fmt.Errorf("Stash scan %s: %s", job.FindJob.Status, job.FindJob.Error)}
		}
		return errors.New("scan is " + job.FindJob.Status)
	}); err != nil {
		return StashRun{}, err
	}

	var scenes struct {
		FindScenes struct {
			Scenes []struct {
				Files []struct {
					Path         string  `json:"path"`
					Size         int64   `json:"size"`
					Duration     float64 `json:"duration"`
					Fingerprints []struct {
						Type  string `json:"type"`
						Value string `json:"value"`
					} `json:"fingerprints"`
				} `json:"files"`
			} `json:"scenes"`
		} `json:"findScenes"`
	}
	if err := stashQuery(ctx, name, stashScenesQuery, &scenes); err != nil {
		return StashRun{}, fmt.Errorf("read Stash fingerprints: %w", err)
	}
	run := StashRun{Provenance: StashProvenance{Release: version.Version.Version, Commit: version.Version.Hash,
		BuildTime: version.Version.BuildTime, ImageIndex: config.Image.ImageIndex, Platform: platform, PlatformDigest: digest, DockerHost: dockerHost,
		FFmpegVersion: firstLine(ffmpegVersion),
		Decoder:       "software: container started without devices, so Stash InitHWSupport finds no hardware codecs",
		Network:       "none", ScanMutation: StashScanMutation}}
	for _, scene := range scenes.FindScenes.Scenes {
		for _, file := range scene.Files {
			relative, err := stashRelativePath(file.Path)
			if err != nil {
				return StashRun{}, err
			}
			item := StashFile{RelativePath: relative, Size: file.Size, DurationSeconds: file.Duration}
			for _, fingerprint := range file.Fingerprints {
				switch fingerprint.Type {
				case "oshash":
					item.OSHash = fingerprint.Value
				case "md5":
					item.MD5 = fingerprint.Value
				case "phash":
					item.PHash = fingerprint.Value
					value, err := strconv.ParseUint(fingerprint.Value, 16, 64)
					if err != nil {
						return StashRun{}, fmt.Errorf("Stash pHash %q of %s is not hexadecimal", fingerprint.Value, relative)
					}
					item.PHashHex16 = fmt.Sprintf("%016x", value)
				}
			}
			run.Files = append(run.Files, item)
		}
	}
	sort.Slice(run.Files, func(i, j int) bool { return run.Files[i].RelativePath < run.Files[j].RelativePath })
	// Stash logs to stderr, which docker logs replays on its own stderr.
	logs, err := exec.CommandContext(ctx, "docker", "logs", name).CombinedOutput()
	if err != nil {
		return StashRun{}, fmt.Errorf("read Stash log: %w", err)
	}
	run.Rejected = stashRejections(string(logs))
	return run, nil
}

var stashRejectionLine = regexp.MustCompile(`error processing "([^"]+)": (.*?)\s*$`)
var ansiEscape = regexp.MustCompile("\x1b\\[[0-9;]*m")

func stashRejections(logs string) []StashRejection {
	rejected := []StashRejection{}
	for _, line := range strings.Split(ansiEscape.ReplaceAllString(logs, ""), "\n") {
		match := stashRejectionLine.FindStringSubmatch(line)
		if match == nil {
			continue
		}
		relative, err := stashRelativePath(match[1])
		if err != nil {
			continue
		}
		rejected = append(rejected, StashRejection{RelativePath: relative, Error: match[2]})
	}
	sort.Slice(rejected, func(i, j int) bool { return rejected[i].RelativePath < rejected[j].RelativePath })
	return rejected
}

func stashRelativePath(path string) (string, error) {
	relative, ok := strings.CutPrefix(path, stashMediaRoot+"/")
	if !ok || relative == "" {
		return "", fmt.Errorf("Stash reported %q outside the media mount", path)
	}
	return relative, nil
}

func stashQuery(ctx context.Context, container, query string, target any) error {
	body, _ := json.Marshal(map[string]string{"query": query})
	output, err := docker(ctx, "exec", container, "wget", "-q", "-O", "-", "--header", "Content-Type: application/json",
		"--post-data", string(body), stashGraphQLPath)
	if err != nil {
		return err
	}
	var response struct {
		Data   json.RawMessage `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := json.Unmarshal([]byte(output), &response); err != nil {
		return fmt.Errorf("decode Stash response: %w", err)
	}
	if len(response.Errors) > 0 {
		return fmt.Errorf("Stash GraphQL: %s", response.Errors[0].Message)
	}
	return json.Unmarshal(response.Data, target)
}

type backoffStop struct{ error }

func waitFor(ctx context.Context, check func() error) error {
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		err := check()
		if err == nil {
			return nil
		}
		var stop backoffStop
		if errors.As(err, &stop) {
			return stop.error
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%w (last: %v)", ctx.Err(), err)
		case <-ticker.C:
		}
	}
}

func docker(ctx context.Context, arguments ...string) (string, error) {
	command := exec.CommandContext(ctx, "docker", arguments...)
	var stdout, stderr bytes.Buffer
	command.Stdout, command.Stderr = &stdout, &stderr
	if err := command.Run(); err != nil {
		return "", fmt.Errorf("docker %s: %w: %s", arguments[0], err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}

func firstLine(value string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(value), "\n")
	return line
}
