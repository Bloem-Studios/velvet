package stashparity

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"

	"github.com/Velvet-Project/velvet-server/internal/storage"
)

// Check verdicts.
const (
	// VerdictCurrent: the latest Stash release is the recorded one and it still
	// produces exactly the committed goldens.
	VerdictCurrent = "current"
	// VerdictRecordNewRelease: a newer Stash release produces exactly the
	// committed goldens. Only the recorded Stash release changes.
	VerdictRecordNewRelease = "record-new-release"
	// VerdictInvestigate: a fresh Stash run differs from the committed goldens,
	// or the recorded release tag now names another image. This is not yet a
	// recipe change; adopting one goes through a new algorithm version.
	VerdictInvestigate = "investigate"
)

// GoldenDifference is one golden value a fresh Stash run disagrees with.
// Platform is set for per-platform pHash values only.
type GoldenDifference struct {
	File     string `json:"file"`
	Field    string `json:"field"`
	Platform string `json:"platform,omitempty"`
	Recorded string `json:"recorded"`
	Fresh    string `json:"fresh"`
}

// DiffGoldens lists every value fresh disagrees with recorded on, in fixture
// order. pHash is compared only on the given platforms, the ones the fresh
// goldens were produced on.
func DiffGoldens(recorded, fresh Manifest, platforms []string) []GoldenDifference {
	byFile := func(manifest Manifest) map[string]GoldenFixture {
		fixtures := make(map[string]GoldenFixture, len(manifest.Fixtures))
		for _, fixture := range manifest.Fixtures {
			fixtures[fixture.File] = fixture
		}
		return fixtures
	}
	recordedFixtures, freshFixtures := byFile(recorded), byFile(fresh)
	files := make([]string, 0, len(recordedFixtures))
	for file := range recordedFixtures {
		files = append(files, file)
	}
	for file := range freshFixtures {
		if _, ok := recordedFixtures[file]; !ok {
			files = append(files, file)
		}
	}
	sort.Strings(files)
	sortedPlatforms := append([]string(nil), platforms...)
	sort.Strings(sortedPlatforms)

	var differences []GoldenDifference
	for _, file := range files {
		old, hasOld := recordedFixtures[file]
		current, hasCurrent := freshFixtures[file]
		if !hasOld || !hasCurrent {
			differences = append(differences, GoldenDifference{File: file, Field: "fixture",
				Recorded: presence(hasOld), Fresh: presence(hasCurrent)})
			continue
		}
		add := func(field, platform, recordedValue, freshValue string) {
			if recordedValue != freshValue {
				differences = append(differences, GoldenDifference{File: file, Field: field, Platform: platform,
					Recorded: recordedValue, Fresh: freshValue})
			}
		}
		add("size", "", strconv.FormatInt(old.Size, 10), strconv.FormatInt(current.Size, 10))
		add("sha256", "", old.SHA256, current.SHA256)
		add("video", "", strconv.FormatBool(old.Video), strconv.FormatBool(current.Video))
		add("stashDurationSeconds", "", strconv.FormatFloat(old.StashDurationSeconds, 'g', -1, 64),
			strconv.FormatFloat(current.StashDurationSeconds, 'g', -1, 64))
		add("oshash", "", old.OSHash, current.OSHash)
		add("md5", "", old.MD5, current.MD5)
		add("stashError", "", old.StashError, current.StashError)
		for _, platform := range sortedPlatforms {
			add("phash", platform, old.PHash[platform], current.PHash[platform])
		}
	}
	return differences
}

func presence(present bool) string {
	if present {
		return "present"
	}
	return "absent"
}

