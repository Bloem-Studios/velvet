// Command velvet-scan-baseline measures scan and fingerprint timing against
// a generated fixture library on PostgreSQL, and writes the
// numbers with the host, FFmpeg build and settings to a local JSON file.
// Later scan and matching changes cite its metrics as before/after evidence.
//
// It runs the real server in-process, drives it through the public HTTP API,
// and observes it from outside: a read-only database connection, a write
// counter attached through the database driver, and an optional process
// shim that counts FFmpeg launches. It changes no server behaviour, and it
// never reads customer media: every fixture is generated with FFmpeg.
//
// Usage:
//
//	go run ./cmd/velvet-scan-baseline [flags]
//	go run ./cmd/velvet-scan-baseline compare this.json other.json
//
// See docs/scan-timing-baseline.md.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "compare" {
		os.Exit(compareCommand(os.Args[2:]))
	}
	os.Exit(runCommand(os.Args[1:]))
}

func compareCommand(args []string) int {
	if len(args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: velvet-scan-baseline compare this.json other.json")
		return 2
	}
	this, err := readResult(callerPath(args[0]))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	other, err := readResult(callerPath(args[1]))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	outcome := compareResults(this, other, args[1])
	printComparison(os.Stdout, outcome)
	if !outcome.Agree {
		return 3
	}
	return 0
}

