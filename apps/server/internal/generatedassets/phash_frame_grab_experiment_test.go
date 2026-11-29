package generatedassets

// Experiment: extracting the 25 Stash pHash frames with one FFmpeg process
// instead of one per frame. The candidate was not adopted; this file is the
// evidence and re-checks the decision. It runs only when
// VELVET_PHASH_FRAME_GRAB_EXPERIMENT=1:
//
//	VELVET_PHASH_FRAME_GRAB_EXPERIMENT=1 go test ./internal/generatedassets \
//	    -run TestPHashSingleProcessFrameGrabExperiment -v -count=1
//
// VELVET_PHASH_FRAME_GRAB_EXPERIMENT_MEDIA may name a directory of extra
// videos to time (it is read only). See docs/media-fingerprints.md for the
// recorded result.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/draw"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/corona10/goimagehash"
)

const (
	frameGrabExperimentEnv      = "VELVET_PHASH_FRAME_GRAB_EXPERIMENT"
	frameGrabExperimentMediaEnv = "VELVET_PHASH_FRAME_GRAB_EXPERIMENT_MEDIA"
	frameGrabExperimentReps     = 5
)

// stashPHashSampleSeconds are the 25 sample times production computes for a
// source whose duration, rounded to milliseconds, is durationMS. Production
// rounds FFprobe's format duration to hundredths of a second, as Stash does.
func stashPHashSampleSeconds(durationMS int64) []float64 {
	return stashPHashFrameTimes(math.Round(float64(durationMS)/10) / 100)
}

// singleProcessStashPHashArgs is the candidate: one FFmpeg process with 25
// inputs, each opened with the same input options and input seek as
// stashPHashFrameArgs, and 25 outputs with the same filter and encoder. FFmpeg
// cannot seek one input to 25 points, so this is the only one-process form
// that keeps the per-frame seek semantics Stash uses. (A single decode with
// split and trim also matched on every fixture, but it decodes the whole file:
// 33 s instead of 2.5 s for a 10-minute 1080p source.)
func singleProcessStashPHashArgs(_ ffmpegGenerator, input, directory string, seconds []float64) []string {
	arguments := []string{"-v", "error", "-y"}
	// pHash frames always decode on the CPU.
	for _, second := range seconds {
		arguments = append(arguments, "-ss", fmt.Sprint(second), "-i", input)
	}
	filter := fmt.Sprintf("scale=%d:-2", stashPHashWidth)
	for index := range seconds {
		arguments = append(arguments, "-map", strconv.Itoa(index)+":v:0", "-frames:v", "1", "-vf", filter,
			"-c:v", "bmp", "-f", "rawvideo", "-y", filepath.Join(directory, fmt.Sprintf("frame-%02d.bmp", index)))
	}
	return arguments
}

type frameGrabRun struct {
	frames  [][]byte
	elapsed time.Duration
	maxRSS  int64 // bytes, the largest of the run's FFmpeg processes
}

func rusageMaxRSS(state *os.ProcessState) int64 {
	usage, ok := state.SysUsage().(*syscall.Rusage)
	if !ok {
		return 0
	}
	if runtime.GOOS == "darwin" {
		return usage.Maxrss // bytes on Darwin
	}
	return usage.Maxrss * 1024 // KiB on Linux
}