// GuardGoldenReplacement refuses to replace an existing golden manifest with
// one that changes or drops a recorded value. Old golden sets are kept:
// identical values may refresh provenance and add fixtures in place, but
// changed values belong in a new file.
func GuardGoldenReplacement(path string, fresh Manifest) error {
	recorded, err := LoadManifest(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var platforms []string
	for _, run := range fresh.StashRuns {
		platforms = append(platforms, run.Platform)
	}
	if len(platforms) == 0 {
		for platform := range StashPlatformDigests {
			platforms = append(platforms, platform)
		}
	}
	var lines []string
	for _, difference := range DiffGoldens(recorded, fresh, platforms) {
		// A newly added fixture leaves every recorded value as it was.
		if difference.Field == "fixture" && difference.Recorded == presence(false) {
			continue
		}
		lines = append(lines, difference.String())
	}
	if len(lines) == 0 {
		return nil
	}
	return fmt.Errorf("Stash %s values differ from the goldens in %s; keep that golden set and write the new one to a "+
		"new -manifest path, then follow docs/media-fingerprints.md:\n  %s", fresh.StashRelease, path,
		strings.Join(lines, "\n  "))
}

func (difference GoldenDifference) String() string {
	field := difference.Field
	if difference.Platform != "" {
		field += " (" + difference.Platform + ")"
	}
	return fmt.Sprintf("%s %s: recorded %q, fresh %q", difference.File, field, difference.Recorded, difference.Fresh)
}

// CheckConfig drives Check. The functions default to the real GitHub release
// lookup, registry resolution and Stash container.
type CheckConfig struct {
	Fixtures  string
	Manifest  string
	Platforms []string

	LatestRelease func(context.Context) (string, error)
	ResolveImage  func(context.Context, string) (StashImageRef, error)
	RunStash      func(context.Context, string, StashConfig) (StashRun, error)
}

// CheckReport is what Check found. It is only a report: nothing in it has
// been written anywhere.
type CheckReport struct {
	RecordedRelease    string `json:"recordedRelease"`
	RecordedImageIndex string `json:"recordedImageIndex"`
	LatestRelease      string `json:"latestRelease"`
	LatestImageIndex   string `json:"latestImageIndex"`
	NewerRelease       bool   `json:"newerRelease"`
	// ImageMoved is true when the recorded release tag names an image other
	// than the pinned one.
	ImageMoved bool `json:"imageMoved"`
	// VelvetStoredPHashVersion is the pHash version Velvet stores. The check
	// never changes it.
	VelvetStoredPHashVersion string             `json:"velvetStoredPhashVersion"`
	Platforms                []string           `json:"platforms"`
	FreshRuns                []StashProvenance  `json:"freshRuns"`
	GoldensChanged           bool               `json:"goldensChanged"`
	Differences              []GoldenDifference `json:"differences"`
	Verdict                  string             `json:"verdict"`
}

// ExitCode is 0 when nothing needs doing and 1 when the verdict asks for
// action.
func (report CheckReport) ExitCode() int {
	if report.Verdict == VerdictCurrent {
		return 0
	}
	return 1
}

// Check compares the Stash release the committed goldens record with the
// latest Stash release, runs that release over the fixtures on every
// platform, and reports whether the fresh values differ from the goldens.
//
// It only reads: it never writes the manifest or fixtures, never touches a
// database or media_fingerprints, and never changes a stored algorithm
// version.
func Check(ctx context.Context, config CheckConfig) (CheckReport, error) {
	if config.Fixtures == "" || config.Manifest == "" {
		return CheckReport{}, errors.New("fixtures and manifest are required")
	}
	if len(config.Platforms) == 0 {
		return CheckReport{}, errors.New("at least one Stash platform is required")
	}
	if config.LatestRelease == nil {
		config.LatestRelease = func(ctx context.Context) (string, error) {
			return LatestStashRelease(ctx, nil, StashLatestReleaseURL)
		}
	}
	if config.ResolveImage == nil {
		config.ResolveImage = ResolveStashImage
	}
	if config.RunStash == nil {
		config.RunStash = RunStash
	}
	recorded, err := LoadManifest(config.Manifest)
	if err != nil {
		return CheckReport{}, err
	}
	if recorded.StashRelease != StashRelease {
		return CheckReport{}, fmt.Errorf("goldens record Stash %s but the pinned release is %s", recorded.StashRelease,
			StashRelease)
	}
	latest, err := config.LatestRelease(ctx)
	if err != nil {
		return CheckReport{}, err
	}
	image, err := config.ResolveImage(ctx, latest)
	if err != nil {
		return CheckReport{}, err
	}
	report := CheckReport{RecordedRelease: recorded.StashRelease, RecordedImageIndex: StashImageIndex,
		LatestRelease: latest, LatestImageIndex: image.ImageIndex, NewerRelease: latest != recorded.StashRelease,
		VelvetStoredPHashVersion: storage.FingerprintPHashVersion,
		Platforms:                append([]string(nil), config.Platforms...), Differences: []GoldenDifference{}}
	report.ImageMoved = !report.NewerRelease && image.ImageIndex != StashImageIndex

	var runs []StashRun
	for _, platform := range config.Platforms {
		run, err := config.RunStash(ctx, config.Fixtures, StashConfig{Image: image, Platform: platform})
		if err != nil {
			return CheckReport{}, fmt.Errorf("Stash %s on %s: %w", latest, platform, err)
		}
		runs = append(runs, run)
		report.FreshRuns = append(report.FreshRuns, run.Provenance)
	}
	fresh, err := BuildManifest(config.Fixtures, runs)
	if err != nil {
		return CheckReport{}, err
	}
	if differences := DiffGoldens(recorded, fresh, config.Platforms); len(differences) > 0 {
		report.Differences, report.GoldensChanged = differences, true
	}
	switch {
	case report.GoldensChanged || report.ImageMoved:
		report.Verdict = VerdictInvestigate
	case report.NewerRelease:
		report.Verdict = VerdictRecordNewRelease
	default:
		report.Verdict = VerdictCurrent
	}
	return report, nil
}