func runCommand(args []string) int {
	flags := flag.NewFlagSet("velvet-scan-baseline", flag.ContinueOnError)
	drivers := flags.String("drivers", "postgres", "databases to measure: postgres, the only database Core supports")
	postgresAdmin := flags.String("postgres-admin-dsn", os.Getenv("VELVET_TEST_POSTGRES_ADMIN_DSN"),
		"PostgreSQL administrator DSN; a fresh database is created per repetition (default $VELVET_TEST_POSTGRES_ADMIN_DSN)")
	repetitions := flags.Int("reps", 3, "repetitions per database; each uses a fresh server, database and library")
	files := flags.Int("files", 16, "library videos for the full scan")
	newFiles := flags.Int("new-files", 6, "videos in each new-file batch (pHash backlog and idle)")
	changedFiles := flags.Int("changed-files", 3, "library videos rewritten for the changed-files incremental scan")
	images := flags.Int("images", 500, "small still images added to the library, so incremental scans cover a realistic inventory")
	duration := flags.Int("duration", 12, "seconds per fixture video")
	width := flags.Int("width", 1280, "fixture video width")
	height := flags.Int("height", 720, "fixture video height")
	fps := flags.Int("fps", 25, "fixture video frame rate")
	bitrate := flags.Int("bitrate", 6000, "fixture video bitrate, kb/s")
	gop := flags.Int("gop", 60, "fixture video keyframe interval, frames")
	processingMode := flags.String("processing-mode", "", "set the server's processing mode (low, standard, high) before scanning; default leaves the stored policy")
	cache := flags.String("cache", "warm", "page-cache state before the full scan: warm (pre-read) or cold (needs root to drop caches)")
	output := flags.String("out", "", "result file (default <repo>/.tmp/scan-baseline/<host>-<time>.json)")
	compare := flags.String("compare", "", "a previous result to check agreement with; exit 3 when it disagrees")
	fixtureCache := flags.String("fixture-cache", "", "generated fixture cache (default <user cache>/velvet-scan-baseline/fixtures)")
	workDir := flags.String("work", "", "scratch directory for libraries and databases (default a temporary directory)")
	keep := flags.Bool("keep", false, "keep each repetition's scratch directory")
	countLaunches := flags.Bool("count-launches", true, "count FFmpeg/FFprobe launches through a pass-through shim")
	ffmpeg := flags.String("ffmpeg", "ffmpeg", "FFmpeg binary")
	ffprobe := flags.String("ffprobe", "ffprobe", "FFprobe binary")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if *repetitions < 1 || *files < 1 || *newFiles < 1 || *changedFiles < 1 || *changedFiles > *files || *images < 0 {
		fmt.Fprintln(os.Stderr, "reps, files, new-files and changed-files must be positive, changed-files at most files")
		return 2
	}
	if *processingMode != "" && *processingMode != "low" && *processingMode != "standard" && *processingMode != "high" {
		fmt.Fprintln(os.Stderr, "processing-mode must be low, standard or high")
		return 2
	}
	if *cache != "warm" && *cache != "cold" {
		fmt.Fprintln(os.Stderr, "cache must be warm or cold")
		return 2
	}
	for _, path := range []*string{output, compare, fixtureCache, workDir} {
		*path = callerPath(*path)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	logf := func(format string, args ...any) {
		fmt.Fprintf(os.Stderr, "%s "+format+"\n", append([]any{time.Now().Format("15:04:05")}, args...)...)
	}
	result, err := run(ctx, runOptions{drivers: *drivers, postgresAdmin: *postgresAdmin, repetitions: *repetitions,
		spec: fixtureSpec{Files: *files, NewFiles: *newFiles, ChangedFiles: *changedFiles, Images: *images,
			DurationSeconds: *duration, Width: *width, Height: *height, FPS: *fps, BitrateKbps: *bitrate, GOPFrames: *gop},
		cache: *cache, processingMode: *processingMode, fixtureCache: *fixtureCache, workDir: *workDir, keep: *keep, countLaunches: *countLaunches,
		ffmpeg: *ffmpeg, ffprobe: *ffprobe}, logf)
	if err != nil {
		fmt.Fprintf(os.Stderr, "scan baseline: %v\n", err)
		return 1
	}
	exit := 0
	if *compare != "" {
		other, err := readResult(*compare)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		outcome := compareResults(result, other, *compare)
		result.Agreement = &outcome
		if !outcome.Agree {
			exit = 3
		}
	}
	path := *output
	if path == "" {
		hostname, _ := os.Hostname()
		hostname = strings.Split(hostname, ".")[0]
		path = filepath.Join(repositoryRoot(), ".tmp", "scan-baseline",
			fmt.Sprintf("%s-%s.json", hostname, result.StartedAt.UTC().Format("20060102T150405Z")))
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	raw, _ := json.MarshalIndent(result, "", "  ")
	if err := os.WriteFile(path, append(raw, '\n'), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	printSummary(os.Stdout, result)
	if result.Agreement != nil {
		printComparison(os.Stdout, *result.Agreement)
	}
	fmt.Printf("\nresult: %s\n", path)
	return exit
}

type runOptions struct {
	drivers, postgresAdmin string
	repetitions            int
	spec                   fixtureSpec
	cache                  string
	processingMode         string
	fixtureCache, workDir  string
	keep, countLaunches    bool
	ffmpeg, ffprobe        string
}

func run(ctx context.Context, options runOptions, logf func(string, ...any)) (Result, error) {
	started := time.Now().UTC()
	// The server's request log goes to the default logger; per-request
	// logging would add cost to every measured API call and bury progress.
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn})))
	ffmpeg, err := exec.LookPath(options.ffmpeg)
	if err != nil {
		return Result{}, fmt.Errorf("FFmpeg is required to generate fixtures: %w", err)
	}
	ffprobe, err := exec.LookPath(options.ffprobe)
	if err != nil {
		return Result{}, fmt.Errorf("FFprobe is required for inspection: %w", err)
	}
	ffmpeg, _ = filepath.Abs(ffmpeg)
	ffprobe, _ = filepath.Abs(ffprobe)
	workRoot := options.workDir
	if workRoot == "" {
		workRoot, err = os.MkdirTemp("", "velvet-scan-baseline-")
		if err != nil {
			return Result{}, err
		}
		if !options.keep {
			defer os.RemoveAll(workRoot)
		}
	}
	workRoot, _ = filepath.Abs(workRoot)
	if err := os.MkdirAll(workRoot, 0o755); err != nil {
		return Result{}, err
	}
	media := describeFFmpeg(ffmpeg, ffprobe)
	cacheRoot := options.fixtureCache
	if cacheRoot == "" {
		userCache, err := os.UserCacheDir()
		if err != nil {
			return Result{}, err
		}
		cacheRoot = filepath.Join(userCache, "velvet-scan-baseline", "fixtures")
	}
	fixtures, err := prepareFixtures(ctx, cacheRoot, ffmpeg, media.FFmpegVersion, options.spec, logf)
	if err != nil {
		return Result{}, err
	}
	effective := &settings{Repetitions: options.repetitions, Cache: options.cache,
		RecoveryIntervalMS: recoveryInterval.Milliseconds(), QuiesceMS: quiesceFor.Milliseconds(),
		SampleIntervalMS: sampleInterval.Milliseconds(), VelvetEnvironment: velvetEnvironment()}
	h := &harness{ffmpeg: ffmpeg, ffprobe: ffprobe, fixtures: fixtures, workRoot: workRoot, cache: options.cache,
		keep: options.keep, processingMode: options.processingMode, postgresAdminDSN: options.postgresAdmin, logf: logf, effectiveSettings: effective}
	if options.countLaunches {
		h.shimDir = filepath.Join(workRoot, "shim")
		if err := buildShim(ctx, h.shimDir); err != nil {
			return Result{}, fmt.Errorf("build the launch-counting shim (or pass -count-launches=false): %w", err)
		}
		media.Shimmed = true
	}
	load := &hostLoad{}
	startLoad, _ := sampleLoad()
	load.observe(startLoad, runtime.NumCPU())
	h.load = load
	result := Result{Schema: resultSchema, StartedAt: started, Host: describeHost(workRoot), Velvet: describeVelvet(),
		FFmpeg: media, Fixtures: fixtures, Tolerances: toleranceMap(), Metrics: metricMetadataMap()}
	for _, driver := range strings.Split(options.drivers, ",") {
		driver = strings.TrimSpace(driver)
		database := databaseResult{Driver: driver, Status: "ok"}
		switch {
		case driver == "sqlite":
			return Result{}, errors.New("sqlite is no longer measured: Velvet Core requires PostgreSQL")
		case driver != "postgres":
			return Result{}, fmt.Errorf("unknown driver %q", driver)
		case options.postgresAdmin == "":
			return Result{}, errors.New("no PostgreSQL administrator DSN: set VELVET_TEST_POSTGRES_ADMIN_DSN or " +
				"-postgres-admin-dsn (scripts/perf/scan-baseline.sh starts a disposable container when Docker is available)")
		}
		for index := 1; index <= options.repetitions; index++ {
			logf("%s: repetition %d of %d", driver, index, options.repetitions)
			repetition, version, err := h.runRepetition(ctx, driver, index)
			if err != nil {
				return Result{}, fmt.Errorf("%s repetition %d: %w", driver, index, err)
			}
			database.Version = version
			database.Repetitions = append(database.Repetitions, repetition)
		}
		summarizeDatabase(&database)
		result.Databases = append(result.Databases, database)
	}
	result.Settings = *effective
	endLoad, _ := sampleLoad()
	load.observe(endLoad, runtime.NumCPU())
	result.Load = *load
	if load.Loaded {
		result.Notes = append(result.Notes, fmt.Sprintf("the host was loaded during this run (peak 1-minute load %.2f per CPU); timings may be noisy", load.MaxPerCPU))
	}
	if !media.Shimmed {
		result.Notes = append(result.Notes, "launch counting disabled; FFmpeg launch metrics are absent")
	}
	// A pHash never decodes on a GPU.
	result.Notes = append(result.Notes, "pHashes decode on the CPU on every host; "+
		"phash.hardware.per_file_ms is absent")
	result.FinishedAt = time.Now().UTC()
	return result, nil
}

