// Command velvet-stash-parity compares Velvet's stored fingerprints with the
// pinned Stash release's on the same files. It is local operator tooling.
//
//	velvet-stash-parity compare -library DIR [-report FILE]
//	    Hashes DIR, read in place, with Velvet's production pipeline and with
//	    the pinned Stash container (no network, media mounted read-only),
//	    writes a local JSON report, and prints matched/mismatched counts and
//	    the mismatched paths. Exits 1 when any file differs. It fails if any
//	    entry under DIR changed during the run.
//
//	velvet-stash-parity check [-fixtures DIR] [-manifest FILE] [-latest TAG] [-json]
//	    Reports the Stash release the goldens record, the latest Stash
//	    release, and whether that release, run fresh over the fixtures on every
//	    platform, differs from the committed goldens. It only reports: it
//	    writes no file, no database and no media_fingerprints row. Exits 0
//	    when current, 1 when the verdict asks for action.
//
//	velvet-stash-parity goldens -fixtures DIR -manifest FILE
//	    Regenerates the golden manifest from Stash runs on every pinned
//	    platform. It refuses to replace an existing manifest whose values
//	    differ; a changed golden set goes to a new file.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/Velvet-Project/velvet-server/internal/mediaexec"
	"github.com/Velvet-Project/velvet-server/internal/stashparity"
	"github.com/Velvet-Project/velvet-server/internal/testsupport/pgtest"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if len(os.Args) < 2 {
		usage()
	}
	var err error
	code := 0
	switch os.Args[1] {
	case "compare":
		code, err = compare(ctx, os.Args[2:])
	case "check":
		code, err = check(ctx, os.Args[2:])
	case "goldens":
		err = goldens(ctx, os.Args[2:])
	default:
		usage()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "velvet-stash-parity:", err)
		os.Exit(2)
	}
	os.Exit(code)
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: velvet-stash-parity compare -library DIR [-report FILE]")
	fmt.Fprintln(os.Stderr, "       velvet-stash-parity check [-fixtures DIR] [-manifest FILE] [-latest TAG] [-json]")
	fmt.Fprintln(os.Stderr, "       velvet-stash-parity goldens -fixtures DIR -manifest FILE")
	os.Exit(2)
}

// Report is the local comparison report. It holds file paths and fingerprint
// values from the library, so it is written only to the local disk.
type Report struct {
	GeneratedAt time.Time                   `json:"generatedAt"`
	Library     string                      `json:"library"`
	Stash       stashparity.StashProvenance `json:"stash"`
	Velvet      velvetProvenance            `json:"velvet"`
	Comparison  stashparity.Comparison      `json:"comparison"`
	VelvetScan  velvetScan                  `json:"velvetScan"`
}

type velvetProvenance struct {
	StoredVersions map[string]string `json:"storedVersions"`
	FFmpeg         string            `json:"ffmpeg"`
	FFmpegVersion  string            `json:"ffmpegVersion"`
	HardwareReady  bool              `json:"hardwareReady"`
	Architecture   string            `json:"architecture"`
}

type velvetScan struct {
	Status      string `json:"status"`
	Error       string `json:"error,omitempty"`
	FailedFiles int64  `json:"failedFiles"`
}