// grabFramesPerProcess runs the production per-frame command, with
// stashPHashFrames' concurrency or another, and keeps each frame's raw BMP.
func grabFramesPerProcess(ctx context.Context, generator ffmpegGenerator, input string, durationMS int64, concurrency int) (frameGrabRun, error) {
	seconds := stashPHashSampleSeconds(durationMS)
	run := frameGrabRun{frames: make([][]byte, len(seconds))}
	errs := make([]error, len(seconds))
	var mutex sync.Mutex
	slots := make(chan struct{}, concurrency)
	var group sync.WaitGroup
	started := time.Now()
	for index, second := range seconds {
		group.Add(1)
		go func() {
			defer group.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			command := exec.CommandContext(ctx, generator.path, stashPHashFrameArgs(generator, input, second, false, 0)...)
			var stdout, stderr bytes.Buffer
			command.Stdout, command.Stderr = &stdout, &stderr
			if err := command.Run(); err != nil {
				errs[index] = fmt.Errorf("frame %d: %w: %s", index, err, strings.TrimSpace(stderr.String()))
				return
			}
			run.frames[index] = stdout.Bytes()
			mutex.Lock()
			run.maxRSS = max(run.maxRSS, rusageMaxRSS(command.ProcessState))
			mutex.Unlock()
		}()
	}
	group.Wait()
	run.elapsed = time.Since(started)
	for _, err := range errs {
		if err != nil {
			return run, err
		}
	}
	return run, nil
}

