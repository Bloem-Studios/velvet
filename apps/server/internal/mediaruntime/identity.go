// Package mediaruntime identifies the FFmpeg Velvet is configured to run.
//
// Official packages bundle a pinned FFmpeg (internal/buildinfo/ffmpeg.lock.json). An operator may
// point VELVET_FFMPEG_PATH and VELVET_FFPROBE_PATH at an FFmpeg of their own instead, such as
// jellyfin-ffmpeg, which Velvet never bundles. Velvet accepts it: capability and GPU probes sense
// what any build offers. This package only reports which build is in use, honestly: the pinned
// one (its binaries match the lock's digests) or one the operator supplied, with its version,
// build configuration, and whether it is nonfree or links fdk-aac.
//
// Identification is bounded, whatever the paths name: each path must be a regular file (a
// symlink is resolved deliberately), the hash read is capped a little above the largest static
// binary, every command's output is capped and its pipes are released after a short wait, and one
// deadline covers the whole identification. Any failure is reported in Error; nothing waits on
// it, so startup and the administrator's device page never block.
package mediaruntime

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/mediaexec"
)

// Stash parity states.
const (
	// StashParityVerified: the pinned build on an architecture whose Stash parity goldens run in
	// CI against the image's own binaries.
	StashParityVerified = "verified"
	// StashParityUnverified: any other FFmpeg, or the pinned build where the goldens do not run.
	// Its frame output, and so its pHashes, may differ from Stash's; see docs/deployment.md.
	StashParityUnverified = "unverified"
)

// Identification states.
const (
	// StateIdentifying: identification has not finished; only the paths are known.
	StateIdentifying = "identifying"
	// StateIdentified: identification finished; Error says whether it failed.
	StateIdentified = "identified"
)

// Limits on identification. Variables so tests can tighten them.
var (
	// identifyTimeout bounds the whole identification: both hashes and every command.
	identifyTimeout = 30 * time.Second
	// commandWaitDelay is how long a command's pipes may stay open after it exits (a child it
	// left running may hold them) before the command is abandoned.
	commandWaitDelay = 2 * time.Second
	// maxBinaryBytes caps each binary's hash read: a little above the largest static build
	// (BtbN's amd64 ffmpeg is 173 MB).
	maxBinaryBytes int64 = 256 << 20
)

// maxCommandOutput caps what one command may print; more is an error.
const maxCommandOutput = 1 << 20

// maxBuildConfiguration caps the reported build configuration (OpenAPI maxLength), in whole flags.
const maxBuildConfiguration = 64 << 10

// Pinned is the SHA-256 of the packaged ffmpeg and ffprobe for this architecture, or empty when
// none is packaged. ParityVerified says whether this architecture's Stash parity goldens run in
// CI against the packaged binaries.
type Pinned struct {
	FFmpegSHA256, FFprobeSHA256 string
	ParityVerified              bool
}

// Identity is the FFmpeg in use.
type Identity struct {
	FFmpegPath  string `json:"ffmpegPath"`
	FFprobePath string `json:"ffprobePath"`
	// Version is what `ffmpeg -version` names, e.g. n8.1.3-27-g8dca1586f4-20261031 or 8.1.3-Jellyfin.
	Version string `json:"version"`
	// BuildConfiguration is `ffmpeg -buildconf`'s flags, space-separated.
	BuildConfiguration string `json:"buildConfiguration"`
	// Packaged: both binaries are the pinned ones.
	Packaged           bool `json:"packaged"`
	SuppliedByOperator bool `json:"suppliedByOperator"`
	// Nonfree and FDKAAC are null when the command that settles them failed: unknown, not false.
	Nonfree     *bool  `json:"nonfree"`
	FDKAAC      *bool  `json:"fdkAac"`
	StashParity string `json:"stashParity"`
	State       string `json:"state"`
	Error       string `json:"error,omitempty"`
}