func compare(ctx context.Context, arguments []string) (int, error) {
	flags := flag.NewFlagSet("compare", flag.ExitOnError)
	library := flags.String("library", "", "media directory to compare, read in place")
	reportPath := flags.String("report", "", "report file (default: the user cache directory)")
	ffmpeg := flags.String("ffmpeg", envOr("VELVET_FFMPEG_PATH", "ffmpeg"), "FFmpeg for Velvet")
	ffprobe := flags.String("ffprobe", envOr("VELVET_FFPROBE_PATH", "ffprobe"), "FFprobe for Velvet")
	platform := flags.String("platform", "", "Stash image platform (default: the Docker host's)")
	workers := flags.Int("workers", 2, "concurrent Velvet pHash generations")
	postgresAdmin := flags.String("postgres-admin-dsn", os.Getenv(pgtest.AdminEnvironment),
		"PostgreSQL administrator DSN; Velvet records into a throwaway database created and dropped there "+
			"(default $"+pgtest.AdminEnvironment+")")
	_ = flags.Parse(arguments)
	if *postgresAdmin == "" {
		return 0, errors.New("-postgres-admin-dsn is required: Velvet records into a throwaway PostgreSQL database")
	}
	if err := os.Setenv(pgtest.AdminEnvironment, *postgresAdmin); err != nil {
		return 0, err
	}
	if *library == "" {
		return 0, errors.New("-library is required")
	}
	root, err := filepath.Abs(*library)
	if err != nil {
		return 0, err
	}
	if info, err := os.Stat(root); err != nil || !info.IsDir() {
		return 0, fmt.Errorf("library %s is not a directory", root)
	}
	if *reportPath == "" {
		cache, err := os.UserCacheDir()
		if err != nil {
			return 0, err
		}
		*reportPath = filepath.Join(cache, "velvet", "stash-parity",
			"report-"+time.Now().UTC().Format("20060102T150405Z")+".json")
	}
	if *reportPath, err = filepath.Abs(*reportPath); err != nil {
		return 0, err
	}
	if relative, err := filepath.Rel(root, *reportPath); err == nil && filepath.IsLocal(relative) {
		return 0, errors.New("the report must be written outside the library; media is never written")
	}
	ffmpegPath, err := exec.LookPath(*ffmpeg)
	if err != nil {
		return 0, fmt.Errorf("Velvet needs FFmpeg: %w", err)
	}
	ffprobePath, err := exec.LookPath(*ffprobe)
	if err != nil {
		return 0, fmt.Errorf("Velvet needs FFprobe: %w", err)
	}

	before, err := snapshot(root)
	if err != nil {
		return 0, err
	}
	fmt.Fprintln(os.Stderr, "hashing with Stash", stashparity.StashRelease, "...")
	stash, err := stashparity.RunStash(ctx, root, stashparity.StashConfig{Platform: *platform})
	if err != nil {
		return 0, err
	}
	fmt.Fprintln(os.Stderr, "hashing with Velvet ...")
	databaseDSN, dropDatabase, err := pgtest.CreateEmpty(ctx, "velvet_stash_parity_")
	if err != nil {
		return 0, err
	}
	defer dropDatabase()
	velvet, err := stashparity.RunVelvet(ctx, root, stashparity.VelvetConfig{FFmpegPath: ffmpegPath,
		FFprobePath: ffprobePath, DatabaseDSN: databaseDSN, Workers: *workers, Timeout: 24 * time.Hour})
	if err != nil {
		return 0, err
	}
	after, err := snapshot(root)
	if err != nil {
		return 0, err
	}
	if !maps.Equal(before, after) {
		return 0, errors.New("the library changed during the comparison; rerun it on a quiescent library")
	}
	version, _ := mediaexec.FFmpeg(ctx, ffmpegPath, "-hide_banner", "-version").Output()
	report := Report{GeneratedAt: time.Now().UTC(), Library: root, Stash: stash.Provenance,
		Velvet: velvetProvenance{StoredVersions: stashparity.CurrentVelvetStoredVersions(), FFmpeg: ffmpegPath,
			FFmpegVersion: strings.SplitN(strings.TrimSpace(string(version)), "\n", 2)[0],
			HardwareReady: velvet.HardwareReady, Architecture: runtime.GOOS + "/" + runtime.GOARCH},
		Comparison: stashparity.Compare(velvet, stash),
		VelvetScan: velvetScan{Status: velvet.ScanStatus, Error: velvet.ScanError, FailedFiles: velvet.ScanFailedFiles}}
	if err := writeJSON(*reportPath, report, 0o600); err != nil {
		return 0, err
	}
	fmt.Printf("matched: %d\nmismatched: %d\n", report.Comparison.Matched, report.Comparison.Mismatched)
	for _, path := range report.Comparison.MismatchedPaths {
		fmt.Println("mismatch:", path)
	}
	if count := len(report.Comparison.NotConsideredByStash); count > 0 {
		fmt.Printf("not considered by Stash (not compared): %d\n", count)
	}
	fmt.Println("report:", *reportPath)
	if report.Comparison.Mismatched > 0 {
		return 1, nil
	}
	return 0, nil
}