// buildShim compiles procshim and installs it as ffmpeg and ffprobe.
func buildShim(ctx context.Context, dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	binary := filepath.Join(dir, "procshim")
	command := exec.CommandContext(ctx, "go", "build", "-o", binary, "github.com/Velvet-Project/velvet-server/cmd/velvet-scan-baseline/procshim")
	command.Dir = serverModuleRoot()
	if combined, err := command.CombinedOutput(); err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(combined)))
	}
	for _, name := range []string{"ffmpeg", "ffprobe"} {
		if err := copyFile(binary, filepath.Join(dir, name)); err != nil {
			return err
		}
		if err := os.Chmod(filepath.Join(dir, name), 0o755); err != nil {
			return err
		}
	}
	return nil
}

// prepareCache sets the page-cache state the full scan starts from.
func prepareCache(state, dir string) error {
	if state == "warm" {
		return filepath.WalkDir(dir, func(path string, entry os.DirEntry, err error) error {
			if err != nil || entry.IsDir() {
				return err
			}
			file, err := os.Open(path)
			if err != nil {
				return err
			}
			defer file.Close()
			_, err = io.Copy(io.Discard, file)
			return err
		})
	}
	_ = exec.Command("sync").Run()
	var command *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		command = exec.Command("purge")
	case "linux":
		command = exec.Command("sh", "-c", "echo 3 > /proc/sys/vm/drop_caches")
	default:
		return fmt.Errorf("cold cache is not supported on %s", runtime.GOOS)
	}
	if combined, err := command.CombinedOutput(); err != nil {
		return fmt.Errorf("drop the page cache for a cold run (needs root): %w: %s", err, strings.TrimSpace(string(combined)))
	}
	return nil
}

// callerPath resolves a relative path flag against the directory the user
// ran scripts/perf/scan-baseline.sh from; the script itself runs here, in
// apps/server, so a relative path would otherwise land in the wrong place.
func callerPath(path string) string {
	caller := os.Getenv("VELVET_SCAN_BASELINE_CALLER_DIR")
	if path == "" || filepath.IsAbs(path) || caller == "" {
		return path
	}
	return filepath.Join(caller, path)
}

func repositoryRoot() string {
	if root := commandLine("git", "rev-parse", "--show-toplevel"); root != "" {
		return root
	}
	directory, _ := os.Getwd()
	return directory
}

// serverModuleRoot finds apps/server, where the go.mod lives.
func serverModuleRoot() string {
	directory, _ := os.Getwd()
	for current := directory; ; current = filepath.Dir(current) {
		if raw, err := os.ReadFile(filepath.Join(current, "go.mod")); err == nil &&
			strings.Contains(string(raw), "module github.com/Velvet-Project/velvet-server") {
			return current
		}
		if candidate := filepath.Join(current, "apps", "server"); fileExists(filepath.Join(candidate, "go.mod")) {
			return candidate
		}
		if filepath.Dir(current) == current {
			return directory
		}
	}
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return !errors.Is(err, os.ErrNotExist)
}