// Identify hashes and runs the configured ffmpeg and ffprobe once, within identifyTimeout.
func Identify(ctx context.Context, ffmpegPath, ffprobePath string, pinned Pinned) Identity {
	ctx, cancel := context.WithTimeout(ctx, identifyTimeout)
	defer cancel()
	identity := Identity{FFmpegPath: lookPath(ffmpegPath), FFprobePath: lookPath(ffprobePath),
		StashParity: StashParityUnverified, SuppliedByOperator: true, State: StateIdentified}
	fail := func(format string, arguments ...any) Identity {
		identity.Error = fmt.Sprintf(format, arguments...)
		if ctx.Err() != nil && !strings.Contains(identity.Error, "timed out") {
			identity.Error += " (identification timed out)"
		}
		return identity
	}
	ffmpegDigest, err := digest(ctx, identity.FFmpegPath)
	if err != nil {
		return fail("ffmpeg: %v", err)
	}
	ffprobeDigest, err := digest(ctx, identity.FFprobePath)
	if err != nil {
		return fail("ffprobe: %v", err)
	}
	identity.Packaged = pinned.FFmpegSHA256 != "" && ffmpegDigest == pinned.FFmpegSHA256 &&
		ffprobeDigest == pinned.FFprobeSHA256
	if identity.Packaged {
		identity.SuppliedByOperator = false
		if pinned.ParityVerified {
			identity.StashParity = StashParityVerified
		}
	}
	version, err := run(ctx, identity.FFmpegPath, "-version")
	if err != nil {
		return fail("ffmpeg -version failed: %v", err)
	}
	identity.Version = parseVersion(version)
	if _, err := run(ctx, identity.FFprobePath, "-version"); err != nil {
		return fail("ffprobe -version failed: %v", err)
	}
	// Every later command is bounded and checked: a binary that answers -version and then floods,
	// hangs or fails is reported with what was learned, the error, and the flags the failed command
	// would have settled left unknown (they were reported false).
	failures := []string{}
	known := true
	if configuration, err := run(ctx, identity.FFmpegPath, "-buildconf"); err != nil {
		failures = append(failures, fmt.Sprintf("ffmpeg -buildconf failed: %v", err))
		known = false
	} else {
		identity.BuildConfiguration = parseBuildConfiguration(configuration)
		flags := " " + identity.BuildConfiguration + " "
		identity.Nonfree = flag(strings.Contains(flags, " --enable-nonfree "))
		if strings.Contains(flags, " --enable-libfdk-aac ") {
			identity.FDKAAC = flag(true)
		}
	}
	if identity.FDKAAC == nil {
		found := false
		for _, listing := range []string{"-encoders", "-decoders"} {
			output, err := run(ctx, identity.FFmpegPath, listing)
			if err != nil {
				failures = append(failures, fmt.Sprintf("ffmpeg %s failed: %v", listing, err))
				known = false
				continue
			}
			found = found || strings.Contains(output, "libfdk_aac")
		}
		if found || known {
			identity.FDKAAC = flag(found)
		}
	}
	if len(failures) > 0 {
		return fail("%s", strings.Join(failures, "; "))
	}
	return identity
}

func flag(value bool) *bool { return &value }

// Identifier identifies the configured FFmpeg once in the background. Current never waits: before
// Run finishes it reports StateIdentifying with the configured paths.
type Identifier struct {
	ffmpegPath, ffprobePath string
	pinned                  Pinned
	mu                      sync.Mutex
	result                  *Identity
}

func NewIdentifier(ffmpegPath, ffprobePath string, pinned Pinned) *Identifier {
	return &Identifier{ffmpegPath: ffmpegPath, ffprobePath: ffprobePath, pinned: pinned}
}

// Run identifies the FFmpeg and records the result.
func (identifier *Identifier) Run(ctx context.Context) Identity {
	identity := Identify(ctx, identifier.ffmpegPath, identifier.ffprobePath, identifier.pinned)
	identifier.mu.Lock()
	identifier.result = &identity
	identifier.mu.Unlock()
	return identity
}

// Current is the result, or StateIdentifying while Run has not finished.
func (identifier *Identifier) Current() Identity {
	identifier.mu.Lock()
	defer identifier.mu.Unlock()
	if identifier.result != nil {
		return *identifier.result
	}
	return Identity{FFmpegPath: identifier.ffmpegPath, FFprobePath: identifier.ffprobePath,
		StashParity: StashParityUnverified, State: StateIdentifying}
}

// Summary is the one startup log line: which FFmpeg is in use and what that means, without the
// build configuration.
func (identity Identity) Summary() string {
	if identity.Error != "" {
		return fmt.Sprintf("media runtime %s cannot be identified: %s", identity.FFmpegPath, identity.Error)
	}
	if identity.Packaged {
		parity := "Stash parity verified"
		if identity.StashParity != StashParityVerified {
			parity = "Stash parity not verified on this architecture"
		}
		return fmt.Sprintf("media runtime: the packaged FFmpeg %s (%s); %s", identity.Version, identity.FFmpegPath, parity)
	}
	notes := []string{}
	if identity.Nonfree != nil && *identity.Nonfree {
		notes = append(notes, "nonfree build")
	}
	if identity.FDKAAC != nil && *identity.FDKAAC {
		notes = append(notes, "links fdk-aac")
	}
	detail := ""
	if len(notes) > 0 {
		detail = " (" + strings.Join(notes, ", ") + ")"
	}
	return fmt.Sprintf("media runtime: operator-supplied FFmpeg %s at %s%s; pHashes are not verified "+
		"against Stash for this build, so they may not match Stash's (docs/deployment.md)",
		identity.Version, identity.FFmpegPath, detail)
}