func grabFramesSingleProcess(ctx context.Context, generator ffmpegGenerator, input string, durationMS int64) (frameGrabRun, error) {
	directory, err := os.MkdirTemp("", "c8-single-process-*")
	if err != nil {
		return frameGrabRun{}, err
	}
	defer os.RemoveAll(directory)
	seconds := stashPHashSampleSeconds(durationMS)
	started := time.Now()
	command := exec.CommandContext(ctx, generator.path, singleProcessStashPHashArgs(generator, input, directory, seconds)...)
	var stderr bytes.Buffer
	command.Stderr = &stderr
	if err := command.Run(); err != nil {
		return frameGrabRun{}, fmt.Errorf("single process: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	run := frameGrabRun{elapsed: time.Since(started), maxRSS: rusageMaxRSS(command.ProcessState)}
	for index := range seconds {
		payload, err := os.ReadFile(filepath.Join(directory, fmt.Sprintf("frame-%02d.bmp", index)))
		if err != nil {
			return frameGrabRun{}, fmt.Errorf("frame %d: %w", index, err)
		}
		run.frames = append(run.frames, payload)
	}
	return run, nil
}

// montageOf decodes raw frames the way stashPHashFrame does and builds the
// production montage, returning its pixels and pHash.
func montageOf(t *testing.T, raw [][]byte) ([]byte, uint64) {
	t.Helper()
	frames := make([]image.Image, len(raw))
	for index, payload := range raw {
		frame, _, err := image.Decode(bytes.NewReader(payload))
		if err != nil {
			t.Fatalf("decode frame %d: %v", index, err)
		}
		frames[index] = frame
	}
	montage, err := stashPHashMontage(frames)
	if err != nil {
		t.Fatal(err)
	}
	rgba := image.NewNRGBA(montage.Bounds())
	draw.Draw(rgba, rgba.Bounds(), montage, montage.Bounds().Min, draw.Src)
	hash, err := goimagehash.PerceptionHash(montage)
	if err != nil {
		t.Fatal(err)
	}
	return rgba.Pix, hash.GetHash()
}

// probeDurationMS reads the container duration in whole milliseconds, as the
// inspector stores it.
func probeDurationMS(t *testing.T, ffprobe, input string) int64 {
	t.Helper()
	output, err := exec.Command(ffprobe, "-v", "error", "-show_entries", "format=duration",
		"-of", "default=noprint_wrappers=1:nokey=1", input).Output()
	if err != nil {
		t.Fatalf("probe %s: %v", input, err)
	}
	seconds, err := strconv.ParseFloat(strings.TrimSpace(string(output)), 64)
	if err != nil {
		t.Fatalf("parse duration of %s: %v", input, err)
	}
	return int64(seconds * 1000)
}

func hostLoad() string {
	if runtime.GOOS == "darwin" {
		output, err := exec.Command("sysctl", "-n", "vm.loadavg").Output()
		if err == nil {
			return strings.TrimSpace(string(output))
		}
	}
	output, err := os.ReadFile("/proc/loadavg")
	if err == nil {
		return strings.TrimSpace(string(output))
	}
	return "unknown"
}

type experimentFixture struct {
	path       string
	durationMS int64
	golden     string // this architecture's Stash golden, "" for timing-only media
}

func TestPHashSingleProcessFrameGrabExperiment(t *testing.T) {
	if os.Getenv(frameGrabExperimentEnv) != "1" {
		t.Skipf("frame-grab experiment; set %s=1 to run it", frameGrabExperimentEnv)
	}
	ffmpeg, err := exec.LookPath(firstNonEmpty(os.Getenv("VELVET_FFMPEG_PATH"), "ffmpeg"))
	if err != nil {
		t.Fatal(err)
	}
	ffprobe, err := exec.LookPath(firstNonEmpty(os.Getenv("VELVET_FFPROBE_PATH"), "ffprobe"))
	if err != nil {
		t.Fatal(err)
	}
	version, _ := exec.Command(ffmpeg, "-hide_banner", "-version").Output()
	t.Logf("ffmpeg: %s; GOARCH %s; %d logical CPUs; load at start %s",
		strings.SplitN(string(version), "\n", 2)[0], runtime.GOARCH, runtime.NumCPU(), hostLoad())
	t.Logf("hardware: VAAPI pHash decoding needs a Linux VAAPI device; this run measures software only")

	fixtures := loadGoldenFixtures(t, ffprobe)
	ctx := context.Background()
	software := ffmpegGenerator{path: ffmpeg}

	// Parity: every frame byte-identical, the montage pixel-identical, and the
	// hash equal to production and to Stash's golden on this architecture.
	for _, fixture := range fixtures {
		name := filepath.Base(fixture.path)
		current, err := grabFramesPerProcess(ctx, software, fixture.path, fixture.durationMS, stashPHashFrameConcurrency)
		if err != nil {
			t.Fatalf("%s current: %v", name, err)
		}
		candidate, err := grabFramesSingleProcess(ctx, software, fixture.path, fixture.durationMS)
		if err != nil {
			t.Fatalf("%s single process: %v", name, err)
		}
		differing := 0
		for index := range current.frames {
			if !bytes.Equal(current.frames[index], candidate.frames[index]) {
				differing++
				t.Errorf("%s frame %d differs (%d vs %d bytes)", name, index, len(current.frames[index]), len(candidate.frames[index]))
			}
		}
		currentPixels, currentHash := montageOf(t, current.frames)
		candidatePixels, candidateHash := montageOf(t, candidate.frames)
		source, err := probeStashPHashSource(ctx, ffprobe, fixture.path)
		if err != nil {
			t.Fatalf("%s probe: %v", name, err)
		}
		production, err := software.sampleStashVideoPHash(ctx, fixture.path, source)
		if err != nil {
			t.Fatalf("%s production pHash: %v", name, err)
		}
		montageEqual := bytes.Equal(currentPixels, candidatePixels)
		if !montageEqual {
			t.Errorf("%s montage pixels differ", name)
		}
		if candidateHash != production || currentHash != production {
			t.Errorf("%s hash: candidate %016x, current %016x, production %016x", name, candidateHash, currentHash, production)
		}
		if got := fmt.Sprintf("%016x", candidateHash); got != fixture.golden {
			t.Errorf("%s candidate %s != Stash golden %s (%s)", name, got, fixture.golden, runtime.GOARCH)
		}
		t.Logf("parity %-26s durationMS=%-6d differing frames=%d/25 montage equal=%t pHash=%016x golden=%s",
			name, fixture.durationMS, differing, montageEqual, candidateHash, fixture.golden)
	}

	// Timing: production per-frame (concurrency 2), the single process, and a
	// control with per-frame processes at the single process's concurrency
	// (25), which separates launch overhead from parallelism.
	timed := append([]experimentFixture(nil), fixtures...)
	timed = append(timed, generatedTimingMedia(t, ffmpeg, ffprobe)...)
	if extra := os.Getenv(frameGrabExperimentMediaEnv); extra != "" {
		timed = append(timed, mediaIn(t, ffprobe, extra)...)
	}
	for _, fixture := range timed {
		name := filepath.Base(fixture.path)
		var current, candidate, control []time.Duration
		var currentRSS, candidateRSS int64
		for range frameGrabExperimentReps {
			run, err := grabFramesPerProcess(ctx, software, fixture.path, fixture.durationMS, stashPHashFrameConcurrency)
			if err != nil {
				t.Fatalf("%s current: %v", name, err)
			}
			current, currentRSS = append(current, run.elapsed), max(currentRSS, run.maxRSS)
			run, err = grabFramesSingleProcess(ctx, software, fixture.path, fixture.durationMS)
			if err != nil {
				t.Fatalf("%s single process: %v", name, err)
			}
			candidate, candidateRSS = append(candidate, run.elapsed), max(candidateRSS, run.maxRSS)
			run, err = grabFramesPerProcess(ctx, software, fixture.path, fixture.durationMS, stashPHashFrameCount)
			if err != nil {
				t.Fatalf("%s control: %v", name, err)
			}
			control = append(control, run.elapsed)
		}
		t.Logf("timing %-26s current(p2) %s | single process %s | per-frame p25 %s | peak RSS per process: current %d MiB, single %d MiB | load %s",
			name, summarize(current), summarize(candidate), summarize(control), currentRSS>>20, candidateRSS>>20, hostLoad())
	}
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

// summarize prints the median and range in milliseconds.
func summarize(durations []time.Duration) string {
	sorted := slices.Clone(durations)
	slices.Sort(sorted)
	ms := func(duration time.Duration) int64 { return duration.Milliseconds() }
	return fmt.Sprintf("%d ms (%d–%d)", ms(sorted[len(sorted)/2]), ms(sorted[0]), ms(sorted[len(sorted)-1]))
}

func loadGoldenFixtures(t *testing.T, ffprobe string) []experimentFixture {
	t.Helper()
	const directory = "../stashparity/testdata/fixtures"
	payload, err := os.ReadFile("../stashparity/testdata/manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		Fixtures []struct {
			File  string            `json:"file"`
			Video bool              `json:"video"`
			PHash map[string]string `json:"phash"`
		} `json:"fixtures"`
	}
	if err := json.Unmarshal(payload, &manifest); err != nil {
		t.Fatal(err)
	}
	platform := "linux/" + runtime.GOARCH
	var fixtures []experimentFixture
	for _, entry := range manifest.Fixtures {
		if !entry.Video {
			continue
		}
		path := filepath.Join(directory, entry.File)
		fixtures = append(fixtures, experimentFixture{path: path, durationMS: probeDurationMS(t, ffprobe, path),
			golden: entry.PHash[platform]})
	}
	if len(fixtures) == 0 {
		t.Fatal("no video fixtures in the golden manifest")
	}
	return fixtures
}

// generatedTimingMedia generates one clip shaped like the scan baseline's
// default fixture (12 s, 1280x720, 25 fps, 6000 kb/s, GOP 60).
func generatedTimingMedia(t *testing.T, ffmpeg, ffprobe string) []experimentFixture {
	t.Helper()
	path := filepath.Join(t.TempDir(), "baseline-shape-720p-12s.mp4")
	command := exec.Command(ffmpeg, "-nostdin", "-v", "error", "-f", "lavfi",
		"-i", "testsrc2=size=1280x720:rate=25,noise=alls=8:allf=t", "-t", "12",
		"-c:v", "libx264", "-b:v", "6000k", "-g", "60", "-pix_fmt", "yuv420p", "-y", path)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("generate timing clip: %v: %s", err, output)
	}
	return []experimentFixture{{path: path, durationMS: probeDurationMS(t, ffprobe, path)}}
}

func mediaIn(t *testing.T, ffprobe, directory string) []experimentFixture {
	t.Helper()
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatal(err)
	}
	var media []experimentFixture
	for _, entry := range entries {
		if entry.Type().IsRegular() {
			path := filepath.Join(directory, entry.Name())
			media = append(media, experimentFixture{path: path, durationMS: probeDurationMS(t, ffprobe, path)})
		}
	}
	return media
}