func goldens(ctx context.Context, arguments []string) error {
	flags := flag.NewFlagSet("goldens", flag.ExitOnError)
	fixtures := flags.String("fixtures", "", "fixture directory")
	manifestPath := flags.String("manifest", "", "golden manifest to write")
	platforms := flags.String("platforms", "linux/amd64,linux/arm64", "Stash platforms that must agree")
	_ = flags.Parse(arguments)
	if *fixtures == "" || *manifestPath == "" {
		return errors.New("-fixtures and -manifest are required")
	}
	var runs []stashparity.StashRun
	for _, platform := range strings.Split(*platforms, ",") {
		fmt.Fprintln(os.Stderr, "hashing fixtures with Stash", stashparity.StashRelease, "on", platform, "...")
		run, err := stashparity.RunStash(ctx, *fixtures, stashparity.StashConfig{Platform: strings.TrimSpace(platform)})
		if err != nil {
			return err
		}
		runs = append(runs, run)
	}
	manifest, err := stashparity.BuildManifest(*fixtures, runs)
	if err != nil {
		return err
	}
	if err := stashparity.GuardGoldenReplacement(*manifestPath, manifest); err != nil {
		return err
	}
	if err := writeJSON(*manifestPath, manifest, 0o644); err != nil {
		return err
	}
	fmt.Println("wrote", *manifestPath)
	return nil
}

func check(ctx context.Context, arguments []string) (int, error) {
	flags := flag.NewFlagSet("check", flag.ExitOnError)
	fixtures := flags.String("fixtures", "internal/stashparity/testdata/fixtures", "committed fixture directory")
	manifestPath := flags.String("manifest", "internal/stashparity/testdata/manifest.json", "committed golden manifest")
	platforms := flags.String("platforms", "linux/amd64,linux/arm64", "Stash platforms to run")
	latest := flags.String("latest", "", "Stash release to treat as latest (default: GitHub's latest release)")
	asJSON := flags.Bool("json", false, "print the report as JSON")
	_ = flags.Parse(arguments)
	config := stashparity.CheckConfig{Fixtures: *fixtures, Manifest: *manifestPath,
		RunStash: func(ctx context.Context, root string, config stashparity.StashConfig) (stashparity.StashRun, error) {
			fmt.Fprintln(os.Stderr, "hashing fixtures with Stash", config.Image.Release, "on", config.Platform, "...")
			return stashparity.RunStash(ctx, root, config)
		}}
	for _, platform := range strings.Split(*platforms, ",") {
		config.Platforms = append(config.Platforms, strings.TrimSpace(platform))
	}
	if *latest != "" {
		config.LatestRelease = func(context.Context) (string, error) { return *latest, nil }
	}
	report, err := stashparity.Check(ctx, config)
	if err != nil {
		return 0, err
	}
	if *asJSON {
		payload, err := json.MarshalIndent(report, "", "  ")
		if err != nil {
			return 0, err
		}
		fmt.Println(string(payload))
		return report.ExitCode(), nil
	}
	fmt.Printf("recorded Stash release: %s (%s)\n", report.RecordedRelease, report.RecordedImageIndex)
	fmt.Printf("latest Stash release:   %s (%s)\n", report.LatestRelease, report.LatestImageIndex)
	fmt.Printf("Velvet stored pHash version: %s (unchanged by this check)\n", report.VelvetStoredPHashVersion)
	fmt.Printf("fresh Stash run on: %s\n", strings.Join(report.Platforms, ", "))
	if report.ImageMoved {
		fmt.Println("the recorded release tag now names a different image than the pinned digest")
	}
	if report.GoldensChanged {
		fmt.Printf("goldens changed: yes (%d differences)\n", len(report.Differences))
		for _, difference := range report.Differences {
			fmt.Println("  differs:", difference)
		}
	} else {
		fmt.Println("goldens changed: no")
	}
	fmt.Println("verdict:", report.Verdict)
	switch report.Verdict {
	case stashparity.VerdictRecordNewRelease:
		fmt.Println("next: record the new Stash release only; see docs/media-fingerprints.md")
	case stashparity.VerdictInvestigate:
		fmt.Println("next: investigate before calling this a recipe change; adopting one is a separate change")
	}
	return report.ExitCode(), nil
}

func writeJSON(path string, value any, mode os.FileMode) error {
	payload, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, append(payload, '\n'), mode)
}

// snapshot records every entry under root, so a run can prove it changed
// nothing in the library.
func snapshot(root string) (map[string]string, error) {
	entries := map[string]string{}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		entries[path] = fmt.Sprintf("%s %d %d", info.Mode(), info.Size(), info.ModTime().UnixNano())
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("snapshot library: %w", err)
	}
	return entries, nil
}

func envOr(name, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(name)); value != "" {
		return value
	}
	return fallback
}