func lookPath(path string) string {
	if !strings.ContainsRune(path, filepath.Separator) {
		if resolved, err := exec.LookPath(path); err == nil {
			return resolved
		}
	}
	return path
}

// regularFile resolves path deliberately (Lstat, then the link target) and requires a regular
// file no larger than maxBinaryBytes.
func regularFile(path string) (string, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	resolved := path
	if info.Mode()&os.ModeSymlink != 0 {
		if resolved, err = filepath.EvalSymlinks(path); err != nil {
			return "", err
		}
		if info, err = os.Lstat(resolved); err != nil {
			return "", err
		}
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%s is not a regular file", path)
	}
	if info.Size() > maxBinaryBytes {
		return "", fmt.Errorf("%s is larger than %d bytes", path, maxBinaryBytes)
	}
	return resolved, nil
}

func digest(ctx context.Context, path string) (string, error) {
	resolved, err := regularFile(path)
	if err != nil {
		return "", err
	}
	file, err := os.Open(resolved)
	if err != nil {
		return "", err
	}
	defer file.Close()
	hash := sha256.New()
	buffer := make([]byte, 1<<20)
	var read int64
	for {
		if err := ctx.Err(); err != nil {
			return "", fmt.Errorf("hashing %s: %w", path, err)
		}
		count, err := file.Read(buffer)
		read += int64(count)
		if read > maxBinaryBytes {
			return "", fmt.Errorf("%s is larger than %d bytes", path, maxBinaryBytes)
		}
		hash.Write(buffer[:count])
		if errors.Is(err, io.EOF) {
			return hex.EncodeToString(hash.Sum(nil)), nil
		}
		if err != nil {
			return "", err
		}
	}
}

// cappedBuffer keeps at most maxCommandOutput bytes; past that it stops the command (a process
// writing without end would otherwise block on the full pipe until the deadline).
type cappedBuffer struct {
	mu       sync.Mutex
	buffer   bytes.Buffer
	overflow bool
	stop     context.CancelFunc
}

func (output *cappedBuffer) Write(data []byte) (int, error) {
	output.mu.Lock()
	defer output.mu.Unlock()
	if output.overflow || output.buffer.Len()+len(data) > maxCommandOutput {
		output.overflow = true
		output.stop()
		return 0, errors.New("output limit reached")
	}
	return output.buffer.Write(data)
}

func (output *cappedBuffer) result() (string, bool) {
	output.mu.Lock()
	defer output.mu.Unlock()
	return output.buffer.String(), output.overflow
}

func run(ctx context.Context, path, argument string) (string, error) {
	resolved, err := regularFile(path)
	if err != nil {
		return "", err
	}
	commandCtx, stop := context.WithCancel(ctx)
	defer stop()
	output := &cappedBuffer{stop: stop}
	command := mediaexec.FFmpeg(commandCtx, resolved, "-hide_banner", argument)
	command.Stdout, command.Stderr = output, output
	command.WaitDelay = commandWaitDelay
	err = command.Run()
	text, overflow := output.result()
	switch {
	case overflow:
		return "", fmt.Errorf("printed more than %d bytes", maxCommandOutput)
	case errors.Is(err, exec.ErrWaitDelay):
		return "", errors.New("left a process holding its output open")
	case ctx.Err() != nil:
		return "", errors.New("timed out")
	case err != nil:
		return "", err
	}
	return text, nil
}

// parseVersion is the token after "ffmpeg version " on the first line.
func parseVersion(output string) string {
	line, _, _ := strings.Cut(output, "\n")
	_, rest, found := strings.Cut(line, " version ")
	if !found {
		return strings.TrimSpace(line)
	}
	version, _, _ := strings.Cut(strings.TrimSpace(rest), " ")
	return version
}

// parseBuildConfiguration joins -buildconf's flag lines.
func parseBuildConfiguration(output string) string {
	var flags []string
	length := 0
	for _, line := range strings.Split(output, "\n") {
		field := strings.TrimSpace(line)
		if !strings.HasPrefix(field, "--") {
			continue
		}
		if length+len(field)+1 > maxBuildConfiguration {
			break
		}
		flags = append(flags, field)
		length += len(field) + 1
	}
	return strings.Join(flags, " ")
}
